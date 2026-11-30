// Package server implements the S3-compatible HTTP API over a store.Store.
package server

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jclement/nanos3/internal/buckets"
	"github.com/jclement/nanos3/internal/store"
)

const maxXMLBody = 1 << 20 // request bodies for ?delete / CompleteMultipartUpload

// Config holds the server's identity. Buckets, credentials and storage policy
// all live in the registry — none of it is settable from the command line.
type Config struct {
	Registry *buckets.Registry
	// Settings are the effective process settings at startup: what the
	// dashboard last saved, with any explicitly-supplied flag layered over it.
	Settings buckets.Settings
	// Locks maps a settings field to the flag or environment variable pinning
	// it, so the dashboard can disable that control instead of accepting an
	// edit the next restart would discard.
	Locks map[string]string
	// LogLevel is the live level the process logs at. The dashboard writes to
	// it directly; nil disables changing the level from the UI.
	LogLevel *slog.LevelVar
	// Logs holds the recent log records the dashboard displays. nil hides the
	// log viewer entirely.
	Logs *LogBuffer
	// UI is the built dashboard SPA. nil serves a page explaining how to build
	// it, which is what a Go-only checkout gets.
	UI fs.FS
	// Network describes the socket this process actually bound, for display
	// only. It is deliberately not settable from the dashboard: see resolveTLS
	// in main for why the launcher owns the socket.
	Network NetworkInfo
	Version string
	Admin   AdminConfig
}

// NetworkInfo is the read-only summary of how this process is listening.
type NetworkInfo struct {
	Listen string
	TLS    string
}

// Server is the S3 API front end plus the admin UI.
type Server struct {
	cfg     Config
	log     *slog.Logger
	start   time.Time
	metrics metrics
	admin   *adminState
	events  *hub

	// settings is swapped wholesale on every save so readers on the request
	// path never take a lock. Fields needing a restart are stored here too,
	// and simply are not consulted until the next boot.
	settings atomic.Pointer[buckets.Settings]

	// proxies is the parsed forwarding configuration. Like settings it is
	// swapped wholesale rather than mutated, and for the same reason: it is
	// rewritten by whichever request saves the proxy settings while every other
	// request is reading it on the hot path.
	proxies atomic.Pointer[proxyConfig]
}

// live returns the settings currently in force.
func (s *Server) live() buckets.Settings { return *s.settings.Load() }

// region is the region reported to clients.
func (s *Server) region() string { return s.live().Region }

// proxy is the forwarding configuration currently in force.
func (s *Server) proxy() *proxyConfig { return s.proxies.Load() }

// setLive swaps in a mutated copy of the running settings. Readers hold the
// old pointer until their next Load, which is fine: every field here is a
// hint for the next request, not state anything is mid-way through using.
func (s *Server) setLive(mutate func(*buckets.Settings)) {
	next := s.live()
	mutate(&next)
	s.settings.Store(&next)
}

// New creates a Server.
func New(cfg Config, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	if cfg.Registry == nil {
		panic("server.New: Config.Registry is required")
	}
	if cfg.Settings.Region == "" {
		cfg.Settings = buckets.DefaultSettings()
	}
	s := &Server{cfg: cfg, log: log, start: time.Now(), events: newHub()}
	settings := cfg.Settings
	s.settings.Store(&settings)
	s.proxies.Store(parseProxyConfig(settings.IPHeaders, settings.IPPriority))
	s.admin = newAdminState(cfg.Admin)
	return s
}

// bucketCtx binds one request to one bucket. It embeds *Server so the handlers
// keep reaching the shared pieces (logging, config, error rendering) unchanged
// while the store and bucket name become per-request values.
type bucketCtx struct {
	*Server
	name string
	st   *store.Store
}

// bucketFor resolves a bucket name to its store, or nil if there is no such
// bucket.
func (s *Server) bucketFor(name string) *bucketCtx {
	if st := s.cfg.Registry.Store(name); st != nil {
		return &bucketCtx{Server: s, name: name, st: st}
	}
	return nil
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
}

func (sr *statusRecorder) WriteHeader(code int) {
	if sr.wroteHeader {
		return
	}
	sr.wroteHeader = true
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func (sr *statusRecorder) Write(p []byte) (int, error) {
	if !sr.wroteHeader {
		sr.WriteHeader(http.StatusOK)
	}
	n, err := sr.ResponseWriter.Write(p)
	sr.bytes += int64(n)
	return n, err
}

// Flush forwards to the underlying ResponseWriter. Without it this wrapper
// hides the Flusher the event stream needs, and the dashboard would receive
// nothing until the connection closed.
func (sr *statusRecorder) Flush() {
	if !sr.wroteHeader {
		sr.WriteHeader(http.StatusOK)
	}
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqID := newRequestID()
	w.Header().Set("x-amz-request-id", reqID)
	w.Header().Set("Server", "nanos3")

	sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	startedAt := time.Now()
	s.route(sr, r)
	took := time.Since(startedAt)
	s.metrics.record(r.Method, sr.status, r.ContentLength, sr.bytes)
	if bucket, key := s.requestBucketKey(r); bucket != "" {
		s.noteRequest(r.Method, bucket, key, sr.status, max(r.ContentLength, sr.bytes), took)
	}
	s.log.Info("request",
		"method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
		"status", sr.status, "dur", took.Round(time.Microsecond).String(),
		"remote", s.clientAddrString(r))
}

func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	vhost := s.virtualHostBucket(r)
	bucket, key := s.splitPath(r, vhost)

	// nanos3's own paths, under path-style addressing only (a virtual-host
	// request means the path is an object key, which must win). The names are
	// refused as bucket names, so there is nothing to disambiguate.
	if vhost == "" {
		switch {
		case r.URL.Path == "/healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "ok\n")
			return
		case r.URL.Path == "/metrics" && s.live().Metrics && r.Method == http.MethodGet:
			s.handleMetrics(w)
			return
		// The admin API lives under /admin so one session cookie path covers
		// both it and the dashboard, and so a bucket named "api" cannot
		// collide with it in the root namespace the S3 API owns.
		case strings.HasPrefix(r.URL.Path, "/admin/api/v1"):
			s.serveAPI(w, r)
			return
		case r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/"):
			s.serveSPA(w, r)
			return
		}
	}

	auth, apiErr := s.verifyRequest(r)
	if apiErr != nil {
		s.metrics.authFail.Add(1)
		s.writeError(w, r, apiErr)
		return
	}
	// Only now, past a verified signature, does the key count as used — a
	// request that merely named a real key ID must not keep it looking live
	// when the admin is deciding what is safe to revoke.
	s.cfg.Registry.TouchKey(auth.accessKey)
	read := r.Method == http.MethodGet || r.Method == http.MethodHead
	if !read && !auth.role.CanWrite() {
		s.writeError(w, r, errAccessDenied("this credential is read-only"))
		return
	}
	// An append-only credential may add objects but never remove one. The
	// overwrite half is enforced per-object at the PUT itself, because whether
	// a PUT replaces something is only knowable there.
	if r.Method == http.MethodDelete && !auth.role.CanReplace() {
		s.writeError(w, r, errAccessDenied("this credential is append-only and cannot delete"))
		return
	}
	// A multi-bucket credential is scoped to exactly one bucket. Report
	// anything else as absent rather than forbidden, so a misconfigured client
	// cannot use error codes to enumerate the buckets it cannot reach.
	if auth.bucket != "" && bucket != "" && bucket != auth.bucket {
		s.writeError(w, r, errNoSuchBucket())
		return
	}

	if bucket == "" {
		if r.Method == http.MethodGet {
			s.listBuckets(w, auth)
			return
		}
		s.writeError(w, r, &apiError{Code: "MethodNotAllowed", Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
		return
	}
	b := s.bucketFor(bucket)
	if b == nil {
		s.writeError(w, r, errNoSuchBucket())
		return
	}
	if key == "" {
		b.bucketOp(w, r, auth)
		return
	}
	b.objectOp(w, r, auth, key)
}

func errNoSuchBucket() *apiError {
	return &apiError{Code: "NoSuchBucket", Status: http.StatusNotFound, Message: "The specified bucket does not exist."}
}

// virtualHostBucket returns the bucket named by "<bucket>.host" addressing, or
// "" when the request is path-style.
func (s *Server) virtualHostBucket(r *http.Request) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	label, rest, ok := strings.Cut(host, ".")
	if ok && rest != "" && s.cfg.Registry.Has(label) {
		return label
	}
	return ""
}

// splitPath resolves bucket and key for both path-style and
// virtual-host-style addressing. vhost is virtualHostBucket's result.
func (s *Server) splitPath(r *http.Request, vhost string) (bucket, key string) {
	if vhost != "" {
		return vhost, strings.TrimPrefix(r.URL.Path, "/")
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	bucket, key, _ = strings.Cut(p, "/")
	return bucket, key
}

func newRequestID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

// ---- responses ----

func (s *Server) writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	io.WriteString(w, xml.Header)
	if err := xml.NewEncoder(w).Encode(v); err != nil {
		s.log.Error("xml encode", "err", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, e *apiError) {
	if e.Cause != nil {
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path,
			"code", e.Code, "err", e.Cause)
	}
	switch e.Code {
	case "ObjectImmutable":
		s.metrics.immutableDenied.Add(1)
	case "QuotaExceeded":
		s.metrics.quotaDenied.Add(1)
	}
	s.writeXML(w, e.Status, errorResponse{
		Code: e.Code, Message: e.Message,
		Resource:  r.URL.Path,
		RequestID: w.Header().Get("x-amz-request-id"),
	})
}

func mapErr(err error) *apiError {
	var bce badChecksumError
	var sce store.ChecksumError
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errNoSuchKey()
	case errors.Is(err, store.ErrAppendOnly):
		// Deliberately NOT AccessDenied: that code reads as a credential
		// problem in clients and dashboards. This is the store working as
		// configured.
		return &apiError{Code: "ObjectImmutable", Status: http.StatusForbidden,
			Message: "this store is append-only; existing objects cannot be overwritten or deleted"}
	case errors.Is(err, store.ErrQuota):
		return &apiError{Code: "QuotaExceeded", Status: http.StatusForbidden, Message: "The store's configured maximum size would be exceeded."}
	case errors.Is(err, store.ErrInvalidKey):
		return &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "invalid object key (empty segments, '.', '..', and keys ending in '/' are not supported)"}
	case errors.Is(err, store.ErrBadDigest):
		return &apiError{Code: "BadDigest", Status: http.StatusBadRequest, Message: "The Content-MD5 you specified did not match what we received."}
	case errors.Is(err, store.ErrConflict):
		return &apiError{Code: "PathConflict", Status: http.StatusConflict, Message: "the key conflicts with an existing object path (this store maps keys to files, so 'a' and 'a/b' cannot both exist)"}
	case errors.Is(err, store.ErrNoSuchUpload):
		return &apiError{Code: "NoSuchUpload", Status: http.StatusNotFound, Message: "The specified multipart upload does not exist."}
	case errors.Is(err, store.ErrInvalidPart):
		return &apiError{Code: "InvalidPart", Status: http.StatusBadRequest, Message: "One or more of the specified parts could not be found or did not match."}
	case errors.Is(err, store.ErrInvalidPartOrder):
		return &apiError{Code: "InvalidPartOrder", Status: http.StatusBadRequest, Message: "The list of parts was not in ascending order."}
	case errors.Is(err, store.ErrEntityTooSmall):
		return &apiError{Code: "EntityTooSmall", Status: http.StatusBadRequest, Message: "Your proposed upload is smaller than the minimum allowed object size."}
	case errors.Is(err, store.ErrPrecondition):
		return &apiError{Code: "PreconditionFailed", Status: http.StatusPreconditionFailed, Message: "At least one of the pre-conditions you specified did not hold"}
	case errors.Is(err, errSHA256Mismatch):
		return &apiError{Code: "XAmzContentSHA256Mismatch", Status: http.StatusBadRequest, Message: err.Error()}
	case errors.Is(err, errChunkSignature):
		return errSignatureMismatch()
	case errors.Is(err, errMalformedChunked):
		return &apiError{Code: "InvalidRequest", Status: http.StatusBadRequest, Message: err.Error()}
	case errors.As(err, &bce):
		return &apiError{Code: "BadDigest", Status: http.StatusBadRequest, Message: err.Error()}
	case errors.As(err, &sce):
		return &apiError{Code: "BadDigest", Status: http.StatusBadRequest, Message: err.Error()}
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		// A full disk is not retryable the way a 500 is.
		return &apiError{Code: "InsufficientStorage", Status: http.StatusInsufficientStorage,
			Message: "The storage volume is full."}
	default:
		// Do not expose host paths or other implementation details in an S3
		// response.
		return &apiError{Code: "InternalError", Status: http.StatusInternalServerError,
			Message: "We encountered an internal error. Please try again.", Cause: err}
	}
}

// ---- service / bucket level ----

// listBuckets reports only what the calling credential can reach, which is the
// one bucket its key is scoped to.
func (s *Server) listBuckets(w http.ResponseWriter, auth *authInfo) {
	var res listAllMyBucketsResult
	res.Xmlns = s3NS
	res.Owner = owner{ID: "nanos3", DisplayName: "nanos3"}
	if auth.bucket != "" {
		created := s.start
		if b, ok := s.cfg.Registry.Bucket(auth.bucket); ok {
			created = b.Created
		}
		res.Buckets.Bucket = []bucketEntry{{Name: auth.bucket, CreationDate: iso8601(created)}}
	}
	s.writeXML(w, http.StatusOK, res)
}

func (b *bucketCtx) bucketOp(w http.ResponseWriter, r *http.Request, auth *authInfo) {
	q := r.URL.Query()
	switch r.Method {
	case http.MethodHead:
		w.Header().Set("x-amz-bucket-region", b.region())
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		b.bucketGet(w, r, q)
	case http.MethodPut:
		if apiErr := unsupportedWriteHeaders(r.Header); apiErr != nil {
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, apiErr)
			return
		}
		switch {
		case q.Has("versioning"):
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "nanos3 does not support bucket versioning"})
		case q.Has("acl"), q.Has("tagging"), q.Has("lifecycle"), q.Has("cors"):
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this bucket configuration is not supported"})
		case unsupportedCreateBucketQuery(q):
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this bucket operation is not supported"})
		default: // CreateBucket for a bucket that exists: idempotent success
			w.Header().Set("Location", "/"+b.name)
			w.WriteHeader(http.StatusOK)
		}
	case http.MethodDelete:
		if q.Has("tagging") || q.Has("cors") || q.Has("lifecycle") {
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this bucket configuration is not supported"})
			return
		}
		b.writeError(w, r, errAccessDenied("buckets are created and deleted in the nanos3 admin UI, not over the S3 API"))
	case http.MethodPost:
		if q.Has("delete") {
			b.batchDelete(w, r, auth)
			return
		}
		b.writeError(w, r, &apiError{Code: "MethodNotAllowed", Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
	default:
		b.writeError(w, r, &apiError{Code: "MethodNotAllowed", Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
	}
}

func unsupportedCreateBucketQuery(q url.Values) bool {
	for key := range q {
		if key == "x-id" || isPresignQuery(key) {
			continue
		}
		return true
	}
	xID := q.Get("x-id")
	return xID != "" && xID != "CreateBucket"
}

func isPresignQuery(key string) bool {
	switch key {
	case "X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date", "X-Amz-Expires",
		"X-Amz-SignedHeaders", "X-Amz-Signature", "X-Amz-Security-Token",
		"X-Amz-Content-Sha256":
		return true
	}
	return false
}

func (b *bucketCtx) bucketGet(w http.ResponseWriter, r *http.Request, q url.Values) {
	notFound := func(code, msg string) {
		b.writeError(w, r, &apiError{Code: code, Status: http.StatusNotFound, Message: msg})
	}
	switch {
	case q.Has("location"):
		v := b.region()
		if v == "us-east-1" {
			v = "" // S3 reports us-east-1 as an empty LocationConstraint
		}
		b.writeXML(w, http.StatusOK, locationConstraint{Xmlns: s3NS, Value: v})
	case q.Has("versioning"):
		b.writeXML(w, http.StatusOK, versioningConfiguration{Xmlns: s3NS})
	case q.Has("versions"):
		b.listVersions(w, r, q)
	case q.Has("uploads"):
		b.listUploads(w, r)
	case q.Has("acl"):
		b.writeACL(w)
	case q.Has("lifecycle"):
		notFound("NoSuchLifecycleConfiguration", "The lifecycle configuration does not exist")
	case q.Has("cors"):
		notFound("NoSuchCORSConfiguration", "The CORS configuration does not exist")
	case q.Has("tagging"):
		notFound("NoSuchTagSet", "The TagSet does not exist")
	case q.Has("policy"):
		notFound("NoSuchBucketPolicy", "The bucket policy does not exist")
	case q.Has("encryption"):
		notFound("ServerSideEncryptionConfigurationNotFoundError", "The server side encryption configuration was not found")
	case q.Has("object-lock"):
		notFound("ObjectLockConfigurationNotFoundError", "Object Lock configuration does not exist for this bucket")
	case q.Has("replication"):
		notFound("ReplicationConfigurationNotFoundError", "The replication configuration was not found")
	case q.Has("website"):
		notFound("NoSuchWebsiteConfiguration", "The specified bucket does not have a website configuration")
	case q.Has("publicAccessBlock"):
		notFound("NoSuchPublicAccessBlockConfiguration", "The public access block configuration was not found")
	case q.Get("list-type") == "2":
		b.listObjectsV2(w, r, q)
	default:
		if unknownBucketQuery(q) {
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this bucket operation is not supported"})
		} else {
			b.listObjectsV1(w, r, q)
		}
	}
}

func unknownBucketQuery(q url.Values) bool {
	allowed := map[string]bool{
		"prefix": true, "delimiter": true, "marker": true, "max-keys": true,
		"encoding-type": true, "fetch-owner": true, "x-id": true,
		"X-Amz-Algorithm": true, "X-Amz-Credential": true,
		"X-Amz-Date": true, "X-Amz-Expires": true,
		"X-Amz-SignedHeaders": true, "X-Amz-Signature": true,
		"X-Amz-Security-Token": true, "X-Amz-Content-Sha256": true,
	}
	for key := range q {
		if !allowed[key] {
			return true
		}
	}
	if xID := q.Get("x-id"); xID != "" && xID != "ListObjects" && xID != "ListObjectsV2" {
		return true
	}
	return false
}

func (b *bucketCtx) writeACL(w http.ResponseWriter) {
	var acl accessControlPolicy
	acl.Xmlns = s3NS
	acl.Owner = owner{ID: "nanos3", DisplayName: "nanos3"}
	acl.Grants.Grant = make([]struct {
		Grantee struct {
			XmlnsXsi    string `xml:"xmlns:xsi,attr"`
			XsiType     string `xml:"xsi:type,attr"`
			ID          string `xml:"ID"`
			DisplayName string `xml:"DisplayName"`
		} `xml:"Grantee"`
		Permission string `xml:"Permission"`
	}, 1)
	g := &acl.Grants.Grant[0]
	g.Grantee.XmlnsXsi = "http://www.w3.org/2001/XMLSchema-instance"
	g.Grantee.XsiType = "CanonicalUser"
	g.Grantee.ID = "nanos3"
	g.Grantee.DisplayName = "nanos3"
	g.Permission = "FULL_CONTROL"
	b.writeXML(w, http.StatusOK, acl)
}

// ---- listings ----

type listEntry struct {
	isPrefix bool
	key      string // object key, or the common prefix
	meta     *store.Meta
}

// listCommon walks objects after `after` under `prefix`, groups by delimiter,
// and truncates to maxKeys entries. nextAfter is the raw key to resume from.
func (b *bucketCtx) listCommon(prefix, delimiter, after string, maxKeys int) (entries []listEntry, truncated bool, nextAfter string, err error) {
	if maxKeys == 0 {
		return nil, false, "", nil
	}
	metas, err := b.st.List(prefix, after)
	if err != nil {
		return nil, false, "", err
	}
	var lastConsumed, lastPrefix string
	for i := range metas {
		m := &metas[i]
		var entry listEntry
		if delimiter != "" {
			rest := m.Key[len(prefix):]
			if idx := strings.Index(rest, delimiter); idx >= 0 {
				cp := m.Key[:len(prefix)+idx+len(delimiter)]
				if cp == lastPrefix { // same group as previous key — consume silently
					lastConsumed = m.Key
					continue
				}
				entry = listEntry{isPrefix: true, key: cp}
			} else {
				entry = listEntry{key: m.Key, meta: m}
			}
		} else {
			entry = listEntry{key: m.Key, meta: m}
		}
		if len(entries) >= maxKeys {
			return entries, true, lastConsumed, nil
		}
		if entry.isPrefix {
			lastPrefix = entry.key
		}
		entries = append(entries, entry)
		lastConsumed = m.Key
	}
	return entries, false, "", nil
}

func parseMaxKeys(q url.Values) (int, *apiError) {
	if v := q.Get("max-keys"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return min(n, 1000), nil
		}
		return 0, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "max-keys must be a non-negative integer"}
	}
	return 1000, nil
}

func encodeToken(key string) string {
	return base64.URLEncoding.EncodeToString([]byte(key))
}

func decodeToken(tok string) string {
	b, err := base64.URLEncoding.DecodeString(tok)
	if err != nil {
		return ""
	}
	return string(b)
}

func (b *bucketCtx) listObjectsV2(w http.ResponseWriter, r *http.Request, q url.Values) {
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	maxKeys, apiErr := parseMaxKeys(q)
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	after := q.Get("start-after")
	if tok := q.Get("continuation-token"); tok != "" {
		after = decodeToken(tok)
		if after == "" && tok != encodeToken("") {
			b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "invalid continuation-token"})
			return
		}
	}
	entries, truncated, nextAfter, err := b.listCommon(prefix, delimiter, after, maxKeys)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	urlEnc := q.Get("encoding-type") == "url"
	enc := func(v string) string {
		if urlEnc {
			return uriEncode(v, false)
		}
		return v
	}
	res := listBucketResultV2{
		Xmlns: s3NS, Name: b.name,
		Prefix: enc(prefix), Delimiter: enc(delimiter),
		MaxKeys: maxKeys, IsTruncated: truncated,
		ContinuationToken: q.Get("continuation-token"),
		StartAfter:        enc(q.Get("start-after")),
	}
	if urlEnc {
		res.EncodingType = "url"
	}
	for _, e := range entries {
		if e.isPrefix {
			res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{Prefix: enc(e.key)})
		} else {
			res.Contents = append(res.Contents, contentsEntry{
				Key: enc(e.key), LastModified: iso8601(e.meta.ModTime),
				ETag: store.FormatETag(e.meta.ETag), Size: e.meta.Size, StorageClass: "STANDARD",
			})
		}
	}
	res.KeyCount = len(entries)
	if truncated {
		res.NextContinuationToken = encodeToken(nextAfter)
	}
	b.writeXML(w, http.StatusOK, res)
}

func (b *bucketCtx) listObjectsV1(w http.ResponseWriter, r *http.Request, q url.Values) {
	prefix, delimiter, marker := q.Get("prefix"), q.Get("delimiter"), q.Get("marker")
	maxKeys, apiErr := parseMaxKeys(q)
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	entries, truncated, nextAfter, err := b.listCommon(prefix, delimiter, marker, maxKeys)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	urlEnc := q.Get("encoding-type") == "url"
	enc := func(v string) string {
		if urlEnc {
			return uriEncode(v, false)
		}
		return v
	}
	res := listBucketResultV1{
		Xmlns: s3NS, Name: b.name,
		Prefix: enc(prefix), Delimiter: enc(delimiter), Marker: enc(marker),
		MaxKeys: maxKeys, IsTruncated: truncated,
	}
	if urlEnc {
		res.EncodingType = "url"
	}
	for _, e := range entries {
		if e.isPrefix {
			res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{Prefix: enc(e.key)})
		} else {
			res.Contents = append(res.Contents, contentsEntry{
				Key: enc(e.key), LastModified: iso8601(e.meta.ModTime),
				ETag: store.FormatETag(e.meta.ETag), Size: e.meta.Size, StorageClass: "STANDARD",
			})
		}
	}
	if truncated {
		res.NextMarker = enc(nextAfter)
	}
	b.writeXML(w, http.StatusOK, res)
}

func (b *bucketCtx) listVersions(w http.ResponseWriter, r *http.Request, q url.Values) {
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	maxKeys, apiErr := parseMaxKeys(q)
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	if q.Get("version-id-marker") != "" && q.Get("key-marker") == "" {
		b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "version-id-marker cannot be specified without key-marker"})
		return
	}
	entries, truncated, nextAfter, err := b.listCommon(prefix, delimiter, q.Get("key-marker"), maxKeys)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	urlEnc := q.Get("encoding-type") == "url"
	enc := func(v string) string {
		if urlEnc {
			return uriEncode(v, false)
		}
		return v
	}
	res := listVersionsResult{
		Xmlns: s3NS, Name: b.name, Prefix: enc(prefix),
		KeyMarker: enc(q.Get("key-marker")), VersionIDMarker: q.Get("version-id-marker"),
		Delimiter: enc(delimiter), MaxKeys: maxKeys, IsTruncated: truncated,
	}
	if urlEnc {
		res.EncodingType = "url"
	}
	for _, e := range entries {
		if e.isPrefix {
			res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{Prefix: enc(e.key)})
			continue
		}
		res.Versions = append(res.Versions, versionEntry{
			Key: enc(e.key), VersionID: "null", IsLatest: true,
			LastModified: iso8601(e.meta.ModTime), ETag: store.FormatETag(e.meta.ETag),
			Size: e.meta.Size, StorageClass: "STANDARD",
			Owner: owner{ID: "nanos3", DisplayName: "nanos3"},
		})
	}
	if truncated {
		res.NextKeyMarker = enc(nextAfter)
		res.NextVersionIDMarker = "null"
	}
	b.writeXML(w, http.StatusOK, res)
}

// ---- object level ----

func (b *bucketCtx) objectOp(w http.ResponseWriter, r *http.Request, auth *authInfo, key string) {
	q := r.URL.Query()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		switch {
		case q.Has("uploadId"):
			b.listParts(w, r, q, key)
		case q.Has("acl"):
			if _, err := b.st.Stat(key); err != nil {
				b.writeError(w, r, mapErr(err))
				return
			}
			b.writeACL(w)
		case q.Has("tagging"):
			if _, err := b.st.Stat(key); err != nil {
				b.writeError(w, r, mapErr(err))
				return
			}
			b.writeXML(w, http.StatusOK, struct {
				XMLName xml.Name `xml:"Tagging"`
				Xmlns   string   `xml:"xmlns,attr"`
				TagSet  struct{} `xml:"TagSet"`
			}{Xmlns: s3NS})
		case q.Has("partNumber"):
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "GetObject partNumber is not supported"})
		case unknownObjectQuery(q, "GetObject", "HeadObject", "versionId", "response-content-type", "response-content-disposition", "response-cache-control", "response-content-language", "response-content-encoding", "response-expires"):
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this object operation is not supported"})
		default:
			b.getObject(w, r, q, key)
		}
	case http.MethodPut:
		if apiErr := unsupportedWriteHeaders(r.Header); apiErr != nil {
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, apiErr)
			return
		}
		switch {
		case q.Has("uploadId") && q.Has("partNumber"):
			b.putPart(w, r, auth, q, key)
		case q.Has("acl"), q.Has("tagging"):
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "object ACLs and tags are not supported"})
		case r.Header.Get("x-amz-copy-source") != "":
			b.copyObject(w, r, auth, key)
		case unknownObjectQuery(q, "PutObject"):
			io.Copy(io.Discard, requestBody(r, auth))
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this object operation is not supported"})
		default:
			b.putObject(w, r, auth, key)
		}
	case http.MethodPost:
		switch {
		case q.Has("uploads"):
			b.initiateMultipart(w, r, key)
		case q.Has("uploadId"):
			b.completeMultipart(w, r, auth, q, key)
		default:
			b.writeError(w, r, &apiError{Code: "MethodNotAllowed", Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
		}
	case http.MethodDelete:
		switch {
		case q.Has("uploadId"):
			if err := b.st.AbortMultipartForKey(q.Get("uploadId"), key); err != nil {
				b.writeError(w, r, mapErr(err))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case q.Has("tagging"):
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "object tags are not supported"})
		case unknownObjectQuery(q, "DeleteObject", "versionId"):
			b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "this object operation is not supported"})
		default:
			b.deleteObject(w, r, q, key)
		}
	default:
		b.writeError(w, r, &apiError{Code: "MethodNotAllowed", Status: http.StatusMethodNotAllowed, Message: "method not allowed"})
	}
}

func unknownObjectQuery(q url.Values, xIDs ...string) bool {
	allowed := map[string]bool{
		"x-id":            true,
		"X-Amz-Algorithm": true, "X-Amz-Credential": true,
		"X-Amz-Date": true, "X-Amz-Expires": true,
		"X-Amz-SignedHeaders": true, "X-Amz-Signature": true,
		"X-Amz-Security-Token": true, "X-Amz-Content-Sha256": true,
	}
	allowedXID := map[string]bool{"": true}
	for _, value := range xIDs {
		if strings.HasPrefix(value, "response-") || value == "versionId" {
			allowed[value] = true
		} else {
			allowedXID[value] = true
		}
	}
	for key := range q {
		if !allowed[key] {
			return true
		}
	}
	return !allowedXID[q.Get("x-id")]
}

func unsupportedWriteHeaders(h http.Header) *apiError {
	if acl := h.Get("x-amz-acl"); acl != "" && acl != "private" && acl != "bucket-owner-full-control" {
		return &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "the requested ACL is not supported"}
	}
	if class := h.Get("x-amz-storage-class"); class != "" && class != "STANDARD" {
		return &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "only STANDARD storage class is supported"}
	}
	for name := range h {
		lower := strings.ToLower(name)
		switch {
		case lower == "x-amz-tagging",
			lower == "x-amz-tagging-directive",
			lower == "x-amz-website-redirect-location",
			strings.HasPrefix(lower, "x-amz-grant-"),
			strings.HasPrefix(lower, "x-amz-object-lock-"),
			strings.HasPrefix(lower, "x-amz-server-side-encryption"):
			return &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "the requested S3 object feature is not supported"}
		}
	}
	return nil
}

func (b *bucketCtx) getObject(w http.ResponseWriter, r *http.Request, q url.Values, key string) {
	if v := q.Get("versionId"); v != "" && v != "null" {
		b.writeError(w, r, &apiError{Code: "NoSuchVersion", Status: http.StatusNotFound, Message: "The specified version does not exist."})
		return
	}
	meta, f, err := b.st.Open(key)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	defer f.Close()

	contentType := meta.ContentType
	if v := q.Get("response-content-type"); v != "" {
		contentType = v
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", store.FormatETag(meta.ETag))
	w.Header().Set("Accept-Ranges", "bytes")
	for name, value := range meta.Headers {
		w.Header().Set(name, value)
	}
	if strings.EqualFold(r.Header.Get("x-amz-checksum-mode"), "ENABLED") {
		for algo, value := range meta.Checksums {
			w.Header().Set("x-amz-checksum-"+algo, value)
		}
		if meta.ChecksumType != "" {
			w.Header().Set("x-amz-checksum-type", meta.ChecksumType)
		}
	}
	for param, header := range map[string]string{
		"response-content-disposition": "Content-Disposition",
		"response-cache-control":       "Cache-Control",
		"response-content-language":    "Content-Language",
		"response-content-encoding":    "Content-Encoding",
		"response-expires":             "Expires",
	} {
		if v := q.Get(param); v != "" {
			w.Header().Set(header, v)
		}
	}
	// ServeContent handles Range, If-Match/If-None-Match/If-(Un)Modified-Since,
	// HEAD, Content-Length, and Last-Modified.
	http.ServeContent(w, r, "", meta.ModTime, f)
}

// putErr maps a store error from a write, but reports a precondition failure
// the *server* imposed as what it actually is. An append-only credential that
// gets a bare 412 cannot tell whether its own conditional header failed or the
// role refused the replace, and that ambiguity is what lands in someone's
// backup log at 3am. A precondition the client actually asked for still
// reports as 412, because that is the honest answer to the question it asked.
func putErr(err error, role buckets.Role, clientAskedForCondition bool) *apiError {
	if errors.Is(err, store.ErrPrecondition) && !clientAskedForCondition && !role.CanReplace() {
		return errAccessDenied("this credential is append-only and cannot replace an existing object")
	}
	return mapErr(err)
}

func (b *bucketCtx) putObject(w http.ResponseWriter, r *http.Request, auth *authInfo, key string) {
	existing, _ := b.st.Stat(key)
	cond := store.PutCondition{}
	clientCond := r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Match") != ""
	// An append-only credential creates or fails. Expressing it as the
	// existing if-absent condition means the store evaluates it under the same
	// lock as the write, so there is no window between checking and replacing.
	if !auth.role.CanReplace() {
		cond.IfNoneMatch = true
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		if inm != "*" {
			b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "If-None-Match for PutObject must be *"})
			return
		}
		cond.IfNoneMatch = true
	}
	if im := r.Header.Get("If-Match"); im != "" {
		cond.IfMatch = im
	}

	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	var expectedMD5 []byte
	if v := r.Header.Get("Content-MD5"); v != "" {
		sum, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(sum) != 16 {
			b.writeError(w, r, &apiError{Code: "InvalidDigest", Status: http.StatusBadRequest, Message: "The Content-MD5 you specified is not valid."})
			return
		}
		expectedMD5 = sum
	}
	// Cheap early rejection when the declared size alone busts the quota.
	if max := b.st.MaxSize(); max > 0 {
		var oldSize int64
		if existing != nil {
			oldSize = existing.Size
		}
		if dl := declaredLength(r, auth); dl > 0 && b.st.TotalUsed()-oldSize+dl > max {
			b.writeError(w, r, mapErr(store.ErrQuota))
			return
		}
	}

	body := requestBody(r, auth)
	meta, err := b.st.PutConditional(key, contentType, body, expectedMD5, body.Checksums(), objectHeaders(r.Header), cond)
	if err != nil {
		// The bucket flag refuses before the store looks at the precondition,
		// but a client that asked "only if absent" is owed that answer.
		if errors.Is(err, store.ErrAppendOnly) && r.Header.Get("If-None-Match") != "" {
			err = store.ErrPrecondition
		}
		b.writeError(w, r, putErr(err, auth.role, clientCond))
		return
	}
	w.Header().Set("ETag", store.FormatETag(meta.ETag))
	writeChecksumHeaders(w.Header(), meta.Checksums)
	w.WriteHeader(http.StatusOK)
}

// parseCopySource resolves an x-amz-copy-source header to (bucket, key).
func parseCopySource(v string) (string, string, string, error) {
	v, rawQuery, _ := strings.Cut(v, "?")
	versionID := ""
	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			versionID = q.Get("versionId")
		}
	}
	if dec, err := url.PathUnescape(v); err == nil {
		v = dec
	}
	v = strings.TrimPrefix(v, "/")
	bucket, key, ok := strings.Cut(v, "/")
	if !ok || key == "" {
		return "", "", "", errors.New("invalid x-amz-copy-source")
	}
	return bucket, key, versionID, nil
}

func (b *bucketCtx) copyObject(w http.ResponseWriter, r *http.Request, auth *authInfo, dstKey string) {
	if r.Header.Get("x-amz-checksum-algorithm") != "" {
		b.writeError(w, r, &apiError{Code: "NotImplemented", Status: http.StatusNotImplemented, Message: "selecting a new checksum during CopyObject is not supported"})
		return
	}
	srcBucket, srcKey, versionID, err := parseCopySource(r.Header.Get("x-amz-copy-source"))
	if err != nil {
		b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: err.Error()})
		return
	}
	if srcBucket != b.name {
		b.writeError(w, r, &apiError{Code: "NoSuchBucket", Status: http.StatusNotFound, Message: "The specified bucket does not exist."})
		return
	}
	if versionID != "" && versionID != "null" {
		b.writeError(w, r, &apiError{Code: "NoSuchVersion", Status: http.StatusNotFound, Message: "The specified version does not exist."})
		return
	}
	srcMeta, f, err := b.st.Open(srcKey)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	defer f.Close()
	if match := r.Header.Get("x-amz-copy-source-if-match"); match != "" && strings.Trim(match, "\"") != srcMeta.ETag {
		b.writeError(w, r, mapErr(store.ErrPrecondition))
		return
	}
	if none := r.Header.Get("x-amz-copy-source-if-none-match"); none == "*" || (none != "" && strings.Trim(none, "\"") == srcMeta.ETag) {
		b.writeError(w, r, mapErr(store.ErrPrecondition))
		return
	}
	contentType := srcMeta.ContentType
	headers := cloneHeaderMap(srcMeta.Headers)
	directive := strings.ToUpper(r.Header.Get("x-amz-metadata-directive"))
	if directive != "" && directive != "COPY" && directive != "REPLACE" {
		b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "invalid x-amz-metadata-directive"})
		return
	}
	if directive == "REPLACE" {
		contentType = r.Header.Get("Content-Type")
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		headers = objectHeaders(r.Header)
	}
	// A copy is a write to the destination, so it obeys the same rule a PUT
	// does: an append-only credential may create the destination, not replace it.
	copyCond := store.PutCondition{IfNoneMatch: !auth.role.CanReplace()}
	meta, err := b.st.PutConditionalWithChecksumType(dstKey, contentType, f, nil, srcMeta.Checksums, srcMeta.ChecksumType, headers, copyCond)
	if err != nil {
		// The x-amz-copy-source-if-* headers condition the *source*, so any
		// precondition failure on the destination is the role's doing.
		b.writeError(w, r, putErr(err, auth.role, false))
		return
	}
	res := copyObjectResult{
		Xmlns: s3NS, ETag: store.FormatETag(meta.ETag), LastModified: iso8601(meta.ModTime),
	}
	setCopyChecksumFields(&res, meta.Checksums)
	b.writeXML(w, http.StatusOK, res)
}

func (b *bucketCtx) deleteObject(w http.ResponseWriter, r *http.Request, q url.Values, key string) {
	if v := q.Get("versionId"); v != "" && v != "null" {
		b.writeError(w, r, &apiError{Code: "NoSuchVersion", Status: http.StatusNotFound, Message: "The specified version does not exist."})
		return
	}
	if err := b.st.Delete(key); err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (b *bucketCtx) batchDelete(w http.ResponseWriter, r *http.Request, auth *authInfo) {
	// DeleteObjects is a POST, so the DELETE-method gate never sees it. Any
	// credential that cannot delete one object cannot delete a thousand.
	if !auth.role.CanReplace() {
		b.writeError(w, r, errAccessDenied("this credential is append-only and cannot delete"))
		return
	}
	body, err := io.ReadAll(io.LimitReader(requestBody(r, auth), maxXMLBody))
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	if apiErr := validateContentMD5(body, r.Header.Get("Content-MD5"), true); apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	var req deleteRequest
	if err := xml.Unmarshal(body, &req); err != nil || req.XMLName.Local != "Delete" || len(req.Objects) == 0 {
		b.writeError(w, r, &apiError{Code: "MalformedXML", Status: http.StatusBadRequest, Message: "The XML you provided was not well-formed"})
		return
	}
	res := deleteResult{Xmlns: s3NS}
	if len(req.Objects) > 1000 {
		b.writeError(w, r, &apiError{Code: "InvalidRequest", Status: http.StatusBadRequest, Message: "DeleteObjects supports at most 1000 objects per request"})
		return
	}
	for _, obj := range req.Objects {
		if obj.VersionID != "" && obj.VersionID != "null" {
			res.Errors = append(res.Errors, deleteErrEntry{Key: obj.Key, VersionID: obj.VersionID, Code: "NoSuchVersion", Message: "The specified version does not exist."})
			continue
		}
		if err := b.st.Delete(obj.Key); err != nil {
			ae := mapErr(err)
			res.Errors = append(res.Errors, deleteErrEntry{Key: obj.Key, VersionID: obj.VersionID, Code: ae.Code, Message: ae.Message})
		} else if !req.Quiet {
			res.Deleted = append(res.Deleted, deletedEntry{Key: obj.Key, VersionID: obj.VersionID})
		}
	}
	b.writeXML(w, http.StatusOK, res)
}

// ---- multipart ----

func (b *bucketCtx) initiateMultipart(w http.ResponseWriter, r *http.Request, key string) {
	if apiErr := unsupportedWriteHeaders(r.Header); apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	algorithm := strings.ToLower(r.Header.Get("x-amz-checksum-algorithm"))
	switch algorithm {
	case "", "crc32", "crc32c", "crc64nvme", "sha1", "sha256":
	default:
		b.writeError(w, r, &apiError{Code: "InvalidRequest", Status: http.StatusBadRequest, Message: "unsupported multipart checksum algorithm"})
		return
	}
	checksumType := strings.ToUpper(r.Header.Get("x-amz-checksum-type"))
	if algorithm != "" && checksumType == "" {
		if algorithm == "crc64nvme" {
			checksumType = "FULL_OBJECT"
		} else {
			checksumType = "COMPOSITE"
		}
	}
	if checksumType != "" && checksumType != "FULL_OBJECT" && checksumType != "COMPOSITE" {
		b.writeError(w, r, &apiError{Code: "InvalidRequest", Status: http.StatusBadRequest, Message: "invalid multipart checksum type"})
		return
	}
	id, err := b.st.CreateMultipartWithOptions(key, contentType, algorithm, checksumType, objectHeaders(r.Header))
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	b.writeXML(w, http.StatusOK, initiateMultipartUploadResult{
		Xmlns: s3NS, Bucket: b.name, Key: key, UploadID: id,
	})
}

type copyPartResult struct {
	XMLName           xml.Name `xml:"CopyPartResult"`
	Xmlns             string   `xml:"xmlns,attr"`
	ETag              string   `xml:"ETag"`
	LastModified      string   `xml:"LastModified"`
	ChecksumCRC32     string   `xml:"ChecksumCRC32,omitempty"`
	ChecksumCRC32C    string   `xml:"ChecksumCRC32C,omitempty"`
	ChecksumCRC64NVME string   `xml:"ChecksumCRC64NVME,omitempty"`
	ChecksumSHA1      string   `xml:"ChecksumSHA1,omitempty"`
	ChecksumSHA256    string   `xml:"ChecksumSHA256,omitempty"`
}

func (b *bucketCtx) putPart(w http.ResponseWriter, r *http.Request, auth *authInfo, q url.Values, key string) {
	partNum, err := strconv.Atoi(q.Get("partNumber"))
	if err != nil {
		b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "invalid partNumber"})
		return
	}
	if src := r.Header.Get("x-amz-copy-source"); src != "" { // UploadPartCopy
		srcBucket, srcKey, versionID, err := parseCopySource(src)
		if err != nil || srcBucket != b.name {
			b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "invalid x-amz-copy-source"})
			return
		}
		if versionID != "" && versionID != "null" {
			b.writeError(w, r, &apiError{Code: "NoSuchVersion", Status: http.StatusNotFound, Message: "The specified version does not exist."})
			return
		}
		meta, f, err := b.st.Open(srcKey)
		if err != nil {
			b.writeError(w, r, mapErr(err))
			return
		}
		defer f.Close()
		var reader io.Reader = f
		if rng := r.Header.Get("x-amz-copy-source-range"); rng != "" {
			var start, end int64
			if _, err := fmtSscanfRange(rng, &start, &end); err != nil || start > end || end >= meta.Size {
				b.writeError(w, r, &apiError{Code: "InvalidRange", Status: http.StatusRequestedRangeNotSatisfiable, Message: "invalid x-amz-copy-source-range"})
				return
			}
			reader = io.NewSectionReader(f.(io.ReaderAt), start, end-start+1)
		}
		etag, sums, err := b.st.PutPartForKeyWithChecksums(q.Get("uploadId"), key, partNum, reader, nil, nil)
		if err != nil {
			b.writeError(w, r, mapErr(err))
			return
		}
		res := copyPartResult{Xmlns: s3NS, ETag: store.FormatETag(etag), LastModified: iso8601(time.Now())}
		res.ChecksumCRC32 = sums["crc32"]
		res.ChecksumCRC32C = sums["crc32c"]
		res.ChecksumCRC64NVME = sums["crc64nvme"]
		res.ChecksumSHA1 = sums["sha1"]
		res.ChecksumSHA256 = sums["sha256"]
		b.writeXML(w, http.StatusOK, res)
		return
	}
	body := requestBody(r, auth)
	expectedMD5, apiErr := decodeContentMD5(r.Header.Get("Content-MD5"))
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	etag, sums, err := b.st.PutPartForKeyWithChecksums(q.Get("uploadId"), key, partNum, body, expectedMD5, body.Checksums())
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	w.Header().Set("ETag", store.FormatETag(etag))
	writeChecksumHeaders(w.Header(), sums)
	w.WriteHeader(http.StatusOK)
}

func fmtSscanfRange(rng string, start, end *int64) (int, error) {
	rng = strings.TrimPrefix(rng, "bytes=")
	a, b, ok := strings.Cut(rng, "-")
	if !ok {
		return 0, errors.New("bad range")
	}
	var err error
	if *start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, err
	}
	if *end, err = strconv.ParseInt(b, 10, 64); err != nil {
		return 0, err
	}
	return 2, nil
}

func (b *bucketCtx) completeMultipart(w http.ResponseWriter, r *http.Request, auth *authInfo, q url.Values, key string) {
	body, err := io.ReadAll(io.LimitReader(requestBodyMode(r, auth, false), maxXMLBody))
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	if apiErr := validateContentMD5(body, r.Header.Get("Content-MD5"), false); apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	var req completeMultipartUpload
	if err := xml.Unmarshal(body, &req); err != nil || req.XMLName.Local != "CompleteMultipartUpload" {
		b.writeError(w, r, &apiError{Code: "MalformedXML", Status: http.StatusBadRequest, Message: "The XML you provided was not well-formed"})
		return
	}
	parts := make([]store.CompletePart, len(req.Parts))
	for i, p := range req.Parts {
		parts[i] = store.CompletePart{
			Number: p.PartNumber, ETag: p.ETag,
			Checksums: map[string]string{
				"crc32": p.ChecksumCRC32, "crc32c": p.ChecksumCRC32C,
				"crc64nvme": p.ChecksumCRC64NVME, "sha1": p.ChecksumSHA1,
				"sha256": p.ChecksumSHA256,
			},
		}
	}
	// Completing a multipart upload lands an object at a key like any other
	// write, so an append-only credential may create it but not replace one.
	meta, err := b.st.CompleteMultipartForKey(q.Get("uploadId"), key, parts,
		checksumHeaderValues(r.Header), store.PutCondition{IfNoneMatch: !auth.role.CanReplace()})
	if err != nil {
		b.writeError(w, r, putErr(err, auth.role, false))
		return
	}
	res := completeMultipartUploadResult{
		Xmlns:    s3NS,
		Location: "/" + b.name + "/" + key,
		Bucket:   b.name, Key: key, ETag: store.FormatETag(meta.ETag),
	}
	setCompleteChecksumFields(&res, meta.Checksums)
	res.ChecksumType = meta.ChecksumType
	b.writeXML(w, http.StatusOK, res)
}

func validateContentMD5(body []byte, encoded string, required bool) *apiError {
	if encoded == "" {
		if required {
			return &apiError{Code: "InvalidRequest", Status: http.StatusBadRequest, Message: "Content-MD5 is required for this request"}
		}
		return nil
	}
	want, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(want) != md5.Size {
		return &apiError{Code: "InvalidDigest", Status: http.StatusBadRequest, Message: "The Content-MD5 you specified is not valid."}
	}
	got := md5.Sum(body)
	if subtle.ConstantTimeCompare(want, got[:]) != 1 {
		return &apiError{Code: "BadDigest", Status: http.StatusBadRequest, Message: "The Content-MD5 you specified did not match what we received."}
	}
	return nil
}

func decodeContentMD5(encoded string) ([]byte, *apiError) {
	if encoded == "" {
		return nil, nil
	}
	want, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(want) != md5.Size {
		return nil, &apiError{Code: "InvalidDigest", Status: http.StatusBadRequest, Message: "The Content-MD5 you specified is not valid."}
	}
	return want, nil
}

func (b *bucketCtx) listParts(w http.ResponseWriter, r *http.Request, q url.Values, key string) {
	storedKey, parts, err := b.st.ListPartsForKey(q.Get("uploadId"), key)
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	marker, apiErr := parseBoundedInt(q.Get("part-number-marker"), 0, 10000, 0, "part-number-marker")
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	maxParts, apiErr := parseBoundedInt(q.Get("max-parts"), 0, 1000, 1000, "max-parts")
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	filtered := parts[:0]
	for _, part := range parts {
		if part.Number > marker {
			filtered = append(filtered, part)
		}
	}
	truncated := len(filtered) > maxParts
	if truncated {
		filtered = filtered[:maxParts]
	}
	res := listPartsResult{
		Xmlns: s3NS, Bucket: b.name, Key: storedKey,
		UploadID: q.Get("uploadId"), PartNumberMarker: marker,
		MaxParts: maxParts, Truncated: truncated,
	}
	for _, p := range filtered {
		entry := partEntry{
			PartNumber: p.Number, LastModified: iso8601(p.ModTime),
			ETag: store.FormatETag(p.ETag), Size: p.Size,
		}
		setPartChecksumFields(&entry, p.Checksums)
		res.Parts = append(res.Parts, entry)
	}
	if truncated && len(filtered) > 0 {
		res.NextPartNumberMarker = filtered[len(filtered)-1].Number
	}
	b.writeXML(w, http.StatusOK, res)
}

func (b *bucketCtx) listUploads(w http.ResponseWriter, r *http.Request) {
	uploads, err := b.st.ListUploads()
	if err != nil {
		b.writeError(w, r, mapErr(err))
		return
	}
	q := r.URL.Query()
	maxUploads, apiErr := parseBoundedInt(q.Get("max-uploads"), 1, 1000, 1000, "max-uploads")
	if apiErr != nil {
		b.writeError(w, r, apiErr)
		return
	}
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	keyMarker, uploadMarker := q.Get("key-marker"), q.Get("upload-id-marker")
	if uploadMarker != "" && keyMarker == "" {
		b.writeError(w, r, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: "upload-id-marker requires key-marker"})
		return
	}
	urlEnc := q.Get("encoding-type") == "url"
	enc := func(v string) string {
		if urlEnc {
			return uriEncode(v, false)
		}
		return v
	}
	res := listMultipartUploadsResult{
		Xmlns: s3NS, Bucket: b.name, Prefix: enc(prefix), Delimiter: enc(delimiter),
		KeyMarker: enc(keyMarker), UploadIDMarker: uploadMarker, MaxUploads: maxUploads,
	}
	if urlEnc {
		res.EncodingType = "url"
	}
	seenPrefix := map[string]bool{}
	count := 0
	var lastKey, lastID string
	pastMarker := keyMarker == ""
	for _, u := range uploads {
		if !pastMarker {
			switch {
			case u.Key < keyMarker:
				continue
			case u.Key > keyMarker:
				pastMarker = true
			case uploadMarker == "":
				continue
			case u.ID == uploadMarker:
				pastMarker = true
				continue
			default:
				// Uploads for a key are ordered by initiation time, not by
				// their opaque upload IDs. Continue until the exact marker
				// returned by the previous page is seen.
				continue
			}
		}
		if !strings.HasPrefix(u.Key, prefix) {
			continue
		}
		if delimiter != "" {
			rest := strings.TrimPrefix(u.Key, prefix)
			if idx := strings.Index(rest, delimiter); idx >= 0 {
				cp := u.Key[:len(prefix)+idx+len(delimiter)]
				if seenPrefix[cp] {
					lastKey, lastID = u.Key, u.ID
					continue
				}
				if count >= maxUploads {
					res.IsTruncated = true
					break
				}
				seenPrefix[cp] = true
				res.CommonPrefixes = append(res.CommonPrefixes, commonPrefix{Prefix: enc(cp)})
				count++
				lastKey, lastID = u.Key, u.ID
				continue
			}
		}
		if count >= maxUploads {
			res.IsTruncated = true
			break
		}
		who := owner{ID: "nanos3", DisplayName: "nanos3"}
		res.Uploads = append(res.Uploads, uploadEntry{
			Key: enc(u.Key), UploadID: u.ID, Initiated: iso8601(u.Initiated),
			Initiator: who, Owner: who, StorageClass: "STANDARD",
		})
		count++
		lastKey, lastID = u.Key, u.ID
	}
	if res.IsTruncated {
		res.NextKeyMarker = enc(lastKey)
		res.NextUploadIDMarker = lastID
	}
	b.writeXML(w, http.StatusOK, res)
}

func parseBoundedInt(value string, min, max, def int, name string) (int, *apiError) {
	if value == "" {
		return def, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < min || n > max {
		return 0, &apiError{Code: "InvalidArgument", Status: http.StatusBadRequest, Message: name + " is out of range"}
	}
	return n, nil
}

func checksumHeaderValues(h http.Header) map[string]string {
	out := map[string]string{}
	for algo := range checksumAlgos {
		if value := h.Get("x-amz-checksum-" + algo); value != "" {
			out[algo] = value
		}
	}
	return out
}

func writeChecksumHeaders(h http.Header, sums map[string]string) {
	for algo, value := range sums {
		if value != "" {
			h.Set("x-amz-checksum-"+algo, value)
		}
	}
}

func setCompleteChecksumFields(res *completeMultipartUploadResult, sums map[string]string) {
	res.ChecksumCRC32 = sums["crc32"]
	res.ChecksumCRC32C = sums["crc32c"]
	res.ChecksumCRC64NVME = sums["crc64nvme"]
	res.ChecksumSHA1 = sums["sha1"]
	res.ChecksumSHA256 = sums["sha256"]
}

func setCopyChecksumFields(res *copyObjectResult, sums map[string]string) {
	res.ChecksumCRC32 = sums["crc32"]
	res.ChecksumCRC32C = sums["crc32c"]
	res.ChecksumCRC64NVME = sums["crc64nvme"]
	res.ChecksumSHA1 = sums["sha1"]
	res.ChecksumSHA256 = sums["sha256"]
}

func setPartChecksumFields(entry *partEntry, sums map[string]string) {
	entry.ChecksumCRC32 = sums["crc32"]
	entry.ChecksumCRC32C = sums["crc32c"]
	entry.ChecksumCRC64NVME = sums["crc64nvme"]
	entry.ChecksumSHA1 = sums["sha1"]
	entry.ChecksumSHA256 = sums["sha256"]
}

func objectHeaders(h http.Header) map[string]string {
	out := map[string]string{}
	for _, name := range []string{
		"Cache-Control", "Content-Disposition", "Content-Language", "Expires",
	} {
		if value := h.Get(name); value != "" {
			out[name] = value
		}
	}
	if value := h.Get("Content-Encoding"); value != "" {
		var encodings []string
		for _, encoding := range strings.Split(value, ",") {
			encoding = strings.TrimSpace(encoding)
			if encoding != "" && !strings.EqualFold(encoding, "aws-chunked") {
				encodings = append(encodings, encoding)
			}
		}
		if len(encodings) > 0 {
			out["Content-Encoding"] = strings.Join(encodings, ", ")
		}
	}
	for name, values := range h {
		if strings.HasPrefix(strings.ToLower(name), "x-amz-meta-") && len(values) > 0 {
			out[http.CanonicalHeaderKey(name)] = strings.Join(values, ",")
		}
	}
	return out
}

func cloneHeaderMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

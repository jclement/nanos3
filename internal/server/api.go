package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jclement/nanos3/internal/buckets"
)

// The JSON API the dashboard SPA talks to. Everything lives under
// /admin/api/v1 and
// shares one envelope: {"data": …} on success, {"error": {...}} on failure.
// The SPA is served from the same origin, so a session cookie authenticates
// every call and there is no CORS anywhere — in development Vite proxies /api
// through to this process rather than talking cross-origin.

// apiEnvelope is the success shape.
type apiEnvelope struct {
	Data any           `json:"data"`
	Meta *apiListMeta  `json:"meta,omitempty"`
	Err  *apiErrorBody `json:"error,omitempty"`
}

type apiListMeta struct {
	Total int `json:"total"`
}

type apiErrorBody struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// Error codes, as the house API contract defines them.
const (
	codeValidation   = "VALIDATION_ERROR"
	codeUnauthorized = "UNAUTHORIZED"
	codeNotFound     = "NOT_FOUND"
	codeConflict     = "CONFLICT"
	codeRateLimited  = "RATE_LIMITED"
	codeInternal     = "INTERNAL_ERROR"
)

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func apiOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, apiEnvelope{Data: data})
}

func apiList(w http.ResponseWriter, data any, total int) {
	writeJSON(w, http.StatusOK, apiEnvelope{Data: data, Meta: &apiListMeta{Total: total}})
}

func apiFail(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, apiEnvelope{Err: &apiErrorBody{Message: msg, Code: code}})
}

// serveAPI routes /api/v1/*. Only health and the session endpoints are
// reachable without a session.
func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/admin/api/v1"), "/")
	if path == "" {
		path = "/"
	}

	if path == "/health" {
		apiOK(w, map[string]any{
			"status": "ok", "version": s.cfg.Version, "update_available": false,
		})
		return
	}

	nonce := s.adminNonce(r)
	authed := nonce != "" && s.admin.validSession(nonce)

	// Session handling is the one thing an unauthenticated caller may do.
	if path == "/session" {
		switch r.Method {
		case http.MethodGet:
			apiOK(w, map[string]any{"authenticated": authed, "passwordFixed": s.cfg.Admin.Fixed})
		case http.MethodPost:
			s.apiLogin(w, r)
		case http.MethodDelete:
			if authed {
				s.admin.endSession(nonce)
			}
			s.clearAdminCookie(w, r)
			apiOK(w, map[string]any{"authenticated": false})
		default:
			apiFail(w, http.StatusMethodNotAllowed, codeValidation, "method not allowed")
		}
		return
	}

	if !authed {
		apiFail(w, http.StatusUnauthorized, codeUnauthorized, "sign in to continue")
		return
	}
	// Same-origin guard for anything that changes state. SameSite=Strict on the
	// cookie already blocks the cross-site case; this is the belt to that braces.
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		apiFail(w, http.StatusForbidden, codeUnauthorized, "cross-origin request refused")
		return
	}

	switch {
	case path == "/overview" && r.Method == http.MethodGet:
		s.apiOverview(w)
	case path == "/settings" && r.Method == http.MethodGet:
		s.apiGetSettings(w, r)
	case path == "/settings" && r.Method == http.MethodPut:
		s.apiPutSettings(w, r)
	case path == "/password" && r.Method == http.MethodPost:
		s.apiChangePassword(w, r)
	case path == "/logs" && r.Method == http.MethodGet:
		s.apiLogs(w, r)
	case path == "/logs/download" && r.Method == http.MethodGet:
		s.adminLogDownload(w, r)
	case path == "/events" && r.Method == http.MethodGet:
		s.serveEvents(w, r)
	case path == "/buckets" && r.Method == http.MethodGet:
		s.apiListBuckets(w)
	case path == "/buckets" && r.Method == http.MethodPost:
		s.apiCreateBucket(w, r)
	case strings.HasPrefix(path, "/buckets/"):
		s.apiBucketRoute(w, r, strings.TrimPrefix(path, "/buckets/"))
	default:
		apiFail(w, http.StatusNotFound, codeNotFound, "no such endpoint")
	}
}

// apiLogin exchanges a password for a session cookie.
func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	client := s.clientAddr(r)
	if !s.admin.allowAttempt(client) {
		apiFail(w, http.StatusTooManyRequests, codeRateLimited, "too many attempts; wait a minute")
		return
	}
	if !s.admin.checkPassword(body.Password) {
		s.log.Warn("admin login failed", "remote", client)
		apiFail(w, http.StatusUnauthorized, codeUnauthorized, "wrong password")
		return
	}
	s.admin.clearAttempts(client)
	nonce, expiry, err := s.admin.newSession()
	if err != nil {
		apiFail(w, http.StatusInternalServerError, codeInternal, "could not start a session")
		return
	}
	s.setAdminCookie(w, r, nonce, expiry)
	apiOK(w, map[string]any{"authenticated": true})
}

// apiChangePassword sets a new dashboard password, ending every session.
func (s *Server) apiChangePassword(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Admin.Fixed {
		apiFail(w, http.StatusConflict, codeConflict,
			"the password is set by --admin-password; change it there and restart")
		return
	}
	var body struct{ Password, Confirm string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	if body.Password != body.Confirm {
		apiFail(w, http.StatusBadRequest, codeValidation, "the two passwords do not match")
		return
	}
	if err := s.cfg.Registry.SetAdminPassword(body.Password); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, err.Error())
		return
	}
	s.admin.setPassword(body.Password)
	s.admin.endAllSessions()
	s.clearAdminCookie(w, r)
	s.log.Warn("admin password changed", "remote", s.clientAddr(r))
	apiOK(w, map[string]any{"changed": true})
}

// bucketSummary is one row of the overview table.
type bucketSummary struct {
	Name       string `json:"name"`
	Objects    int64  `json:"objects"`
	Bytes      int64  `json:"bytes"`
	Trash      int64  `json:"trash"`
	Keys       int    `json:"keys"`
	AppendOnly bool   `json:"appendOnly"`
	MaxSize    int64  `json:"maxSize"`
	RetainSecs int64  `json:"retainSecs"`
	Uploads    int    `json:"uploads"`
	Created    string `json:"created"`
}

func (s *Server) bucketSummaries() []bucketSummary {
	snaps := s.snapshots()
	byName := make(map[string]storeSnapshot, len(snaps))
	for _, sn := range snaps {
		byName[sn.bucket] = sn
	}
	list := s.cfg.Registry.List()
	out := make([]bucketSummary, 0, len(list))
	for _, b := range list {
		sn := byName[b.Name]
		out = append(out, bucketSummary{
			Name: b.Name, Objects: sn.stats.LiveObjects, Bytes: sn.stats.LiveBytes,
			Trash: sn.stats.TrashBytes, Keys: len(b.Keys), AppendOnly: b.AppendOnly,
			MaxSize: b.MaxSize, RetainSecs: b.RetainSecs, Uploads: sn.uploads,
			Created: b.Created.Format(time.RFC3339),
		})
	}
	return out
}

func (s *Server) apiOverview(w http.ResponseWriter) {
	snaps := s.snapshots()
	total, uploads := aggregate(snaps)
	apiOK(w, map[string]any{
		"buckets": s.bucketSummaries(),
		"totals": map[string]any{
			"objects": total.LiveObjects, "bytes": total.LiveBytes,
			"trash": total.TrashBytes, "uploads": uploads,
			"requests": s.metrics.total(), "authFailures": s.metrics.authFail.Load(),
			"bytesIn": s.metrics.bytesIn.Load(), "bytesOut": s.metrics.bytesOut.Load(),
			"denied": s.metrics.immutableDenied.Load() + s.metrics.quotaDenied.Load(),
		},
		"version": s.cfg.Version,
		"uptime":  int64(time.Since(s.start).Seconds()),
	})
}

func (s *Server) apiListBuckets(w http.ResponseWriter) {
	rows := s.bucketSummaries()
	apiList(w, rows, len(rows))
}

func (s *Server) apiCreateBucket(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name       string `json:"name"`
		AppendOnly bool   `json:"appendOnly"`
		MaxSize    string `json:"maxSize"`
		Retain     string `json:"retain"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	maxSize, err := buckets.ParseSize(body.MaxSize)
	if err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "max size: "+err.Error())
		return
	}
	retain, err := buckets.ParseDuration(body.Retain)
	if err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "retain: "+err.Error())
		return
	}
	b, err := s.cfg.Registry.CreateBucket(strings.TrimSpace(body.Name), body.AppendOnly, maxSize, retain)
	if err != nil {
		status := http.StatusBadRequest
		code := codeValidation
		if err == buckets.ErrBucketExists {
			status, code = http.StatusConflict, codeConflict
		}
		apiFail(w, status, code, createBucketMessage(body.Name, err))
		return
	}
	s.log.Info("admin created bucket", "bucket", b.Name, "appendOnly", body.AppendOnly)
	apiOK(w, map[string]any{"name": b.Name})
}

// apiBucketRoute dispatches everything under /api/v1/buckets/<name>/…
func (s *Server) apiBucketRoute(w http.ResponseWriter, r *http.Request, rest string) {
	name, action, _ := strings.Cut(rest, "/")
	b, ok := s.cfg.Registry.Bucket(name)
	if !ok {
		apiFail(w, http.StatusNotFound, codeNotFound, "no such bucket")
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		s.apiBucketDetail(w, r, b)
	case action == "" && r.Method == http.MethodPatch:
		s.apiUpdateBucket(w, r, b)
	case action == "" && r.Method == http.MethodDelete:
		s.apiDeleteBucket(w, r, b)
	case action == "keys" && r.Method == http.MethodPost:
		s.apiCreateKey(w, r, b)
	case strings.HasPrefix(action, "keys/"):
		s.apiKeyRoute(w, r, b, strings.TrimPrefix(action, "keys/"))
	case action == "objects" && r.Method == http.MethodGet:
		s.apiObjects(w, r, b.Name)
	case action == "object" && r.Method == http.MethodGet:
		s.apiObject(w, r, b.Name)
	case action == "object/raw" && r.Method == http.MethodGet:
		if bc := s.bucketFor(b.Name); bc != nil {
			bc.adminObjectRaw(w, r)
		}
	case action == "object/download" && r.Method == http.MethodGet:
		if bc := s.bucketFor(b.Name); bc != nil {
			bc.adminObjectDownload(w, r)
		}
	default:
		apiFail(w, http.StatusNotFound, codeNotFound, "no such endpoint")
	}
}

func (s *Server) apiKeyRoute(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, rest string) {
	id, sub, _ := strings.Cut(rest, "/")
	switch {
	case sub == "reveal" && r.Method == http.MethodPost:
		secret, err := s.cfg.Registry.Secret(b.Name, id)
		if err != nil {
			apiFail(w, http.StatusNotFound, codeNotFound, "no such key on this bucket")
			return
		}
		s.log.Info("admin revealed key", "bucket", b.Name, "key", id, "remote", s.clientAddr(r))
		apiOK(w, map[string]any{"id": id, "secret": secret})
	case sub == "" && r.Method == http.MethodDelete:
		if err := s.cfg.Registry.RevokeKey(b.Name, id); err != nil {
			apiFail(w, http.StatusNotFound, codeNotFound, "no such key on this bucket")
			return
		}
		s.log.Info("admin revoked key", "bucket", b.Name, "key", id)
		apiOK(w, map[string]any{"revoked": id})
	default:
		apiFail(w, http.StatusNotFound, codeNotFound, "no such endpoint")
	}
}

type keyInfo struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	RoleLabel string `json:"roleLabel"`
	Label     string `json:"label"`
	Created   string `json:"created"`
	LastUsed  string `json:"lastUsed"`
}

func (s *Server) apiBucketDetail(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	st := s.cfg.Registry.Store(b.Name)
	stats := st.Stats()
	keys := make([]keyInfo, 0, len(b.Keys))
	for _, k := range b.Keys {
		last := ""
		if !k.LastUsed.IsZero() {
			last = k.LastUsed.Format(time.RFC3339)
		}
		keys = append(keys, keyInfo{
			ID: k.ID, Role: string(k.Role), RoleLabel: k.Role.Label(), Label: k.Label,
			Created: k.Created.Format(time.RFC3339), LastUsed: last,
		})
	}
	apiOK(w, map[string]any{
		"name": b.Name, "appendOnly": b.AppendOnly, "maxSize": b.MaxSize,
		"endpoint": s.publicBase(r), "region": s.region(), "connect": s.connectCommand(r, b.Name),
		"retainSecs": b.RetainSecs, "created": b.Created.Format(time.RFC3339),
		"keys": keys,
		"stats": map[string]any{
			"objects": stats.LiveObjects, "bytes": stats.LiveBytes,
			"trash": stats.TrashBytes, "trashVersions": stats.TrashVersions,
			"multipart": stats.MultipartBytes, "uploads": st.UploadsInProgress(),
		},
	})
}

func (s *Server) apiUpdateBucket(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	var body struct {
		AppendOnly bool   `json:"appendOnly"`
		MaxSize    string `json:"maxSize"`
		Retain     string `json:"retain"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	maxSize, err := buckets.ParseSize(body.MaxSize)
	if err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "max size: "+err.Error())
		return
	}
	retain, err := buckets.ParseDuration(body.Retain)
	if err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "retain: "+err.Error())
		return
	}
	if err := s.cfg.Registry.UpdateBucket(b.Name, body.AppendOnly, maxSize, retain); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, err.Error())
		return
	}
	s.log.Info("admin updated bucket", "bucket", b.Name, "appendOnly", body.AppendOnly)
	updated, _ := s.cfg.Registry.Bucket(b.Name)
	s.apiBucketDetail(w, r, updated)
}

func (s *Server) apiDeleteBucket(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	// Typing the name is required by the server, not just by the dialog. A
	// disabled button is a hint to a browser; this is the thing that stops a
	// mistyped curl, a stale tab, or a replayed request from taking a bucket
	// with it.
	if r.URL.Query().Get("confirm") != b.Name {
		apiFail(w, http.StatusBadRequest, codeValidation,
			"confirm the deletion by sending the bucket's name")
		return
	}
	force := r.URL.Query().Get("force") == "true"
	if err := s.cfg.Registry.DeleteBucket(b.Name, force); err != nil {
		if err == buckets.ErrNotEmpty {
			apiFail(w, http.StatusConflict, codeConflict,
				"the bucket still holds objects; confirm to delete them too")
			return
		}
		apiFail(w, http.StatusBadRequest, codeValidation, err.Error())
		return
	}
	s.log.Warn("admin deleted bucket", "bucket", b.Name, "remote", s.clientAddr(r))
	apiOK(w, map[string]any{"deleted": b.Name})
}

func (s *Server) apiCreateKey(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	var body struct{ Role, Label string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	role := buckets.Role(strings.TrimSpace(body.Role))
	if !role.Valid() {
		apiFail(w, http.StatusBadRequest, codeValidation, "role must be rw, append or ro")
		return
	}
	k, err := s.cfg.Registry.CreateKey(b.Name, role, strings.TrimSpace(body.Label))
	if err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, err.Error())
		return
	}
	s.log.Info("admin created key", "bucket", b.Name, "key", k.ID, "role", role)
	apiOK(w, map[string]any{
		"id": k.ID, "secret": k.Secret, "role": string(k.Role),
		"roleLabel": k.Role.Label(), "label": k.Label,
	})
}

func (s *Server) apiObjects(w http.ResponseWriter, r *http.Request, bucket string) {
	bc := s.bucketFor(bucket)
	if bc == nil {
		apiFail(w, http.StatusNotFound, codeNotFound, "no such bucket")
		return
	}
	prefix := r.URL.Query().Get("prefix")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	metas, err := bc.st.List(prefix, "")
	if err != nil {
		apiFail(w, http.StatusInternalServerError, codeInternal, "could not list objects")
		return
	}
	entries, total, bytes, truncated := groupByPrefix(bucket, prefix, metas)
	type row struct {
		Name     string `json:"name"`
		IsPrefix bool   `json:"isPrefix"`
		Key      string `json:"key"`
		Prefix   string `json:"prefix"`
		Size     string `json:"size"`
		Modified string `json:"modified"`
		Type     string `json:"type"`
		Count    string `json:"count"`
	}
	rows := make([]row, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, row{
			Name: e.Name, IsPrefix: e.IsPrefix, Size: e.Size, Modified: e.Modified,
			Type: e.Type, Count: e.Count,
			Key:    map[bool]string{true: "", false: prefix + e.Name}[e.IsPrefix],
			Prefix: map[bool]string{true: prefix + e.Name, false: ""}[e.IsPrefix],
		})
	}
	apiOK(w, map[string]any{
		"prefix": prefix, "entries": rows, "objects": total,
		"bytes": bytes, "truncated": truncated,
		"crumbs": crumbsFor(bucket, prefix),
	})
}

func (s *Server) apiObject(w http.ResponseWriter, r *http.Request, bucket string) {
	bc := s.bucketFor(bucket)
	if bc == nil {
		apiFail(w, http.StatusNotFound, codeNotFound, "no such bucket")
		return
	}
	v, ok := bc.objectDetail(r.URL.Query().Get("key"))
	if !ok {
		apiFail(w, http.StatusNotFound, codeNotFound, "no such object")
		return
	}
	apiOK(w, v)
}

func (s *Server) apiLogs(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Logs == nil {
		apiFail(w, http.StatusNotFound, codeNotFound, "the log buffer is disabled")
		return
	}
	level, query, f := logsFilter(r)
	if n := r.URL.Query().Get("limit"); n != "" {
		if v, err := strconv.Atoi(n); err == nil && v > 0 {
			f.Limit = v
		}
	}
	recs := s.cfg.Logs.Records(f)
	type row struct {
		Seq   uint64    `json:"seq"`
		Time  string    `json:"time"`
		Level string    `json:"level"`
		Msg   string    `json:"msg"`
		Attrs []LogAttr `json:"attrs"`
	}
	rows := make([]row, 0, len(recs))
	for i := len(recs) - 1; i >= 0; i-- { // newest first, the order a tail is read in
		rec := recs[i]
		rows = append(rows, row{
			Seq: rec.Seq, Time: rec.Time.Format(time.RFC3339Nano),
			Level: strings.ToLower(rec.Level.String()), Msg: rec.Msg, Attrs: rec.Attrs,
		})
	}
	apiOK(w, map[string]any{
		"records": rows, "held": s.cfg.Logs.Len(), "capacity": LogCapacity,
		"level": level, "query": query, "levels": buckets.LogLevels,
	})
}

func (s *Server) apiGetSettings(w http.ResponseWriter, r *http.Request) {
	stored := s.cfg.Registry.Settings()
	apiOK(w, map[string]any{
		"settings":      stored,
		"locks":         s.cfg.Locks,
		"network":       s.cfg.Network,
		"detectedBase":  s.detectedBase(r),
		"connection":    s.connInfoFor(r),
		"suggestions":   DefaultIPHeaderSuggestions,
		"logLevels":     buckets.LogLevels,
		"passwordFixed": s.cfg.Admin.Fixed,
	})
}

func (s *Server) apiPutSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Section    string `json:"section"`
		Metrics    bool   `json:"metrics"`
		LogLevel   string `json:"logLevel"`
		Region     string `json:"region"`
		PublicHost string `json:"publicHost"`
		IPHeaders  string `json:"ipHeaders"`
		IPPriority string `json:"ipPriority"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, "expected a JSON body")
		return
	}
	stored := s.cfg.Registry.Settings()
	next := stored
	runtime := body.Section == "" || body.Section == "runtime"
	proxy := body.Section == "" || body.Section == "proxy"

	// A pinned field keeps its stored value: the control is disabled in the UI,
	// but a disabled control is a hint to a browser, not a promise to a server.
	if _, locked := s.cfg.Locks["metrics"]; runtime && !locked {
		next.Metrics = body.Metrics
	}
	if _, locked := s.cfg.Locks["logLevel"]; runtime && !locked {
		next.LogLevel = strings.TrimSpace(body.LogLevel)
	}
	if _, locked := s.cfg.Locks["region"]; runtime && !locked {
		next.Region = strings.TrimSpace(body.Region)
	}
	if _, locked := s.cfg.Locks["publicHost"]; proxy && !locked {
		next.PublicHost = strings.TrimSpace(body.PublicHost)
	}
	if _, locked := s.cfg.Locks["ipHeaders"]; proxy && !locked {
		next.IPHeaders = strings.TrimSpace(body.IPHeaders)
		next.IPPriority = strings.TrimSpace(body.IPPriority)
	}
	if err := s.cfg.Registry.SetSettings(next); err != nil {
		apiFail(w, http.StatusBadRequest, codeValidation, err.Error())
		return
	}
	s.applySettings(next)
	s.log.Info("settings saved", "section", body.Section, "metrics", next.Metrics, "logLevel", next.LogLevel)
	s.apiGetSettings(w, r)
}

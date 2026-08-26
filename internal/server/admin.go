package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jclement/nanos3/internal/buckets"
)

// The admin UI: a small authenticated surface for creating buckets, minting
// and revoking keys, and seeing where the disk went. It exists only in
// multi-bucket mode — a single-bucket instance is configured entirely by flags
// and has nothing to manage.

const (
	adminCookie     = "nanos3_admin"
	adminSessionTTL = 12 * time.Hour

	// loginWindow / loginBurst throttle password guessing per client address.
	loginWindow = time.Minute
	loginBurst  = 5
)

// AdminConfig is the admin UI's authentication material.
type AdminConfig struct {
	Password string // compared in constant time
	// Fixed marks a password supplied by flag or environment. It cannot be
	// changed from the dashboard, because the stored file would be ignored
	// and the change would silently do nothing.
	Fixed bool
}

// adminState is the admin UI's live state: which sessions are valid and who
// has been guessing passwords.
type adminState struct {
	cfg AdminConfig

	mu       sync.Mutex
	password string               // the live password; changeable from the dashboard
	sessions map[string]time.Time // nonce -> expiry
	attempts map[string]*attemptCounter
}

type attemptCounter struct {
	count int
	reset time.Time
}

func newAdminState(cfg AdminConfig) *adminState {
	return &adminState{
		cfg:      cfg,
		password: cfg.Password,
		sessions: map[string]time.Time{},
		attempts: map[string]*attemptCounter{},
	}
}

// checkPassword verifies a submitted password.
func (a *adminState) checkPassword(given string) bool {
	a.mu.Lock()
	want := a.password
	a.mu.Unlock()
	if want == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(given)) == 1
}

// setPassword updates what checkPassword accepts, after the registry has
// persisted the change.
func (a *adminState) setPassword(next string) {
	a.mu.Lock()
	a.password = next
	a.mu.Unlock()
}

// allowAttempt reports whether client may try a password right now, counting
// this attempt against its budget.
func (a *adminState) allowAttempt(client string) bool {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, c := range a.attempts { // opportunistic sweep; the map stays tiny
		if now.After(c.reset) {
			delete(a.attempts, k)
		}
	}
	c := a.attempts[client]
	if c == nil || now.After(c.reset) {
		c = &attemptCounter{reset: now.Add(loginWindow)}
		a.attempts[client] = c
	}
	c.count++
	return c.count <= loginBurst
}

// clearAttempts forgets a client's failures after a successful login.
func (a *adminState) clearAttempts(client string) {
	a.mu.Lock()
	delete(a.attempts, client)
	a.mu.Unlock()
}

// newSession registers a session and returns its nonce.
func (a *adminState) newSession() (string, time.Time, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, err
	}
	nonce := hex.EncodeToString(buf)
	expiry := time.Now().Add(adminSessionTTL)
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, exp := range a.sessions {
		if time.Now().After(exp) {
			delete(a.sessions, k)
		}
	}
	a.sessions[nonce] = expiry
	return nonce, expiry, nil
}

// validSession reports whether a nonce is still live. Sessions live only in
// memory, so a restart signs everyone out — the right default for a tool whose
// password may itself have been regenerated at startup.
func (a *adminState) validSession(nonce string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	exp, ok := a.sessions[nonce]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(a.sessions, nonce)
		return false
	}
	return true
}

func (a *adminState) endSession(nonce string) {
	a.mu.Lock()
	delete(a.sessions, nonce)
	a.mu.Unlock()
}

// endAllSessions signs every browser out, used when the password changes.
func (a *adminState) endAllSessions() {
	a.mu.Lock()
	clear(a.sessions)
	a.mu.Unlock()
}

// ---- cookies ----

// cookieValue is "<nonce>.<hmac>". The HMAC means a forged nonce is rejected
// without touching the session map, so the map cannot be grown by an attacker.
func (s *Server) adminCookieValue(nonce string) string {
	mac := s.cfg.Registry.SignSession(nonce)
	return nonce + "." + base64.RawURLEncoding.EncodeToString(mac)
}

func (s *Server) adminNonce(r *http.Request) string {
	c, err := r.Cookie(adminCookie)
	if err != nil {
		return ""
	}
	nonce, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return ""
	}
	want := s.cfg.Registry.SignSession(nonce)
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(want, got) {
		return ""
	}
	return nonce
}

func (s *Server) setAdminCookie(w http.ResponseWriter, r *http.Request, nonce string, expiry time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: s.adminCookieValue(nonce), Path: "/admin",
		Expires: expiry, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearAdminCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: "", Path: "/admin", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
}

func clientAddr(r *http.Request) string {
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

// sameOrigin guards state-changing requests. SameSite=Strict already blocks
// cross-site cookie use in current browsers; this is the belt to that braces,
// and costs one header comparison.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// No Origin on a form POST means an old browser or a direct client;
		// fall back to Referer, and accept its absence rather than break them.
		ref := r.Header.Get("Referer")
		if ref == "" {
			return true
		}
		u, err := url.Parse(ref)
		return err == nil && u.Host == r.Host
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

// ---- routing ----

func (s *Server) serveAdmin(w http.ResponseWriter, r *http.Request) {
	// The admin UI is same-origin HTML with no third-party anything; lock it
	// down so a stored object name can never become script on this origin.
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; "+
			"connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	path := strings.TrimSuffix(r.URL.Path, "/")
	switch path {
	case "/admin/htmx.js":
		s.serveAdminAsset(w, r, htmxJS)
		return
	case "/admin/app.js":
		s.serveAdminAsset(w, r, adminJS)
		return
	}

	nonce := s.adminNonce(r)
	authed := nonce != "" && s.admin.validSession(nonce)

	if path == "/admin/login" {
		s.adminLogin(w, r, authed)
		return
	}
	if !authed {
		s.adminRedirect(w, r, "/admin/login")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}

	switch {
	case path == "/admin":
		s.adminDashboard(w, r, nil)
	case path == "/admin/events" && r.Method == http.MethodGet:
		s.serveEvents(w, r)
	case path == "/admin/password" && r.Method == http.MethodPost:
		s.adminChangePassword(w, r)
	case path == "/admin/logout":
		s.admin.endSession(nonce)
		s.clearAdminCookie(w, r)
		s.adminRedirect(w, r, "/admin/login")
	case path == "/admin/buckets" && r.Method == http.MethodPost:
		s.adminCreateBucket(w, r)
	case strings.HasPrefix(path, "/admin/b/"):
		s.adminBucketRoute(w, r, strings.TrimPrefix(path, "/admin/b/"))
	default:
		http.NotFound(w, r)
	}
}

// adminBucketRoute dispatches everything under /admin/b/<name>[/action].
func (s *Server) adminBucketRoute(w http.ResponseWriter, r *http.Request, rest string) {
	name, action, _ := strings.Cut(rest, "/")
	name, err := url.PathUnescape(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	b, ok := s.cfg.Registry.Bucket(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	post := r.Method == http.MethodPost
	switch {
	case action == "" && r.Method == http.MethodGet:
		s.adminBucketPage(w, r, b, nil, false)
	case action == "settings" && post:
		s.adminUpdateSettings(w, r, b)
	case action == "keys" && post:
		s.adminCreateKey(w, r, b)
	case action == "keys/reveal" && post:
		s.adminRevealKey(w, r, b)
	case action == "keys/revoke" && post:
		s.adminRevokeKey(w, r, b)
	case action == "delete" && post:
		s.adminDeleteBucket(w, r, b)
	default:
		http.NotFound(w, r)
	}
}

// adminRedirect sends the browser somewhere, in the way htmx understands when
// the request came from htmx and the browser understands when it did not.
func (s *Server) adminRedirect(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// ---- handlers ----

func (s *Server) adminLogin(w http.ResponseWriter, r *http.Request, authed bool) {
	if authed && r.Method == http.MethodGet {
		s.adminRedirect(w, r, "/admin")
		return
	}
	if r.Method != http.MethodPost {
		s.renderAdmin(w, r, s.loginView(""))
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderAdmin(w, r, s.loginView("malformed form submission"))
		return
	}
	client := clientAddr(r)
	if !s.admin.allowAttempt(client) {
		s.log.Warn("admin login throttled", "remote", client)
		w.WriteHeader(http.StatusTooManyRequests)
		s.renderAdmin(w, r, s.loginView("too many attempts — wait a minute and try again"))
		return
	}
	if !s.admin.checkPassword(r.PostFormValue("password")) {
		s.log.Warn("admin login failed", "remote", client)
		w.WriteHeader(http.StatusUnauthorized)
		s.renderAdmin(w, r, s.loginView("incorrect password"))
		return
	}
	nonce, expiry, err := s.admin.newSession()
	if err != nil {
		s.adminFail(w, r, err)
		return
	}
	s.admin.clearAttempts(client)
	s.setAdminCookie(w, r, nonce, expiry)
	s.log.Info("admin login", "remote", client)
	s.adminRedirect(w, r, "/admin")
}

func (s *Server) adminCreateBucket(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	appendOnly := r.PostFormValue("appendOnly") != ""
	maxSize, err := buckets.ParseSize(r.PostFormValue("maxSize"))
	if err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "Max size: " + err.Error()})
		return
	}
	retain, err := buckets.ParseDuration(r.PostFormValue("retain"))
	if err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "Retain: " + err.Error()})
		return
	}

	b, fresh, err := s.cfg.Registry.CreateBucket(name, appendOnly, maxSize, retain)
	if err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: createBucketMessage(name, err)})
		return
	}
	s.log.Info("admin created bucket", "bucket", name, "appendOnly", appendOnly, "maxSize", maxSize, "retain", retain.String())
	s.adminBucketPage(w, r, b, fresh, false)
}

// createBucketMessage turns a registry error into something a person can act on.
func createBucketMessage(name string, err error) string {
	switch {
	case errors.Is(err, buckets.ErrBucketExists):
		return fmt.Sprintf("A bucket named %q already exists.", name)
	case errors.Is(err, buckets.ErrReserved):
		return fmt.Sprintf("%q is reserved: nanos3 serves its own page at /%s.", name, name)
	default:
		return err.Error()
	}
}

func (s *Server) adminUpdateSettings(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	if err := r.ParseForm(); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	appendOnly := r.PostFormValue("appendOnly") != ""
	maxSize, err := buckets.ParseSize(r.PostFormValue("maxSize"))
	if err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "Max size: " + err.Error()})
		return
	}
	retain, err := buckets.ParseDuration(r.PostFormValue("retain"))
	if err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "Retain: " + err.Error()})
		return
	}
	if err := s.cfg.Registry.UpdateBucket(b.Name, appendOnly, maxSize, retain); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: err.Error()})
		return
	}
	s.log.Info("admin updated bucket", "bucket", b.Name, "appendOnly", appendOnly, "maxSize", maxSize, "retain", retain.String())
	updated, _ := s.cfg.Registry.Bucket(b.Name)
	s.adminBucketMsg(w, r, updated, &banner{Kind: "ok", Text: "Settings saved."})
}

func (s *Server) adminCreateKey(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	if err := r.ParseForm(); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	role := buckets.Role(r.PostFormValue("role"))
	label := strings.TrimSpace(r.PostFormValue("label"))
	if len(label) > 60 {
		label = label[:60]
	}
	k, err := s.cfg.Registry.CreateKey(b.Name, role, label)
	if err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: err.Error()})
		return
	}
	s.log.Info("admin created key", "bucket", b.Name, "key", k.ID, "role", role)
	updated, _ := s.cfg.Registry.Bucket(b.Name)
	s.adminBucketPage(w, r, updated, []buckets.NewKey{k}, false)
}

func (s *Server) adminRevealKey(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	if err := r.ParseForm(); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	id := r.PostFormValue("id")
	secret, err := s.cfg.Registry.Secret(b.Name, id)
	if err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "No such access key on this bucket."})
		return
	}
	var shown buckets.NewKey
	for _, k := range b.Keys {
		if k.ID == id {
			shown = buckets.NewKey{Key: k, Secret: secret}
		}
	}
	s.log.Info("admin revealed key", "bucket", b.Name, "key", id, "remote", clientAddr(r))
	s.adminBucketPage(w, r, b, []buckets.NewKey{shown}, true)
}

func (s *Server) adminRevokeKey(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	if err := r.ParseForm(); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	id := r.PostFormValue("id")
	if err := s.cfg.Registry.RevokeKey(b.Name, id); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: err.Error()})
		return
	}
	s.log.Info("admin revoked key", "bucket", b.Name, "key", id)
	updated, _ := s.cfg.Registry.Bucket(b.Name)
	s.adminBucketMsg(w, r, updated, &banner{Kind: "ok", Text: "Key " + id + " revoked. Any client still using it now gets InvalidAccessKeyId."})
}

func (s *Server) adminDeleteBucket(w http.ResponseWriter, r *http.Request, b *buckets.Bucket) {
	if err := r.ParseForm(); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	// Deleting a bucket destroys every object in it. Typing the name is the
	// only confirmation there is, so it is required rather than advisory.
	if r.PostFormValue("confirm") != b.Name {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: "Type the bucket name exactly to confirm deletion."})
		return
	}
	if err := s.cfg.Registry.DeleteBucket(b.Name, true); err != nil {
		s.adminBucketMsg(w, r, b, &banner{Kind: "error", Text: err.Error()})
		return
	}
	s.log.Warn("admin deleted bucket", "bucket", b.Name, "remote", clientAddr(r))
	s.adminDashboard(w, r, &banner{Kind: "ok", Text: "Bucket " + b.Name + " and everything in it was deleted."})
}

// adminChangePassword rotates the stored password. Every existing session is
// dropped, including this one: a password change is usually a response to
// believing it leaked, and leaving other browsers signed in would defeat it.
func (s *Server) adminChangePassword(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Admin.Fixed {
		s.adminDashboard(w, r, &banner{Kind: "error",
			Text: "This password comes from --admin-password / NANOS3_ADMIN_PASSWORD. Change it there and restart."})
		return
	}
	if err := r.ParseForm(); err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "malformed form submission"})
		return
	}
	current := r.PostFormValue("current")
	next := r.PostFormValue("next")
	if !s.admin.checkPassword(current) {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "The current password is not correct."})
		return
	}
	if next != r.PostFormValue("confirm") {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: "The two new passwords do not match."})
		return
	}
	if err := s.cfg.Registry.SetAdminPassword(next); err != nil {
		s.adminDashboard(w, r, &banner{Kind: "error", Text: err.Error()})
		return
	}
	s.admin.setPassword(next)
	s.admin.endAllSessions()
	s.clearAdminCookie(w, r)
	s.log.Warn("admin password changed", "remote", clientAddr(r))
	s.adminRedirect(w, r, "/admin/login")
}

func (s *Server) adminFail(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("admin request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// ---- static asset ----

// serveAdminAsset serves one of the embedded scripts. They are versioned by
// the binary, so they are safe to cache hard — the query string on the script
// tag changes with the nanos3 version.
func (s *Server) serveAdminAsset(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodHead {
		return
	}
	w.Write(body)
}

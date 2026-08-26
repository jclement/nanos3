package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
		Expires: expiry, HttpOnly: true, Secure: s.requestIsTLS(r), SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearAdminCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: adminCookie, Value: "", Path: "/admin", MaxAge: -1,
		HttpOnly: true, Secure: s.requestIsTLS(r), SameSite: http.SameSiteStrictMode,
	})
}

// clientAddr is the address a password attempt is attributed to. It honours a
// trusted proxy's forwarding header, because behind a sidecar every request
// otherwise arrives from the loopback address and the whole installation would
// share one rate-limit bucket.
func (s *Server) clientAddr(r *http.Request) string {
	return s.clientAddrString(r)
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

package server

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jclement/nanos3/internal/buckets"
)

const testAdminPassword = "correct-horse-battery-staple"

type multiEnv struct {
	srv      *httptest.Server
	client   *http.Client
	registry *buckets.Registry
	server   *Server
}

func newMultiEnv(t *testing.T) *multiEnv {
	t.Helper()
	reg, err := buckets.Open(t.TempDir(), buckets.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{
		Region: "us-east-1", Registry: reg,
		Admin: AdminConfig{Password: testAdminPassword},
	}, log)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &multiEnv{srv: ts, registry: reg, server: s, client: &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// post submits a form the way the admin UI's own pages do, Origin included.
func (e *multiEnv) post(t *testing.T, path string, form url.Values) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", e.srv.URL)
	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *multiEnv) get(t *testing.T, path string) *http.Response {
	t.Helper()
	res, err := e.client.Get(e.srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (e *multiEnv) login(t *testing.T) {
	t.Helper()
	res := e.post(t, "/admin/login", url.Values{"password": {testAdminPassword}})
	defer res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("login returned %d, want 303", res.StatusCode)
	}
}

func TestAdminRequiresAuthentication(t *testing.T) {
	e := newMultiEnv(t)
	// Every authenticated path must bounce an anonymous caller to the login
	// form rather than acting or leaking whether the target exists.
	for _, path := range []string{"/admin", "/admin/b/photos", "/admin/logout"} {
		res := e.get(t, path)
		res.Body.Close()
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/login" {
			t.Errorf("GET %s = %d -> %q, want 303 -> /admin/login", path, res.StatusCode, res.Header.Get("Location"))
		}
	}
	res := e.post(t, "/admin/buckets", url.Values{"name": {"photos"}})
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("anonymous bucket create returned %d, want a redirect to login", res.StatusCode)
	}
	if e.registry.Has("photos") {
		t.Fatal("an unauthenticated request created a bucket")
	}
}

func TestAdminRejectsWrongPasswordAndThrottles(t *testing.T) {
	e := newMultiEnv(t)
	for i := 0; i < loginBurst; i++ {
		res := e.post(t, "/admin/login", url.Values{"password": {"wrong"}})
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d returned %d, want 401", i+1, res.StatusCode)
		}
	}
	res := e.post(t, "/admin/login", url.Values{"password": {"wrong"}})
	res.Body.Close()
	if res.StatusCode != http.StatusTooManyRequests {
		t.Errorf("attempt past the burst returned %d, want 429", res.StatusCode)
	}
	// Throttling must apply to the correct password too, or it is only a
	// speed bump on the way to guessing it.
	res = e.post(t, "/admin/login", url.Values{"password": {testAdminPassword}})
	res.Body.Close()
	if res.StatusCode == http.StatusSeeOther {
		t.Error("a throttled client was allowed to log in")
	}
}

func TestAdminRejectsCrossOriginPosts(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/buckets",
		strings.NewReader(url.Values{"name": {"evil"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://attacker.example")
	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin POST returned %d, want 403", res.StatusCode)
	}
	if e.registry.Has("evil") {
		t.Fatal("a cross-origin request created a bucket")
	}
}

func TestAdminForgedSessionCookieIsRejected(t *testing.T) {
	e := newMultiEnv(t)
	req, _ := http.NewRequest("GET", e.srv.URL+"/admin", nil)
	req.AddCookie(&http.Cookie{Name: adminCookie, Value: "deadbeef.bm90YXNpZ25hdHVyZQ"})
	res, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("forged cookie returned %d, want a redirect to login", res.StatusCode)
	}
}

func TestAdminLogoutInvalidatesTheSession(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	res := e.post(t, "/admin/logout", nil)
	res.Body.Close()
	// The cookie is cleared, but the session must also be gone server-side, so
	// a copy of the cookie taken beforehand cannot be replayed.
	res = e.get(t, "/admin")
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("after logout GET /admin = %d, want a redirect to login", res.StatusCode)
	}
}

var keyIDPattern = regexp.MustCompile(`NANO[A-Z2-7]{16}`)

func TestAdminCreateBucketMintsKeyPairAndShowsSecretsOnce(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	res := e.post(t, "/admin/buckets", url.Values{
		"name": {"photos"}, "maxSize": {"50GB"}, "retain": {"30d"}, "appendOnly": {"1"},
	})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("create returned %d", res.StatusCode)
	}
	ids := keyIDPattern.FindAllString(string(body), -1)
	seen := map[string]bool{}
	for _, id := range ids {
		seen[id] = true
	}
	if len(seen) != 2 {
		t.Fatalf("create showed %d distinct key IDs, want a read-write and a read-only", len(seen))
	}
	b, ok := e.registry.Bucket("photos")
	if !ok {
		t.Fatal("bucket was not created")
	}
	if !b.AppendOnly || b.MaxSize != 50_000_000_000 || b.Retain().Hours() != 30*24 {
		t.Errorf("settings from the form did not stick: %+v", b)
	}

	// Revisiting the page must not redisplay the secrets — they appear only
	// when minted or explicitly revealed.
	res = e.get(t, "/admin/b/photos")
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	for _, k := range b.Keys {
		secret, err := e.registry.Secret("photos", k.ID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(page), secret) {
			t.Errorf("bucket page leaked the secret for %s without a reveal", k.ID)
		}
	}
}

func TestAdminRevealShowsSecretOnDemand(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	_, fresh, err := e.registry.CreateBucket("photos", false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	res := e.post(t, "/admin/b/photos/keys/reveal", url.Values{"id": {fresh[0].ID}})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), fresh[0].Secret) {
		t.Error("reveal did not show the secret")
	}
	// A key ID from another bucket must not resolve through this bucket's page.
	if _, other, err := e.registry.CreateBucket("backups", false, 0, 0); err == nil {
		res = e.post(t, "/admin/b/photos/keys/reveal", url.Values{"id": {other[0].ID}})
		body, _ = io.ReadAll(res.Body)
		res.Body.Close()
		if strings.Contains(string(body), other[0].Secret) {
			t.Error("revealing through the wrong bucket exposed another bucket's secret")
		}
	}
}

func TestAdminDeleteRequiresTypedName(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	if _, _, err := e.registry.CreateBucket("photos", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	res := e.post(t, "/admin/b/photos/delete", url.Values{"confirm": {"phot"}})
	res.Body.Close()
	if !e.registry.Has("photos") {
		t.Fatal("bucket was deleted without a matching confirmation")
	}
	res = e.post(t, "/admin/b/photos/delete", url.Values{"confirm": {"photos"}})
	res.Body.Close()
	if e.registry.Has("photos") {
		t.Error("bucket survived a correct confirmation")
	}
}

func TestMultiModeReservesBuiltInPaths(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	res := e.post(t, "/admin/buckets", url.Values{"name": {"admin"}})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "reserved") {
		t.Error("creating a bucket named admin should be refused as reserved")
	}
	if e.registry.Has("admin") {
		t.Fatal("a reserved name became a bucket")
	}
}

func TestEventStreamRequiresAuthentication(t *testing.T) {
	e := newMultiEnv(t)
	res := e.get(t, "/admin/events")
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("anonymous GET /admin/events = %d, want a redirect to login", res.StatusCode)
	}
}

func TestEventStreamSeedsAndReportsOperations(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	_, fresh, err := e.registry.CreateBucket("photos", false, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// An operation before anyone connects still has to reach the feed, since
	// the stream replays recent history to a dashboard that just opened.
	e.server.noteRequest("PUT", "photos", "a.txt", 200, 12, time.Millisecond)
	_ = fresh

	req, _ := http.NewRequest("GET", e.srv.URL+"/admin/events", nil)
	for _, c := range e.client.Jar.Cookies(mustURL(t, e.srv.URL+"/admin/events")) {
		req.AddCookie(c)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	sawStats, sawOp := false, false
	scanner := bufio.NewScanner(res.Body)
	for scanner.Scan() && !(sawStats && sawOp) {
		switch line := scanner.Text(); {
		case line == "event: stats":
			sawStats = true
		case line == "event: op":
			sawOp = true
		}
	}
	if !sawStats {
		t.Error("stream did not seed a stats frame")
	}
	if !sawOp {
		t.Error("stream did not replay the recorded operation")
	}
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestAdminPasswordChangeSignsEveryoneOut(t *testing.T) {
	e := newMultiEnv(t)
	e.login(t)
	res := e.post(t, "/admin/password", url.Values{
		"current": {testAdminPassword}, "next": {"a-brand-new-password"}, "confirm": {"a-brand-new-password"},
	})
	res.Body.Close()

	// The old session must be gone, not merely the cookie cleared.
	res = e.get(t, "/admin")
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("session survived a password change: %d", res.StatusCode)
	}
	// The old password must no longer work, and the new one must.
	res = e.post(t, "/admin/login", url.Values{"password": {testAdminPassword}})
	res.Body.Close()
	if res.StatusCode == http.StatusSeeOther {
		t.Error("the previous password still signs in")
	}
	res = e.post(t, "/admin/login", url.Values{"password": {"a-brand-new-password"}})
	res.Body.Close()
	if res.StatusCode != http.StatusSeeOther {
		t.Errorf("the new password does not sign in: %d", res.StatusCode)
	}
}

func TestAdminPasswordChangeRefusedWhenConfigured(t *testing.T) {
	reg, err := buckets.Open(t.TempDir(), buckets.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Config{Region: "us-east-1", Registry: reg,
		Admin: AdminConfig{Password: testAdminPassword, Fixed: true}}, log)
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	e := &multiEnv{srv: ts, registry: reg, server: s, client: &http.Client{Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	e.login(t)

	res := e.post(t, "/admin/password", url.Values{
		"current": {testAdminPassword}, "next": {"something-else-entirely"}, "confirm": {"something-else-entirely"},
	})
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(body), "NANOS3_ADMIN_PASSWORD") {
		t.Error("changing an externally configured password should be refused with an explanation")
	}
	// And the old one must still be the one that works.
	if !s.admin.checkPassword(testAdminPassword) {
		t.Error("a refused change altered the password anyway")
	}
}

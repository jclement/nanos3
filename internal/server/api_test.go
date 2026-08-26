package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

// The dashboard is a SPA against this JSON API, so the API is where the admin
// behaviours are asserted: what needs a session, what a locked setting refuses,
// and what a bucket looks like the moment it is created.

type apiEnv struct {
	srv      *httptest.Server
	client   *http.Client
	registry *buckets.Registry
	server   *Server
}

func newAPIEnv(t *testing.T, tweak func(*Config)) *apiEnv {
	t.Helper()
	reg, err := buckets.Open(t.TempDir(), buckets.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		Registry: reg, Settings: buckets.DefaultSettings(),
		Admin: AdminConfig{Password: testAdminPassword},
	}
	if tweak != nil {
		tweak(&cfg)
	}
	s := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	jar, _ := cookiejar.New(nil)
	return &apiEnv{srv: ts, registry: reg, server: s, client: &http.Client{Jar: jar}}
}

// do issues a request against the API, with the Origin header the browser
// would send.
func (e *apiEnv) do(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.srv.URL+"/admin/api/v1"+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", e.srv.URL)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// decode unwraps the envelope, failing the test if the server reported an error.
func decode[T any](t *testing.T, res *http.Response) T {
	t.Helper()
	defer func() { _ = res.Body.Close() }()
	var env struct {
		Data  T `json:"data"`
		Error *struct {
			Message, Code string
		} `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&env); err != nil {
		t.Fatalf("decoding response: %v", err)
	}
	if env.Error != nil {
		t.Fatalf("%s: %s", env.Error.Code, env.Error.Message)
	}
	return env.Data
}

// failure reads the error out of a response that is expected to fail.
func failure(t *testing.T, res *http.Response) (code, message string) {
	t.Helper()
	defer func() { _ = res.Body.Close() }()
	var env struct {
		Error *struct{ Message, Code string } `json:"error"`
	}
	_ = json.NewDecoder(res.Body).Decode(&env)
	if env.Error == nil {
		t.Fatalf("expected an error envelope, got status %d", res.StatusCode)
	}
	return env.Error.Code, env.Error.Message
}

func (e *apiEnv) login(t *testing.T) {
	t.Helper()
	res := e.do(t, "POST", "/session", map[string]string{"password": testAdminPassword})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("login returned %d", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPIHealthIsUnauthenticated(t *testing.T) {
	e := newAPIEnv(t, nil)
	res := e.do(t, "GET", "/health", nil)
	got := decode[map[string]any](t, res)
	if got["status"] != "ok" {
		t.Errorf("health = %v", got)
	}
}

func TestAPIRequiresASession(t *testing.T) {
	e := newAPIEnv(t, nil)
	for _, path := range []string{"/overview", "/buckets", "/settings", "/logs"} {
		res := e.do(t, "GET", path, nil)
		if res.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, want 401", path, res.StatusCode)
		}
		code, _ := failure(t, res)
		if code != codeUnauthorized {
			t.Errorf("GET %s code = %s", path, code)
		}
	}
}

func TestAPIRejectsWrongPasswordAndThrottles(t *testing.T) {
	e := newAPIEnv(t, nil)
	var throttled bool
	for i := 0; i < 12; i++ {
		res := e.do(t, "POST", "/session", map[string]string{"password": "nope"})
		if res.StatusCode == http.StatusTooManyRequests {
			throttled = true
			_ = res.Body.Close()
			break
		}
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d returned %d", i, res.StatusCode)
		}
		_ = res.Body.Close()
	}
	if !throttled {
		t.Error("repeated wrong passwords were never rate limited")
	}
}

func TestAPIRejectsCrossOriginWrites(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/api/v1/buckets",
		strings.NewReader(`{"name":"evil"}`))
	req.Header.Set("Origin", "https://evil.example.com")
	req.Header.Set("Content-Type", "application/json")
	res, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin POST = %d, want 403", res.StatusCode)
	}
}

func TestAPILogoutEndsTheSession(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = e.do(t, "DELETE", "/session", nil).Body.Close()
	res := e.do(t, "GET", "/overview", nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("after logout GET /overview = %d, want 401", res.StatusCode)
	}
	_ = res.Body.Close()
}

// Creating a bucket is not a request for a credential.
func TestAPICreateBucketMintsNoKeys(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "POST", "/buckets", map[string]any{
		"name": "photos", "appendOnly": true, "maxSize": "50GB", "retain": "30d",
	}))

	type detail struct {
		Name       string        `json:"name"`
		AppendOnly bool          `json:"appendOnly"`
		MaxSize    int64         `json:"maxSize"`
		RetainSecs int64         `json:"retainSecs"`
		Keys       []interface{} `json:"keys"`
	}
	d := decode[detail](t, e.do(t, "GET", "/buckets/photos", nil))
	if len(d.Keys) != 0 {
		t.Errorf("new bucket has %d keys, want none", len(d.Keys))
	}
	if !d.AppendOnly || d.MaxSize != 50_000_000_000 || d.RetainSecs != 30*24*3600 {
		t.Errorf("settings did not stick: %+v", d)
	}
}

func TestAPICreateBucketRejectsDuplicate(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "POST", "/buckets", map[string]any{"name": "photos"}))
	res := e.do(t, "POST", "/buckets", map[string]any{"name": "photos"})
	if res.StatusCode != http.StatusConflict {
		t.Errorf("duplicate create = %d, want 409", res.StatusCode)
	}
	code, _ := failure(t, res)
	if code != codeConflict {
		t.Errorf("code = %s", code)
	}
}

type mintedKey struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	Role      string `json:"role"`
	RoleLabel string `json:"roleLabel"`
}

func TestAPIKeyLifecycle(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "POST", "/buckets", map[string]any{"name": "photos"}))

	// Every role the dashboard offers must round-trip.
	for _, role := range []string{"rw", "append", "ro"} {
		k := decode[mintedKey](t, e.do(t, "POST", "/buckets/photos/keys",
			map[string]string{"role": role, "label": role + " key"}))
		if k.Role != role || k.Secret == "" || !strings.HasPrefix(k.ID, "NANO") {
			t.Fatalf("minted %+v", k)
		}

		// The secret is derived, so revealing it later returns the same value.
		again := decode[mintedKey](t, e.do(t, "POST", "/buckets/photos/keys/"+k.ID+"/reveal", nil))
		if again.Secret != k.Secret {
			t.Errorf("revealed secret differs from the minted one")
		}

		// ...and revoking it removes it.
		_ = decode[map[string]any](t, e.do(t, "DELETE", "/buckets/photos/keys/"+k.ID, nil))
		res := e.do(t, "POST", "/buckets/photos/keys/"+k.ID+"/reveal", nil)
		if res.StatusCode != http.StatusNotFound {
			t.Errorf("revealing a revoked key = %d, want 404", res.StatusCode)
		}
		_ = res.Body.Close()
	}
}

func TestAPIRejectsUnknownRole(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "POST", "/buckets", map[string]any{"name": "photos"}))
	res := e.do(t, "POST", "/buckets/photos/keys", map[string]string{"role": "godmode"})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	_, msg := failure(t, res)
	if !strings.Contains(msg, "rw") {
		t.Errorf("message did not name the valid roles: %q", msg)
	}
}

// A key from one bucket must not resolve through another bucket's endpoints.
func TestAPIKeyRevealIsScopedToItsBucket(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	for _, name := range []string{"photos", "backups"} {
		_ = decode[map[string]any](t, e.do(t, "POST", "/buckets", map[string]any{"name": name}))
	}
	k := decode[mintedKey](t, e.do(t, "POST", "/buckets/backups/keys", map[string]string{"role": "rw"}))

	res := e.do(t, "POST", "/buckets/photos/keys/"+k.ID+"/reveal", nil)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("cross-bucket reveal = %d, want 404", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPISettingsSaveTogglesMetricsLive(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)

	res, err := e.client.Get(e.srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode == http.StatusOK {
		t.Fatal("/metrics served before it was enabled")
	}

	_ = decode[map[string]any](t, e.do(t, "PUT", "/settings", map[string]any{
		"section": "runtime", "metrics": true, "logLevel": "warn", "region": "earth-1",
	}))

	res, err = e.client.Get(e.srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("/metrics after enabling = %d", res.StatusCode)
	}
	if got := e.registry.Settings(); !got.Metrics || got.LogLevel != "warn" {
		t.Errorf("stored settings = %+v", got)
	}
}

// A disabled control is a hint to a browser, not a promise to a server.
func TestAPISettingsIgnoresLockedField(t *testing.T) {
	e := newAPIEnv(t, func(c *Config) { c.Locks = map[string]string{"region": "--region"} })
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "PUT", "/settings", map[string]any{
		"section": "runtime", "logLevel": "info", "region": "hijacked",
	}))
	if got := e.registry.Settings().Region; got == "hijacked" {
		t.Errorf("locked region was overwritten: %q", got)
	}
}

// Saving one panel must not blank the fields of another that simply was not on
// the form.
func TestAPISettingsSectionsAreIndependent(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "PUT", "/settings", map[string]any{
		"section": "runtime", "metrics": true, "logLevel": "info", "region": "earth-1",
	}))
	_ = decode[map[string]any](t, e.do(t, "PUT", "/settings", map[string]any{
		"section": "proxy", "ipHeaders": "CF-Connecting-IP", "ipPriority": "rightmost",
	}))
	got := e.registry.Settings()
	if !got.Metrics {
		t.Error("saving the proxy panel cleared metrics")
	}
	if got.IPHeaders != "CF-Connecting-IP" {
		t.Errorf("ipHeaders = %q", got.IPHeaders)
	}
}

func TestAPISettingsRejectsBadLogLevel(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	res := e.do(t, "PUT", "/settings", map[string]any{
		"section": "runtime", "logLevel": "chatty", "region": "earth-1",
	})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPISettingsReportsConnectionAndNetwork(t *testing.T) {
	e := newAPIEnv(t, func(c *Config) {
		c.Network = NetworkInfo{Listen: ":9000", TLS: "None — plain HTTP"}
	})
	e.login(t)
	type payload struct {
		Network    NetworkInfo `json:"network"`
		Connection connInfo    `json:"connection"`
	}
	got := decode[payload](t, e.do(t, "GET", "/settings", nil))
	if got.Network.Listen != ":9000" {
		t.Errorf("network = %+v", got.Network)
	}
	if got.Connection.Client == "" {
		t.Error("connection panel reported no client address")
	}
}

func TestAPILogs(t *testing.T) {
	buf := NewLogBuffer(50)
	e := newAPIEnv(t, func(c *Config) { c.Logs = buf })
	e.login(t)
	e.server.log = slog.New(buf.Handler(slog.NewTextHandler(io.Discard, nil)))
	e.server.log.Info("a distinctive log line", "bucket", "photos")

	type payload struct {
		Records []struct {
			Msg   string    `json:"msg"`
			Level string    `json:"level"`
			Attrs []LogAttr `json:"attrs"`
		} `json:"records"`
		Held int `json:"held"`
	}
	got := decode[payload](t, e.do(t, "GET", "/logs?level=info", nil))
	var found bool
	for _, r := range got.Records {
		if r.Msg == "a distinctive log line" {
			found = true
		}
	}
	if !found {
		t.Error("log line missing from the API")
	}

	filtered := decode[payload](t, e.do(t, "GET", "/logs?level=info&q=nothingmatches", nil))
	if len(filtered.Records) != 0 {
		t.Errorf("filter returned %d records, want none", len(filtered.Records))
	}
}

func TestAPILogsAbsentWithoutBuffer(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	res := e.do(t, "GET", "/logs", nil)
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("status = %d, want 404", res.StatusCode)
	}
	_ = res.Body.Close()
}

// seedObjects lays a few objects out in folders.
func seedObjects(t *testing.T, e *apiEnv, bucket string) {
	t.Helper()
	if _, err := e.registry.CreateBucket(bucket, false, 0, 0); err != nil {
		t.Fatal(err)
	}
	st := e.registry.Store(bucket)
	for key, body := range map[string]string{
		"notes.txt":        "hello from the top level",
		"2026/report.json": `{"ok":true}`,
		"2026/raw/a.bin":   "\x00\x01\x02binary\xff",
	} {
		ct := "text/plain"
		if strings.HasSuffix(key, ".json") {
			ct = "application/json"
		} else if strings.HasSuffix(key, ".bin") {
			ct = "application/octet-stream"
		}
		if _, err := st.Put(key, ct, strings.NewReader(body), nil); err != nil {
			t.Fatal(err)
		}
	}
}

type listing struct {
	Prefix  string `json:"prefix"`
	Entries []struct {
		Name     string `json:"name"`
		IsPrefix bool   `json:"isPrefix"`
		Key      string `json:"key"`
		Prefix   string `json:"prefix"`
	} `json:"entries"`
	Objects int `json:"objects"`
}

func TestAPIObjectBrowser(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	seedObjects(t, e, "photos")

	root := decode[listing](t, e.do(t, "GET", "/buckets/photos/objects", nil))
	names := map[string]bool{}
	for _, en := range root.Entries {
		names[en.Name] = true
	}
	if !names["2026/"] || !names["notes.txt"] {
		t.Errorf("root listing = %v", names)
	}
	if names["report.json"] {
		t.Error("a nested object leaked into the root listing")
	}

	sub := decode[listing](t, e.do(t, "GET", "/buckets/photos/objects?prefix=2026%2F", nil))
	names = map[string]bool{}
	for _, en := range sub.Entries {
		names[en.Name] = true
	}
	if !names["report.json"] || !names["raw/"] {
		t.Errorf("prefix listing = %v", names)
	}
}

func TestAPIObjectPreview(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	seedObjects(t, e, "photos")

	text := decode[objectView](t, e.do(t, "GET", "/buckets/photos/object?key=notes.txt", nil))
	if !strings.Contains(text.Text, "hello from the top level") {
		t.Errorf("text preview = %q", text.Text)
	}

	bin := decode[objectView](t, e.do(t, "GET", "/buckets/photos/object?key=2026%2Fraw%2Fa.bin", nil))
	if !strings.Contains(bin.Hex, "00000000") {
		t.Errorf("hex preview missing: %q", bin.Hex)
	}
}

func TestAPIObjectDownloadIsAttachment(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	seedObjects(t, e, "photos")

	res := e.do(t, "GET", "/buckets/photos/object/download?key=notes.txt", nil)
	defer func() { _ = res.Body.Close() }()
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("Content-Type = %q", ct)
	}
}

// An object is attacker-controlled bytes and the admin origin holds the session
// cookie, so stored HTML must never render inline there.
func TestAPIObjectRawRefusesInlineHTML(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	if _, err := e.registry.CreateBucket("docs", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	st := e.registry.Store("docs")
	if _, err := st.Put("evil.html", "text/html", strings.NewReader("<script>alert(1)</script>"), nil); err != nil {
		t.Fatal(err)
	}
	res := e.do(t, "GET", "/buckets/docs/object/raw?key=evil.html", nil)
	defer func() { _ = res.Body.Close() }()
	if ct := res.Header.Get("Content-Type"); strings.Contains(ct, "text/html") {
		t.Errorf("HTML served inline from the admin origin: %q", ct)
	}
	if cd := res.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") {
		t.Errorf("HTML was not forced to download: %q", cd)
	}
}

func TestAPIPasswordChangeSignsEveryoneOut(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	_ = decode[map[string]any](t, e.do(t, "POST", "/password",
		map[string]string{"password": "a-much-better-password", "confirm": "a-much-better-password"}))

	res := e.do(t, "GET", "/overview", nil)
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("session survived a password change: %d", res.StatusCode)
	}
	_ = res.Body.Close()

	// The new password works, the old one does not.
	res = e.do(t, "POST", "/session", map[string]string{"password": testAdminPassword})
	if res.StatusCode != http.StatusUnauthorized {
		t.Errorf("old password still works: %d", res.StatusCode)
	}
	_ = res.Body.Close()
	res = e.do(t, "POST", "/session", map[string]string{"password": "a-much-better-password"})
	if res.StatusCode != http.StatusOK {
		t.Errorf("new password rejected: %d", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPIPasswordChangeRefusedWhenPinned(t *testing.T) {
	e := newAPIEnv(t, func(c *Config) { c.Admin.Fixed = true })
	e.login(t)
	res := e.do(t, "POST", "/password", map[string]string{"password": "x", "confirm": "x"})
	if res.StatusCode != http.StatusConflict {
		t.Errorf("status = %d, want 409", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPIPasswordChangeRequiresMatchingConfirmation(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	res := e.do(t, "POST", "/password", map[string]string{"password": "one", "confirm": "two"})
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()
}

func TestAPIBucketDeletion(t *testing.T) {
	e := newAPIEnv(t, nil)
	e.login(t)
	seedObjects(t, e, "photos")

	// The name has to be typed, whatever else is set.
	res := e.do(t, "DELETE", "/buckets/photos?force=true", nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("delete without confirmation = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()
	if _, ok := e.registry.Bucket("photos"); !ok {
		t.Fatal("bucket was deleted without confirmation")
	}

	// A confirmation naming a different bucket is not a confirmation.
	res = e.do(t, "DELETE", "/buckets/photos?force=true&confirm=backups", nil)
	if res.StatusCode != http.StatusBadRequest {
		t.Errorf("delete with the wrong name = %d, want 400", res.StatusCode)
	}
	_ = res.Body.Close()

	// Without force, a bucket holding objects is refused rather than emptied.
	res = e.do(t, "DELETE", "/buckets/photos?confirm=photos", nil)
	if res.StatusCode != http.StatusConflict {
		t.Errorf("delete of a full bucket = %d, want 409", res.StatusCode)
	}
	_ = res.Body.Close()

	_ = decode[map[string]any](t, e.do(t, "DELETE", "/buckets/photos?force=true&confirm=photos", nil))
	if _, ok := e.registry.Bucket("photos"); ok {
		t.Error("bucket survived a forced delete")
	}
}

package server

import (
	"strings"
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

// newMetricsEnv is newEnv with the Prometheus endpoint turned on.
func newMetricsEnv(t *testing.T, appendOnly bool) *env {
	t.Helper()
	e := newEnv(t, appendOnly, 0)
	e.server.setLive(func(st *buckets.Settings) { st.Metrics = true })
	return e
}

func TestMetricsDisabledByDefault(t *testing.T) {
	e := newEnv(t, false, 0)
	resp, err := e.srv.Client().Get(e.url("/metrics"))
	if err != nil {
		t.Fatal(err)
	}
	// With the endpoint off, /metrics is an ordinary path: it reaches the S3
	// router and fails authentication rather than serving anything.
	body := readBody(t, resp)
	if resp.StatusCode == 200 || strings.Contains(body, "nanos3_requests_total") {
		t.Errorf("metrics served without --metrics: %d %s", resp.StatusCode, body)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	e := newMetricsEnv(t, false)
	wantStatus(t, e.put(t, "doc.txt", []byte("hello"), nil), 200)

	resp, err := e.srv.Client().Get(e.url("/metrics"))
	if err != nil {
		t.Fatal(err)
	}
	body := wantStatus(t, resp, 200)
	for _, want := range []string{
		"# TYPE nanos3_requests_total counter",
		`nanos3_requests_total{method="PUT"}`,
		`nanos3_store_objects{bucket="nanos3"} 1`,
		`nanos3_store_bytes{bucket="nanos3",state="live"} 5`,
		"nanos3_buckets 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestMetricsLabelsEveryBucket(t *testing.T) {
	e := newMetricsEnv(t, false)
	if _, err := e.registry.CreateBucket("second", false, 0, 0); err != nil {
		t.Fatal(err)
	}
	resp, err := e.srv.Client().Get(e.url("/metrics"))
	if err != nil {
		t.Fatal(err)
	}
	body := wantStatus(t, resp, 200)
	for _, want := range []string{`nanos3_store_objects{bucket="nanos3"}`, `nanos3_store_objects{bucket="second"}`, "nanos3_buckets 2"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics missing %q:\n%s", want, body)
		}
	}
}

func TestReadOnlyCredential(t *testing.T) {
	e := newEnv(t, false, 0)
	ro := e.roSigner
	wantStatus(t, e.put(t, "doc.txt", []byte("hello"), nil), 200)

	// The read-only key can GET, HEAD and list.
	resp := doSigned(t, e.srv.Client(), ro, "GET", e.url("/"+testBucket+"/doc.txt"), nil, nil, "")
	if body := wantStatus(t, resp, 200); body != "hello" {
		t.Errorf("body = %q", body)
	}
	resp = doSigned(t, e.srv.Client(), ro, "GET", e.url("/"+testBucket+"?list-type=2"), nil, nil, "")
	wantStatus(t, resp, 200)

	// ...but not PUT, DELETE or POST.
	resp = doSigned(t, e.srv.Client(), ro, "PUT", e.url("/"+testBucket+"/new.txt"), []byte("x"), nil, "")
	if body := wantStatus(t, resp, 403); !strings.Contains(body, "read-only") {
		t.Errorf("body = %s", body)
	}
	resp = doSigned(t, e.srv.Client(), ro, "DELETE", e.url("/"+testBucket+"/doc.txt"), nil, nil, "")
	wantStatus(t, resp, 403)
	if _, err := e.store.Stat("doc.txt"); err != nil {
		t.Error("object deleted by read-only credential")
	}

	// A wrong secret on a real read-only key still fails verification.
	bad := &testSigner{accessKey: ro.accessKey, secretKey: "wrong", region: "us-east-1"}
	resp = doSigned(t, e.srv.Client(), bad, "GET", e.url("/"+testBucket+"/doc.txt"), nil, nil, "")
	wantStatus(t, resp, 403)
}

func TestBlockedWritesCountedSeparately(t *testing.T) {
	e := newMetricsEnv(t, true)
	wantStatus(t, e.put(t, "locked", []byte("v1"), nil), 200)
	wantStatus(t, e.put(t, "locked", []byte("v2"), nil), 403)
	wantStatus(t, e.put(t, "locked", []byte("v3"), nil), 403)

	if got := e.server.metrics.immutableDenied.Load(); got != 2 {
		t.Errorf("immutableDenied = %d, want 2", got)
	}
	if got := e.server.metrics.authFail.Load(); got != 0 {
		t.Errorf("authFail = %d — append-only denials must not count as auth failures", got)
	}

	resp, err := e.srv.Client().Get(e.url("/metrics"))
	if err != nil {
		t.Fatal(err)
	}
	body := wantStatus(t, resp, 200)
	if !strings.Contains(body, `nanos3_blocked_writes_total{reason="immutable"} 2`) {
		t.Errorf("metrics missing blocked writes: %s", body)
	}
}

func TestAuthFailuresCounted(t *testing.T) {
	e := newEnv(t, false, 0)
	for range 3 {
		resp, err := e.srv.Client().Get(e.url("/" + testBucket + "?list-type=2"))
		if err != nil {
			t.Fatal(err)
		}
		readBody(t, resp)
	}
	if got := e.server.metrics.authFail.Load(); got != 3 {
		t.Errorf("authFail = %d, want 3", got)
	}
}

func TestLiveStatsReflectsTheStore(t *testing.T) {
	// The dashboard's live frames are built from the same aggregation the
	// tiles render from, so this covers both.
	e := newEnv(t, false, 0)
	wantStatus(t, e.put(t, "a.txt", []byte("hello"), nil), 200)
	wantStatus(t, e.put(t, "b.txt", []byte("world!"), nil), 200)

	live := e.server.liveStats()
	if live.Buckets != 1 {
		t.Errorf("Buckets = %d, want 1", live.Buckets)
	}
	if live.Objects != "2" {
		t.Errorf("Objects = %q, want 2", live.Objects)
	}
	if len(live.Rows) != 1 || live.Rows[0].Name != testBucket {
		t.Fatalf("Rows = %+v", live.Rows)
	}
	if live.Rows[0].Pct != -1 {
		t.Errorf("an uncapped bucket should report Pct -1, got %v", live.Rows[0].Pct)
	}
	if len(live.Hours) != 24 {
		t.Errorf("Hours has %d entries, want 24", len(live.Hours))
	}
}

func TestLiveStatsReportsQuotaUsage(t *testing.T) {
	e := newEnv(t, false, 1000)
	wantStatus(t, e.put(t, "a.txt", []byte(strings.Repeat("x", 900)), nil), 200)
	live := e.server.liveStats()
	if len(live.Rows) != 1 {
		t.Fatalf("Rows = %+v", live.Rows)
	}
	if live.Rows[0].Pct < 89 || live.Rows[0].Pct > 91 {
		t.Errorf("Pct = %v, want about 90", live.Rows[0].Pct)
	}
	if live.Rows[0].Class != "crit" {
		t.Errorf("Class = %q, want crit at 90%% full", live.Rows[0].Class)
	}
}

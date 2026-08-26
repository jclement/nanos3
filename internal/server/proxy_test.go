package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

// serverWithProxy builds a bare server with the given forwarding settings.
func serverWithProxy(t *testing.T, headers, priority string) *Server {
	t.Helper()
	reg, err := buckets.Open(t.TempDir(), buckets.Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	set := buckets.DefaultSettings()
	set.IPHeaders, set.IPPriority = headers, priority
	return New(Config{Registry: reg, Settings: set,
		Admin: AdminConfig{Password: testAdminPassword}},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func requestFrom(peer string, headers map[string]string) *http.Request {
	r := httptest.NewRequest("GET", "/admin", nil)
	r.RemoteAddr = peer
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

// With no header configured nothing is believed: anyone who can reach the port
// can set one, and the value gates admin password rate limiting.
func TestClientIPIgnoresHeadersWhenNoneConfigured(t *testing.T) {
	s := serverWithProxy(t, "", "")
	r := requestFrom("203.0.113.9:5555", map[string]string{
		"X-Forwarded-For":  "1.2.3.4",
		"CF-Connecting-IP": "5.6.7.8",
	})
	if got := s.clientAddrString(r); got != "203.0.113.9" {
		t.Errorf("clientAddr = %q, want the peer address", got)
	}
}

// The case that motivated this: a cloudflared sidecar sets CF-Connecting-IP,
// which an X-Forwarded-For-only implementation would silently ignore.
func TestClientIPReadsCloudflareHeader(t *testing.T) {
	s := serverWithProxy(t, "CF-Connecting-IP", "")
	r := requestFrom("127.0.0.1:5555", map[string]string{
		"CF-Connecting-IP": "2604:3d09:148c:8b00:f010:7992:5fa7:2544",
	})
	ip, header := s.clientIPFrom(r)
	if ip.String() != "2604:3d09:148c:8b00:f010:7992:5fa7:2544" {
		t.Errorf("clientIP = %v", ip)
	}
	if header != "Cf-Connecting-Ip" {
		t.Errorf("detected header = %q", header)
	}
}

// Headers are consulted in the configured order.
func TestClientIPPrefersEarlierHeader(t *testing.T) {
	s := serverWithProxy(t, "CF-Connecting-IP,X-Forwarded-For", "")
	r := requestFrom("127.0.0.1:5555", map[string]string{
		"CF-Connecting-IP": "5.6.7.8",
		"X-Forwarded-For":  "1.2.3.4",
	})
	if got := s.clientAddrString(r); got != "5.6.7.8" {
		t.Errorf("clientAddr = %q, want the first configured header", got)
	}

	// ...and falls through when the preferred header is absent.
	r = requestFrom("127.0.0.1:5555", map[string]string{"X-Forwarded-For": "1.2.3.4"})
	if got := s.clientAddrString(r); got != "1.2.3.4" {
		t.Errorf("fallthrough clientAddr = %q", got)
	}
}

// A client can prepend anything it likes to X-Forwarded-For.
func TestClientIPPriorityRightmostVsLeftmost(t *testing.T) {
	hdr := map[string]string{"X-Forwarded-For": "1.1.1.1, 198.51.100.7"}

	right := serverWithProxy(t, "X-Forwarded-For", "rightmost")
	if got := right.clientAddrString(requestFrom("127.0.0.1:5555", hdr)); got != "198.51.100.7" {
		t.Errorf("rightmost = %q", got)
	}

	left := serverWithProxy(t, "X-Forwarded-For", "leftmost")
	if got := left.clientAddrString(requestFrom("127.0.0.1:5555", hdr)); got != "1.1.1.1" {
		t.Errorf("leftmost = %q", got)
	}
}

func TestClientIPFallsBackWhenHeaderAbsent(t *testing.T) {
	s := serverWithProxy(t, "CF-Connecting-IP", "")
	r := requestFrom("127.0.0.1:5555", nil)
	if got := s.clientAddrString(r); got != "127.0.0.1" {
		t.Errorf("clientAddr = %q", got)
	}
}

// Behind a TLS-terminating sidecar the session cookie still has to be Secure.
func TestRequestIsTLSFollowsForwardedProto(t *testing.T) {
	s := serverWithProxy(t, "CF-Connecting-IP", "")
	if !s.requestIsTLS(requestFrom("127.0.0.1:5555", map[string]string{"X-Forwarded-Proto": "https"})) {
		t.Error("forwarded https not recognised")
	}
	if s.requestIsTLS(requestFrom("127.0.0.1:5555", map[string]string{"X-Forwarded-Proto": "http"})) {
		t.Error("forwarded http reported as TLS")
	}
	// Cloudflare states the visitor's scheme differently.
	if !s.requestIsTLS(requestFrom("127.0.0.1:5555", map[string]string{"Cf-Visitor": `{"scheme":"https"}`})) {
		t.Error("Cf-Visitor https not recognised")
	}
}

func TestParseProxyConfig(t *testing.T) {
	p := parseProxyConfig("cf-connecting-ip, x-forwarded-for", "leftmost")
	if p.priority != IPLeftmost {
		t.Errorf("priority = %q", p.priority)
	}
	// Header names are canonicalised so Header.Get finds them.
	if len(p.headers) != 2 || p.headers[0] != "Cf-Connecting-Ip" {
		t.Errorf("headers = %v", p.headers)
	}
	if !p.enabled() {
		t.Error("expected enabled")
	}
	if parseProxyConfig("", "").enabled() {
		t.Error("empty header spec must leave forwarding off")
	}
}

// Saving the proxy settings rewrites the forwarding config while every other
// request is reading it to decide whose address to believe. That made it a data
// race until the config was swapped through an atomic pointer, so this exercises
// both sides at once under -race.
func TestProxyConfigSwapIsRaceFree(t *testing.T) {
	s := serverWithProxy(t, "X-Forwarded-For", "")

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Readers: the hot path, both of the things that consult the config.
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := requestFrom("127.0.0.1:5555", map[string]string{
				"X-Forwarded-For":   "198.51.100.7",
				"X-Forwarded-Proto": "https",
			})
			for {
				select {
				case <-stop:
					return
				default:
					_ = s.clientAddrString(r)
					_ = s.requestIsTLS(r)
				}
			}
		}()
	}

	// Writer: an admin saving the panel, flipping the config back and forth.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if i%2 == 0 {
				s.proxies.Store(parseProxyConfig("CF-Connecting-IP", "leftmost"))
			} else {
				s.proxies.Store(parseProxyConfig("X-Forwarded-For", "rightmost"))
			}
		}
		close(stop)
	}()

	wg.Wait()
}

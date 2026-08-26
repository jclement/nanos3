package server

import (
	"net"
	"net/http"
	"strings"
)

// IPPriority says which address to take from a header that carries a list.
type IPPriority string

const (
	// IPRightmost takes the last address in the list. A proxy appends rather
	// than replaces, so the right-most entry is the one the nearest hop
	// actually observed — everything left of it is client-supplied text.
	IPRightmost IPPriority = "rightmost"
	// IPLeftmost takes the first address, which is the original client when
	// every hop in front is trusted to append honestly.
	IPLeftmost IPPriority = "leftmost"
)

// DefaultIPHeaderSuggestions are the headers worth offering in the UI. They
// are only suggestions: the operator names the ones their proxy actually sets.
var DefaultIPHeaderSuggestions = []string{"CF-Connecting-IP", "X-Forwarded-For", "Fly-Client-IP", "X-Real-IP"}

// proxyConfig is the parsed forwarding configuration: naming a header turns on
// "trust the proxy" mode.
//
// It is off unless a header is named, and turning it on is a real commitment.
// Any client that can open a connection can set these headers, and nanos3 uses
// the resulting address to rate-limit admin password attempts — so a listener
// that is reachable directly, with this enabled, hands an attacker unlimited
// guesses by varying a header. The rule is the one every reverse-proxy setup
// already relies on: reachable only through the proxy.
type proxyConfig struct {
	headers  []string // in the order they are consulted
	priority IPPriority
}

// parseProxyConfig builds the runtime forwarding configuration.
func parseProxyConfig(headerSpec, prioritySpec string) *proxyConfig {
	p := &proxyConfig{priority: IPRightmost}
	if strings.EqualFold(strings.TrimSpace(prioritySpec), string(IPLeftmost)) {
		p.priority = IPLeftmost
	}
	for _, h := range strings.Split(headerSpec, ",") {
		if h = strings.TrimSpace(h); h != "" {
			p.headers = append(p.headers, http.CanonicalHeaderKey(h))
		}
	}
	return p
}

// enabled reports whether any forwarding header is configured at all.
func (p *proxyConfig) enabled() bool { return p != nil && len(p.headers) > 0 }

// peerIP is the address the connection actually came from.
func peerIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

// pickFromHeader extracts an address from one header value according to the
// configured priority. A single-valued header — which is what Cloudflare and
// Tailscale both send — reads the same either way.
func (p *proxyConfig) pickFromHeader(value string) net.IP {
	parts := strings.Split(value, ",")
	if p.priority == IPLeftmost {
		for _, part := range parts {
			if ip := net.ParseIP(strings.TrimSpace(part)); ip != nil {
				return ip
			}
		}
		return nil
	}
	for i := len(parts) - 1; i >= 0; i-- {
		if ip := net.ParseIP(strings.TrimSpace(parts[i])); ip != nil {
			return ip
		}
	}
	return nil
}

// clientIPFrom resolves the address to attribute a request to, and names the
// header it came from so the dashboard can show its work.
func (s *Server) clientIPFrom(r *http.Request) (ip net.IP, header string) {
	peer := peerIP(r)
	// Load once: a settings save concurrent with this request must not change
	// the header list halfway through deciding which one to believe.
	p := s.proxy()
	if !p.enabled() {
		return peer, ""
	}
	for _, name := range p.headers {
		v := r.Header.Get(name)
		if v == "" {
			continue
		}
		if got := p.pickFromHeader(v); got != nil {
			return got, name
		}
	}
	return peer, ""
}

// clientIP is the address to attribute a request to.
func (s *Server) clientIP(r *http.Request) net.IP {
	ip, _ := s.clientIPFrom(r)
	return ip
}

// clientAddrString renders the attributed client address for logs and for the
// rate limiter's bucket key.
func (s *Server) clientAddrString(r *http.Request) string {
	if ip := s.clientIP(r); ip != nil {
		return ip.String()
	}
	return r.RemoteAddr
}

// requestIsTLS reports whether the browser's connection is encrypted, which is
// not the same question as whether nanos3's own listener is: a proxy that
// terminates TLS forwards plaintext and says so in X-Forwarded-Proto.
//
// Getting this wrong drops the Secure attribute from the admin session cookie
// on a deployment that is HTTPS from the browser's point of view.
func (s *Server) requestIsTLS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !s.proxy().enabled() {
		return false
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		// A proxy chain may append, so the first entry is the scheme the
		// browser used.
		return strings.EqualFold(strings.TrimSpace(strings.Split(proto, ",")[0]), "https")
	}
	// Cloudflare states the visitor's scheme here instead.
	if v := r.Header.Get("Cf-Visitor"); strings.Contains(v, `"https"`) {
		return true
	}
	return false
}

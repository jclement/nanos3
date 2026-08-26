package server

import (
	"net/http"

	"github.com/jclement/nanos3/internal/buckets"
)

// connInfo is what nanos3 sees of the browser asking for this page. It exists
// because proxy-header configuration is otherwise pure guesswork: the operator
// has to know which header their proxy sets and what address it arrives from,
// and the only component that can answer both is this one.
type connInfo struct {
	Peer           string
	Client         string
	DetectedHeader string
	Scheme         string
	CookieSecure   bool
	Host           string
	Headers        []LogAttr
	Suggest        string
	SuggestValue   string
}

// connInfoFor describes the current request.
func (s *Server) connInfoFor(r *http.Request) connInfo {
	peer := peerIP(r)
	peerStr := r.RemoteAddr
	if peer != nil {
		peerStr = peer.String()
	}
	_, viaHeader := s.clientIPFrom(r)
	ci := connInfo{
		Peer:           peerStr,
		Client:         s.clientAddrString(r),
		DetectedHeader: viaHeader,
		CookieSecure:   s.requestIsTLS(r),
		Host:           r.Host,
	}
	ci.Scheme = "http"
	if ci.CookieSecure {
		ci.Scheme = "https"
	}

	// Show every candidate header that actually arrived, so the operator can
	// see what their proxy sets even when nanos3 is not reading it yet.
	var present []string
	for _, h := range candidateIPHeaders {
		if v := r.Header.Get(h); v != "" {
			ci.Headers = append(ci.Headers, LogAttr{Key: http.CanonicalHeaderKey(h), Value: v})
			present = append(present, http.CanonicalHeaderKey(h))
		}
	}
	for _, h := range []string{"X-Forwarded-Proto", "X-Forwarded-Host", "Cf-Visitor", "Cf-Ray"} {
		if v := r.Header.Get(h); v != "" {
			ci.Headers = append(ci.Headers, LogAttr{Key: http.CanonicalHeaderKey(h), Value: v})
		}
	}

	switch {
	case viaHeader != "":
		ci.Suggest = "Your address was read from " + viaHeader + ". If that is not your real IP, change the header order."
	case !s.proxy().enabled() && len(present) > 0:
		// The interesting case: something in front is forwarding, but nanos3
		// has not been told to read any of it.
		ci.Suggest = "Forwarding headers are arriving but none is configured, so every client shares one rate-limit bucket and the address above is the proxy's. Add one of the headers below."
		ci.SuggestValue = present[0]
	case s.proxy().enabled() && len(present) == 0:
		ci.Suggest = "Headers are configured but none of them arrived on this request."
	default:
		ci.Suggest = "No forwarding headers seen — this looks like a direct connection."
	}
	return ci
}

// candidateIPHeaders are the headers the diagnostics panel looks for. It is a
// superset of what is configured, so the panel can point out a header the
// operator has not enabled yet.
var candidateIPHeaders = []string{
	"CF-Connecting-IP", "X-Forwarded-For", "Fly-Client-IP", "X-Real-IP",
	"True-Client-IP", "Forwarded",
}

// applySettings puts the live-changeable parts of a saved settings block into
// effect. Listen address and TLS are deliberately absent: the listener is
// already bound, and the page says so rather than silently doing nothing.
func (s *Server) applySettings(next buckets.Settings) {
	s.setLive(func(st *buckets.Settings) {
		st.Metrics = next.Metrics
		st.Region = next.Region
		st.LogLevel = next.LogLevel
		st.IPHeaders = next.IPHeaders
		st.IPPriority = next.IPPriority
	})
	s.proxies.Store(parseProxyConfig(next.IPHeaders, next.IPPriority))
	if s.cfg.LogLevel != nil {
		if lvl, ok := ParseLogLevel(next.LogLevel); ok {
			s.cfg.LogLevel.Set(lvl)
		}
	}
}

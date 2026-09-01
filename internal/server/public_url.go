package server

import (
	"net/http"
	"strings"
)

// publicBase is the base URL clients should use to reach this instance: the
// configured public host when set, otherwise whatever this request reveals.
func (s *Server) publicBase(r *http.Request) string {
	if v := strings.TrimSpace(s.live().PublicHost); v != "" {
		if !strings.Contains(v, "://") {
			v = s.requestScheme(r) + "://" + v
		}
		return strings.TrimRight(v, "/")
	}
	return s.detectedBase(r)
}

// detectedBase derives the base URL from the request alone. Behind a proxy the
// externally visible name arrives in X-Forwarded-Host, which is only consulted
// when the operator has said a proxy is in front.
func (s *Server) detectedBase(r *http.Request) string {
	host := r.Host
	if s.proxy().enabled() {
		if h := r.Header.Get("X-Forwarded-Host"); h != "" {
			host = strings.TrimSpace(strings.Split(h, ",")[0])
		}
	}
	return s.requestScheme(r) + "://" + host
}

// requestScheme is the scheme the browser used, which behind a TLS-terminating
// proxy is not the scheme this process is speaking.
func (s *Server) requestScheme(r *http.Request) string {
	if s.requestIsTLS(r) {
		return "https"
	}
	return "http"
}

// connectCommand is a copy-pasteable rclone invocation against this instance,
// using the public base URL rather than the raw request: behind a proxy the
// request is plaintext and would otherwise advertise an http:// endpoint for a
// deployment that is HTTPS everywhere it matters.
func (s *Server) connectCommand(r *http.Request, bucket string) string {
	return strings.Join([]string{
		"rclone lsf :s3:" + bucket + " \\",
		"  --s3-provider Other \\",
		"  --s3-endpoint " + s.publicBase(r) + " \\",
		"  --s3-region " + s.region() + " \\",
		"  --s3-access-key-id <access key> \\",
		"  --s3-secret-access-key <secret> \\",
		"  --s3-force-path-style",
	}, "\n")
}

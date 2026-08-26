package server

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// The dashboard is a single-page app mounted at /admin. Everything under that
// prefix that is not a real file resolves to index.html, so a deep link like
// /admin/b/photos/objects survives a reload — the router in the browser reads
// the path, not the server.

// serveSPA handles /admin and everything beneath it.
func (s *Server) serveSPA(w http.ResponseWriter, r *http.Request) {
	ui := s.cfg.UI
	if ui == nil {
		s.spaMissing(w)
		return
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/admin"), "/")

	// Hashed assets are immutable; the entry document never is.
	if rel != "" && rel != "index.html" {
		if f, err := ui.Open(rel); err == nil {
			defer func() { _ = f.Close() }()
			if st, err := f.Stat(); err == nil && !st.IsDir() {
				if strings.HasPrefix(rel, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				w.Header().Set("X-Content-Type-Options", "nosniff")
				if rs, ok := f.(io.ReadSeeker); ok {
					http.ServeContent(w, r, path.Base(rel), st.ModTime(), rs)
					return
				}
				_, _ = io.Copy(w, f)
				return
			}
		}
	}
	s.spaIndex(w, r, ui)
}

// spaIndex writes the entry document. It must never be cached: it names the
// hashed bundle, so a stale copy pins the browser to a deleted asset.
func (s *Server) spaIndex(w http.ResponseWriter, r *http.Request, ui fs.FS) {
	data, err := fs.ReadFile(ui, "index.html")
	if err != nil {
		s.spaMissing(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	// The bundle is self-contained: no CDN, no inline styles beyond what the
	// build emits, and the only inline script is the pre-paint theme setter,
	// which is why 'unsafe-inline' is allowed for scripts but nothing else is.
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; "+
			"form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

// spaMissing explains the one failure mode a developer will actually hit:
// running the Go binary from a checkout where the frontend was never built.
func (s *Server) spaMissing(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8">
<title>nanos3 — dashboard not built</title>
<body style="font:14px/1.6 system-ui;max-width:34rem;margin:12vh auto;padding:0 1rem">
<h1 style="font-size:1.1rem">The dashboard bundle is missing</h1>
<p>This binary was built without the web assets. Build them and rebuild:</p>
<pre style="background:#f1f5f9;padding:1rem;border-radius:8px">mise run build</pre>
<p>For development with hot reload, use <code>mise run dev</code> instead and
open the Vite URL it prints.</p>
</body>`)
}

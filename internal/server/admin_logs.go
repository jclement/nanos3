package server

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// contentDisposition builds an attachment header for a name the browser may
// not be able to spell in Latin-1. Per RFC 6266 the plain filename carries an
// ASCII-folded version for old clients and filename* carries the real one.
func contentDisposition(name string) string {
	name = strings.ReplaceAll(name, `"`, "")
	ascii := strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return '_'
		}
		return r
	}, name)
	return fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii, url.PathEscape(name))
}

// logsFilter reads the level and search terms out of the query string.
func logsFilter(r *http.Request) (level string, query string, f LogFilter) {
	level = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("level")))
	min, ok := ParseLogLevel(level)
	if !ok {
		level, min = "info", slog.LevelInfo
	}
	query = strings.TrimSpace(r.URL.Query().Get("q"))
	return level, query, LogFilter{MinLevel: min, Contains: query}
}

// adminLogDownload writes the filtered log as plain text, so an operator can
// hand a slice of it to someone else without screenshotting a table.
func (s *Server) adminLogDownload(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Logs == nil {
		http.NotFound(w, r)
		return
	}
	_, _, f := logsFilter(r)
	name := fmt.Sprintf("nanos3-%s.log", time.Now().Format("20060102-150405"))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", contentDisposition(name))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	for _, rec := range s.cfg.Logs.Records(f) {
		var b strings.Builder
		fmt.Fprintf(&b, "%s %-5s %s", rec.Time.Format(time.RFC3339), rec.Level.String(), rec.Msg)
		for _, a := range rec.Attrs {
			fmt.Fprintf(&b, " %s=%s", a.Key, a.Value)
		}
		b.WriteString("\n")
		if _, err := w.Write([]byte(b.String())); err != nil {
			return
		}
	}
}

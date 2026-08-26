package server

import (
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jclement/nanos3/internal/store"
)

const (
	// objectsPerPrefix caps how many entries one folder view renders. A prefix
	// with more than this is reported as truncated rather than turned into a
	// megabyte of HTML.
	objectsPerPrefix = 500
	// previewMaxBytes is how much of an object the viewer will read. Previews
	// are a convenience, not a file manager; anything larger is a download.
	previewMaxBytes = 256 << 10
	// hexPreviewBytes is how much of a binary object gets a hex dump.
	hexPreviewBytes = 1 << 10
)

// inlineImageTypes are the only content types served inline from the admin
// origin. Anything else — HTML above all — is forced to download, because an
// object is attacker-controlled bytes and the admin origin holds the session
// cookie. This list is deliberately closed rather than a "not HTML" check.
var inlineImageTypes = map[string]bool{
	"image/png":                true,
	"image/jpeg":               true,
	"image/gif":                true,
	"image/webp":               true,
	"image/avif":               true,
	"image/bmp":                true,
	"image/x-icon":             true,
	"image/vnd.microsoft.icon": true,
}

// textualTypes are content types rendered as text in the preview pane. The
// bytes are escaped by html/template on the way out, so this only decides
// what is worth showing, never how safely.
func textualType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
	if strings.HasPrefix(ct, "text/") {
		return true
	}
	switch ct {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml",
		"application/javascript", "application/x-ndjson", "application/toml",
		"application/x-sh", "application/sql", "image/svg+xml":
		return true
	}
	return strings.HasSuffix(ct, "+json") || strings.HasSuffix(ct, "+xml")
}

// objectEntry is one row in the browser: either a folder or an object.
type objectEntry struct {
	Name     string // the last path segment, which is what the row shows
	Href     string // where clicking it goes
	IsPrefix bool
	Size     string
	Modified string
	Type     string
	Count    string // folders only: how many objects are under it
}

// objectCrumb is one step of the prefix breadcrumb.
type objectCrumb struct {
	Name string
	Href string
}

// objectView is the detail pane for a single object.
type objectView struct {
	Bucket      string
	Key         string
	Parent      string // prefix to go back to
	Size        string
	SizeBytes   int64
	Modified    string
	ETag        string
	ContentType string
	Checksums   []LogAttr // reused as a plain key/value pair list
	Headers     []LogAttr

	// Exactly one of these is set.
	Text     string
	Image    bool
	Hex      string
	TooLarge bool

	Truncated bool // the text shown is only the head of the object
	RawURL    string
	DownURL   string
}

// objectsHref builds a link into the browser at a given prefix.
func objectsHref(bucket, prefix string) string {
	u := "/admin/b/" + url.PathEscape(bucket) + "/objects"
	if prefix != "" {
		u += "?prefix=" + url.QueryEscape(prefix)
	}
	return u
}

// crumbsFor turns "a/b/c/" into the chain of links back to the bucket root.
func crumbsFor(bucket, prefix string) []objectCrumb {
	crumbs := []objectCrumb{{Name: bucket, Href: objectsHref(bucket, "")}}
	if prefix == "" {
		return crumbs
	}
	var built string
	for _, seg := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		built += seg + "/"
		crumbs = append(crumbs, objectCrumb{Name: seg, Href: objectsHref(bucket, built)})
	}
	return crumbs
}

// groupByPrefix collapses a flat key listing into one level of folders and
// objects, the same way ListObjectsV2 does with delimiter="/". Folders carry
// the aggregate size and count of everything beneath them, which the flat
// listing already gives us for free.
func groupByPrefix(bucket, prefix string, metas []store.Meta) (entries []objectEntry, total int64, bytes int64, truncated bool) {
	type folder struct {
		count int64
		bytes int64
	}
	folders := map[string]*folder{}
	var order []string
	var objects []objectEntry

	for i := range metas {
		m := &metas[i]
		total++
		bytes += m.Size
		rest := strings.TrimPrefix(m.Key, prefix)
		if idx := strings.Index(rest, "/"); idx >= 0 {
			name := rest[:idx]
			f, seen := folders[name]
			if !seen {
				f = &folder{}
				folders[name] = f
				order = append(order, name)
			}
			f.count++
			f.bytes += m.Size
			continue
		}
		objects = append(objects, objectEntry{
			Name:     rest,
			Href:     "/admin/b/" + url.PathEscape(bucket) + "/object?key=" + url.QueryEscape(m.Key),
			Size:     humanBytes(m.Size),
			Modified: shortTime(m.ModTime),
			Type:     shortType(m.ContentType),
		})
	}

	sort.Strings(order)
	for _, name := range order {
		f := folders[name]
		entries = append(entries, objectEntry{
			Name:     name + "/",
			Href:     objectsHref(bucket, prefix+name+"/"),
			IsPrefix: true,
			Size:     humanBytes(f.bytes),
			Count:    plural(f.count, "object"),
		})
	}
	sort.Slice(objects, func(i, j int) bool { return objects[i].Name < objects[j].Name })
	entries = append(entries, objects...)
	if len(entries) > objectsPerPrefix {
		entries, truncated = entries[:objectsPerPrefix], true
	}
	return entries, total, bytes, truncated
}

// shortType trims the parameters off a content type for display.
func shortType(ct string) string {
	if ct == "" {
		return "—"
	}
	return strings.TrimSpace(strings.SplitN(ct, ";", 2)[0])
}

// shortTime renders a timestamp the way the rest of the dashboard does.
func shortTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// objectDetail gathers one object's metadata and a preview of its contents.
// Both the JSON API and the server-rendered page read from this, so a preview
// decision — what counts as text, how much of it to read — is made once.
func (b *bucketCtx) objectDetail(key string) (objectView, bool) {
	if key == "" {
		return objectView{}, false
	}
	meta, rc, err := b.st.Open(key)
	if err != nil {
		return objectView{}, false
	}
	defer func() { _ = rc.Close() }()

	esc := url.QueryEscape(key)
	v := objectView{
		Bucket:      b.name,
		Key:         key,
		Parent:      objectsHref(b.name, parentPrefix(key)),
		Size:        humanBytes(meta.Size),
		SizeBytes:   meta.Size,
		Modified:    shortTime(meta.ModTime),
		ETag:        meta.ETag,
		ContentType: shortType(meta.ContentType),
		RawURL:      "/admin/api/v1/buckets/" + url.PathEscape(b.name) + "/object/raw?key=" + esc,
		DownURL:     "/admin/api/v1/buckets/" + url.PathEscape(b.name) + "/object/download?key=" + esc,
	}
	for k, val := range meta.Checksums {
		v.Checksums = append(v.Checksums, LogAttr{Key: k, Value: val})
	}
	sort.Slice(v.Checksums, func(i, j int) bool { return v.Checksums[i].Key < v.Checksums[j].Key })
	for k, val := range meta.Headers {
		v.Headers = append(v.Headers, LogAttr{Key: k, Value: val})
	}
	sort.Slice(v.Headers, func(i, j int) bool { return v.Headers[i].Key < v.Headers[j].Key })

	switch {
	case inlineImageTypes[strings.ToLower(shortType(meta.ContentType))]:
		v.Image = true
	case meta.Size == 0:
		v.Text = ""
	default:
		head := make([]byte, min(int64(previewMaxBytes), meta.Size))
		n, _ := io.ReadFull(rc, head)
		head = head[:n]
		v.Truncated = int64(n) < meta.Size
		if textualType(meta.ContentType) || utf8.Valid(head) {
			v.Text = string(head)
		} else {
			v.Hex = hexDump(head, hexPreviewBytes)
		}
	}
	return v, true
}

// parentPrefix is the folder an object lives in.
func parentPrefix(key string) string {
	if idx := strings.LastIndex(key, "/"); idx >= 0 {
		return key[:idx+1]
	}
	return ""
}

// hexDump renders the classic offset/hex/ASCII view of the first limit bytes.
func hexDump(data []byte, limit int) string {
	if len(data) > limit {
		data = data[:limit]
	}
	return hex.Dump(data)
}

// adminObjectRaw serves an object's bytes inline, and only for the handful of
// image types that cannot carry script. Everything else becomes a download:
// the admin origin holds the session cookie, so rendering arbitrary stored
// bytes here would be a stored-XSS vector.
func (b *bucketCtx) adminObjectRaw(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	meta, rc, err := b.st.Open(key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = rc.Close() }()
	ct := strings.ToLower(shortType(meta.ContentType))
	if !inlineImageTypes[ct] {
		b.adminObjectDownload(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", meta.ModTime, rc)
}

// adminObjectDownload sends the object as an attachment. The content type is
// deliberately generic so nothing renders in the browser.
func (b *bucketCtx) adminObjectDownload(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	meta, rc, err := b.st.Open(key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = rc.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", contentDisposition(path.Base(key)))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", meta.ModTime, rc)
}

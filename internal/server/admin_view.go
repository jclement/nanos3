package server

import (
	"bytes"
	_ "embed"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jclement/nanos3/internal/buckets"
	"github.com/jclement/nanos3/internal/store"
)

// htmx 2.0.4, https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js (BSD-2-Clause).
// Vendored rather than linked so the admin UI stays inside the single binary
// and the page's Content-Security-Policy can forbid every external origin.
//
//go:embed htmx.min.js
var htmxJS []byte

// statTile is one headline number on the dashboard.
type statTile struct {
	Label string
	Value string
	Sub   string
	ID    string // element id, when the live stream updates this tile in place
}

// capacityView renders a bucket's usage against its quota as a meter.
type capacityView struct {
	Show   bool
	Pct    float64
	Class  string // ok / warn / crit
	Word   string
	Used   string
	Limit  string
	BarPct float64
}

// banner is the one-line result of the last action, shown above the page.
type banner struct {
	Kind string // "ok" or "error"
	Text string
}

// hourBar is one column of the 24-hour request sparkline, pre-projected into
// the SVG's coordinate space so the template does no arithmetic.
type hourBar struct {
	X, Y, H float64
	Count   int64
	Label   string
}

// sparkline geometry. 24 columns of 21px on a 27px pitch fills the viewBox
// exactly, and the baseline sits 4px above the bottom so a zero bar is still
// visible as a hairline.
const (
	sparkPitch  = 27.0
	sparkBase   = 88.0
	sparkHeight = 80.0
)

// sparkline projects hourly counts into bars, and reports the peak.
func sparkline(hours []int64) ([]hourBar, int64) {
	var peak int64
	for _, c := range hours {
		peak = max(peak, c)
	}
	now := time.Now()
	bars := make([]hourBar, 0, len(hours))
	for i, c := range hours {
		h := 1.0
		if peak > 0 && c > 0 {
			h = max(float64(c)/float64(peak)*sparkHeight, 2)
		}
		at := now.Add(-time.Duration(len(hours)-1-i) * time.Hour)
		bars = append(bars, hourBar{
			X: float64(i) * sparkPitch, Y: sparkBase - h, H: h, Count: c,
			Label: at.Format("15:00") + " · " + plural(c, "request"),
		})
	}
	return bars, peak
}

// adminChrome is what every admin page needs from the surrounding shell.
type adminChrome struct {
	Version string
	Title   string
	Nav     bool // show the header bar and sign-out link
	Live    bool // open the event stream and patch this page from it
	Tagline string
	Banner  *banner
}

type loginView struct {
	adminChrome
	Error       string
	BucketCount string
}

func (loginView) template() string { return "login" }

// loginView builds the sign-in page. The lede states the instance's scale but
// never a bucket name — this page is reachable by anyone.
func (s *Server) loginView(errMsg string) loginView {
	n := len(s.cfg.Registry.Names())
	count := plural(int64(n), "bucket")
	if n == 0 {
		count = "no buckets yet"
	}
	return loginView{
		adminChrome: adminChrome{Version: s.cfg.Version, Tagline: randomTagline()},
		Error:       errMsg,
		BucketCount: count,
	}
}
func (loginView) pushURL() string { return "/admin/login" }

// bucketRow is one line of the dashboard table.
type bucketRow struct {
	Name     string
	Objects  string
	Size     string
	Trash    string
	Keys     int
	Flags    []string
	Capacity capacityView
}

type dashboardView struct {
	adminChrome
	Tiles         []statTile
	Hours         []hourBar
	HourPeak      string
	MixPct        [4]float64
	MixCount      [4]string
	TrafficLine   string
	BucketNote    string
	Buckets       []bucketRow
	Defaults      settingsForm
	Empty         bool
	PasswordFixed bool
}

func (dashboardView) template() string { return "dashboard" }
func (dashboardView) pushURL() string  { return "/admin" }

// settingsForm carries the three storage settings in the spelling a person
// typed them, so editing and resubmitting is lossless.
type settingsForm struct {
	AppendOnly bool
	MaxSize    string
	Retain     string
}

type keyRow struct {
	ID       string
	Role     string
	RoleWord string
	Label    string
	Created  string
	LastUsed string
}

// freshKey is a credential whose secret is on screen right now — either just
// minted, or re-derived by an explicit reveal.
type freshKey struct {
	ID       string
	Secret   string
	RoleWord string
	Label    string
	Revealed bool // shown by request rather than freshly created
}

type bucketView struct {
	adminChrome
	Name     string
	Created  string
	Tiles    []statTile
	Capacity capacityView
	Settings settingsForm
	Keys     []keyRow
	Fresh    []freshKey
	Example  string
}

func (bucketView) template() string  { return "bucket" }
func (v bucketView) pushURL() string { return "/admin/b/" + v.Name }

// adminView is any page the admin UI can render. pushURL is the address the
// page lives at, so an htmx swap leaves the browser's location bar pointing
// somewhere a reload will reproduce.
type adminView interface {
	template() string
	pushURL() string
}

// renderAdmin writes a view as a whole document, or as just the swappable
// region when htmx asked for it.
func (s *Server) renderAdmin(w http.ResponseWriter, r *http.Request, v adminView) {
	name := v.template()
	if r.Header.Get("HX-Request") != "" {
		name += "Main"
		w.Header().Set("HX-Push-Url", v.pushURL())
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var buf bytes.Buffer
	if err := adminTemplate.ExecuteTemplate(&buf, name, v); err != nil {
		s.adminFail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}

func (s *Server) chrome(title string, b *banner, live bool) adminChrome {
	return adminChrome{
		Version: s.cfg.Version, Title: title, Nav: true, Live: live,
		Tagline: randomTagline(), Banner: b,
	}
}

// ---- dashboard ----

func (s *Server) adminDashboard(w http.ResponseWriter, r *http.Request, b *banner) {
	list := s.cfg.Registry.List()
	snaps := s.snapshots()
	byName := make(map[string]storeSnapshot, len(snaps))
	for _, sn := range snaps {
		byName[sn.bucket] = sn
	}
	total, uploads := aggregate(snaps)

	rows := make([]bucketRow, 0, len(list))
	for _, bk := range list {
		sn, ok := byName[bk.Name]
		if !ok {
			continue
		}
		rows = append(rows, bucketRow{
			Name:     bk.Name,
			Objects:  humanCount(sn.stats.LiveObjects),
			Size:     humanBytes(sn.stats.LiveBytes),
			Trash:    humanBytes(sn.stats.TrashBytes),
			Keys:     len(bk.Keys),
			Flags:    bucketFlags(bk),
			Capacity: capacityFor(sn.stats),
		})
	}

	hourly := s.metrics.hourly(time.Now())
	hours, peak := sparkline(hourly[:])
	mix := [4]int64{
		s.metrics.status2xx.Load(), s.metrics.status3xx.Load(),
		s.metrics.status4xx.Load(), s.metrics.status5xx.Load(),
	}
	uploadNote := ""
	if uploads > 0 {
		uploadNote = " · " + plural(int64(uploads), "upload") + " in flight"
	}

	defaults := s.cfg.Registry.Defaults()
	s.renderAdmin(w, r, dashboardView{
		adminChrome: s.chrome("overview", b, true),
		Tiles: []statTile{
			{ID: "stored", Label: "Stored", Value: humanBytes(total.LiveBytes), Sub: humanBytes(total.TrashBytes+total.MultipartBytes) + " trash & parts"},
			{ID: "objects", Label: "Objects", Value: humanCount(total.LiveObjects), Sub: plural(int64(len(rows)), "bucket") + uploadNote},
			{ID: "requests", Label: "Requests", Value: humanCount(s.metrics.total()), Sub: humanCount(s.metrics.authFail.Load()) + " auth failures"},
			{ID: "uptime", Label: "Uptime", Value: humanDuration(time.Since(s.start)), Sub: "nanos3 " + s.cfg.Version},
		},
		Hours:         hours,
		HourPeak:      humanCount(peak),
		MixPct:        mixPercent(mix),
		MixCount:      [4]string{humanCount(mix[0]), humanCount(mix[1]), humanCount(mix[2]), humanCount(mix[3])},
		TrafficLine:   trafficLine(s.metrics.bytesIn.Load(), s.metrics.bytesOut.Load(), s.metrics.immutableDenied.Load()+s.metrics.quotaDenied.Load()),
		BucketNote:    plural(int64(countKeys(list)), "key") + " across " + plural(int64(len(rows)), "bucket"),
		Buckets:       rows,
		Empty:         len(rows) == 0,
		PasswordFixed: s.cfg.Admin.Fixed,
		Defaults: settingsForm{
			AppendOnly: defaults.AppendOnly,
			MaxSize:    buckets.FormatSize(defaults.MaxSize),
			Retain:     buckets.FormatDuration(defaults.Retain),
		},
	})
}

// mixPercent turns response-class counts into bar widths. With no traffic yet
// the bar stays empty rather than showing a misleading full-width 2xx.
func mixPercent(mix [4]int64) [4]float64 {
	var total int64
	for _, n := range mix {
		total += n
	}
	if total == 0 {
		return [4]float64{}
	}
	var out [4]float64
	for i, n := range mix {
		out[i] = float64(n) / float64(total) * 100
	}
	return out
}

func trafficLine(in, out, blocked int64) string {
	line := humanBytes(in) + " received · " + humanBytes(out) + " sent"
	if blocked > 0 {
		line += " · " + humanCount(blocked) + " writes refused by policy"
	}
	return line
}

func countKeys(list []*buckets.Bucket) int {
	n := 0
	for _, b := range list {
		n += len(b.Keys)
	}
	return n
}

func bucketFlags(b *buckets.Bucket) []string {
	var out []string
	if b.AppendOnly {
		out = append(out, "append-only")
	}
	if b.RetainSecs > 0 {
		out = append(out, "retain "+buckets.FormatDuration(b.Retain()))
	}
	if b.MaxSize > 0 {
		out = append(out, "cap "+humanBytes(b.MaxSize))
	}
	return out
}

// capacityFor renders a bucket's quota as a meter, mirroring the /stats page.
func capacityFor(st store.Stats) capacityView {
	if st.MaxSize <= 0 {
		return capacityView{}
	}
	used := st.LiveBytes + st.TrashBytes + st.MultipartBytes
	pct := float64(used) / float64(st.MaxSize) * 100
	v := capacityView{Show: true, Pct: pct, Used: humanBytes(used), Limit: humanBytes(st.MaxSize)}
	v.BarPct = pct
	if v.BarPct > 100 {
		v.BarPct = 100
	}
	switch {
	case pct >= 90:
		v.Class, v.Word = "crit", "nearly full"
	case pct >= 75:
		v.Class, v.Word = "warn", "filling up"
	default:
		v.Class, v.Word = "ok", "healthy"
	}
	return v
}

// ---- bucket detail ----

// adminBucketMsg re-renders a bucket page with a result banner and no secrets.
func (s *Server) adminBucketMsg(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, msg *banner) {
	s.adminBucketPageWith(w, r, b, nil, false, msg)
}

// adminBucketPage renders a bucket page, optionally displaying the secrets for
// keys that were just minted. revealed distinguishes an explicit reveal of an
// existing key from a freshly created one, which the page words differently.
func (s *Server) adminBucketPage(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, fresh []buckets.NewKey, revealed bool) {
	s.adminBucketPageWith(w, r, b, fresh, revealed, nil)
}

func (s *Server) adminBucketPageWith(w http.ResponseWriter, r *http.Request, b *buckets.Bucket, fresh []buckets.NewKey, revealed bool, msg *banner) {
	if b == nil {
		http.NotFound(w, r)
		return
	}
	st := s.cfg.Registry.Store(b.Name)
	if st == nil {
		http.NotFound(w, r)
		return
	}
	stats := st.Stats()

	tiles := []statTile{
		{Label: "Objects", Value: humanCount(stats.LiveObjects), Sub: humanBytes(stats.LiveBytes) + " live"},
		{Label: "Trash", Value: humanBytes(stats.TrashBytes), Sub: plural(stats.TrashVersions, "version") + " awaiting purge"},
		{Label: "Multipart", Value: humanBytes(stats.MultipartBytes), Sub: plural(int64(st.UploadsInProgress()), "upload") + " in progress"},
		{Label: "Keys", Value: fmt.Sprintf("%d", len(b.Keys)), Sub: keySummary(b)},
	}

	keys := make([]keyRow, 0, len(b.Keys))
	for _, k := range b.Keys {
		row := keyRow{
			ID: k.ID, Role: string(k.Role), RoleWord: roleWord(k.Role), Label: k.Label,
			Created: k.Created.Format("2006-01-02"), LastUsed: "never",
		}
		if !k.LastUsed.IsZero() {
			// Use is recorded hourly, so anything inside that window is as
			// current as this page can know.
			if since := time.Since(k.LastUsed); since < time.Hour {
				row.LastUsed = "within the hour"
			} else {
				row.LastUsed = humanDuration(since) + " ago"
			}
		}
		keys = append(keys, row)
	}

	shown := make([]freshKey, 0, len(fresh))
	for _, k := range fresh {
		if k.ID == "" {
			continue
		}
		shown = append(shown, freshKey{
			ID: k.ID, Secret: k.Secret, RoleWord: roleWord(k.Role), Label: k.Label,
			Revealed: revealed,
		})
	}

	s.renderAdmin(w, r, bucketView{
		adminChrome: s.chrome(b.Name, msg, false),
		Name:        b.Name,
		Created:     b.Created.Format("2 Jan 2006"),
		Tiles:       tiles,
		Capacity:    capacityFor(stats),
		Settings: settingsForm{
			AppendOnly: b.AppendOnly,
			MaxSize:    buckets.FormatSize(b.MaxSize),
			Retain:     buckets.FormatDuration(b.Retain()),
		},
		Keys:    keys,
		Fresh:   shown,
		Example: exampleCommand(r, b.Name),
	})
}

func roleWord(r buckets.Role) string {
	if r == buckets.RoleRO {
		return "read-only"
	}
	return "read-write"
}

func keySummary(b *buckets.Bucket) string {
	var rw, ro int
	for _, k := range b.Keys {
		if k.Role == buckets.RoleRO {
			ro++
		} else {
			rw++
		}
	}
	return fmt.Sprintf("%d read-write, %d read-only", rw, ro)
}

// exampleCommand builds a copy-pasteable rclone invocation against this
// instance, using the host the admin actually reached it on.
func exampleCommand(r *http.Request, bucket string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	endpoint := scheme + "://" + r.Host
	return strings.Join([]string{
		"rclone lsf :s3:" + bucket + " \\",
		"  --s3-provider Other \\",
		"  --s3-endpoint " + endpoint + " \\",
		"  --s3-access-key-id <access key> \\",
		"  --s3-secret-access-key <secret> \\",
		"  --s3-force-path-style",
	}, "\n")
}

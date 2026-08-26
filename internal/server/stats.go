package server

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jclement/nanos3/internal/store"
)

// Request counters and store aggregation. Everything here feeds the admin
// dashboard and the optional /metrics endpoint; nanos3 has no unauthenticated
// status page.

// statsHistogramTTL bounds the one expensive read — a tree walk per bucket for
// the object-size histogram — so a dashboard left open cannot make the server
// do real work on every refresh.
const statsHistogramTTL = 5 * time.Minute

// metrics holds process-lifetime request counters, all atomic.
type metrics struct {
	byMethod  [5]atomic.Int64 // GET HEAD PUT POST DELETE
	other     atomic.Int64
	status2xx atomic.Int64
	status3xx atomic.Int64
	status4xx atomic.Int64
	status5xx atomic.Int64
	authFail  atomic.Int64
	// Writes the store refused by policy — working as configured, so they
	// are surfaced separately from auth failures.
	immutableDenied atomic.Int64
	quotaDenied     atomic.Int64
	bytesIn         atomic.Int64
	bytesOut        atomic.Int64

	// 24 hourly buckets keyed by absolute unix hour, so stale buckets from a
	// previous day are recognizable and rendered as zero.
	hourStamp [24]atomic.Int64
	hourCount [24]atomic.Int64
}

var methodNames = []string{"GET", "HEAD", "PUT", "POST", "DELETE"}

func (m *metrics) record(method string, status int, bytesIn, bytesOut int64) {
	idx := -1
	for i, name := range methodNames {
		if name == method {
			idx = i
			break
		}
	}
	if idx >= 0 {
		m.byMethod[idx].Add(1)
	} else {
		m.other.Add(1)
	}
	switch {
	case status >= 500:
		m.status5xx.Add(1)
	case status >= 400:
		m.status4xx.Add(1)
	case status >= 300:
		m.status3xx.Add(1)
	default:
		m.status2xx.Add(1)
	}
	if bytesIn > 0 {
		m.bytesIn.Add(bytesIn)
	}
	m.bytesOut.Add(bytesOut)

	hour := time.Now().Unix() / 3600
	slot := int(hour % 24)
	if m.hourStamp[slot].Load() != hour {
		m.hourStamp[slot].Store(hour)
		m.hourCount[slot].Store(0)
	}
	m.hourCount[slot].Add(1)
}

func (m *metrics) total() int64 {
	t := m.other.Load()
	for i := range m.byMethod {
		t += m.byMethod[i].Load()
	}
	return t
}

// hourly returns the last 24 hourly counts, oldest first.
func (m *metrics) hourly(now time.Time) [24]int64 {
	var out [24]int64
	cur := now.Unix() / 3600
	for i := 0; i < 24; i++ {
		hour := cur - int64(23-i)
		slot := int(hour % 24)
		if m.hourStamp[slot].Load() == hour {
			out[i] = m.hourCount[slot].Load()
		}
	}
	return out
}

func humanBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/float64(div)), ".0") + " " + string("KMGTPE"[exp]) + "B"
}

func humanCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e6), ".0") + "M"
	case n >= 10_000:
		return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/1e3), ".0") + "k"
	default:
		return fmt.Sprintf("%d", n)
	}
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		if h := int(d.Hours()) % 24; h != 0 {
			return fmt.Sprintf("%dd %dh", int(d.Hours())/24, h)
		}
		return fmt.Sprintf("%dd", int(d.Hours())/24)
	case d >= time.Hour:
		if m := int(d.Minutes()) % 60; m != 0 {
			return fmt.Sprintf("%dh %dm", int(d.Hours()), m)
		}
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
}

func plural(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return humanCount(n) + " " + word + "s"
}

// storeSnapshot is one bucket's figures at a moment in time.
type storeSnapshot struct {
	bucket  string
	stats   store.Stats
	uploads int
}

// snapshots reads every store this instance serves, in bucket-name order.
func (s *Server) snapshots() []storeSnapshot {
	var out []storeSnapshot
	s.cfg.Registry.Each(func(name string, st *store.Store) {
		out = append(out, storeSnapshot{bucket: name, stats: st.Stats(), uploads: st.UploadsInProgress()})
	})
	return out
}

// aggregate folds every store into one set of figures for the dashboard's
// headline tiles. Policy fields describe the whole instance: append-only only
// if every bucket is, the longest retention window, and no size cap unless
// every bucket has one (a partial total would read as a limit that does not
// exist).
func aggregate(snaps []storeSnapshot) (store.Stats, int) {
	var total store.Stats
	var uploads int
	total.AppendOnly = len(snaps) > 0
	allCapped := len(snaps) > 0
	for _, sn := range snaps {
		total.LiveBytes += sn.stats.LiveBytes
		total.LiveObjects += sn.stats.LiveObjects
		total.TrashBytes += sn.stats.TrashBytes
		total.TrashVersions += sn.stats.TrashVersions
		total.MultipartBytes += sn.stats.MultipartBytes
		total.MaxSize += sn.stats.MaxSize
		uploads += sn.uploads
		total.AppendOnly = total.AppendOnly && sn.stats.AppendOnly
		allCapped = allCapped && sn.stats.MaxSize > 0
		if sn.stats.Retain > total.Retain {
			total.Retain = sn.stats.Retain
		}
		if sn.stats.LastScrub != nil && sn.stats.LastScrubTime.After(total.LastScrubTime) {
			total.LastScrub, total.LastScrubTime = sn.stats.LastScrub, sn.stats.LastScrubTime
		}
	}
	if !allCapped {
		total.MaxSize = 0
	}
	return total, uploads
}

// statsHistogram is the size distribution across every bucket.
func (s *Server) statsHistogram() (*store.SizeHistogram, error) {
	combined := &store.SizeHistogram{ComputedAt: time.Now()}
	var err error
	s.cfg.Registry.Each(func(_ string, st *store.Store) {
		h, herr := st.Histogram(statsHistogramTTL)
		if herr != nil {
			err = herr
			return
		}
		for i, n := range h.Counts {
			combined.Counts[i] += n
		}
	})
	if err != nil {
		return nil, err
	}
	return combined, nil
}

func (s *Server) handleMetrics(w http.ResponseWriter) {
	snaps := s.snapshots()
	// Store gauges carry a bucket label so per-bucket alerting is possible.
	label := func(sn storeSnapshot, extra string) string {
		parts := []string{fmt.Sprintf("bucket=%q", sn.bucket)}
		if extra != "" {
			parts = append(parts, extra)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	var b strings.Builder
	emit := func(name, help, typ string, lines ...string) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
		for _, l := range lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	var methodLines []string
	for i, m := range methodNames {
		methodLines = append(methodLines, fmt.Sprintf(`nanos3_requests_total{method=%q} %d`, m, s.metrics.byMethod[i].Load()))
	}
	methodLines = append(methodLines, fmt.Sprintf(`nanos3_requests_total{method="other"} %d`, s.metrics.other.Load()))
	emit("nanos3_requests_total", "Requests served since start, by method.", "counter", methodLines...)
	emit("nanos3_responses_total", "Responses by status class.", "counter",
		fmt.Sprintf(`nanos3_responses_total{class="2xx"} %d`, s.metrics.status2xx.Load()),
		fmt.Sprintf(`nanos3_responses_total{class="3xx"} %d`, s.metrics.status3xx.Load()),
		fmt.Sprintf(`nanos3_responses_total{class="4xx"} %d`, s.metrics.status4xx.Load()),
		fmt.Sprintf(`nanos3_responses_total{class="5xx"} %d`, s.metrics.status5xx.Load()))
	emit("nanos3_auth_failures_total", "Requests rejected at authentication.", "counter",
		fmt.Sprintf("nanos3_auth_failures_total %d", s.metrics.authFail.Load()))
	emit("nanos3_blocked_writes_total", "Writes refused by store policy.", "counter",
		fmt.Sprintf(`nanos3_blocked_writes_total{reason="immutable"} %d`, s.metrics.immutableDenied.Load()),
		fmt.Sprintf(`nanos3_blocked_writes_total{reason="quota"} %d`, s.metrics.quotaDenied.Load()))
	emit("nanos3_bytes_received_total", "Request body bytes received.", "counter",
		fmt.Sprintf("nanos3_bytes_received_total %d", s.metrics.bytesIn.Load()))
	emit("nanos3_bytes_sent_total", "Response body bytes sent.", "counter",
		fmt.Sprintf("nanos3_bytes_sent_total %d", s.metrics.bytesOut.Load()))
	var bytesLines, objectLines, trashLines, maxLines, uploadLines []string
	var scrubObjects, scrubCorrupt, scrubTime []string
	for _, sn := range snaps {
		bytesLines = append(bytesLines,
			fmt.Sprintf("nanos3_store_bytes%s %d", label(sn, `state="live"`), sn.stats.LiveBytes),
			fmt.Sprintf("nanos3_store_bytes%s %d", label(sn, `state="trash"`), sn.stats.TrashBytes),
			fmt.Sprintf("nanos3_store_bytes%s %d", label(sn, `state="multipart"`), sn.stats.MultipartBytes))
		objectLines = append(objectLines, fmt.Sprintf("nanos3_store_objects%s %d", label(sn, ""), sn.stats.LiveObjects))
		trashLines = append(trashLines, fmt.Sprintf("nanos3_store_trash_versions%s %d", label(sn, ""), sn.stats.TrashVersions))
		maxLines = append(maxLines, fmt.Sprintf("nanos3_store_max_bytes%s %d", label(sn, ""), sn.stats.MaxSize))
		uploadLines = append(uploadLines, fmt.Sprintf("nanos3_multipart_uploads%s %d", label(sn, ""), sn.uploads))
		if sn.stats.LastScrub != nil {
			scrubObjects = append(scrubObjects, fmt.Sprintf("nanos3_scrub_objects%s %d", label(sn, ""), sn.stats.LastScrub.Objects))
			scrubCorrupt = append(scrubCorrupt, fmt.Sprintf("nanos3_scrub_corrupt%s %d", label(sn, ""), len(sn.stats.LastScrub.Corrupt)))
			scrubTime = append(scrubTime, fmt.Sprintf("nanos3_scrub_timestamp_seconds%s %d", label(sn, ""), sn.stats.LastScrubTime.Unix()))
		}
	}
	emit("nanos3_store_bytes", "Bytes held by the store.", "gauge", bytesLines...)
	emit("nanos3_store_objects", "Live objects in the store.", "gauge", objectLines...)
	emit("nanos3_store_trash_versions", "Soft-deleted versions awaiting purge.", "gauge", trashLines...)
	emit("nanos3_store_max_bytes", "Configured size cap (0 = unlimited).", "gauge", maxLines...)
	emit("nanos3_multipart_uploads", "Multipart uploads in progress.", "gauge", uploadLines...)
	if len(scrubObjects) > 0 {
		emit("nanos3_scrub_objects", "Objects checked by the last scrub.", "gauge", scrubObjects...)
		emit("nanos3_scrub_corrupt", "Corrupt objects found by the last scrub.", "gauge", scrubCorrupt...)
		emit("nanos3_scrub_timestamp_seconds", "Unix time of the last completed scrub.", "gauge", scrubTime...)
	}
	emit("nanos3_buckets", "Buckets served by this instance.", "gauge",
		fmt.Sprintf("nanos3_buckets %d", len(snaps)))
	emit("nanos3_start_time_seconds", "Unix time the process started.", "gauge",
		fmt.Sprintf("nanos3_start_time_seconds %d", s.start.Unix()))
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	io.WriteString(w, b.String())
}

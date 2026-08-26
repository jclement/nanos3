package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The live layer behind the dashboard: a server-sent-events stream carrying
// periodic store snapshots and a tail of S3 operations as they happen.
//
// Everything here is best-effort. A subscriber that cannot keep up loses
// frames rather than slowing down the request that produced them — the S3 path
// must never block on a browser.

const (
	// subBuffer is how far behind a browser may fall before frames are
	// dropped. A few seconds of a busy tail.
	subBuffer = 64
	// tickInterval is how often store figures are re-read while anyone is
	// watching. The cheap counters are atomic; the per-bucket stats are a
	// mutex and some adds.
	tickInterval = 2 * time.Second
	// opFeedDepth is how much history a newly opened dashboard receives, so
	// the activity feed is not empty on arrival.
	opFeedDepth = 40
	// sseRetry is how long a browser waits before reconnecting a dropped
	// stream, in milliseconds.
	sseRetry = 3000
)

// hub fans events out to connected dashboards and keeps a short op history.
type hub struct {
	mu     sync.Mutex
	subs   map[chan []byte]struct{}
	recent []opEvent // ring of the most recent operations, oldest first
}

func newHub() *hub { return &hub{subs: map[chan []byte]struct{}{}} }

// opEvent is one S3 request, as the activity feed shows it.
type opEvent struct {
	At     string `json:"at"`
	Method string `json:"method"`
	Bucket string `json:"bucket"`
	Key    string `json:"key"`
	Status int    `json:"status"`
	Bytes  int64  `json:"bytes"`
	Millis int64  `json:"ms"`
}

// subscribe registers a dashboard and returns its frame channel plus the
// function that unregisters it.
func (h *hub) subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, subBuffer)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

func (h *hub) subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// history returns the recent operations a joining dashboard should start with.
func (h *hub) history() []opEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]opEvent(nil), h.recent...)
}

// publish delivers one SSE frame to every subscriber, dropping it for any that
// has fallen behind.
func (h *hub) publish(event string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, body))
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- frame:
		default: // this dashboard is behind; it will catch up on the next tick
		}
	}
}

// recordOp appends to the history and publishes, whether or not anyone is
// watching — the history is what makes a newly opened feed useful.
func (h *hub) recordOp(op opEvent) {
	h.mu.Lock()
	h.recent = append(h.recent, op)
	if len(h.recent) > opFeedDepth {
		h.recent = h.recent[len(h.recent)-opFeedDepth:]
	}
	watching := len(h.subs) > 0
	h.mu.Unlock()
	if watching {
		h.publish("op", op)
	}
}

// noteRequest turns a finished S3 request into an activity-feed entry. Admin
// and metrics traffic is deliberately excluded: the feed is about the object
// store, and echoing the dashboard's own polling would drown it.
func (s *Server) noteRequest(method, bucket, key string, status int, bytes int64, took time.Duration) {
	if bucket == "" {
		return
	}
	s.events.recordOp(opEvent{
		At:     time.Now().UTC().Format("15:04:05"),
		Method: method,
		Bucket: bucket,
		Key:    key,
		Status: status,
		Bytes:  bytes,
		Millis: took.Milliseconds(),
	})
}

// ---- the stream ----

// serveEvents streams dashboard updates. It is mounted inside the admin UI, so
// it is already behind the session check.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	// Proxies that buffer would defeat the whole point of a live stream.
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "retry: %d\n\n", sseRetry)

	ch, cancel := s.events.subscribe()
	defer cancel()

	// Seed the dashboard so it renders complete before the first tick.
	s.writeFrame(w, "stats", s.liveStats())
	for _, op := range s.events.history() {
		s.writeFrame(w, "op", op)
	}
	flusher.Flush()

	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			s.writeFrame(w, "stats", s.liveStats())
			flusher.Flush()
		case frame, open := <-ch:
			if !open {
				return
			}
			w.Write(frame)
			flusher.Flush()
		}
	}
}

func (s *Server) writeFrame(w http.ResponseWriter, event string, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body)
}

// ---- what the stream carries ----

// liveStats is the snapshot the dashboard patches itself from. Field names are
// the element ids the browser writes into, so adding a tile is a one-line
// change on each side.
type liveStats struct {
	Buckets    int             `json:"buckets"`
	Objects    string          `json:"objects"`
	Stored     string          `json:"stored"`
	Overhead   string          `json:"overhead"`
	Requests   string          `json:"requests"`
	AuthFails  string          `json:"authFails"`
	BytesIn    string          `json:"bytesIn"`
	BytesOut   string          `json:"bytesOut"`
	Blocked    string          `json:"blocked"`
	Uptime     string          `json:"uptime"`
	Uploads    int             `json:"uploads"`
	Hours      []int64         `json:"hours"`
	Rows       []liveBucketRow `json:"rows"`
	StatusMix  []int64         `json:"statusMix"` // 2xx, 3xx, 4xx, 5xx
	Generated  string          `json:"generated"`
	AppendOnly bool            `json:"appendOnly"`
}

// liveBucketRow is one row of the dashboard table, refreshed in place.
type liveBucketRow struct {
	Name    string  `json:"name"`
	Objects string  `json:"objects"`
	Size    string  `json:"size"`
	Trash   string  `json:"trash"`
	Pct     float64 `json:"pct"` // -1 when the bucket has no quota
	Class   string  `json:"class"`
}

func (s *Server) liveStats() liveStats {
	snaps := s.snapshots()
	total, uploads := aggregate(snaps)
	hours := s.metrics.hourly(time.Now())

	out := liveStats{
		Buckets:    len(snaps),
		Objects:    humanCount(total.LiveObjects),
		Stored:     humanBytes(total.LiveBytes),
		Overhead:   humanBytes(total.TrashBytes + total.MultipartBytes),
		Requests:   humanCount(s.metrics.total()),
		AuthFails:  humanCount(s.metrics.authFail.Load()),
		BytesIn:    humanBytes(s.metrics.bytesIn.Load()),
		BytesOut:   humanBytes(s.metrics.bytesOut.Load()),
		Blocked:    humanCount(s.metrics.immutableDenied.Load() + s.metrics.quotaDenied.Load()),
		Uptime:     humanDuration(time.Since(s.start)),
		Uploads:    uploads,
		Hours:      hours[:],
		AppendOnly: total.AppendOnly,
		Generated:  time.Now().UTC().Format("15:04:05"),
		StatusMix: []int64{
			s.metrics.status2xx.Load(), s.metrics.status3xx.Load(),
			s.metrics.status4xx.Load(), s.metrics.status5xx.Load(),
		},
	}
	for _, sn := range snaps {
		row := liveBucketRow{
			Name:    sn.bucket,
			Objects: humanCount(sn.stats.LiveObjects),
			Size:    humanBytes(sn.stats.LiveBytes),
			Trash:   humanBytes(sn.stats.TrashBytes),
			Pct:     -1,
		}
		// Percentage of quota used, or -1 when the bucket is unlimited.
		if sn.stats.MaxSize > 0 {
			used := sn.stats.LiveBytes + sn.stats.TrashBytes + sn.stats.MultipartBytes
			pct := float64(used) / float64(sn.stats.MaxSize) * 100
			row.Pct = min(pct, 100)
			switch {
			case pct >= 90:
				row.Class = "crit"
			case pct >= 75:
				row.Class = "warn"
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out
}

// sseKeyLimit keeps one absurd object key from dominating the feed.
const sseKeyLimit = 80

func trimKey(key string) string {
	if len(key) <= sseKeyLimit {
		return key
	}
	return "…" + key[len(key)-sseKeyLimit+1:]
}

// requestBucketKey recovers what the activity feed labels a request with,
// without re-running authentication.
func (s *Server) requestBucketKey(r *http.Request) (bucket, key string) {
	bucket, key = s.splitPath(r, s.virtualHostBucket(r))
	if strings.HasPrefix(r.URL.Path, "/admin") || r.URL.Path == "/metrics" || r.URL.Path == "/healthz" {
		return "", ""
	}
	return bucket, trimKey(key)
}

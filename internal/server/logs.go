package server

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// LogCapacity is how many recent records the dashboard can show. The ring is
// fixed-size and allocated up front: a log viewer that can grow without bound
// is a memory leak with a nice UI on it.
const LogCapacity = 2000

// LogAttr is one structured field on a record, kept as text because that is
// all the dashboard does with it.
type LogAttr struct {
	Key   string
	Value string
}

// LogRecord is one captured log line.
type LogRecord struct {
	Seq   uint64
	Time  time.Time
	Level slog.Level
	Msg   string
	Attrs []LogAttr
}

// LogBuffer keeps the most recent records in memory so the admin UI can show
// them. It is the only place log output is retained — nanos3 still writes
// every line to stderr, and this never touches disk, so a log viewer cannot
// quietly become a second copy of the operator's logs somewhere unexpected.
type LogBuffer struct {
	mu   sync.RWMutex
	ring []LogRecord
	next int  // where the next record goes
	full bool // whether the ring has wrapped
	seq  uint64
}

// NewLogBuffer allocates a buffer holding the last capacity records.
func NewLogBuffer(capacity int) *LogBuffer {
	if capacity <= 0 {
		capacity = LogCapacity
	}
	return &LogBuffer{ring: make([]LogRecord, capacity)}
}

// add appends a record, overwriting the oldest once the ring is full.
func (b *LogBuffer) add(r LogRecord) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	r.Seq = b.seq
	b.ring[b.next] = r
	b.next = (b.next + 1) % len(b.ring)
	if b.next == 0 {
		b.full = true
	}
}

// LogFilter narrows what Records returns.
type LogFilter struct {
	MinLevel slog.Level
	Contains string // case-insensitive match over the message and attribute values
	Limit    int    // 0 = no limit
}

// Records returns the matching records, oldest first.
func (b *LogBuffer) Records(f LogFilter) []LogRecord {
	b.mu.RLock()
	defer b.mu.RUnlock()

	// Walk the ring in chronological order: the oldest entry is at next once
	// it has wrapped, and at 0 before that.
	count := len(b.ring)
	start := b.next
	if !b.full {
		count, start = b.next, 0
	}
	needle := strings.ToLower(f.Contains)
	out := make([]LogRecord, 0, count)
	for i := 0; i < count; i++ {
		r := b.ring[(start+i)%len(b.ring)]
		if r.Level < f.MinLevel {
			continue
		}
		if needle != "" && !recordMatches(r, needle) {
			continue
		}
		out = append(out, r)
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[len(out)-f.Limit:] // keep the newest
	}
	return out
}

// recordMatches reports whether the record contains needle, which the caller
// has already lower-cased.
func recordMatches(r LogRecord, needle string) bool {
	if strings.Contains(strings.ToLower(r.Msg), needle) {
		return true
	}
	for _, a := range r.Attrs {
		if strings.Contains(strings.ToLower(a.Key), needle) ||
			strings.Contains(strings.ToLower(a.Value), needle) {
			return true
		}
	}
	return false
}

// Len reports how many records are currently held.
func (b *LogBuffer) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.full {
		return len(b.ring)
	}
	return b.next
}

// Handler wraps base so every record it accepts is also captured here. The
// wrapper delegates Enabled, so raising the level from the dashboard stops
// records reaching both stderr and the buffer at the same moment.
func (b *LogBuffer) Handler(base slog.Handler) slog.Handler {
	return &logHandler{base: base, buf: b}
}

// logHandler tees records into a LogBuffer on their way to the real handler.
type logHandler struct {
	base  slog.Handler
	buf   *LogBuffer
	attrs []LogAttr // accumulated through WithAttrs
	group string    // innermost WithGroup, used to qualify attribute names
}

func (h *logHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.base.Enabled(ctx, l)
}

func (h *logHandler) Handle(ctx context.Context, r slog.Record) error {
	rec := LogRecord{Time: r.Time, Level: r.Level, Msg: r.Message}
	rec.Attrs = append(rec.Attrs, h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		rec.Attrs = append(rec.Attrs, flattenAttr(h.group, a))
		return true
	})
	h.buf.add(rec)
	return h.base.Handle(ctx, r)
}

func (h *logHandler) WithAttrs(as []slog.Attr) slog.Handler {
	next := &logHandler{base: h.base.WithAttrs(as), buf: h.buf, group: h.group}
	next.attrs = append(append([]LogAttr{}, h.attrs...), attrsToLog(h.group, as)...)
	return next
}

func (h *logHandler) WithGroup(name string) slog.Handler {
	return &logHandler{
		base: h.base.WithGroup(name), buf: h.buf,
		attrs: append([]LogAttr{}, h.attrs...),
		group: joinGroup(h.group, name),
	}
}

func joinGroup(outer, name string) string {
	if outer == "" {
		return name
	}
	return outer + "." + name
}

func attrsToLog(group string, as []slog.Attr) []LogAttr {
	out := make([]LogAttr, 0, len(as))
	for _, a := range as {
		out = append(out, flattenAttr(group, a))
	}
	return out
}

// flattenAttr renders one attribute as text, qualified by its group.
func flattenAttr(group string, a slog.Attr) LogAttr {
	key := a.Key
	if group != "" {
		key = group + "." + key
	}
	return LogAttr{Key: key, Value: formatValue(a.Value)}
}

func formatValue(v slog.Value) string {
	v = v.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindTime:
		return v.Time().Format(time.RFC3339)
	case slog.KindGroup:
		var b strings.Builder
		for i, a := range v.Group() {
			if i > 0 {
				b.WriteString(" ")
			}
			fmt.Fprintf(&b, "%s=%s", a.Key, formatValue(a.Value))
		}
		return b.String()
	default:
		return v.String()
	}
}

// ParseLogLevel maps a dashboard level name to a slog level.
func ParseLogLevel(s string) (slog.Level, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, true
	case "info":
		return slog.LevelInfo, true
	case "warn", "warning":
		return slog.LevelWarn, true
	case "error":
		return slog.LevelError, true
	}
	return slog.LevelInfo, false
}

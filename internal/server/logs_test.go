package server

import (
	"io"
	"log/slog"
	"strings"
	"testing"
)

// newTestLogger returns a logger writing only into the buffer.
func newTestLogger(b *LogBuffer, level slog.Level) *slog.Logger {
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: level})
	return slog.New(b.Handler(base))
}

func TestLogBufferCapturesRecords(t *testing.T) {
	b := NewLogBuffer(10)
	log := newTestLogger(b, slog.LevelInfo)
	log.Info("bucket created", "bucket", "photos", "size", 42)

	recs := b.Records(LogFilter{MinLevel: slog.LevelDebug})
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0].Msg != "bucket created" {
		t.Errorf("msg = %q", recs[0].Msg)
	}
	got := map[string]string{}
	for _, a := range recs[0].Attrs {
		got[a.Key] = a.Value
	}
	if got["bucket"] != "photos" || got["size"] != "42" {
		t.Errorf("attrs = %v", got)
	}
}

func TestLogBufferRespectsHandlerLevel(t *testing.T) {
	b := NewLogBuffer(10)
	log := newTestLogger(b, slog.LevelWarn)
	log.Info("not captured")
	log.Warn("captured")

	recs := b.Records(LogFilter{MinLevel: slog.LevelDebug})
	if len(recs) != 1 || recs[0].Msg != "captured" {
		t.Fatalf("records = %+v", recs)
	}
}

func TestLogBufferWrapsAndKeepsOrder(t *testing.T) {
	b := NewLogBuffer(3)
	log := newTestLogger(b, slog.LevelDebug)
	for _, m := range []string{"one", "two", "three", "four", "five"} {
		log.Info(m)
	}
	if n := b.Len(); n != 3 {
		t.Fatalf("Len = %d, want 3", n)
	}
	recs := b.Records(LogFilter{MinLevel: slog.LevelDebug})
	var msgs []string
	for _, r := range recs {
		msgs = append(msgs, r.Msg)
	}
	// Oldest first, with the two earliest overwritten.
	if strings.Join(msgs, ",") != "three,four,five" {
		t.Errorf("messages = %v", msgs)
	}
	// Sequence numbers keep counting past the wrap.
	if recs[len(recs)-1].Seq != 5 {
		t.Errorf("last seq = %d, want 5", recs[len(recs)-1].Seq)
	}
}

func TestLogBufferFilters(t *testing.T) {
	b := NewLogBuffer(20)
	log := newTestLogger(b, slog.LevelDebug)
	log.Debug("scrub started", "bucket", "photos")
	log.Info("object stored", "bucket", "backups")
	log.Error("scrub failed", "bucket", "photos")

	if recs := b.Records(LogFilter{MinLevel: slog.LevelError}); len(recs) != 1 {
		t.Errorf("level filter got %d, want 1", len(recs))
	}
	// Matches the message...
	if recs := b.Records(LogFilter{MinLevel: slog.LevelDebug, Contains: "SCRUB"}); len(recs) != 2 {
		t.Errorf("message filter got %d, want 2", len(recs))
	}
	// ...and attribute values.
	if recs := b.Records(LogFilter{MinLevel: slog.LevelDebug, Contains: "backups"}); len(recs) != 1 {
		t.Errorf("attr filter got %d, want 1", len(recs))
	}
}

func TestLogBufferLimitKeepsNewest(t *testing.T) {
	b := NewLogBuffer(20)
	log := newTestLogger(b, slog.LevelDebug)
	for _, m := range []string{"a", "b", "c", "d"} {
		log.Info(m)
	}
	recs := b.Records(LogFilter{MinLevel: slog.LevelDebug, Limit: 2})
	if len(recs) != 2 || recs[0].Msg != "c" || recs[1].Msg != "d" {
		t.Errorf("records = %+v", recs)
	}
}

func TestLogHandlerCarriesAttrsAndGroups(t *testing.T) {
	b := NewLogBuffer(10)
	log := newTestLogger(b, slog.LevelDebug).With("component", "store")
	log.Info("ready")

	recs := b.Records(LogFilter{MinLevel: slog.LevelDebug})
	if len(recs) != 1 {
		t.Fatalf("got %d records", len(recs))
	}
	if len(recs[0].Attrs) != 1 || recs[0].Attrs[0].Key != "component" || recs[0].Attrs[0].Value != "store" {
		t.Errorf("attrs = %+v", recs[0].Attrs)
	}

	// A group qualifies the names of attributes logged under it.
	grouped := newTestLogger(b, slog.LevelDebug).WithGroup("scrub")
	grouped.Info("done", "objects", 7)
	recs = b.Records(LogFilter{MinLevel: slog.LevelDebug})
	last := recs[len(recs)-1]
	if len(last.Attrs) != 1 || last.Attrs[0].Key != "scrub.objects" {
		t.Errorf("grouped attrs = %+v", last.Attrs)
	}
}

func TestParseLogLevel(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want slog.Level
		ok   bool
	}{
		{"debug", slog.LevelDebug, true},
		{"INFO", slog.LevelInfo, true},
		{"warn", slog.LevelWarn, true},
		{"warning", slog.LevelWarn, true},
		{"error", slog.LevelError, true},
		{"chatty", slog.LevelInfo, false},
	} {
		got, ok := ParseLogLevel(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseLogLevel(%q) = %v,%v want %v,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

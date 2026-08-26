package main

import (
	"testing"

	"github.com/jclement/nanos3/internal/buckets"
)

func TestIsTailnetName(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"nano.tail1234.ts.net", true},
		{"NANO.TAIL1234.TS.NET", true},
		{"  nano.tail1234.ts.net  ", true},
		{"s3.example.com", false},
		{"ts.net.example.com", false},
		{"", false},
	} {
		if got := isTailnetName(tc.host); got != tc.want {
			t.Errorf("isTailnetName(%q) = %v, want %v", tc.host, got, tc.want)
		}
	}
}

// Nothing pinned on the command line means the stored settings are used
// verbatim — the property that lets the dashboard own the configuration.
func TestResolveSettingsPrefersStoredWhenNothingPinned(t *testing.T) {
	stored := buckets.Settings{
		Metrics: true, LogLevel: "debug", Region: "moon-2",
	}
	got, locks := resolveSettings(stored, map[string]bool{}, flagValues{
		// Flag defaults are present but were never set, so they must not win.
		logLevel: "info", region: "earth-1",
	})
	if got != stored {
		t.Errorf("settings = %+v, want %+v", got, stored)
	}
	if len(locks) != 0 {
		t.Errorf("locks = %v, want none", locks)
	}
}

func TestResolveSettingsFlagOverridesAndLocks(t *testing.T) {
	stored := buckets.Settings{LogLevel: "debug", Region: "moon-2"}
	set := map[string]bool{"region": true}
	got, locks := resolveSettings(stored, set, flagValues{region: "earth-1", logLevel: "info"})

	if got.Region != "earth-1" {
		t.Errorf("region = %q, want the flag value", got.Region)
	}
	if got.LogLevel != "debug" {
		t.Errorf("logLevel = %q, want the stored value", got.LogLevel)
	}
	if locks["region"] != "--region" {
		t.Errorf("locks[region] = %q", locks["region"])
	}
	if _, ok := locks["logLevel"]; ok {
		t.Error("logLevel should not be locked")
	}
}

func TestResolveTLSFromHostname(t *testing.T) {
	for _, tc := range []struct {
		name     string
		hostname string
		wantMode buckets.TLSMode
		wantACME string
	}{
		{"tailnet name uses Tailscale", "nano.tail1234.ts.net", buckets.TLSTailscale, ""},
		{"public name uses Let's Encrypt", "s3.example.com", buckets.TLSACME, "s3.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, acme := resolveTLS(flagValues{hostname: tc.hostname})
			if mode != tc.wantMode {
				t.Errorf("TLSMode = %q, want %q", mode, tc.wantMode)
			}
			if acme != tc.wantACME {
				t.Errorf("ACMEHost = %q, want %q", acme, tc.wantACME)
			}
		})
	}
}

// Certificate files win when no hostname is given.
func TestResolveTLSPrecedence(t *testing.T) {
	if mode, _ := resolveTLS(flagValues{tlsCert: "/etc/cert.pem", tlsKey: "/etc/key.pem"}); mode != buckets.TLSFiles {
		t.Errorf("TLSMode = %q, want files", mode)
	}
	if mode, _ := resolveTLS(flagValues{tsTLS: true}); mode != buckets.TLSTailscale {
		t.Errorf("TLSMode = %q, want tailscale", mode)
	}
	if mode, _ := resolveTLS(flagValues{}); mode != buckets.TLSOff {
		t.Errorf("TLSMode = %q, want off", mode)
	}
}

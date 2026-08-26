package buckets

import (
	"fmt"
	"strings"
)

// TLSMode is how the server obtains its certificate.
type TLSMode string

const (
	TLSOff       TLSMode = "off"       // plain HTTP
	TLSFiles     TLSMode = "files"     // a certificate and key on disk
	TLSACME      TLSMode = "acme"      // Let's Encrypt for a public hostname
	TLSTailscale TLSMode = "tailscale" // certs from the local tailscaled
)

// Valid reports whether m is a mode this build understands.
func (m TLSMode) Valid() bool {
	switch m {
	case TLSOff, TLSFiles, TLSACME, TLSTailscale:
		return true
	}
	return false
}

// Restart reports whether changing to this mode needs a restart to take
// effect. Every TLS change does — the listener is already bound.
func (m TLSMode) Restart() bool { return true }

// LogLevels are the accepted --log-level values, in increasing severity.
var LogLevels = []string{"debug", "info", "warn", "error"}

func validLogLevel(s string) bool {
	for _, l := range LogLevels {
		if s == l {
			return true
		}
	}
	return false
}

// Settings are the process-wide options an operator can change from the
// dashboard. They live in config.json beside the buckets so a restart keeps
// them, which is what lets nanos3 run from nothing but a data directory.
//
// A flag or environment variable that is set explicitly overrides the stored
// value for that run and locks the field in the UI, mirroring how an explicit
// --admin-password already wins over the stored one. That rule keeps a
// container's declarative configuration authoritative while still letting a
// bare `nanos3 --data ...` be managed entirely from the browser.
type Settings struct {
	// Applied live, no restart needed.
	Metrics  bool   `json:"metrics"`
	LogLevel string `json:"logLevel"`
	Region   string `json:"region"`
	// IPHeaders names the forwarding headers to read the client address from,
	// in priority order, e.g. "CF-Connecting-IP,X-Forwarded-For". Empty — the
	// default — means nanos3 is not behind a proxy and every such header is
	// ignored.
	//
	// Setting it is a statement that nanos3 is reachable only through that
	// proxy. Any client able to open a connection can forge these headers, and
	// the address they yield gates admin login rate limiting.
	IPHeaders string `json:"ipHeaders,omitempty"`
	// IPPriority is which address to take from a header carrying a list:
	// "rightmost" (the default, and the safe choice for X-Forwarded-For) or
	// "leftmost".
	IPPriority string `json:"ipPriority,omitempty"`
	// PublicHost is the base URL clients should use, e.g.
	// "https://s3.example.com". Empty means derive it from each request, which
	// is right until something in front rewrites the Host header or the
	// operator wants a canonical URL in the dashboard's copy-paste snippets.
	PublicHost string `json:"publicHost,omitempty"`
}

// DefaultSettings is what a brand-new installation starts with: no metrics
// endpoint, info logging, nothing proxying in front.
//
// The region is cosmetic — nanos3 accepts a signature from any region and only
// echoes this one back from GetBucketLocation — so it gets to be "earth-1"
// rather than cargo-culting us-east-1 at a server that has never met AWS.
func DefaultSettings() Settings {
	return Settings{
		Metrics:  false,
		LogLevel: "info",
		Region:   "earth-1",
	}
}

// Validate reports why s could not be applied, if it could not.
//
// Everything here takes effect immediately and none of it can stop the server
// binding. That is deliberate: the listen address and TLS come from the
// command line only. A bad value there is invisible until a restart, and by
// then the dashboard that could have corrected it is gone.
func (s *Settings) Validate() error {
	if !validLogLevel(s.LogLevel) {
		return fmt.Errorf("log level must be one of %s", strings.Join(LogLevels, ", "))
	}
	if strings.TrimSpace(s.Region) == "" {
		return fmt.Errorf("region cannot be empty")
	}
	switch strings.ToLower(strings.TrimSpace(s.IPPriority)) {
	case "", "rightmost", "leftmost":
	default:
		return fmt.Errorf("IP priority must be rightmost or leftmost")
	}
	return nil
}

// Settings returns the stored process settings.
func (r *Registry) Settings() Settings {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cfg.Settings == nil {
		return DefaultSettings()
	}
	return *r.cfg.Settings
}

// SetSettings validates and persists the process settings. Applying them to a
// running server is the caller's job: the registry only owns the file.
func (r *Registry) SetSettings(s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	prev := r.cfg.Settings
	r.cfg.Settings = &s
	if err := saveConfig(r.confPath, r.cfg); err != nil {
		r.cfg.Settings = prev
		return err
	}
	return nil
}

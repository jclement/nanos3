// nanos3 is a tiny, single-binary, S3-compatible object store for several
// buckets, managed from a web dashboard.
//
// Startup needs nothing but a directory. On first run nanos3 generates the
// master key every credential derives from and an admin password, stores both
// under <data>/.nanos3, and prints the password once. Buckets and their access
// keys are created in the dashboard at /admin; none of it is configurable from
// the command line.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/tailscale/tscert"
	"golang.org/x/crypto/acme/autocert"

	"github.com/jclement/nanos3/internal/buckets"
	"github.com/jclement/nanos3/internal/server"
	"github.com/jclement/nanos3/internal/store"
	"github.com/jclement/nanos3/web"
)

var version = "dev" // set via -ldflags at release time

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func envBool(name string) bool {
	v := strings.ToLower(os.Getenv(name))
	return v == "1" || v == "true" || v == "yes"
}

// tsCertCache wraps tscert.GetCertificate (which asks the local tailscaled
// for the node's LetsEncrypt cert over its LocalAPI socket) with a small
// in-memory cache, so S3 clients opening many connections don't do a
// LocalAPI round-trip per TLS handshake. tailscaled owns issuance/renewal.
type tsCertCache struct {
	mu    sync.Mutex
	certs map[string]*tls.Certificate
}

func (c *tsCertCache) getCertificate(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	name := hello.ServerName
	c.mu.Lock()
	cached := c.certs[name]
	c.mu.Unlock()
	if cached != nil && cached.Leaf != nil && time.Now().Before(cached.Leaf.NotAfter.Add(-2*time.Hour)) {
		return cached, nil
	}
	cert, err := tscert.GetCertificate(hello)
	if err != nil {
		if cached != nil { // serve a still-valid cached cert over a transient LocalAPI error
			return cached, nil
		}
		return nil, err
	}
	c.mu.Lock()
	c.certs[name] = cert
	c.mu.Unlock()
	return cert, nil
}

// acmeHostPolicy allows the bare hostname plus virtual-host-style
// "<bucket>.host" for every bucket that currently exists, so a bucket created
// in the dashboard becomes reachable without a restart.
func acmeHostPolicy(acmeHost string, registry *buckets.Registry) autocert.HostPolicy {
	return func(_ context.Context, host string) error {
		if host == acmeHost {
			return nil
		}
		if label, rest, ok := strings.Cut(host, "."); ok && rest == acmeHost && registry.Has(label) {
			return nil
		}
		return fmt.Errorf("acme: host %q not configured", host)
	}
}

// lockedBy reports how the operator pinned a setting outside the dashboard, or
// "" if they did not. A flag wins over the environment; both are reported in
// the spelling the operator would have typed, because that is where they have
// to go to change it.
//
// Environment variables need checking separately from flags: every default
// here is already envOr(...), so a value that arrived from the environment is
// indistinguishable from a built-in default by the time flag.Visit runs.
func lockedBy(setFlags map[string]bool, flagName, envName string) string {
	if setFlags[flagName] {
		return "--" + flagName
	}
	if os.Getenv(envName) != "" {
		return envName
	}
	return ""
}

// isTailnetName reports whether a hostname belongs to a tailnet, which is the
// one case a public CA cannot issue for: .ts.net names resolve only inside the
// tailnet, so the ACME HTTP-01 and TLS-ALPN-01 challenges can never be reached.
func isTailnetName(host string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(host)), ".ts.net")
}

// resolveSettings layers the explicitly-supplied flags and environment over
// the settings stored in the data directory. The stored value is the default
// for everything the operator did not pin, which is what allows a bare
// `nanos3 --data <dir>` to be configured entirely from the dashboard.
//
// It returns the settings to run with and, for each pinned field, the flag or
// variable that pinned it, so the dashboard can grey the control out and say
// where the real value lives instead of silently discarding an edit.
func resolveSettings(stored buckets.Settings, setFlags map[string]bool, f flagValues) (buckets.Settings, map[string]string) {
	eff := stored
	locks := map[string]string{}
	pin := func(field, flagName, envName string, apply func()) {
		if src := lockedBy(setFlags, flagName, envName); src != "" {
			locks[field] = src
			apply()
		}
	}
	pin("metrics", "metrics", "NANOS3_METRICS", func() { eff.Metrics = f.metrics })
	pin("logLevel", "log-level", "NANOS3_LOG_LEVEL", func() { eff.LogLevel = f.logLevel })
	pin("region", "region", "NANOS3_REGION", func() { eff.Region = f.region })
	pin("ipHeaders", "ip-headers", "NANOS3_IP_HEADERS", func() { eff.IPHeaders = f.ipHeaders })
	pin("publicHost", "public-host", "NANOS3_PUBLIC_HOST", func() { eff.PublicHost = f.publicHost })
	return eff, locks
}

// resolveTLS decides how to serve TLS from the command line alone.
//
// The listen address and TLS deliberately never come from stored settings: a
// wrong value here does nothing until the next restart, and by then the
// dashboard that could have corrected it is unreachable. The launcher —
// compose file, unit file, plist — owns the socket; the dashboard owns
// behaviour.
func resolveTLS(f flagValues) (mode buckets.TLSMode, acmeHost string) {
	switch {
	case f.hostname != "":
		// One hostname picks the mechanism: a tailnet name can only be served
		// by Tailscale, and anything else has to go to a public CA.
		if isTailnetName(f.hostname) {
			return buckets.TLSTailscale, ""
		}
		return buckets.TLSACME, f.hostname
	case f.tsTLS:
		return buckets.TLSTailscale, ""
	case f.acmeHost != "":
		return buckets.TLSACME, f.acmeHost
	case f.tlsCert != "":
		return buckets.TLSFiles, ""
	}
	return buckets.TLSOff, ""
}

// flagValues carries the raw flag values into resolveSettings so it can be
// tested without a flag.FlagSet.
type flagValues struct {
	metrics                              bool
	logLevel, region                     string
	hostname                             string
	ipHeaders, publicHost                string
	tlsCert, tlsKey, acmeHost, acmeEmail string
	tsTLS                                bool
}

// tlsDescription renders how TLS is configured, for the dashboard's read-only
// network summary.
func tlsDescription(mode buckets.TLSMode, acmeHost string) string {
	switch mode {
	case buckets.TLSFiles:
		return "Certificate and key files"
	case buckets.TLSACME:
		return "Let's Encrypt for " + acmeHost
	case buckets.TLSTailscale:
		return "Tailscale node certificate"
	}
	return "None — plain HTTP"
}

// banner prints the first-run credentials to the terminal, and only to the
// terminal: it deliberately does not go through the logger, so a password
// cannot end up in a shipped log stream.
func banner(lines []string) {
	width := 0
	for _, l := range lines {
		width = max(width, utf8.RuneCountInString(l))
	}
	rule := strings.Repeat("─", width+4)
	var b strings.Builder
	fmt.Fprintf(&b, "\n  ┌%s┐\n", rule)
	for _, l := range lines {
		fmt.Fprintf(&b, "  │  %s%s  │\n", l, strings.Repeat(" ", width-utf8.RuneCountInString(l)))
	}
	fmt.Fprintf(&b, "  └%s┘\n\n", rule)
	os.Stderr.WriteString(b.String())
}

// adminURL is the address to print alongside the password.
func adminURL(listen string, tlsOn bool) string {
	scheme := "http"
	if tlsOn {
		scheme = "https"
	}
	host, port, found := strings.Cut(listen, ":")
	if !found {
		return scheme + "://" + listen + "/admin"
	}
	if host == "" || host == "0.0.0.0" || host == "[::]" {
		host = "localhost"
	}
	return scheme + "://" + host + ":" + port + "/admin"
}

func main() {
	var (
		listen      = flag.String("listen", envOr("NANOS3_LISTEN", ":9000"), "listen address (env NANOS3_LISTEN)")
		dataDir     = flag.String("data", envOr("NANOS3_DATA", "./data"), "storage directory; buckets and configuration live here (env NANOS3_DATA)")
		adminPass   = flag.String("admin-password", envOr("NANOS3_ADMIN_PASSWORD", ""), "admin password; one is generated and stored on first run if unset (env NANOS3_ADMIN_PASSWORD)")
		region      = flag.String("region", envOr("NANOS3_REGION", "earth-1"), "region reported to clients; any region is accepted for signing (env NANOS3_REGION)")
		appendOnly  = flag.Bool("append-only", envBool("NANOS3_APPEND_ONLY"), "default for new buckets: disallow overwriting or deleting existing objects (env NANOS3_APPEND_ONLY)")
		maxSizeStr  = flag.String("max-size", envOr("NANOS3_MAX_SIZE", "0"), "default for new buckets: maximum size, e.g. 50GB; 0 = unlimited (env NANOS3_MAX_SIZE)")
		retainStr   = flag.String("retain", envOr("NANOS3_RETAIN", "0"), "default for new buckets: soft-delete window, e.g. 30d; 0 = hard deletes (env NANOS3_RETAIN)")
		tlsCert     = flag.String("tls-cert", envOr("NANOS3_TLS_CERT", ""), "TLS certificate file; serves HTTPS when set with --tls-key (env NANOS3_TLS_CERT)")
		tlsKey      = flag.String("tls-key", envOr("NANOS3_TLS_KEY", ""), "TLS private key file (env NANOS3_TLS_KEY)")
		acmeHost    = flag.String("acme-host", envOr("NANOS3_ACME_HOST", ""), "public hostname for automatic Let's Encrypt certificates; implies listening on :443 with an :80 challenge listener (env NANOS3_ACME_HOST)")
		acmeEmail   = flag.String("acme-email", envOr("NANOS3_ACME_EMAIL", ""), "contact email for Let's Encrypt registration (env NANOS3_ACME_EMAIL)")
		publicHost  = flag.String("public-host", envOr("NANOS3_PUBLIC_HOST", ""), "public base URL clients use, e.g. https://s3.example.com; autodetected from the request when unset (env NANOS3_PUBLIC_HOST)")
		ipHeaders   = flag.String("ip-headers", envOr("NANOS3_IP_HEADERS", ""), "comma-separated forwarding headers to read the client address from, e.g. CF-Connecting-IP (env NANOS3_IP_HEADERS)")
		hostname    = flag.String("hostname", envOr("NANOS3_HOSTNAME", ""), "public hostname; a *.ts.net name serves TLS from Tailscale, anything else from Let's Encrypt (env NANOS3_HOSTNAME)")
		tsTLS       = flag.Bool("tailscale-tls", envBool("NANOS3_TAILSCALE_TLS"), "fetch TLS certs for this node's ts.net name from the local tailscaled; implies listening on :443 (env NANOS3_TAILSCALE_TLS)")
		tsSocket    = flag.String("tailscale-socket", envOr("NANOS3_TAILSCALE_SOCKET", ""), "path to the tailscaled LocalAPI socket, if not the platform default (env NANOS3_TAILSCALE_SOCKET)")
		scrubStr    = flag.String("scrub-interval", envOr("NANOS3_SCRUB_INTERVAL", "0"), "re-verify object checksums on this interval, e.g. 24h; 0 = off (env NANOS3_SCRUB_INTERVAL)")
		mpTTLStr    = flag.String("multipart-ttl", envOr("NANOS3_MULTIPART_TTL", "7d"), "abort multipart uploads idle longer than this; 0 = never (env NANOS3_MULTIPART_TTL)")
		metricsFlag = flag.Bool("metrics", envBool("NANOS3_METRICS"), "serve unauthenticated Prometheus metrics at /metrics (env NANOS3_METRICS)")
		logLevel    = flag.String("log-level", envOr("NANOS3_LOG_LEVEL", "info"), "log level: debug, info, warn, error (env NANOS3_LOG_LEVEL)")
		showPass    = flag.Bool("show-password", false, "print the stored admin password and exit")
		showVersion = flag.Bool("version", false, "print version and exit")
	)
	// Render usage GNU-style: the flag package accepts -name and --name
	// interchangeably; we advertise the long form.
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: nanos3 [options]\n\nOptions:\n")
		flag.VisitAll(func(f *flag.Flag) {
			name, usage := flag.UnquoteUsage(f)
			line := "  --" + f.Name
			if name != "" {
				line += " " + name
			}
			fmt.Fprintf(flag.CommandLine.Output(), "%s\n    \t%s", line, usage)
			if f.DefValue != "" && f.DefValue != "false" {
				fmt.Fprintf(flag.CommandLine.Output(), " (default %s)", f.DefValue)
			}
			fmt.Fprintln(flag.CommandLine.Output())
		})
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("nanos3", version)
		return
	}

	fail := func(args ...any) {
		fmt.Fprintln(os.Stderr, append([]any{"nanos3:"}, args...)...)
		os.Exit(2)
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		fail("--tls-cert and --tls-key must be set together")
	}
	tlsModes := 0
	for _, on := range []bool{*tlsCert != "", *acmeHost != "", *tsTLS, *hostname != ""} {
		if on {
			tlsModes++
		}
	}
	if tlsModes > 1 {
		fail("configure only one of --hostname, certificate files, ACME, or Tailscale TLS")
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fail("--log-level must be debug, info, warn, or error")
	}
	// A LevelVar rather than a fixed level: the dashboard can raise or lower
	// verbosity on a running server, and every logger already handed out keeps
	// pointing at it.
	levelVar := new(slog.LevelVar)
	levelVar.Set(level)
	// Everything still goes to stderr; the buffer additionally keeps the most
	// recent lines in memory so the dashboard can show them.
	logs := server.NewLogBuffer(server.LogCapacity)
	log := slog.New(logs.Handler(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: levelVar})))

	maxSize, err := buckets.ParseSize(*maxSizeStr)
	if err != nil {
		fail("--max-size:", err)
	}
	retain, err := buckets.ParseDuration(*retainStr)
	if err != nil {
		fail("--retain:", err)
	}
	scrubInterval, err := buckets.ParseDuration(*scrubStr)
	if err != nil {
		fail("--scrub-interval:", err)
	}
	mpTTL, err := buckets.ParseDuration(*mpTTLStr)
	if err != nil {
		fail("--multipart-ttl:", err)
	}

	registry, err := buckets.Open(*dataDir, buckets.Defaults{
		AppendOnly: *appendOnly, MaxSize: maxSize, Retain: retain,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "nanos3: opening", *dataDir+":", err)
		os.Exit(1)
	}

	// Layer the explicitly-supplied flags over what the dashboard last saved.
	setFlags := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	flags := flagValues{
		metrics: *metricsFlag, logLevel: *logLevel, region: *region,
		hostname: *hostname, ipHeaders: *ipHeaders, publicHost: *publicHost,
		tlsCert: *tlsCert, tlsKey: *tlsKey,
		acmeHost: *acmeHost, acmeEmail: *acmeEmail, tsTLS: *tsTLS,
	}
	settings, locks := resolveSettings(registry.Settings(), setFlags, flags)
	tlsMode, acmeHostName := resolveTLS(flags)
	listenAddr := *listen
	if err := settings.Validate(); err != nil {
		fail("settings:", err)
	}
	if err := level.UnmarshalText([]byte(settings.LogLevel)); err == nil {
		levelVar.Set(level)
	}

	tlsOn := tlsMode != buckets.TLSOff

	// Resolve the admin password. An explicitly configured one always wins and
	// is never written to disk; otherwise nanos3 generates one on first run and
	// keeps it, so a restart does not lock the operator out.
	password, generated, err := registry.AdminPassword(*adminPass)
	if err != nil {
		fmt.Fprintln(os.Stderr, "nanos3: admin password:", err)
		os.Exit(1)
	}
	if *showPass {
		fmt.Println(password)
		return
	}
	if generated {
		where := filepath.Join(*dataDir, buckets.ConfigDir)
		if abs, absErr := filepath.Abs(where); absErr == nil {
			where = abs
		}
		banner([]string{
			"nanos3 is ready.",
			"",
			"  " + adminURL(listenAddr, tlsOn),
			"  password: " + password,
			"",
			"Stored in " + where,
			"Print it again with --show-password.",
		})
	}

	srv := server.New(server.Config{
		Registry: registry,
		Settings: settings,
		Locks:    locks,
		LogLevel: levelVar,
		Network:  server.NetworkInfo{Listen: listenAddr, TLS: tlsDescription(tlsMode, acmeHostName)},
		Logs:     logs,
		UI:       web.Dist(),
		Version:  version,
		// A password supplied by flag or environment cannot be changed from
		// the dashboard: the stored file would be ignored and the change
		// would silently do nothing.
		Admin: server.AdminConfig{Password: password, Fixed: *adminPass != ""},
	}, log)

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		log.Info("shutting down")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		httpSrv.Shutdown(ctx)
	}()

	// Hourly housekeeping across every bucket: expired trash and abandoned
	// multipart uploads.
	go func() {
		for {
			registry.Each(func(name string, st *store.Store) {
				if n, err := st.PurgeExpiredTrash(); err != nil {
					log.Warn("trash purge failed", "bucket", name, "err", err)
				} else if n > 0 {
					log.Info("purged expired trash", "bucket", name, "versions", n)
				}
				if n, err := st.CleanupUploads(mpTTL); err != nil {
					log.Warn("multipart cleanup failed", "bucket", name, "err", err)
				} else if n > 0 {
					log.Info("aborted stale multipart uploads", "bucket", name, "count", n)
				}
			})
			time.Sleep(time.Hour)
		}
	}()

	if scrubInterval > 0 {
		go func() {
			for {
				time.Sleep(scrubInterval)
				registry.Each(func(name string, st *store.Store) {
					res, err := st.Scrub()
					if err != nil {
						log.Error("scrub failed", "bucket", name, "err", err)
						return
					}
					for _, k := range res.Corrupt {
						log.Error("scrub: object corrupt", "bucket", name, "key", k)
					}
					log.Info("scrub complete", "bucket", name,
						"objects", res.Objects, "skipped", res.Skipped, "corrupt", len(res.Corrupt))
				})
			}
		}()
	}

	var used, trash int64
	registry.Each(func(_ string, st *store.Store) { used += st.Used(); trash += st.TrashUsed() })
	log.Info("nanos3 starting",
		"version", version, "listen", listenAddr, "data", *dataDir,
		"buckets", len(registry.Names()), "used", used, "trash", trash, "tls", tlsOn)

	switch tlsMode {
	case buckets.TLSTailscale:
		if *tsSocket != "" {
			tscert.TailscaledSocket = *tsSocket
		}
		if listenAddr == ":9000" { // untouched default: TLS implies the standard port
			httpSrv.Addr = ":443"
		}
		httpSrv.TLSConfig = &tls.Config{
			GetCertificate: (&tsCertCache{certs: map[string]*tls.Certificate{}}).getCertificate,
			MinVersion:     tls.VersionTLS12,
		}
		if ts, terr := tscert.GetStatus(context.Background()); terr != nil {
			log.Warn("tailscaled not reachable yet; certs will be fetched on first connection", "err", terr)
		} else if len(ts.CertDomains) > 0 {
			log.Info("tailscale TLS enabled", "host", ts.CertDomains[0], "listen", httpSrv.Addr)
		} else {
			log.Warn("tailscale TLS enabled but tailnet reports no cert domains — enable MagicDNS + HTTPS certificates in the admin console")
		}
		err = httpSrv.ListenAndServeTLS("", "")
	case buckets.TLSACME:
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: acmeHostPolicy(acmeHostName, registry),
			Cache:      autocert.DirCache(filepath.Join(registry.ConfigDirPath(), "acme")),
			Email:      *acmeEmail,
		}
		if listenAddr == ":9000" { // untouched default: ACME implies the standard TLS port
			httpSrv.Addr = ":443"
		}
		httpSrv.TLSConfig = m.TLSConfig()
		go func() {
			// HTTP-01 challenges plus a redirect for anything else on :80.
			if err := http.ListenAndServe(":80", m.HTTPHandler(nil)); err != nil {
				log.Warn("acme http listener failed (tls-alpn-01 on :443 still works)", "err", err)
			}
		}()
		log.Info("automatic TLS enabled", "host", acmeHostName, "listen", httpSrv.Addr)
		err = httpSrv.ListenAndServeTLS("", "")
	case buckets.TLSFiles:
		err = httpSrv.ListenAndServeTLS(*tlsCert, *tlsKey)
	default:
		err = httpSrv.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, "nanos3:", err)
		os.Exit(1)
	}
}

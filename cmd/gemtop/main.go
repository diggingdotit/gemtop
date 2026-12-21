// Package main implements gemtop, a zero-install, real-time terminal capacity
// monitor and local transparent reverse proxy gateway for the Google Gemini API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	// Embed IANA timezone database to support Pacific midnight rollover evaluations.
	_ "time/tzdata"

	"gemtop/internal/antigravity"
	"gemtop/internal/config"
	"gemtop/internal/proxy"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
	"gemtop/internal/tui"
)

// cliFlags holds parsed CLI flag values shared between canonical long flags and single-letter aliases.
type cliFlags struct {
	port             int
	profile          string
	configFile       string
	profilesFile     string
	override         string
	target           string
	timeout          int
	plain            bool
	noColor          bool
	stateFile        string
	resetState       bool
	autoPort         bool
	usageLog         string
	watchAntigravity bool
	agyUsageInterval int
	version          bool
	help             bool
}

// Global configuration flags bound to defaultFlags via registerFlags in init.
var (
	defaultFlags cliFlags

	flagPort             = &defaultFlags.port
	flagProfile          = &defaultFlags.profile
	flagConfigFile       = &defaultFlags.configFile
	flagProfilesFile     = &defaultFlags.profilesFile
	flagOverride         = &defaultFlags.override
	flagTarget           = &defaultFlags.target
	flagTimeout          = &defaultFlags.timeout
	flagPlain            = &defaultFlags.plain
	flagNoColor          = &defaultFlags.noColor
	flagStateFile        = &defaultFlags.stateFile
	flagResetState       = &defaultFlags.resetState
	flagAutoPort         = &defaultFlags.autoPort
	flagUsageLog         = &defaultFlags.usageLog
	flagWatchAntigravity = &defaultFlags.watchAntigravity
	flagAgyUsageInterval = &defaultFlags.agyUsageInterval
	flagVersion          = &defaultFlags.version
	flagV                = &defaultFlags.version
	flagHelp             = &defaultFlags.help
)

func init() {
	registerFlags(flag.CommandLine, &defaultFlags)
}

// registerFlags registers all canonical flags and their single-letter POSIX-style aliases on fs.
func registerFlags(fs *flag.FlagSet, opts *cliFlags) {
	fs.BoolVar(&opts.autoPort, "auto-port", false, "Automatically bind to the next available loopback port if target port is already in use")
	fs.BoolVar(&opts.autoPort, "a", false, "Shorthand for --auto-port")

	fs.StringVar(&opts.configFile, "config", "~/.gemtop.json", "Path to unified configuration JSON")
	fs.StringVar(&opts.configFile, "c", "~/.gemtop.json", "Shorthand for --config")

	fs.StringVar(&opts.profilesFile, "profiles-file", "~/.gemtop-profiles.json", "Path to legacy custom profiles JSON (optional)")
	fs.StringVar(&opts.profilesFile, "f", "~/.gemtop-profiles.json", "Shorthand for --profiles-file")

	fs.BoolVar(&opts.help, "help", false, "Show this help message and exit")
	fs.BoolVar(&opts.help, "h", false, "Shorthand for --help")

	fs.BoolVar(&opts.plain, "plain", false, "Non-interactive accessible plain stream log mode")
	fs.BoolVar(&opts.plain, "l", false, "Shorthand for --plain")

	fs.BoolVar(&opts.noColor, "no-color", false, "Strips all ANSI colors; activates monochrome layout")
	fs.BoolVar(&opts.noColor, "n", false, "Shorthand for --no-color")

	fs.StringVar(&opts.override, "override", "", "Ad-hoc limit override (e.g. model:rpm=30,rpd=3000)")
	fs.StringVar(&opts.override, "o", "", "Shorthand for --override")

	fs.IntVar(&opts.port, "port", 0, "Local loopback port (localhost:<port>)")
	fs.IntVar(&opts.port, "p", 0, "Shorthand for --port")

	fs.StringVar(&opts.profile, "profile", "", "Active quota profile (paid, free, or custom profile name)")
	fs.StringVar(&opts.profile, "P", "", "Shorthand for --profile")

	fs.BoolVar(&opts.resetState, "reset-state", false, "Start with a clean session state and clear any persisted state file")
	fs.BoolVar(&opts.resetState, "r", false, "Shorthand for --reset-state")

	fs.StringVar(&opts.stateFile, "state-file", "", "Custom path to session state JSON file (default ~/.gemtop-state.json or ~/.gemtop-state-<port>.json)")
	fs.StringVar(&opts.stateFile, "s", "", "Shorthand for --state-file")

	fs.StringVar(&opts.target, "target", "", "Target upstream URL (e.g. https://generativelanguage.googleapis.com)")
	fs.StringVar(&opts.target, "t", "", "Shorthand for --target")

	fs.IntVar(&opts.timeout, "timeout", 0, "Upstream response header timeout in seconds (default 60)")
	fs.IntVar(&opts.timeout, "T", 0, "Shorthand for --timeout")

	fs.StringVar(&opts.usageLog, "usage-log", "", "Append-only 0600 JSONL path for numeric completion telemetry")
	fs.StringVar(&opts.usageLog, "u", "", "Shorthand for --usage-log")

	fs.BoolVar(&opts.version, "version", false, "Print gemtop version and exit")
	fs.BoolVar(&opts.version, "v", false, "Shorthand for --version")

	fs.BoolVar(&opts.watchAntigravity, "watch-antigravity", true, "Passively tail local Antigravity transcript.jsonl files for live token usage (use -w=false to disable)")
	fs.BoolVar(&opts.watchAntigravity, "w", true, "Shorthand for --watch-antigravity")

	fs.IntVar(&opts.agyUsageInterval, "agy-usage-interval", -1, "Poll interval in seconds for `agy usage --output-format json` (default 15, min 5, 0 to disable)")
	fs.IntVar(&opts.agyUsageInterval, "U", -1, "Shorthand for --agy-usage-interval")

	fs.Usage = func() {
		printUsage(fs.Output())
	}
}

// printUsage writes grouped POSIX/GNU-style CLI flag documentation to w.
func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: gemtop [options]
(Both single-dash -flag and double-dash --flag forms are accepted.)

  -a, --auto-port
        Automatically bind to the next available loopback port if target port is already in use
  -c, --config string
        Path to unified configuration JSON (default "~/.gemtop.json")
  -f, --profiles-file string
        Path to legacy custom profiles JSON (optional) (default "~/.gemtop-profiles.json")
  -h, --help
        Show this help message and exit
  -l, --plain
        Non-interactive accessible plain stream log mode
  -n, --no-color
        Strips all ANSI colors; activates monochrome layout
  -o, --override string
        Ad-hoc limit override (e.g. model:rpm=30,rpd=3000)
  -p, --port int
        Local loopback port (localhost:<port>) (default 8080)
  -P, --profile string
        Active quota profile: paid, free, or custom (default "paid")
  -r, --reset-state
        Start with a clean session state and clear any persisted state file
  -s, --state-file string
        Custom path to session state JSON file (default ~/.gemtop-state.json or ~/.gemtop-state-<port>.json)
  -t, --target string
        Target upstream URL (default "https://generativelanguage.googleapis.com")
  -T, --timeout int
        Upstream response header timeout in seconds (default 60)
  -u, --usage-log string
        Append-only 0600 JSONL path for numeric completion telemetry
  -U, --agy-usage-interval int
        Poll interval in seconds for agy usage --output-format json (default 15, min 5, 0 to disable)
  -v, --version
        Print gemtop version and exit
  -w, --watch-antigravity
        Passively tail local Antigravity transcript.jsonl files (default true; use -w=false to disable)
`)
}

// healthResponse defines the JSON payload returned by GET /__gemtop/health.
type healthResponse struct {
	Status        string `json:"status"`
	Version       string `json:"version"`
	Port          int    `json:"port"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

func writeLocalJSON(rw http.ResponseWriter, req *http.Request, origin string, payload any) {
	if origin != "" {
		rw.Header().Set("Access-Control-Allow-Origin", origin)
		rw.Header().Add("Vary", "Origin")
	}
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")

	data, err := json.Marshal(payload)
	if err != nil {
		http.Error(rw, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	rw.WriteHeader(http.StatusOK)
	if req.Method == http.MethodHead {
		return
	}
	_, _ = rw.Write(append(data, '\n'))
}

// newGatewayHandler wraps proxyHandler with gemtop's loopback security guards,
// local CORS preflight handling for verified loopback browser origins, and
// internal gateway health/status endpoints.
func newGatewayHandler(proxyHandler http.Handler, allowedHosts []string, state *stats.GatewayState, port int) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Section 5.1: Host header validation (DNS rebinding guard).
		if !proxy.IsAllowedHost(req.Host, allowedHosts) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		// Section 5.2: Origin validation (Anti-CSRF / Drive-by cross-site attack guard).
		origin := req.Header.Get("Origin")
		if origin != "" && !proxy.IsAllowedOrigin(origin) {
			http.Error(rw, "Forbidden: Cross-origin request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Section 5.2: Fetch metadata cross-site guard.
		if fetchSite := req.Header.Get("Sec-Fetch-Site"); fetchSite == "cross-site" {
			http.Error(rw, "Forbidden: Cross-site request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Loopback CORS preflight handling: reply locally without forwarding upstream.
		if req.Method == http.MethodOptions && origin != "" {
			rw.Header().Set("Access-Control-Allow-Origin", origin)
			rw.Header().Set("Access-Control-Allow-Methods", proxy.CORSAllowMethods)
			rw.Header().Set("Access-Control-Allow-Headers", proxy.CORSAllowHeaders)
			rw.Header().Set("Vary", "Origin, Access-Control-Request-Method, Access-Control-Request-Headers")
			rw.WriteHeader(http.StatusNoContent)
			return
		}
		// Internal gateway endpoints: serve locally without proxying upstream or mutating metrics.
		switch req.URL.Path {
		case "/__gemtop/health":
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				if origin != "" {
					rw.Header().Set("Access-Control-Allow-Origin", origin)
					rw.Header().Add("Vary", "Origin")
				}
				rw.Header().Set("Allow", "GET, HEAD, OPTIONS")
				http.Error(rw, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			var uptimeSec int64
			if state != nil {
				uptimeSec = int64(state.Uptime(time.Now()).Seconds())
			}
			writeLocalJSON(rw, req, origin, healthResponse{
				Status:        "ok",
				Version:       config.AppVersion,
				Port:          port,
				UptimeSeconds: uptimeSec,
			})
			return

		case "/__gemtop/status":
			if req.Method != http.MethodGet && req.Method != http.MethodHead {
				if origin != "" {
					rw.Header().Set("Access-Control-Allow-Origin", origin)
					rw.Header().Add("Vary", "Origin")
				}
				rw.Header().Set("Allow", "GET, HEAD, OPTIONS")
				http.Error(rw, "Method Not Allowed", http.StatusMethodNotAllowed)
				return
			}
			var snap stats.StatusSnapshot
			if state != nil {
				snap = state.Snapshot(time.Now(), config.AppVersion, port)
			} else {
				snap = stats.StatusSnapshot{
					Version: config.AppVersion,
					Port:    port,
					Models:  make(map[string]stats.ModelSnapshot),
				}
			}
			writeLocalJSON(rw, req, origin, snap)
			return
		}
		proxyHandler.ServeHTTP(rw, req)
	})
}

// validateTargetURL validates that raw is an http/https URL with a non-empty host.
func validateTargetURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid target URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("invalid target URL scheme: %s (must be http or https)", u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, fmt.Errorf("invalid target URL %q: host must not be empty", raw)
	}
	return u, nil
}

// main initializes the gateway, starts the HTTP reverse proxy, and runs the TUI loop.
func main() {
	flag.Parse()

	if *flagHelp {
		printUsage(os.Stdout)
		return
	}

	if *flagVersion || *flagV {
		fmt.Printf("gemtop v%s\n", config.AppVersion)
		return
	}

	// Section 6: NO_COLOR Compliance.
	if os.Getenv("NO_COLOR") != "" || *flagNoColor {
		tui.SetColorEnabled(false)
	}

	// Section 4.2: America/Los_Angeles Pacific Time location for midnight rollover.
	pacificLoc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pacificLoc = time.FixedZone("PST", -8*3600)
	}

	// Load unified hybrid configuration (Embedded Defaults + ~/.gemtop.json overlay)
	cfg, cfgErr := config.LoadAppConfig(*flagConfigFile)
	if cfgErr != nil {
		log.Printf("Warning: failed to load config: %v", cfgErr)
		var defaultCfg config.AppConfig
		_ = json.Unmarshal([]byte(config.DefaultConfigJSON), &defaultCfg)
		cfg = &defaultCfg
		config.SetCurrentAppConfig(*cfg)
	}

	// Apply CLI flag overrides over config file settings (standard precedence)
	port := cfg.Port
	if *flagPort > 0 {
		port = *flagPort
	}
	if port <= 0 {
		port = 8080
	}

	// Section 6 & 7: Terminal raw mode guard and early signal trap before opening the TCP listener
	// so SIGINT/SIGTERM arriving immediately after port bind always triggers clean shutdown.
	fi, statErr := os.Stdin.Stat()
	isTerminal := statErr == nil && (fi.Mode()&os.ModeCharDevice) != 0

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sigChan)
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-sigChan:
			cancel()
		}
		// If a second termination signal arrives while shutting down, force terminal restoration and terminate immediately.
		select {
		case <-ctx.Done():
			return
		case <-sigChan:
			if isTerminal && !*flagPlain {
				terminal.RestoreTerminal()
			}
			os.Exit(130)
		}
	}()

	// Section 3.1 & 5.1: Dual-Stack loopback binding strictly to localhost with auto-port support.
	addr := "localhost:" + strconv.Itoa(port)
	listener, err := net.Listen("tcp", addr)
	if err != nil && *flagAutoPort && (strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE)) {
		originalPort := port
		for offset := 1; offset <= 10; offset++ {
			tryPort := originalPort + offset
			tryAddr := "localhost:" + strconv.Itoa(tryPort)
			if l, tryErr := net.Listen("tcp", tryAddr); tryErr == nil {
				listener = l
				port = tryPort
				addr = tryAddr
				err = nil
				fmt.Printf("ℹ️  Port %d was in use; auto-port bound to %s\n", originalPort, addr)
				break
			}
		}
	}
	if err != nil {
		// Section 10: Port collision handling.
		if strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE) {
			fmt.Fprintf(os.Stderr, "❌ Error: Port %d is in use. Run with -port=%d or use -auto-port\n", port, port+1)
			os.Exit(1)
		}
		log.Fatalf("Failed to bind on %s: %v", addr, err)
	}

	activeProfile := cfg.DefaultProfile
	if *flagProfile != "" {
		activeProfile = *flagProfile
	}
	if activeProfile == "" {
		activeProfile = "paid"
	}

	targetStr := cfg.Target
	if *flagTarget != "" {
		targetStr = *flagTarget
	}
	if targetStr == "" {
		targetStr = "https://generativelanguage.googleapis.com"
	}

	config.InitProfiles()
	config.LoadCustomProfiles(*flagProfilesFile)
	config.ApplyOverride(activeProfile, *flagOverride)
	driftDetected, driftLegacyModels, driftBaselineMajor := config.GetDriftStatus()

	// Multi-instance state isolation: defaults to ~/.gemtop-state.json (or ~/.gemtop-state-<port>.json for non-default ports)
	stateFilePath := config.ResolveStateFilePath(*flagStateFile, port)

	sortByMetric := config.SortByTokens
	if cfg.DefaultSortBy != "" {
		sortByMetric = cfg.DefaultSortBy
	}

	gatewayState := stats.NewGatewayState(activeProfile, driftDetected, driftLegacyModels, driftBaselineMajor)
	if cfg.AntigravityWeekStart != "" {
		anchor, err := config.ParseAntigravityWeekStart(cfg.AntigravityWeekStart)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: ignoring invalid antigravity_week_start (%v); using rolling 7d window\n", err)
		} else if anchor.Set {
			gatewayState.SetAntigravityAnchor(anchor)
		}
	}
	viewState := tui.NewViewState(sortByMetric)
	stateStore := stats.NewStateStore(stateFilePath, pacificLoc)

	watchAntigravity := cfg.ShouldWatchAntigravity()
	agyPollOverride := -1
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "w" || f.Name == "watch-antigravity" {
			watchAntigravity = *flagWatchAntigravity
		}
		if f.Name == "U" || f.Name == "agy-usage-interval" {
			agyPollOverride = *flagAgyUsageInterval
		}
	})
	if watchAntigravity {
		gatewayState.SetSources([]string{"Proxy", "Antigravity"})
	}

	gatewayState.OnClear = func() {
		_ = stateStore.Save(gatewayState)
	}

	if *flagResetState {
		_ = stateStore.Save(gatewayState)
	} else {
		stateStore.Load(gatewayState)
	}

	if *flagPlain {
		gatewayState.OnCompletion = func(model string, statusCode int, _ stats.UsageMetadata, _ bool) {
			tui.PrintPlainLog(gatewayState, model, statusCode)
		}
	}

	targetURL, err := validateTargetURL(targetStr)
	if err != nil {
		log.Fatalf("%v", err)
	}
	gatewayState.SetTargetHost(targetURL.Host)

	usageLogRaw := cfg.UsageLog
	if *flagUsageLog != "" {
		usageLogRaw = *flagUsageLog
	}
	var usageLogger *stats.UsageLogger
	if usageLogRaw != "" {
		var ulErr error
		usageLogger, ulErr = stats.NewUsageLogger(config.ExpandHome(usageLogRaw))
		if ulErr != nil {
			log.Fatalf("Invalid usage log path: %v", ulErr)
		}
		gatewayState.OnUsageLog = func(entry stats.UsageLogEntry) {
			_ = usageLogger.Write(entry)
		}
	}

	timeoutSec := 60
	if cfg.TimeoutSeconds > 0 {
		timeoutSec = cfg.TimeoutSeconds
	}
	if *flagTimeout > 0 {
		timeoutSec = *flagTimeout
	}

	proxyHandler := proxy.NewGatewayReverseProxy(targetURL, time.Duration(timeoutSec)*time.Second, gatewayState, config.GetProfileAPIKey)

	handler := newGatewayHandler(proxyHandler, cfg.AllowedHosts, gatewayState, port)

	// Section 5.5: HTTP server timeout hardening against slow connection starvation.
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB limit
	}

	var watcherWG sync.WaitGroup
	if watchAntigravity {
		watcher := antigravity.NewWatcher(func(model string, usage stats.UsageMetadata) {
			gatewayState.RecordCompletionWithSource(config.SourceAntigravity, model, http.StatusOK, usage, true, 0, "")
		})
		watcherWG.Add(1)
		go func() {
			defer watcherWG.Done()
			watcher.Run(ctx)
		}()

		usagePollInterval := cfg.ResolveAntigravityUsagePollSeconds(agyPollOverride)
		if usagePollInterval > 0 {
			poller := antigravity.NewUsagePoller(
				func(qSnap stats.AntigravityQuotaSnapshot) {
					gatewayState.SetAntigravityQuotas(qSnap)
				},
				antigravity.WithUsagePollInterval(usagePollInterval),
			)
			watcherWG.Add(1)
			go func() {
				defer watcherWG.Done()
				poller.Run(ctx)
			}()
		} else {
			gatewayState.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
				Available: false,
				Source:    "agy /usage",
				Reason:    "CLI polling disabled",
				UpdatedAt: time.Now().UTC(),
			})
		}
	}

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Proxy error: %v", err)
			cancel()
		}
	}()

	triggerRender := make(chan struct{}, 1)

	// Section 6 & 7: Instant responsive window resize via POSIX SIGWINCH signal.
	winchChan := make(chan os.Signal, 1)
	signal.Notify(winchChan, syscall.SIGWINCH)
	defer signal.Stop(winchChan)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-winchChan:
				select {
				case triggerRender <- struct{}{}:
				default:
				}
			}
		}
	}()

	rawModeActive := false
	if isTerminal && !*flagPlain {
		if _, err := terminal.SetRawMode(); err == nil {
			rawModeActive = true
			defer terminal.RestoreTerminal()
			defer terminal.RecoverWithTerminalRestore("main loop", nil)
			fmt.Print("\033[?1049h\033[?25l") // Enter alternate screen buffer and hide cursor.
			go tui.HandleKeypresses(gatewayState, viewState, cancel, triggerRender)
		}
	}

	refreshDuration := 1 * time.Second
	if cfg.RefreshIntervalMS > 0 {
		refreshDuration = time.Duration(cfg.RefreshIntervalMS) * time.Millisecond
	}
	ticker := time.NewTicker(refreshDuration)
	defer ticker.Stop()

	flushTicker := time.NewTicker(30 * time.Second)
	defer flushTicker.Stop()

	lastPacificDate := time.Now().In(pacificLoc).Format("2006-01-02")
	firstRender := true

	if !*flagPlain {
		fmt.Print("\033[2J\033[H")
	}

	renderScreen := func(now time.Time) {
		if *flagPlain {
			return
		}
		w, h := terminal.GetTerminalSize()
		if w < 80 || h < 24 {
			fmt.Print("\033[H\033[2J")
			fmt.Printf("[gemtop: Terminal too small (need 80x24, currently %dx%d). Enlarge window or run with -plain]\n", w, h)
			return
		}

		vs := viewState.Snapshot()
		var output string
		switch vs.ActiveModal {
		case tui.ModalQuotas:
			output = tui.RenderQuotaOverlay()
		case tui.ModalHelp:
			output = tui.RenderHelpOverlay()
		default:
			dashSnap := gatewayState.DashboardView(now)
			hasQuotas := dashSnap.AntigravityQuotas.Available && len(dashSnap.AntigravityQuotas.Groups) > 0
			if len(dashSnap.ProxyModels) == 0 && len(dashSnap.AntigravityModels) == 0 && len(dashSnap.Models) == 0 && !hasQuotas {
				output = tui.RenderEmptyState(dashSnap, port)
			} else {
				output = tui.RenderActiveDashboard(dashSnap, vs, port, h, now)
			}
		}

		fmt.Print("\033[H" + tui.FormatScreen(output))
	}

	for {
		select {
		case <-ctx.Done():
			shutdownCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = server.Shutdown(shutdownCtx)
			sCancel()
			watcherWG.Wait()
			if usageLogger != nil {
				_ = usageLogger.Close()
			}
			_ = stateStore.Save(gatewayState)
			if err := config.EnsureSecureConfigPermissions(*flagConfigFile); err != nil {
				log.Printf("warning: secure config permissions check: %v", err)
			}
			if rawModeActive {
				terminal.RestoreTerminal()
			}
			fmt.Println("\ngemtop: Clean shutdown completed.")
			return

		case <-flushTicker.C:
			_ = stateStore.Save(gatewayState)

		case <-triggerRender:
			renderScreen(time.Now())

		case now := <-ticker.C:
			stateStore.CheckMidnightRollover(gatewayState, &lastPacificDate)
			gatewayState.RecalculateWindows(now)

			if viewState.Snapshot().IsPaused && !firstRender {
				continue
			}
			firstRender = false
			renderScreen(now)
		}
	}
}

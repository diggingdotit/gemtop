// Package main implements gemtop, a zero-install, real-time terminal capacity
// monitor and local transparent reverse proxy gateway for the Google Gemini API.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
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
	initConfig       bool
	version          bool
	help             bool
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

	fs.BoolVar(&opts.initConfig, "init-config", false, "Write default configuration JSON to --config path (0600, refuses to overwrite) and exit")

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

func parseCLI(args []string, stderr io.Writer) (cliFlags, map[string]bool, error) {
	var opts cliFlags
	fs := flag.NewFlagSet("gemtop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	registerFlags(fs, &opts)
	if err := fs.Parse(args); err != nil {
		return cliFlags{}, nil, err
	}
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})
	return opts, visited, nil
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
      --init-config
        Write default configuration JSON to --config path (0600, refuses to overwrite) and exit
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

// bindLoopbackListener binds strictly to localhost:<port> with optional sequential auto-port fallback.
func bindLoopbackListener(port int, autoPort bool, stdout io.Writer) (net.Listener, int, error) {
	addr := "localhost:" + strconv.Itoa(port)
	listener, err := net.Listen("tcp", addr)
	if err != nil && autoPort && (strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE)) {
		originalPort := port
		for offset := 1; offset <= 10; offset++ {
			tryPort := originalPort + offset
			tryAddr := "localhost:" + strconv.Itoa(tryPort)
			if l, tryErr := net.Listen("tcp", tryAddr); tryErr == nil {
				_, _ = fmt.Fprintf(stdout, "ℹ️  Port %d was in use; auto-port bound to %s\n", originalPort, tryAddr)
				return l, tryPort, nil
			}
		}
	}
	if err != nil {
		if strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE) {
			return nil, 0, fmt.Errorf("❌ Error: Port %d is in use. Run with -port=%d or use -auto-port", port, port+1)
		}
		return nil, 0, fmt.Errorf("failed to bind on %s: %w", addr, err)
	}
	return listener, port, nil
}

// main delegates to run() so deferred cleanup and terminal restoration always execute cleanly.
func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run is the testable composition root for gemtop.
func run(parentCtx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	opts, visited, err := parseCLI(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if opts.help {
		printUsage(stdout)
		return nil
	}
	if opts.version {
		_, _ = fmt.Fprintf(stdout, "gemtop v%s\n", config.AppVersion)
		return nil
	}
	if opts.initConfig {
		createdPath, initErr := config.InitDefaultConfig(opts.configFile)
		if initErr != nil {
			return initErr
		}
		_, _ = fmt.Fprintf(stdout, "Created default config at %s (0600)\n", createdPath)
		return nil
	}

	// Section 6: NO_COLOR Compliance.
	renderer := tui.NewRenderer(os.Getenv("NO_COLOR") == "" && !opts.noColor)

	// Section 4.2: America/Los_Angeles Pacific Time location for midnight rollover.
	pacificLoc := config.PacificLocation()

	// Load unified hybrid configuration (Embedded Defaults + ~/.gemtop.json overlay).
	var cfgWarning string
	catalog, cfgErr := config.LoadCatalog(opts.configFile)
	if cfgErr != nil {
		cfgWarning = terminal.SanitizeTerminalString(cfgErr.Error())
		catalog = config.NewDefaultCatalog()
	}
	cfg := catalog.AppConfig()

	port := cfg.Port
	if opts.port > 0 {
		port = opts.port
	}
	if port <= 0 {
		port = 8080
	}

	isTerminal := false
	if f, ok := stdin.(*os.File); ok {
		if fi, statErr := f.Stat(); statErr == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
			isTerminal = true
		}
	}
	if cfgWarning != "" && (opts.plain || !isTerminal) {
		_, _ = fmt.Fprintf(stderr, "Warning: failed to load config (using defaults): %s\n", cfgWarning)
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var restoreOnce sync.Once
	restoreTerm := func() {
		if isTerminal && !opts.plain {
			restoreOnce.Do(terminal.RestoreTerminal)
		}
	}

	shutdownDone := make(chan struct{})
	defer close(shutdownDone)

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer signal.Stop(sigChan)
	go handleSignals(ctx, sigChan, shutdownDone, cancel, func() {
		restoreTerm()
		os.Exit(130)
	})

	listener, port, err := bindLoopbackListener(port, opts.autoPort, stdout)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()

	activeProfile := cfg.DefaultProfile
	if opts.profile != "" {
		activeProfile = opts.profile
	}
	if activeProfile == "" {
		activeProfile = "paid"
	}

	targetStr := cfg.Target
	if opts.target != "" {
		targetStr = opts.target
	}
	if targetStr == "" {
		targetStr = "https://generativelanguage.googleapis.com"
	}

	targetURL, err := validateTargetURL(targetStr)
	if err != nil {
		return err
	}

	appendConfigWarning := func(msg string) {
		if msg == "" {
			return
		}
		if cfgWarning != "" {
			cfgWarning += "; " + msg
		} else {
			cfgWarning = msg
		}
	}
	securePath := func(path string) {
		changed, prevPerm, secErr := config.EnsureSecureConfigPermissions(path)
		if secErr != nil {
			warn := terminal.SanitizeTerminalString(secErr.Error())
			appendConfigWarning(warn)
			if opts.plain || !isTerminal {
				_, _ = fmt.Fprintf(stderr, "Warning: %s\n", warn)
			}
			return
		}
		if changed && (opts.plain || !isTerminal) {
			targetPath := config.DefaultConfigPath()
			if strings.TrimSpace(path) != "" {
				targetPath = config.ExpandHome(path)
			}
			_, _ = fmt.Fprintf(stderr, "🔒 Secured %s permissions to 0600 (was %04o)\n", targetPath, prevPerm)
		}
	}

	if profErr := catalog.LoadCustomProfiles(opts.profilesFile); profErr != nil {
		profWarn := terminal.SanitizeTerminalString(profErr.Error())
		appendConfigWarning(profWarn)
		if opts.plain || !isTerminal {
			_, _ = fmt.Fprintf(stderr, "Warning: failed to load custom profiles: %s\n", profWarn)
		}
	}
	securePath(opts.configFile)
	if strings.TrimSpace(opts.profilesFile) != "" {
		securePath(opts.profilesFile)
	}
	if overrideErr := catalog.ApplyOverride(activeProfile, opts.override); overrideErr != nil {
		return fmt.Errorf("invalid -o override: %w", overrideErr)
	}
	driftDetected, driftLegacyModels, driftBaselineMajor := catalog.DriftStatus()

	stateFilePath := config.ResolveStateFilePath(opts.stateFile, port)
	sortByMetric := config.SortByTokens
	if cfg.DefaultSortBy != "" {
		sortByMetric = cfg.DefaultSortBy
	}

	gatewayState := stats.NewGatewayState(activeProfile, driftDetected, driftLegacyModels, driftBaselineMajor)
	gatewayState.SetCatalog(catalog)
	gatewayState.SetTargetHost(targetURL.Host)
	if cfg.Spend10mWarnUSD > 0 {
		gatewayState.SetSpend10mWarnUSD(cfg.Spend10mWarnUSD)
	}

	if cfg.AntigravityWeekStart != "" {
		anchor, anchorErr := config.ParseAntigravityWeekStart(cfg.AntigravityWeekStart)
		if anchorErr != nil {
			anchorWarn := terminal.SanitizeTerminalString(fmt.Sprintf("ignoring invalid antigravity_week_start (%v); using rolling 7d window", anchorErr))
			appendConfigWarning(anchorWarn)
			if opts.plain || !isTerminal {
				_, _ = fmt.Fprintf(stderr, "Warning: %s\n", anchorWarn)
			}
		} else if anchor.Set {
			catalog.SetWeeklyAnchor(anchor)
			gatewayState.SetAntigravityAnchor(anchor)
		}
	}
	if cfgWarning != "" {
		gatewayState.SetConfigWarning(cfgWarning)
	}

	viewState := tui.NewViewState(sortByMetric)
	stateStore := stats.NewStateStore(stateFilePath, pacificLoc)

	watchAntigravity := cfg.ShouldWatchAntigravity()
	if visited["w"] || visited["watch-antigravity"] {
		watchAntigravity = opts.watchAntigravity
	}
	agyPollOverride := -1
	if visited["U"] || visited["agy-usage-interval"] {
		agyPollOverride = opts.agyUsageInterval
	}
	if watchAntigravity {
		gatewayState.SetSources([]string{"Proxy", "Antigravity"})
	}

	gatewayState.OnClear = func() {
		_ = stateStore.Save(gatewayState)
	}
	if opts.resetState {
		_ = stateStore.Save(gatewayState)
	} else {
		stateStore.Load(gatewayState)
	}

	if opts.plain {
		plainLog := tui.NewPlainLogger(stdout)
		gatewayState.OnCompletionWithSource = func(source, model string, statusCode int, _ stats.UsageMetadata, _ bool) {
			plainLog.LogForSource(gatewayState, catalog, source, model, statusCode)
		}
	}

	usageLogRaw := cfg.UsageLog
	if opts.usageLog != "" {
		usageLogRaw = opts.usageLog
	}
	var usageLogger *stats.UsageLogger
	if usageLogRaw != "" {
		var ulErr error
		usageLogger, ulErr = stats.NewUsageLogger(config.ExpandHome(usageLogRaw))
		if ulErr != nil {
			return fmt.Errorf("invalid usage log path: %w", ulErr)
		}
		gatewayState.OnUsageLog = func(entry stats.UsageLogEntry) {
			_ = usageLogger.Write(entry)
		}
	}

	timeoutSec := 60
	if cfg.TimeoutSeconds > 0 {
		timeoutSec = cfg.TimeoutSeconds
	}
	if opts.timeout > 0 {
		timeoutSec = opts.timeout
	}

	proxyHandler := proxy.NewGatewayReverseProxy(targetURL, time.Duration(timeoutSec)*time.Second, gatewayState, catalog, cfg.AllowedHosts)
	handler := proxy.NewGatewayHandler(proxyHandler, cfg.AllowedHosts, gatewayState, port)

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
		if serveErr := server.Serve(listener); serveErr != nil && serveErr != http.ErrServerClosed {
			_, _ = fmt.Fprintf(stderr, "Proxy error: %v\n", serveErr)
			cancel()
		}
	}()

	triggerRender := make(chan struct{}, 1)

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

	if isTerminal && !opts.plain {
		if rawErr := terminal.SetRawMode(); rawErr == nil {
			defer restoreTerm()
			defer terminal.RecoverWithTerminalRestore("main loop", nil)
			_, _ = fmt.Fprint(stdout, "\033[?1049h\033[?25l") // Enter alternate screen buffer and hide cursor.
			go tui.HandleKeypresses(gatewayState, viewState, catalog, cancel, triggerRender)
		}
	}

	refreshDuration := 1 * time.Second
	if cfg.RefreshIntervalMS > 0 {
		refreshDuration = time.Duration(cfg.RefreshIntervalMS) * time.Millisecond
	}

	runEventLoop(ctx, eventLoopParams{
		opts:            opts,
		port:            port,
		stdout:          stdout,
		stderr:          stderr,
		pacificLoc:      pacificLoc,
		refreshDuration: refreshDuration,
		catalog:         catalog,
		renderer:        renderer,
		gatewayState:    gatewayState,
		viewState:       viewState,
		stateStore:      stateStore,
		server:          server,
		usageLogger:     usageLogger,
		watcherWG:       &watcherWG,
		triggerRender:   triggerRender,
		restoreTerminal: restoreTerm,
	})
	return nil
}

func handleSignals(ctx context.Context, sigChan <-chan os.Signal, shutdownDone <-chan struct{}, cancel context.CancelFunc, onForceExit func()) {
	select {
	case <-ctx.Done():
		return
	case <-sigChan:
		cancel()
	}
	select {
	case <-shutdownDone:
		return
	case <-sigChan:
		if onForceExit != nil {
			onForceExit()
		}
	}
}

type eventLoopParams struct {
	opts            cliFlags
	port            int
	stdout          io.Writer
	stderr          io.Writer
	pacificLoc      *time.Location
	refreshDuration time.Duration
	catalog         *config.Catalog
	renderer        *tui.Renderer
	gatewayState    *stats.GatewayState
	viewState       *tui.ViewState
	stateStore      *stats.StateStore
	server          *http.Server
	usageLogger     *stats.UsageLogger
	watcherWG       *sync.WaitGroup
	triggerRender   <-chan struct{}
	restoreTerminal func()
}

func runEventLoop(ctx context.Context, p eventLoopParams) {
	ticker := time.NewTicker(p.refreshDuration)
	defer ticker.Stop()

	flushTicker := time.NewTicker(30 * time.Second)
	defer flushTicker.Stop()

	stderr := p.stderr
	if stderr == nil {
		stderr = io.Discard
	}

	lastPacificDate := time.Now().In(p.pacificLoc).Format("2006-01-02")

	renderScreen := func(now time.Time) {
		if p.opts.plain {
			return
		}
		w, h := terminal.GetTerminalSize()
		if w < tui.MinTermCols || h < tui.MinTermRows {
			_, _ = fmt.Fprint(p.stdout, "\033[H\033[2J")
			_, _ = fmt.Fprintf(p.stdout, "[gemtop: Terminal too small (need %dx%d, currently %dx%d). Enlarge window or run with -plain]\n",
				tui.MinTermCols, tui.MinTermRows, w, h)
			return
		}

		vs := p.viewState.Snapshot()
		var output string
		switch vs.ActiveModal {
		case tui.ModalQuotas:
			output = tui.RenderQuotaOverlay()
		case tui.ModalHelp:
			output = tui.RenderHelpOverlay()
		default:
			dashSnap := p.gatewayState.DashboardView(now)
			hasQuotas := dashSnap.AntigravityQuotas.Available && len(dashSnap.AntigravityQuotas.Groups) > 0
			if len(dashSnap.ProxyModels) == 0 && len(dashSnap.AntigravityModels) == 0 && !hasQuotas {
				output = tui.RenderEmptyState(dashSnap, p.catalog, p.port)
			} else {
				output = p.renderer.RenderActiveDashboard(dashSnap, vs, p.catalog, p.port, h, now)
			}
		}

		_, _ = fmt.Fprint(p.stdout, "\033[H"+tui.FormatScreen(output))
	}

	if !p.opts.plain && ctx.Err() == nil {
		_, _ = fmt.Fprint(p.stdout, "\033[2J\033[H")
		renderScreen(time.Now())
	}

	for {
		select {
		case <-ctx.Done():
			var shutdownWarnings []string
			shutdownCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if err := p.server.Shutdown(shutdownCtx); err != nil {
				shutdownWarnings = append(shutdownWarnings, fmt.Sprintf("graceful HTTP shutdown failed (%v); forcing close", err))
				_ = p.server.Close()
			}
			sCancel()
			p.watcherWG.Wait()
			if p.usageLogger != nil {
				if err := p.usageLogger.Close(); err != nil {
					shutdownWarnings = append(shutdownWarnings, fmt.Sprintf("failed to close usage log: %v", err))
				}
			}
			if err := p.stateStore.Save(p.gatewayState); err != nil {
				shutdownWarnings = append(shutdownWarnings, fmt.Sprintf("failed to save state on shutdown: %v", err))
			}
			if p.restoreTerminal != nil {
				p.restoreTerminal()
			}
			for _, cfgPath := range []string{p.opts.configFile, p.opts.profilesFile} {
				if cfgPath == p.opts.profilesFile && strings.TrimSpace(cfgPath) == "" {
					continue
				}
				changed, prevPerm, err := config.EnsureSecureConfigPermissions(cfgPath)
				if err != nil {
					shutdownWarnings = append(shutdownWarnings, fmt.Sprintf("secure config permissions check: %v", err))
				} else if changed {
					targetPath := config.DefaultConfigPath()
					if strings.TrimSpace(cfgPath) != "" {
						targetPath = config.ExpandHome(cfgPath)
					}
					_, _ = fmt.Fprintf(stderr, "🔒 Secured %s permissions to 0600 (was %04o)\n", targetPath, prevPerm)
				}
			}
			for _, w := range shutdownWarnings {
				_, _ = fmt.Fprintf(stderr, "warning: %s\n", w)
			}
			_, _ = fmt.Fprintln(p.stdout, "\ngemtop: Clean shutdown completed.")
			return

		case <-flushTicker.C:
			_ = p.stateStore.Save(p.gatewayState)

		case <-p.triggerRender:
			renderScreen(time.Now())

		case now := <-ticker.C:
			p.stateStore.CheckMidnightRollover(p.gatewayState, &lastPacificDate)
			p.gatewayState.RecalculateWindows(now)

			if p.viewState.Snapshot().IsPaused {
				continue
			}
			renderScreen(now)
		}
	}
}

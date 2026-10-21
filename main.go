// Package main implements gemtop, a zero-install, real-time terminal capacity
// monitor and local transparent reverse proxy gateway for the Google Gemini API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	// Embed IANA timezone database to support Pacific midnight rollover evaluations.
	_ "time/tzdata"
)

// Global configuration flags and runtime state.
var (
	flagPort         = flag.Int("port", 0, "Local loopback port (localhost:<port>)")
	flagProfile      = flag.String("profile", "", "Active quota profile (paid, free, or custom profile name)")
	flagConfigFile   = flag.String("config", "~/.gemtop.json", "Path to unified configuration JSON")
	flagProfilesFile = flag.String("profiles-file", "~/.gemtop-profiles.json", "Path to legacy custom profiles JSON (optional)")
	flagOverride     = flag.String("override", "", "Ad-hoc limit override (e.g. model:rpm=30,rpd=3000)")
	flagTarget       = flag.String("target", "", "Target upstream URL (e.g. https://generativelanguage.googleapis.com)")
	flagTimeout      = flag.Int("timeout", 0, "Upstream response header timeout in seconds (default 60)")
	flagPlain        = flag.Bool("plain", false, "Non-interactive accessible stream mode")
	flagNoColor      = flag.Bool("no-color", false, "Strips all ANSI colors; activates monochrome layout")
	flagStateFile    = flag.String("state-file", "", "Custom path to session state JSON file (default ~/.gemtop-state.json or ~/.gemtop-state-<port>.json)")
	flagAutoPort     = flag.Bool("auto-port", false, "Automatically bind to the next available loopback port if target port is already in use")

	keySanitizer = regexp.MustCompile(`([?&]key=)[^&]+`)
	pacificLoc   *time.Location
	stateFile    string
	colorEnabled = true
)

// main initializes the gateway, starts the HTTP reverse proxy, and runs the TUI loop.
func main() {
	flag.Parse()

	// Section 6.3: NO_COLOR Compliance.
	if os.Getenv("NO_COLOR") != "" || *flagNoColor {
		colorEnabled = false
	}

	// Section 4.3: America/Los_Angeles Pacific Time location for midnight rollover.
	var err error
	pacificLoc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pacificLoc = time.FixedZone("PST", -8*3600)
	}

	// Load unified hybrid configuration (Embedded Defaults + ~/.gemtop.json overlay)
	cfg, cfgErr := loadAppConfig(*flagConfigFile)
	if cfgErr != nil {
		log.Printf("Warning: failed to load config: %v", cfgErr)
		var defaultCfg AppConfig
		_ = json.Unmarshal([]byte(defaultConfigJSON), &defaultCfg)
		cfg = &defaultCfg
	}
	appConfig = *cfg

	// Apply CLI flag overrides over config file settings (standard precedence)
	port := appConfig.Port
	if *flagPort > 0 {
		port = *flagPort
	}
	if port <= 0 {
		port = 8080
	}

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
		// Section 6.8: Port collision handling.
		if strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE) {
			fmt.Fprintf(os.Stderr, "❌ Error: Port %d is in use. Run with -port=%d or use -auto-port\n", port, port+1)
			os.Exit(1)
		}
		log.Fatalf("Failed to bind on %s: %v", addr, err)
	}

	activeProfile := appConfig.DefaultProfile
	if *flagProfile != "" {
		activeProfile = *flagProfile
	}
	if activeProfile == "" {
		activeProfile = "paid"
	}

	targetStr := appConfig.Target
	if *flagTarget != "" {
		targetStr = *flagTarget
	}
	if targetStr == "" {
		targetStr = "https://generativelanguage.googleapis.com"
	}

	initProfiles()
	loadCustomProfiles(*flagProfilesFile)
	applyOverride(activeProfile, *flagOverride)

	// Multi-instance state isolation: defaults to ~/.gemtop-state.json (or ~/.gemtop-state-<port>.json for non-default ports)
	stateFile = resolveStateFilePath(*flagStateFile, port)

	sortByMetric := "tokens"
	if appConfig.DefaultSortBy != "" {
		sortByMetric = appConfig.DefaultSortBy
	}

	gatewayState := &GatewayState{
		Models:               make(map[string]*ModelStats),
		StartTime:            time.Now(),
		SortBy:               sortByMetric,
		CurrentProfile:       activeProfile,
		HasDeprecatedModels:  driftDetected,
		DeprecatedModels:     driftLegacyModels,
		BaselineMajorVersion: driftBaselineMajor,
	}

	loadDiskState(gatewayState)

	targetURL, err := url.Parse(targetStr)
	if err != nil {
		log.Fatalf("Invalid target URL: %v", err)
	}
	if targetURL.Scheme != "https" && targetURL.Scheme != "http" {
		log.Fatalf("Invalid target URL scheme: %s (must be http or https)", targetURL.Scheme)
	}

	timeoutSec := 60
	if appConfig.TimeoutSeconds > 0 {
		timeoutSec = appConfig.TimeoutSeconds
	}
	if *flagTimeout > 0 {
		timeoutSec = *flagTimeout
	}

	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.FlushInterval = -1 // Section 3.3: Streaming flush.
	proxy.Transport = &http.Transport{
		DisableCompression:    true, // Prevents automatic gzip injection.
		ResponseHeaderTimeout: time.Duration(timeoutSec) * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	}

	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.Host = targetURL.Host
		req.Header.Del("Accept-Encoding") // Section 3.2: Gzip prevention.

		// Fallback: If client did not provide an API key in query params or headers,
		// inject key from active profile, appConfig, or ambient environment variables ONLY for safe local non-cross-origin requests.
		if req.URL.Query().Get("key") == "" && req.Header.Get("x-goog-api-key") == "" && req.Header.Get("Authorization") == "" {
			if isAllowedOrigin(req.Header.Get("Origin")) && req.Header.Get("Sec-Fetch-Site") != "cross-site" {
				keyToInject := ""
				profilesLock.RLock()
				if prof, ok := profiles[activeProfile]; ok && prof.APIKey != "" {
					keyToInject = prof.APIKey
				}
				profilesLock.RUnlock()
				if keyToInject == "" && appConfig.APIKey != "" {
					keyToInject = appConfig.APIKey
				}
				if keyToInject == "" {
					keyToInject = os.Getenv("GEMINI_API_KEY")
				}
				if keyToInject == "" {
					keyToInject = os.Getenv("GOOGLE_API_KEY")
				}
				if keyToInject != "" {
					req.Header.Set("x-goog-api-key", keyToInject)
				}
			}
		}
	}

	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, _ error) {
		gatewayState.Lock()
		gatewayState.Total5xx++
		sanitizedURL := sanitizeURL(req.URL.String())
		errMsg := fmt.Sprintf("502 Bad Gateway (Upstream error for %s)", sanitizedURL)
		if len(errMsg) > 60 {
			errMsg = errMsg[:57] + "..."
		}
		gatewayState.LastClientError = errMsg
		gatewayState.LastClientTime = time.Now()
		gatewayState.Unlock()

		http.Error(rw, "Bad Gateway: Upstream connection error", http.StatusBadGateway)
	}

	proxy.ModifyResponse = func(res *http.Response) error {
		modelName := resolveModelName(res.Request.URL.Path)
		res.Body = newInspectingReadCloser(res.Body, res.StatusCode, modelName, res.Header, gatewayState)
		return nil
	}

	handler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Section 5.2: Host header validation (DNS rebinding guard).
		if !isAllowedHost(req.Host) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		// Section 5.3: Origin validation (Anti-CSRF / Drive-by cross-site attack guard).
		if origin := req.Header.Get("Origin"); origin != "" && !isAllowedOrigin(origin) {
			http.Error(rw, "Forbidden: Cross-origin request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Section 5.3: Fetch metadata cross-site guard.
		if fetchSite := req.Header.Get("Sec-Fetch-Site"); fetchSite == "cross-site" {
			http.Error(rw, "Forbidden: Cross-site request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(rw, req)
	})

	// Section 5.7: HTTP server timeout hardening against slow connection starvation.
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB limit
	}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Proxy error: %v", err)
			cancel()
		}
	}()

	// Section 6.1: Terminal raw mode guard.
	fi, err := os.Stdin.Stat()
	isTerminal := err == nil && (fi.Mode()&os.ModeCharDevice) != 0

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		<-sigChan
		cancel()
		// If a second termination signal arrives while shutting down, force terminal restoration and terminate immediately.
		<-sigChan
		if isTerminal && !*flagPlain {
			restoreTerminal()
		}
		os.Exit(130)
	}()

	triggerRender := make(chan struct{}, 1)

	// Section 6.1: Instant responsive window resize via POSIX SIGWINCH signal.
	winchChan := make(chan os.Signal, 1)
	signal.Notify(winchChan, syscall.SIGWINCH)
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

	if isTerminal && !*flagPlain {
		if _, err := setRawMode(); err == nil {
			defer restoreTerminal()
			defer recoverWithTerminalRestore("main loop", nil)
			fmt.Print("\033[?1049h\033[?25l") // Enter alternate screen buffer and hide cursor.
		}
		go handleKeypresses(gatewayState, cancel, triggerRender)
	}

	refreshDuration := 1 * time.Second
	if appConfig.RefreshIntervalMS > 0 {
		refreshDuration = time.Duration(appConfig.RefreshIntervalMS) * time.Millisecond
	}
	ticker := time.NewTicker(refreshDuration)
	defer ticker.Stop()

	flushTicker := time.NewTicker(30 * time.Second)
	defer flushTicker.Stop()

	lastPacificDate := ""
	firstRender := true

	if !*flagPlain {
		fmt.Print("\033[2J\033[H")
	}

	renderScreen := func() {
		if *flagPlain {
			return
		}
		w, h := getTerminalSize()
		if w < 80 || h < 24 {
			fmt.Print("\033[H\033[2J")
			fmt.Printf("[gemtop: Terminal too small (need 80x24, currently %dx%d). Enlarge window or run with -plain]\n", w, h)
			return
		}

		gatewayState.RLock()
		showHelp := gatewayState.ShowHelp
		showQuotas := gatewayState.ShowQuotas
		modelCount := len(gatewayState.Models)
		gatewayState.RUnlock()

		var output string
		if showQuotas {
			output = renderQuotaOverlay()
		} else if showHelp {
			output = renderHelpOverlay()
		} else if modelCount == 0 {
			output = renderEmptyState(gatewayState, port)
		} else {
			output = renderActiveDashboard(gatewayState, port, h)
		}

		fmt.Print("\033[H" + formatScreen(output))
	}

	for {
		select {
		case <-ctx.Done():
			saveDiskState(gatewayState)
			if err := ensureSecureConfigPermissions(); err != nil {
				log.Printf("warning: secure config permissions check: %v", err)
			}
			if !*flagPlain && isTerminal {
				restoreTerminal()
			}
			shutdownCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = server.Shutdown(shutdownCtx)
			sCancel()
			fmt.Println("\ngemtop: Clean shutdown completed.")
			return

		case <-flushTicker.C:
			saveDiskState(gatewayState)

		case <-triggerRender:
			renderScreen()

		case now := <-ticker.C:
			checkPacificMidnightRollover(gatewayState, &lastPacificDate)
			gatewayState.recalculateWindows(now)

			gatewayState.RLock()
			isPaused := gatewayState.IsPaused
			gatewayState.RUnlock()

			if isPaused && !firstRender {
				continue
			}
			firstRender = false
			renderScreen()
		}
	}
}

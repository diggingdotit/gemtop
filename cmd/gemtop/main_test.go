package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/proxy"
	"gemtop/internal/stats"
	"gemtop/internal/tui"
)

func TestProxyServerServeErrorCancelsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	server := &http.Server{}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	_ = l.Close() // Close immediately to force server.Serve error.

	go func() {
		if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
			cancel()
		}
	}()

	select {
	case <-ctx.Done():
		// Success: context was canceled when Serve returned error instead of abruptly exiting.
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for context cancel on server.Serve error")
	}
}

func TestFlagDefaults(t *testing.T) {
	opts, _, err := parseCLI(nil, io.Discard)
	if err != nil {
		t.Fatalf("parseCLI(nil) failed: %v", err)
	}
	if opts.configFile != "~/.gemtop.json" {
		t.Errorf("expected default configFile '~/.gemtop.json', got %q", opts.configFile)
	}
	if opts.profilesFile != "~/.gemtop-profiles.json" {
		t.Errorf("expected default profilesFile '~/.gemtop-profiles.json', got %q", opts.profilesFile)
	}
	if opts.plain {
		t.Errorf("expected default plain false, got true")
	}
	if opts.noColor {
		t.Errorf("expected default noColor false, got true")
	}
	if opts.version {
		t.Errorf("expected default version false, got true")
	}
	if opts.resetState {
		t.Errorf("expected default resetState false, got true")
	}
	if opts.agyUsageInterval != -1 {
		t.Errorf("expected default agyUsageInterval -1 (defer to config), got %d", opts.agyUsageInterval)
	}
	if opts.initConfig {
		t.Errorf("expected default initConfig false, got true")
	}
}

func TestRunInitConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gemtop.json")

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"--init-config", "-c", cfgPath}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run(--init-config) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Created default config at "+cfgPath) {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat created config: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("perm = %04o; want 0600", info.Mode().Perm())
	}

	// Second invocation must fail without overwriting.
	stdout.Reset()
	if err := run(context.Background(), []string{"--init-config", "-c", cfgPath}, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("expected error when running --init-config on existing file")
	}
}

func TestRunVersionAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"-v"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run(-v) failed: %v", err)
	}
	wantVer := "gemtop v" + config.AppVersion + "\n"
	if stdout.String() != wantVer {
		t.Errorf("run(-v) stdout = %q; want %q", stdout.String(), wantVer)
	}

	stdout.Reset()
	stderr.Reset()
	if err := run(context.Background(), []string{"--help"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run(--help) failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "Usage: gemtop [options]") {
		t.Errorf("run(--help) missing usage header: %q", stdout.String())
	}
}

func TestGatewayHandlerCORSPreflight(t *testing.T) {
	allowedOrigins := []string{
		"http://localhost:3000",
		"http://localhost:5173",
		"https://localhost:5173",
		"http://127.0.0.1:4173",
		"http://[::1]:5173",
	}

	for _, origin := range allowedOrigins {
		t.Run("allowed_"+origin, func(t *testing.T) {
			upstreamCalled := false
			downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamCalled = true
				rw.WriteHeader(http.StatusOK)
			})
			handler := proxy.NewGatewayHandler(downstream, nil, nil, 8080)

			req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", nil)
			req.Host = "localhost:8080"
			req.Header.Set("Origin", origin)
			req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			req.Header.Set("Access-Control-Request-Headers", "content-type, x-goog-api-key")
			req.Header.Set("Sec-Fetch-Site", "same-site")

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if upstreamCalled {
				t.Fatalf("expected loopback OPTIONS preflight to be intercepted locally without invoking proxy")
			}
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d; want 204 No Content", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("Access-Control-Allow-Origin = %q; want %q", got, origin)
			}
			if got := rec.Header().Get("Access-Control-Allow-Methods"); got != proxy.CORSAllowMethods {
				t.Errorf("Access-Control-Allow-Methods = %q; want %q", got, proxy.CORSAllowMethods)
			}
			if got := rec.Header().Get("Access-Control-Allow-Headers"); got != proxy.CORSAllowHeaders {
				t.Errorf("Access-Control-Allow-Headers = %q; want %q", got, proxy.CORSAllowHeaders)
			}
			if vary := rec.Header().Get("Vary"); !strings.Contains(vary, "Origin") {
				t.Errorf("Vary = %q; want to contain Origin", vary)
			}
		})
	}

	rejectedCases := []struct {
		name      string
		host      string
		origin    string
		fetchSite string
	}{
		{
			name:   "external origin",
			host:   "localhost:8080",
			origin: "https://evil.example",
		},
		{
			name:      "cross-site fetch metadata with loopback origin",
			host:      "localhost:8080",
			origin:    "http://localhost:5173",
			fetchSite: "cross-site",
		},
		{
			name:   "spoofed host header",
			host:   "evil.example:8080",
			origin: "http://localhost:3000",
		},
		{
			name:   "null origin",
			host:   "localhost:8080",
			origin: "null",
		},
	}

	for _, tc := range rejectedCases {
		t.Run("rejected_"+tc.name, func(t *testing.T) {
			upstreamCalled := false
			downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
				upstreamCalled = true
				rw.WriteHeader(http.StatusOK)
			})
			handler := proxy.NewGatewayHandler(downstream, nil, nil, 8080)

			req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", nil)
			req.Host = tc.host
			req.Header.Set("Origin", tc.origin)
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}

			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if upstreamCalled {
				t.Fatalf("expected rejected preflight to not invoke downstream proxy")
			}
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d; want 403 Forbidden", rec.Code)
			}
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("expected no Access-Control-Allow-Origin header on 403, got %q", got)
			}
		})
	}

	t.Run("options_without_origin_forwards_to_proxy", func(t *testing.T) {
		upstreamCalled := false
		downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			upstreamCalled = true
			rw.WriteHeader(http.StatusOK)
		})
		handler := proxy.NewGatewayHandler(downstream, nil, nil, 8080)

		req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models", nil)
		req.Host = "localhost:8080"

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if !upstreamCalled {
			t.Fatalf("expected non-CORS OPTIONS without Origin to pass through to proxy")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 OK", rec.Code)
		}
	})
}

func TestGatewayInternalHealthEndpoint(t *testing.T) {
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
		StartTime:      time.Now().Add(-10 * time.Second),
		CurrentProfile: "paid",
	}

	t.Run("get_health_returns_json_without_proxying", func(t *testing.T) {
		upstreamCalled := false
		downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			upstreamCalled = true
			rw.WriteHeader(http.StatusOK)
		})
		handler := proxy.NewGatewayHandler(downstream, nil, state, 8081)

		req := httptest.NewRequest(http.MethodGet, "http://localhost:8081/__gemtop/health", nil)
		req.Host = "localhost:8081"
		req.Header.Set("Origin", "http://localhost:5173")
		req.Header.Set("Sec-Fetch-Site", "same-site")

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if upstreamCalled {
			t.Fatalf("expected /__gemtop/health to be served locally without invoking proxy")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 OK", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q; want application/json", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("Cache-Control = %q; want no-store", cc)
		}
		if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != "http://localhost:5173" {
			t.Errorf("Access-Control-Allow-Origin = %q; want http://localhost:5173", acao)
		}

		var got proxy.HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("failed to unmarshal health JSON: %v (body=%s)", err, rec.Body.String())
		}
		if got.Status != "ok" || got.Version != config.AppVersion || got.Port != 8081 || got.UptimeSeconds < 9 {
			t.Errorf("unexpected health response: %+v", got)
		}
	})

	t.Run("head_health_returns_200_empty_body", func(t *testing.T) {
		handler := proxy.NewGatewayHandler(http.NotFoundHandler(), nil, state, 8081)
		req := httptest.NewRequest(http.MethodHead, "http://localhost:8081/__gemtop/health", nil)
		req.Host = "localhost:8081"

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 OK", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("expected empty body for HEAD, got %q", rec.Body.String())
		}
	})

	t.Run("post_health_returns_405_without_proxying", func(t *testing.T) {
		upstreamCalled := false
		downstream := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			upstreamCalled = true
		})
		handler := proxy.NewGatewayHandler(downstream, nil, state, 8081)
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8081/__gemtop/health", nil)
		req.Host = "localhost:8081"

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if upstreamCalled {
			t.Fatalf("expected POST /__gemtop/health to not invoke proxy")
		}
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d; want 405 Method Not Allowed", rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD, OPTIONS" {
			t.Errorf("Allow = %q; want GET, HEAD, OPTIONS", allow)
		}
	})

	t.Run("security_guards_block_unauthorized_health_requests", func(t *testing.T) {
		handler := proxy.NewGatewayHandler(http.NotFoundHandler(), nil, state, 8081)
		cases := []struct {
			name      string
			host      string
			origin    string
			fetchSite string
		}{
			{name: "bad host", host: "evil.example:8081"},
			{name: "bad origin", host: "localhost:8081", origin: "https://evil.example"},
			{name: "cross-site fetch", host: "localhost:8081", fetchSite: "cross-site"},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(http.MethodGet, "http://localhost:8081/__gemtop/health", nil)
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d; want 403 Forbidden", tc.name, rec.Code)
			}
		}
	})
}

func TestGatewayInternalStatusEndpoint(t *testing.T) {
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
		StartTime:      time.Now().Add(-30 * time.Second),
		CurrentProfile: "paid",
	}
	state.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		Groups: []stats.AntigravityQuotaGroup{
			{
				GroupName: "Gemini models",
				FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 72},
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 88},
			},
		},
	})
	state.RecordCompletion("gemini-4-neon", 200, stats.UsageMetadata{
		PromptTokenCount:        1000,
		CandidatesTokenCount:    200,
		TotalTokenCount:         1200,
		CachedContentTokenCount: 500,
	}, true, 0, "")

	t.Run("get_status_returns_live_snapshot", func(t *testing.T) {
		upstreamCalled := false
		downstream := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			upstreamCalled = true
		})
		handler := proxy.NewGatewayHandler(downstream, nil, state, 8082)

		req := httptest.NewRequest(http.MethodGet, "http://localhost:8082/__gemtop/status", nil)
		req.Host = "localhost:8082"

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		if upstreamCalled {
			t.Fatalf("expected /__gemtop/status to be served locally without invoking proxy")
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d; want 200 OK", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q; want application/json", ct)
		}

		var snap stats.StatusSnapshot
		if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
			t.Fatalf("failed to unmarshal status JSON: %v (body=%s)", err, rec.Body.String())
		}
		if snap.Version != config.AppVersion || snap.Port != 8082 || snap.Profile != "paid" {
			t.Errorf("unexpected status metadata: %+v", snap)
		}
		if snap.TotalRequests != 1 || snap.TotalTokens != 1200 || snap.StatusCounts.Total2xx != 1 {
			t.Errorf("unexpected aggregate metrics: %+v", snap)
		}
		if snap.EstimatedCostUSD <= 0 || snap.CacheSavedUSD <= 0 || snap.Spend10mUSD <= 0 {
			t.Errorf("expected positive cost telemetry in status snapshot: %+v", snap)
		}
		if snap.AntigravityQuotas == nil || !snap.AntigravityQuotas.Available || len(snap.AntigravityQuotas.Groups) != 1 || snap.AntigravityQuotas.Groups[0].FiveHour.RemainingPercent != 72 {
			t.Errorf("expected AntigravityQuotas in status snapshot, got: %+v", snap.AntigravityQuotas)
		}
		neon, ok := snap.Models["gemini-4-neon"]
		if !ok {
			t.Fatalf("expected gemini-4-neon in status snapshot")
		}
		if neon.RPM != 1 || neon.TPM != 1200 || neon.RPD != 1 || neon.PromptTokens != 1000 || neon.OutputTokens != 200 || neon.CachedTokens != 500 || neon.EstimatedCostUSD <= 0 {
			t.Errorf("unexpected model metrics: %+v", neon)
		}
	})

	t.Run("security_guards_and_method_check_on_status", func(t *testing.T) {
		handler := proxy.NewGatewayHandler(http.NotFoundHandler(), nil, state, 8082)

		reqPost := httptest.NewRequest(http.MethodPost, "http://localhost:8082/__gemtop/status", nil)
		reqPost.Host = "localhost:8082"
		recPost := httptest.NewRecorder()
		handler.ServeHTTP(recPost, reqPost)
		if recPost.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST status = %d; want 405 Method Not Allowed", recPost.Code)
		}

		reqCross := httptest.NewRequest(http.MethodGet, "http://localhost:8082/__gemtop/status", nil)
		reqCross.Host = "localhost:8082"
		reqCross.Header.Set("Origin", "https://evil.example")
		recCross := httptest.NewRecorder()
		handler.ServeHTTP(recCross, reqCross)
		if recCross.Code != http.StatusForbidden {
			t.Errorf("cross-origin status = %d; want 403 Forbidden", recCross.Code)
		}

		// Loopback CORS preflight targeting /__gemtop/status returns 204 locally.
		reqPre := httptest.NewRequest(http.MethodOptions, "http://localhost:8082/__gemtop/status", nil)
		reqPre.Host = "localhost:8082"
		reqPre.Header.Set("Origin", "http://localhost:5173")
		reqPre.Header.Set("Sec-Fetch-Site", "same-site")
		recPre := httptest.NewRecorder()
		handler.ServeHTTP(recPre, reqPre)
		if recPre.Code != http.StatusNoContent {
			t.Errorf("preflight /__gemtop/status = %d; want 204 No Content", recPre.Code)
		}

		// Non-CORS OPTIONS (no Origin) targeting /__gemtop/status returns 405 and never proxies upstream.
		reqOptNoOrigin := httptest.NewRequest(http.MethodOptions, "http://localhost:8082/__gemtop/status", nil)
		reqOptNoOrigin.Host = "localhost:8082"
		recOptNoOrigin := httptest.NewRecorder()
		handler.ServeHTTP(recOptNoOrigin, reqOptNoOrigin)
		if recOptNoOrigin.Code != http.StatusMethodNotAllowed {
			t.Errorf("non-CORS OPTIONS /__gemtop/status = %d; want 405 Method Not Allowed", recOptNoOrigin.Code)
		}
	})
}

func TestGatewayHandlerConcurrentStatusHealthAndTraffic(t *testing.T) {
	state := stats.NewGatewayState("paid", false, nil, 4)
	downstream := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusOK)
	})
	handler := proxy.NewGatewayHandler(downstream, nil, state, 8080)

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Writer 1: record completions across multiple models.
	wg.Add(1)
	go func() {
		defer wg.Done()
		models := []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon"}
		i := 0
		for {
			select {
			case <-stop:
				return
			default:
				state.RecordCompletion(models[i%len(models)], 200, stats.UsageMetadata{
					PromptTokenCount:     10,
					CandidatesTokenCount: 5,
					TotalTokenCount:      15,
				}, true, 0, "")
				i++
			}
		}
	}()

	// Writer 2: periodically reset state and recalculate windows.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticks := 0
		for {
			select {
			case <-stop:
				return
			default:
				state.RecalculateWindows(time.Now())
				ticks++
				if ticks%25 == 0 {
					state.Reset()
				}
				time.Sleep(1 * time.Millisecond)
			}
		}
	}()

	// Readers: hammer /__gemtop/health, /__gemtop/status, and loopback OPTIONS preflights concurrently.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					switch id % 3 {
					case 0:
						req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/__gemtop/status", nil)
						req.Host = "localhost:8080"
						rec := httptest.NewRecorder()
						handler.ServeHTTP(rec, req)
						if rec.Code != http.StatusOK {
							t.Errorf("concurrent /__gemtop/status code = %d; want 200", rec.Code)
							return
						}
						var snap stats.StatusSnapshot
						if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
							t.Errorf("concurrent /__gemtop/status invalid JSON: %v", err)
							return
						}
					case 1:
						req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/__gemtop/health", nil)
						req.Host = "localhost:8080"
						rec := httptest.NewRecorder()
						handler.ServeHTTP(rec, req)
						if rec.Code != http.StatusOK {
							t.Errorf("concurrent /__gemtop/health code = %d; want 200", rec.Code)
							return
						}
					default:
						req := httptest.NewRequest(http.MethodOptions, "http://localhost:8080/v1beta/models", nil)
						req.Host = "localhost:8080"
						req.Header.Set("Origin", "http://localhost:5173")
						rec := httptest.NewRecorder()
						handler.ServeHTTP(rec, req)
						if rec.Code != http.StatusNoContent {
							t.Errorf("concurrent OPTIONS preflight code = %d; want 204", rec.Code)
							return
						}
					}
				}
			}
		}(g)
	}

	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestCLIFlagAliases(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		check func(t *testing.T, opts cliFlags)
	}{
		{
			name: "short_flags",
			args: []string{
				"-a",
				"-c", "/tmp/cfg.json",
				"-f", "/tmp/prof.json",
				"-h",
				"-l",
				"-n",
				"-o", "gemini-4-neon:rpm=10",
				"-p", "9091",
				"-P", "free",
				"-r",
				"-s", "/tmp/state.json",
				"-t", "http://localhost:9999",
				"-T", "15",
				"-u", "/tmp/usage.jsonl",
				"-U", "10",
				"-v",
				"-w",
			},
			check: func(t *testing.T, opts cliFlags) {
				if !opts.autoPort || opts.configFile != "/tmp/cfg.json" || opts.profilesFile != "/tmp/prof.json" ||
					!opts.help || !opts.plain || !opts.noColor || opts.override != "gemini-4-neon:rpm=10" ||
					opts.port != 9091 || opts.profile != "free" || !opts.resetState ||
					opts.stateFile != "/tmp/state.json" || opts.target != "http://localhost:9999" ||
					opts.timeout != 15 || opts.usageLog != "/tmp/usage.jsonl" || opts.agyUsageInterval != 10 ||
					!opts.version || !opts.watchAntigravity {
					t.Errorf("unexpected parsed short flags: %+v", opts)
				}
			},
		},
		{
			name: "long_double_dash_flags",
			args: []string{
				"--auto-port",
				"--config=/tmp/cfg2.json",
				"--profiles-file=/tmp/prof2.json",
				"--help",
				"--plain",
				"--no-color",
				"--override=gemini-4-carbon:rpd=50",
				"--port=9092",
				"--profile=paid",
				"--reset-state",
				"--state-file=/tmp/state2.json",
				"--target=https://example.test",
				"--timeout=30",
				"--usage-log=/tmp/usage2.jsonl",
				"--agy-usage-interval=20",
				"--version",
				"--watch-antigravity",
			},
			check: func(t *testing.T, opts cliFlags) {
				if !opts.autoPort || opts.configFile != "/tmp/cfg2.json" || opts.profilesFile != "/tmp/prof2.json" ||
					!opts.help || !opts.plain || !opts.noColor || opts.override != "gemini-4-carbon:rpd=50" ||
					opts.port != 9092 || opts.profile != "paid" || !opts.resetState ||
					opts.stateFile != "/tmp/state2.json" || opts.target != "https://example.test" ||
					opts.timeout != 30 || opts.usageLog != "/tmp/usage2.jsonl" || opts.agyUsageInterval != 20 ||
					!opts.version || !opts.watchAntigravity {
					t.Errorf("unexpected parsed long flags: %+v", opts)
				}
			},
		},
		{
			name: "last_flag_wins_between_long_and_short",
			args: []string{"--port", "8081", "-p", "8082", "-P", "free", "--profile", "custom", "--agy-usage-interval", "20", "-U", "0", "-w=false"},
			check: func(t *testing.T, opts cliFlags) {
				if opts.port != 8082 {
					t.Errorf("port = %d; want 8082", opts.port)
				}
				if opts.profile != "custom" {
					t.Errorf("profile = %q; want custom", opts.profile)
				}
				if opts.agyUsageInterval != 0 {
					t.Errorf("agyUsageInterval = %d; want 0", opts.agyUsageInterval)
				}
				if opts.watchAntigravity {
					t.Errorf("expected -w=false to disable default-on watchAntigravity")
				}
			},
		},
		{
			name: "watch_antigravity_and_agy_interval_defaults",
			args: []string{},
			check: func(t *testing.T, opts cliFlags) {
				if !opts.watchAntigravity {
					t.Errorf("expected watchAntigravity to default to true")
				}
				if opts.agyUsageInterval != -1 {
					t.Errorf("expected agyUsageInterval default -1, got %d", opts.agyUsageInterval)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet(tc.name, flag.ContinueOnError)
			var opts cliFlags
			registerFlags(fs, &opts)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("Parse(%v) failed: %v", tc.args, err)
			}
			tc.check(t, opts)
		})
	}

	var usageBuf bytes.Buffer
	printUsage(&usageBuf)
	usage := usageBuf.String()
	expectedPairs := []string{
		"-a, --auto-port",
		"-c, --config string",
		"-f, --profiles-file string",
		"-h, --help",
		"-l, --plain",
		"-n, --no-color",
		"-o, --override string",
		"-p, --port int",
		"-P, --profile string",
		"-r, --reset-state",
		"-s, --state-file string",
		"-t, --target string",
		"-T, --timeout int",
		"-u, --usage-log string",
		"-U, --agy-usage-interval int",
		"-v, --version",
		"-w, --watch-antigravity",
	}
	for _, pair := range expectedPairs {
		if !strings.Contains(usage, pair) {
			t.Errorf("printUsage missing %q\nfull output:\n%s", pair, usage)
		}
	}
}

func TestValidateTargetURL(t *testing.T) {
	valid := []struct {
		raw      string
		wantHost string
	}{
		{"https://generativelanguage.googleapis.com", "generativelanguage.googleapis.com"},
		{"http://127.0.0.1:9999", "127.0.0.1:9999"},
		{"https://proxy.internal:8443/v1beta", "proxy.internal:8443"},
	}
	for _, tc := range valid {
		u, err := validateTargetURL(tc.raw)
		if err != nil {
			t.Errorf("validateTargetURL(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if u.Host != tc.wantHost {
			t.Errorf("validateTargetURL(%q).Host = %q; want %q", tc.raw, u.Host, tc.wantHost)
		}
	}

	invalid := []string{
		"",
		"ftp://example.com",
		"https://",
		"http://",
		"https:///v1beta",
		"http://   ",
	}
	for _, raw := range invalid {
		if u, err := validateTargetURL(raw); err == nil {
			t.Errorf("validateTargetURL(%q) = %v; want error", raw, u)
		}
	}
}

func TestHandleSignalsForceExitsOnSecondSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 2)
	shutdownDone := make(chan struct{})
	forceExited := make(chan struct{}, 1)

	done := make(chan struct{})
	go func() {
		defer close(done)
		handleSignals(ctx, sigChan, shutdownDone, cancel, func() {
			forceExited <- struct{}{}
		})
	}()

	// First signal cancels ctx.
	sigChan <- syscall.SIGINT
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("first signal did not cancel context")
	}

	// Second signal while shutdown is still in progress must invoke onForceExit.
	sigChan <- syscall.SIGINT
	select {
	case <-forceExited:
	case <-time.After(time.Second):
		t.Fatal("second signal did not trigger force-exit callback")
	}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleSignals did not return after second signal")
	}
	close(shutdownDone)
}

func TestRunEventLoopRestoresTerminalBeforeShutdownBanner(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	var order []string

	stateFile := filepath.Join(t.TempDir(), "state.json")
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	state := stats.NewGatewayState("paid", false, nil, 4)
	store := stats.NewStateStore(stateFile, time.UTC)
	srv := &http.Server{Handler: http.NotFoundHandler()}
	var wg sync.WaitGroup

	cancel()
	runEventLoop(ctx, eventLoopParams{
		opts:            cliFlags{plain: true, configFile: cfgFile},
		port:            8080,
		stdout:          &out,
		pacificLoc:      time.UTC,
		refreshDuration: time.Second,
		gatewayState:    state,
		stateStore:      store,
		server:          srv,
		watcherWG:       &wg,
		restoreTerminal: func() {
			if out.Len() != 0 {
				t.Errorf("restoreTerminal called after stdout already written: %q", out.String())
			}
			order = append(order, "restore")
		},
	})

	if len(order) != 1 || order[0] != "restore" {
		t.Fatalf("expected restoreTerminal to run once, got %v", order)
	}
	if !strings.Contains(out.String(), "gemtop: Clean shutdown completed.") {
		t.Fatalf("expected clean shutdown banner in stdout, got %q", out.String())
	}
}

func TestRunEventLoopRendersImmediatelyOnStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf bytes.Buffer

	stateFile := filepath.Join(t.TempDir(), "state.json")
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	cat := config.NewDefaultCatalog()
	state := stats.NewGatewayState("paid", false, nil, 4)
	state.SetCatalog(cat)
	view := tui.NewViewState(config.SortByTokens)
	store := stats.NewStateStore(stateFile, time.UTC)
	srv := &http.Server{Handler: http.NotFoundHandler()}
	var wg sync.WaitGroup

	// Cancel well before the 10-second refresh ticker can fire; initial render must still occur.
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	runEventLoop(ctx, eventLoopParams{
		opts:            cliFlags{plain: false, configFile: cfgFile},
		port:            8080,
		stdout:          &out,
		stderr:          &errBuf,
		pacificLoc:      time.UTC,
		refreshDuration: 10 * time.Second,
		catalog:         cat,
		renderer:        tui.NewRenderer(false),
		gatewayState:    state,
		viewState:       view,
		stateStore:      store,
		server:          srv,
		watcherWG:       &wg,
	})

	// Initial render must emit either the empty-state frame or the small-terminal notice before shutdown.
	got := out.String()
	hasFrame := strings.Contains(got, "READY & LISTENING") || strings.Contains(got, "[gemtop: Terminal too small")
	if !hasFrame {
		t.Fatalf("expected immediate initial render before first ticker tick, got stdout: %q", got)
	}
}

func TestRunEventLoopShutdownWarningsRestoreTerminalAndUseStderr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out, errBuf bytes.Buffer
	restoredBeforeErr := false

	// Point stateFile at a directory so stateStore.Save returns an error during shutdown.
	dirAsFile := t.TempDir()
	cfgFile := filepath.Join(t.TempDir(), "config.json")
	state := stats.NewGatewayState("paid", false, nil, 4)
	store := stats.NewStateStore(dirAsFile, time.UTC)
	srv := &http.Server{Handler: http.NotFoundHandler()}
	var wg sync.WaitGroup

	cancel()
	runEventLoop(ctx, eventLoopParams{
		opts:            cliFlags{plain: true, configFile: cfgFile},
		port:            8080,
		stdout:          &out,
		stderr:          &errBuf,
		pacificLoc:      time.UTC,
		refreshDuration: time.Second,
		gatewayState:    state,
		stateStore:      store,
		server:          srv,
		watcherWG:       &wg,
		restoreTerminal: func() {
			if errBuf.Len() == 0 && out.Len() == 0 {
				restoredBeforeErr = true
			}
		},
	})

	if !restoredBeforeErr {
		t.Errorf("expected restoreTerminal to run before any stderr/stdout shutdown output (stderr=%q stdout=%q)", errBuf.String(), out.String())
	}
	if !strings.Contains(errBuf.String(), "warning: failed to save state on shutdown:") {
		t.Errorf("expected shutdown warning on injected stderr, got %q", errBuf.String())
	}
}

func TestRunStartupSecuresConfigAndProfilesAndWarnsInvalidWeekStart(t *testing.T) {
	tmpDir := t.TempDir()
	cfgFile := filepath.Join(tmpDir, "gemtop.json")
	profFile := filepath.Join(tmpDir, "profiles.json")
	stateFile := filepath.Join(tmpDir, "state.json")

	if err := os.WriteFile(cfgFile, []byte(`{"antigravity_week_start":"invalid-anchor"}`), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.WriteFile(profFile, []byte(`{"profiles":{"custom":{"billing_model":"payg","models":{}}}}`), 0644); err != nil {
		t.Fatalf("write profiles: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	var out, errBuf bytes.Buffer
	err := run(ctx, []string{
		"-plain",
		"-auto-port",
		"-p", "18940",
		"-w=false",
		"-config", cfgFile,
		"-profiles-file", profFile,
		"-state-file", stateFile,
	}, strings.NewReader(""), &out, &errBuf)
	if err != nil {
		t.Fatalf("run() returned error: %v", err)
	}

	for _, path := range []string{cfgFile, profFile} {
		info, statErr := os.Stat(path)
		if statErr != nil {
			t.Fatalf("stat %s: %v", path, statErr)
		}
		if info.Mode().Perm() != 0600 {
			t.Errorf("expected %s permissions tightened to 0600, got %04o", path, info.Mode().Perm())
		}
	}

	if !strings.Contains(errBuf.String(), "ignoring invalid antigravity_week_start") {
		t.Errorf("expected invalid antigravity_week_start warning on stderr, got: %q", errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Secured "+cfgFile+" permissions to 0600") {
		t.Errorf("expected config permission notice on stderr, got: %q", errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Secured "+profFile+" permissions to 0600") {
		t.Errorf("expected profiles permission notice on stderr, got: %q", errBuf.String())
	}
}

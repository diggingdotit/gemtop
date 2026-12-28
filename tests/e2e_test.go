package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/proxy"
	"gemtop/internal/stats"
)

// syncBuffer is a goroutine-safe buffer for capturing subprocess output while polling.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func findFreeLocalPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "localhost:0")
	if err != nil {
		t.Fatalf("failed to allocate free loopback port: %v", err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port
}

func waitForTCPReady(t *testing.T, addr string, timeout time.Duration, stdout, stderr *syncBuffer) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s to listen\nstdout:\n%s\nstderr:\n%s", addr, stdout.String(), stderr.String())
}

// TestBinaryE2E compiles the real gemtop binary and exercises CLI flags,
// loopback proxy forwarding, security headers, port collision / auto-port,
// plain-mode stdout logging, and graceful SIGINT state persistence.
func TestBinaryE2E(t *testing.T) {
	tmpDir := t.TempDir()
	binPath := filepath.Join(tmpDir, "gemtop-test-bin")

	buildCmd := exec.Command("go", "build", "-o", binPath, "../cmd/gemtop")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to compile gemtop binary: %v\n%s", err, string(out))
	}

	isolatedEnv := append(os.Environ(), "HOME="+tmpDir)

	t.Run("version_flag", func(t *testing.T) {
		cmd := exec.Command(binPath, "-v")
		cmd.Env = isolatedEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("gemtop -v failed: %v\n%s", err, string(out))
		}
		want := fmt.Sprintf("gemtop v%s\n", config.AppVersion)
		if string(out) != want {
			t.Errorf("gemtop -v = %q; want %q", string(out), want)
		}
	})

	t.Run("proxy_security_plain_and_shutdown", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"candidates": [{"content": {"parts": [{"text": "hello from mock"}]}}],
				"usageMetadata": {
					"promptTokenCount": 12,
					"candidatesTokenCount": 8,
					"totalTokenCount": 20
				}
			}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		addr := fmt.Sprintf("localhost:%d", port)
		cfgPath := filepath.Join(tmpDir, "config.json")
		profilesPath := filepath.Join(tmpDir, "profiles.json")
		statePath := filepath.Join(tmpDir, "state.json")

		var stdout, stderr syncBuffer
		cmd := exec.Command(
			binPath,
			"-plain",
			"-no-color",
			"-port", strconv.Itoa(port),
			"-target", upstream.URL,
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		cmd.Env = isolatedEnv
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop binary: %v", err)
		}
		t.Cleanup(func() {
			if cmd.Process != nil && cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})

		waitForTCPReady(t, addr, 3*time.Second, &stdout, &stderr)

		client := &http.Client{Timeout: 3 * time.Second}
		proxyURL := fmt.Sprintf("http://%s/v1beta/models/gemini-4-neon:generateContent", addr)

		// 1. Valid proxied request succeeds and passes through upstream body.
		req, err := http.NewRequest(http.MethodPost, proxyURL, strings.NewReader(`{"contents":[]}`))
		if err != nil {
			t.Fatalf("failed to build request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("proxied request failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("proxied status = %d; want 200 (body: %s)", resp.StatusCode, string(body))
		}
		if !strings.Contains(string(body), "hello from mock") {
			t.Errorf("unexpected response body: %s", string(body))
		}

		// 2. Real main.go security middleware blocks cross-site Fetch Metadata, bad Origin, and spoofed Host.
		blockedCases := []struct {
			name   string
			mutate func(*http.Request)
		}{
			{
				name: "cross-site fetch metadata",
				mutate: func(r *http.Request) {
					r.Header.Set("Sec-Fetch-Site", "cross-site")
				},
			},
			{
				name: "disallowed origin",
				mutate: func(r *http.Request) {
					r.Header.Set("Origin", "https://evil.example")
				},
			},
			{
				name: "spoofed host header",
				mutate: func(r *http.Request) {
					r.Host = "evil.example:8080"
				},
			},
		}

		for _, tc := range blockedCases {
			bReq, err := http.NewRequest(http.MethodPost, proxyURL, nil)
			if err != nil {
				t.Fatalf("failed to build blocked request (%s): %v", tc.name, err)
			}
			tc.mutate(bReq)
			bResp, err := client.Do(bReq)
			if err != nil {
				t.Fatalf("blocked request (%s) failed: %v", tc.name, err)
			}
			_ = bResp.Body.Close()
			if bResp.StatusCode != http.StatusForbidden {
				t.Errorf("%s: status = %d; want 403 Forbidden", tc.name, bResp.StatusCode)
			}
		}

		// 3. Graceful SIGINT shutdown flushes state to disk and exits cleanly.
		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop did not exit cleanly on SIGINT: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}

		outStr := stdout.String()
		if !strings.Contains(outStr, "gemini-4-neon") {
			t.Errorf("expected plain mode stdout to log gemini-4-neon completion, got:\n%s", outStr)
		}
		if !strings.Contains(outStr, "Clean shutdown completed.") {
			t.Errorf("expected clean shutdown message in stdout, got:\n%s", outStr)
		}

		rawState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatalf("expected state file %s to be flushed on shutdown: %v", statePath, err)
		}
		var persisted stats.DiskState
		if err := json.Unmarshal(rawState, &persisted); err != nil {
			t.Fatalf("failed to unmarshal persisted state: %v", err)
		}
		if gotReq := persisted.TotalReqs["gemini-4-neon"]; gotReq != 1 {
			t.Errorf("persisted TotalReqs[gemini-4-neon] = %d; want 1", gotReq)
		}
		if gotTok := persisted.Tokens["gemini-4-neon"]; gotTok != 20 {
			t.Errorf("persisted Tokens[gemini-4-neon] = %d; want 20", gotTok)
		}
		if persisted.Total2xx != 1 {
			t.Errorf("persisted Total2xx = %d; want 1", persisted.Total2xx)
		}
	})

	t.Run("port_collision_and_auto_port", func(t *testing.T) {
		blocker, err := net.Listen("tcp", "localhost:0")
		if err != nil {
			t.Fatalf("failed to bind blocker listener: %v", err)
		}
		defer func() { _ = blocker.Close() }()
		busyPort := blocker.Addr().(*net.TCPAddr).Port

		cfgPath := filepath.Join(tmpDir, "autoport-config.json")
		profilesPath := filepath.Join(tmpDir, "autoport-profiles.json")
		statePath := filepath.Join(tmpDir, "autoport-state.json")

		// Without -auto-port: should exit non-zero with helpful port-in-use error.
		failCmd := exec.Command(
			binPath,
			"-plain",
			"-port", strconv.Itoa(busyPort),
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		failCmd.Env = isolatedEnv
		failOut, failErr := failCmd.CombinedOutput()
		if failErr == nil {
			t.Fatalf("expected non-zero exit when port %d is already in use", busyPort)
		}
		wantErrMsg := fmt.Sprintf("Port %d is in use", busyPort)
		if !strings.Contains(string(failOut), wantErrMsg) {
			t.Errorf("expected stderr to contain %q, got: %s", wantErrMsg, string(failOut))
		}

		// With -auto-port: should automatically fall back to the next available loopback port.
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}))
		defer upstream.Close()

		var stdout, stderr syncBuffer
		autoCmd := exec.Command(
			binPath,
			"-plain",
			"-no-color",
			"-port", strconv.Itoa(busyPort),
			"-auto-port",
			"-target", upstream.URL,
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		autoCmd.Env = isolatedEnv
		autoCmd.Stdout = &stdout
		autoCmd.Stderr = &stderr

		if err := autoCmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop with -auto-port: %v", err)
		}
		t.Cleanup(func() {
			if autoCmd.Process != nil && autoCmd.ProcessState == nil {
				_ = autoCmd.Process.Kill()
				_ = autoCmd.Wait()
			}
		})

		boundRe := regexp.MustCompile(`auto-port bound to (localhost:\d+)`)
		var boundAddr string
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if m := boundRe.FindStringSubmatch(stdout.String()); len(m) == 2 {
				boundAddr = m[1]
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if boundAddr == "" {
			t.Fatalf("expected auto-port fallback message in stdout, got:\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
		}

		waitForTCPReady(t, boundAddr, 2*time.Second, &stdout, &stderr)

		resp, err := http.Get(fmt.Sprintf("http://%s/v1beta/models/gemini-4-neon:generateContent", boundAddr))
		if err != nil {
			t.Fatalf("request to auto-port %s failed: %v", boundAddr, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("auto-port status = %d; want 200", resp.StatusCode)
		}

		if err := autoCmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT to auto-port process: %v", err)
		}
		if err := autoCmd.Wait(); err != nil {
			t.Fatalf("auto-port process did not exit cleanly: %v", err)
		}
	})

	t.Run("reset_state_flag", func(t *testing.T) {
		port := findFreeLocalPort(t)
		addr := fmt.Sprintf("localhost:%d", port)
		cfgPath := filepath.Join(tmpDir, "reset-config.json")
		profilesPath := filepath.Join(tmpDir, "reset-profiles.json")
		statePath := filepath.Join(tmpDir, "reset-state.json")

		// Pre-populate a same-day state file with a stale legacy model.
		loc, err := time.LoadLocation("America/Los_Angeles")
		if err != nil {
			loc = time.FixedZone("PST", -8*3600)
		}
		stale := stats.DiskState{
			Date:      time.Now().In(loc).Format("2006-01-02"),
			RPDCounts: map[string]int{"gemini-2.0-flash": 99},
			TotalReqs: map[string]int{"gemini-2.0-flash": 99},
			Tokens:    map[string]int{"gemini-2.0-flash": 123456},
			Total2xx:  99,
		}
		raw, err := json.Marshal(stale)
		if err != nil {
			t.Fatalf("failed to marshal stale state: %v", err)
		}
		if err := os.WriteFile(statePath, raw, 0600); err != nil {
			t.Fatalf("failed to seed stale state file: %v", err)
		}

		var stdout, stderr syncBuffer
		cmd := exec.Command(
			binPath,
			"-plain",
			"-no-color",
			"-reset-state",
			"-port", strconv.Itoa(port),
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		cmd.Env = isolatedEnv
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop with -reset-state: %v", err)
		}
		t.Cleanup(func() {
			if cmd.Process != nil && cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})

		waitForTCPReady(t, addr, 3*time.Second, &stdout, &stderr)

		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop -reset-state did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}

		clearedRaw, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatalf("failed to read state file after -reset-state: %v", err)
		}
		var cleared stats.DiskState
		if err := json.Unmarshal(clearedRaw, &cleared); err != nil {
			t.Fatalf("failed to unmarshal cleared state: %v", err)
		}
		if len(cleared.RPDCounts) != 0 || cleared.Total2xx != 0 {
			t.Errorf("expected empty state after -reset-state, got %+v", cleared)
		}
	})

	t.Run("loopback_cors_preflight_and_responses", func(t *testing.T) {
		var upstreamHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"candidates": [], "usageMetadata": {"promptTokenCount": 4, "candidatesTokenCount": 6, "totalTokenCount": 10}}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		addr := fmt.Sprintf("localhost:%d", port)
		cfgPath := filepath.Join(tmpDir, "cors-config.json")
		profilesPath := filepath.Join(tmpDir, "cors-profiles.json")
		statePath := filepath.Join(tmpDir, "cors-state.json")

		var stdout, stderr syncBuffer
		cmd := exec.Command(
			binPath,
			"-plain",
			"-no-color",
			"-port", strconv.Itoa(port),
			"-target", upstream.URL,
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		cmd.Env = isolatedEnv
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop binary for CORS test: %v", err)
		}
		t.Cleanup(func() {
			if cmd.Process != nil && cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})

		waitForTCPReady(t, addr, 3*time.Second, &stdout, &stderr)

		client := &http.Client{Timeout: 3 * time.Second}
		proxyURL := fmt.Sprintf("http://%s/v1beta/models/gemini-4-neon:generateContent", addr)

		// 1. Verified loopback OPTIONS preflights return 204 locally without hitting upstream.
		for _, origin := range []string{"http://localhost:3000", "http://localhost:5173", "http://127.0.0.1:5173"} {
			preReq, err := http.NewRequest(http.MethodOptions, proxyURL, nil)
			if err != nil {
				t.Fatalf("failed to build preflight request: %v", err)
			}
			preReq.Header.Set("Origin", origin)
			preReq.Header.Set("Access-Control-Request-Method", http.MethodPost)
			preReq.Header.Set("Access-Control-Request-Headers", "content-type, x-goog-api-key")
			preReq.Header.Set("Sec-Fetch-Site", "same-site")

			preResp, err := client.Do(preReq)
			if err != nil {
				t.Fatalf("preflight request (%s) failed: %v", origin, err)
			}
			_ = preResp.Body.Close()

			if preResp.StatusCode != http.StatusNoContent {
				t.Errorf("preflight (%s) status = %d; want 204 No Content", origin, preResp.StatusCode)
			}
			if got := preResp.Header.Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("preflight (%s) Access-Control-Allow-Origin = %q; want %q", origin, got, origin)
			}
			if got := preResp.Header.Get("Access-Control-Allow-Methods"); got != proxy.CORSAllowMethods {
				t.Errorf("preflight (%s) Access-Control-Allow-Methods = %q; want %q", origin, got, proxy.CORSAllowMethods)
			}
			if got := preResp.Header.Get("Access-Control-Allow-Headers"); got != proxy.CORSAllowHeaders {
				t.Errorf("preflight (%s) Access-Control-Allow-Headers = %q; want %q", origin, got, proxy.CORSAllowHeaders)
			}
		}

		// 2. Cross-site / untrusted preflights are strictly rejected with 403 and no CORS headers.
		rejectedPreflights := []struct {
			name      string
			origin    string
			fetchSite string
		}{
			{name: "external origin", origin: "https://evil.example"},
			{name: "cross-site fetch metadata", origin: "http://localhost:5173", fetchSite: "cross-site"},
		}
		for _, tc := range rejectedPreflights {
			badReq, err := http.NewRequest(http.MethodOptions, proxyURL, nil)
			if err != nil {
				t.Fatalf("failed to build rejected preflight (%s): %v", tc.name, err)
			}
			badReq.Header.Set("Origin", tc.origin)
			if tc.fetchSite != "" {
				badReq.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			badResp, err := client.Do(badReq)
			if err != nil {
				t.Fatalf("rejected preflight (%s) failed: %v", tc.name, err)
			}
			_ = badResp.Body.Close()

			if badResp.StatusCode != http.StatusForbidden {
				t.Errorf("rejected preflight (%s) status = %d; want 403 Forbidden", tc.name, badResp.StatusCode)
			}
			if got := badResp.Header.Get("Access-Control-Allow-Origin"); got != "" {
				t.Errorf("rejected preflight (%s) leaked Access-Control-Allow-Origin = %q", tc.name, got)
			}
		}

		if hits := upstreamHits.Load(); hits != 0 {
			t.Errorf("expected 0 upstream hits during preflight tests, got %d", hits)
		}

		// 3. Actual proxied POST from a verified loopback origin includes normalized Access-Control-Allow-Origin.
		postReq, err := http.NewRequest(http.MethodPost, proxyURL, strings.NewReader(`{"contents":[]}`))
		if err != nil {
			t.Fatalf("failed to build POST request: %v", err)
		}
		postReq.Header.Set("Origin", "http://localhost:5173")
		postReq.Header.Set("Sec-Fetch-Site", "same-site")

		postResp, err := client.Do(postReq)
		if err != nil {
			t.Fatalf("proxied POST request failed: %v", err)
		}
		_, _ = io.ReadAll(postResp.Body)
		_ = postResp.Body.Close()

		if postResp.StatusCode != http.StatusOK {
			t.Fatalf("proxied POST status = %d; want 200 OK", postResp.StatusCode)
		}
		acaoValues := postResp.Header.Values("Access-Control-Allow-Origin")
		if len(acaoValues) != 1 || acaoValues[0] != "http://localhost:5173" {
			t.Errorf("proxied POST Access-Control-Allow-Origin = %v; want [http://localhost:5173]", acaoValues)
		}
		if vary := strings.Join(postResp.Header.Values("Vary"), ", "); !strings.Contains(vary, "Origin") {
			t.Errorf("proxied POST Vary = %q; want to contain Origin", vary)
		}
		if hits := upstreamHits.Load(); hits != 1 {
			t.Errorf("expected exactly 1 upstream hit after POST, got %d", hits)
		}

		// Shut down cleanly and verify only the actual POST was counted in persisted state.
		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}

		rawState, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatalf("failed to read persisted state: %v", err)
		}
		var persisted stats.DiskState
		if err := json.Unmarshal(rawState, &persisted); err != nil {
			t.Fatalf("failed to unmarshal persisted state: %v", err)
		}
		if got := persisted.TotalReqs["gemini-4-neon"]; got != 1 {
			t.Errorf("persisted TotalReqs[gemini-4-neon] = %d; want 1 (preflights must not increment counters)", got)
		}
	})

	t.Run("internal_health_and_status_endpoints", func(t *testing.T) {
		var upstreamHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			upstreamHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{
				"candidates": [],
				"usageMetadata": {
					"promptTokenCount": 20,
					"candidatesTokenCount": 15,
					"totalTokenCount": 35,
					"cachedContentTokenCount": 5
				}
			}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		addr := fmt.Sprintf("localhost:%d", port)
		cfgPath := filepath.Join(tmpDir, "internal-ep-config.json")
		profilesPath := filepath.Join(tmpDir, "internal-ep-profiles.json")
		statePath := filepath.Join(tmpDir, "internal-ep-state.json")

		var stdout, stderr syncBuffer
		cmd := exec.Command(
			binPath,
			"-plain",
			"-no-color",
			"-port", strconv.Itoa(port),
			"-profile", "free",
			"-target", upstream.URL,
			"-config", cfgPath,
			"-profiles-file", profilesPath,
			"-state-file", statePath,
		)
		cmd.Env = isolatedEnv
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr

		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop binary for internal endpoints test: %v", err)
		}
		t.Cleanup(func() {
			if cmd.Process != nil && cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})

		waitForTCPReady(t, addr, 3*time.Second, &stdout, &stderr)

		client := &http.Client{Timeout: 3 * time.Second}
		healthURL := fmt.Sprintf("http://%s/__gemtop/health", addr)
		statusURL := fmt.Sprintf("http://%s/__gemtop/status", addr)
		proxyURL := fmt.Sprintf("http://%s/v1beta/models/gemini-4-neon:generateContent", addr)

		// 1. GET /__gemtop/health returns 200 OK JSON locally without hitting upstream.
		hResp, err := client.Get(healthURL)
		if err != nil {
			t.Fatalf("GET /__gemtop/health failed: %v", err)
		}
		hBody, _ := io.ReadAll(hResp.Body)
		_ = hResp.Body.Close()
		if hResp.StatusCode != http.StatusOK {
			t.Fatalf("health status = %d; want 200 OK (body=%s)", hResp.StatusCode, string(hBody))
		}
		var healthPayload struct {
			Status        string `json:"status"`
			Version       string `json:"version"`
			Port          int    `json:"port"`
			UptimeSeconds int64  `json:"uptime_seconds"`
		}
		if err := json.Unmarshal(hBody, &healthPayload); err != nil {
			t.Fatalf("failed to unmarshal health JSON: %v (body=%s)", err, string(hBody))
		}
		if healthPayload.Status != "ok" || healthPayload.Version != config.AppVersion || healthPayload.Port != port {
			t.Errorf("unexpected health payload: %+v (want port=%d, version=%s)", healthPayload, port, config.AppVersion)
		}

		// 2. GET /__gemtop/status before traffic returns empty models without hitting upstream.
		sResp0, err := client.Get(statusURL)
		if err != nil {
			t.Fatalf("initial GET /__gemtop/status failed: %v", err)
		}
		sBody0, _ := io.ReadAll(sResp0.Body)
		_ = sResp0.Body.Close()
		if sResp0.StatusCode != http.StatusOK {
			t.Fatalf("initial status code = %d; want 200 OK", sResp0.StatusCode)
		}
		var snap0 stats.StatusSnapshot
		if err := json.Unmarshal(sBody0, &snap0); err != nil {
			t.Fatalf("failed to unmarshal initial status JSON: %v", err)
		}
		if snap0.TotalRequests != 0 || len(snap0.Models) != 0 || snap0.Profile != "free" {
			t.Errorf("unexpected initial status snapshot: %+v", snap0)
		}
		if hits := upstreamHits.Load(); hits != 0 {
			t.Errorf("expected 0 upstream hits from internal endpoints, got %d", hits)
		}

		// 3. Security guards reject cross-site, bad Origin, and spoofed Host on both internal endpoints.
		for _, epURL := range []string{healthURL, statusURL} {
			for _, tc := range []struct {
				name   string
				mutate func(*http.Request)
			}{
				{name: "bad origin", mutate: func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
				{name: "cross-site", mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
				{name: "bad host", mutate: func(r *http.Request) { r.Host = "evil.example:8080" }},
			} {
				bReq, _ := http.NewRequest(http.MethodGet, epURL, nil)
				tc.mutate(bReq)
				bResp, err := client.Do(bReq)
				if err != nil {
					t.Fatalf("%s (%s) failed: %v", epURL, tc.name, err)
				}
				_ = bResp.Body.Close()
				if bResp.StatusCode != http.StatusForbidden {
					t.Errorf("%s (%s): status = %d; want 403 Forbidden", epURL, tc.name, bResp.StatusCode)
				}
			}
		}

		// 4. Send one real proxied request, then verify /__gemtop/status reflects live metrics and loopback CORS.
		pReq, _ := http.NewRequest(http.MethodPost, proxyURL, strings.NewReader(`{"contents":[]}`))
		pResp, err := client.Do(pReq)
		if err != nil {
			t.Fatalf("proxied POST failed: %v", err)
		}
		_, _ = io.ReadAll(pResp.Body)
		_ = pResp.Body.Close()
		if pResp.StatusCode != http.StatusOK {
			t.Fatalf("proxied POST status = %d; want 200 OK", pResp.StatusCode)
		}

		sReq1, _ := http.NewRequest(http.MethodGet, statusURL, nil)
		sReq1.Header.Set("Origin", "http://localhost:5173")
		sReq1.Header.Set("Sec-Fetch-Site", "same-site")
		sResp1, err := client.Do(sReq1)
		if err != nil {
			t.Fatalf("post-traffic GET /__gemtop/status failed: %v", err)
		}
		sBody1, _ := io.ReadAll(sResp1.Body)
		_ = sResp1.Body.Close()
		if sResp1.StatusCode != http.StatusOK {
			t.Fatalf("post-traffic status code = %d; want 200 OK", sResp1.StatusCode)
		}
		if acao := sResp1.Header.Get("Access-Control-Allow-Origin"); acao != "http://localhost:5173" {
			t.Errorf("status Access-Control-Allow-Origin = %q; want http://localhost:5173", acao)
		}

		var snap1 stats.StatusSnapshot
		if err := json.Unmarshal(sBody1, &snap1); err != nil {
			t.Fatalf("failed to unmarshal post-traffic status JSON: %v", err)
		}
		if snap1.TotalRequests != 1 || snap1.TotalTokens != 35 || snap1.StatusCounts.Total2xx != 1 {
			t.Errorf("unexpected post-traffic aggregates: %+v", snap1)
		}
		neon, ok := snap1.Models["gemini-4-neon"]
		if !ok {
			t.Fatalf("expected gemini-4-neon in post-traffic status snapshot: %+v", snap1.Models)
		}
		if neon.RPM != 1 || neon.TPM != 35 || neon.RPD != 1 || neon.PromptTokens != 20 || neon.OutputTokens != 15 || neon.CachedTokens != 5 {
			t.Errorf("unexpected gemini-4-neon snapshot: %+v", neon)
		}
		if hits := upstreamHits.Load(); hits != 1 {
			t.Errorf("expected exactly 1 upstream hit total, got %d", hits)
		}

		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	})

	t.Run("watch_antigravity_transcripts_and_gemini_5_proxy", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":25,"totalTokenCount":75}}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		fakeHome := t.TempDir()
		stateFile := filepath.Join(fakeHome, "state-ag.json")
		missingConfig := filepath.Join(fakeHome, "missing.json")

		logDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "brain", "conv-e2e", ".system_generated", "logs")
		if err := os.MkdirAll(logDir, 0700); err != nil {
			t.Fatalf("mkdir logDir failed: %v", err)
		}
		transcriptPath := filepath.Join(logDir, "transcript.jsonl")
		// Historical line written prior to launch (must be skipped by seek-to-end).
		if err := os.WriteFile(transcriptPath, []byte(`{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-hydrogen-medium","input_tokens":999,"output_tokens":1}`+"\n"), 0600); err != nil {
			t.Fatalf("write historical transcript failed: %v", err)
		}

		cmd := exec.Command(binPath,
			"-plain",
			"-no-color",
			"-watch-antigravity",
			"-port", strconv.Itoa(port),
			"-target", upstream.URL,
			"-config", missingConfig,
			"-state-file", stateFile,
		)
		cmd.Env = append(os.Environ(), "HOME="+fakeHome, "GEMINI_API_KEY=dummy-e2e-key")
		var stdout, stderr syncBuffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop -watch-antigravity: %v", err)
		}
		defer func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}()

		waitForTCPReady(t, fmt.Sprintf("localhost:%d", port), 5*time.Second, &stdout, &stderr)
		// Allow initial seek-to-end PollOnce to complete before appending live turns.
		time.Sleep(300 * time.Millisecond)

		f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatalf("open transcript append failed: %v", err)
		}
		_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-carbon-medium","input_tokens":120,"cache_read_tokens":280,"output_tokens":60}` + "\n")
		_, _ = f.WriteString(`{"type":"CHECKPOINT","status":"DONE","input_tokens":40,"cache_read_tokens":60,"output_tokens":20}` + "\n")
		_ = f.Close()

		// Also proxy a future Gemini 5 model through the HTTP gateway.
		client := &http.Client{Timeout: 5 * time.Second}
		pReq, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://localhost:%d/v1beta/models/gemini-5-neon:generateContent", port), strings.NewReader(`{}`))
		pResp, err := client.Do(pReq)
		if err != nil {
			t.Fatalf("gemini-5 proxy request failed: %v", err)
		}
		_ = pResp.Body.Close()
		if pResp.StatusCode != http.StatusOK {
			t.Fatalf("gemini-5 proxy status = %d; want 200", pResp.StatusCode)
		}

		// Poll /__gemtop/status until the watcher ingests both appended transcript events (poll interval 1.5s).
		statusURL := fmt.Sprintf("http://localhost:%d/__gemtop/status", port)
		var snap stats.StatusSnapshot
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			resp, err := client.Get(statusURL)
			if err == nil {
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				_ = json.Unmarshal(body, &snap)
				if agy, ok := snap.SourcesBreakdown["antigravity"]; ok {
					if _, hasCarbon := agy.Models["gemini-4-carbon-medium"]; hasCarbon {
						break
					}
				}
			}
			time.Sleep(150 * time.Millisecond)
		}

		if len(snap.Sources) != 2 || snap.Sources[0] != "Proxy" || snap.Sources[1] != "Antigravity" {
			t.Errorf("expected Sources [Proxy Antigravity], got %v", snap.Sources)
		}
		if _, leaked := snap.Models["gemini-4-carbon-medium"]; leaked {
			t.Errorf("expected Antigravity model to stay out of top-level proxy Models, got %+v", snap.Models)
		}
		agy := snap.SourcesBreakdown["antigravity"]
		if agy.BillingModel != "subscription" || agy.EstimatedCostUSD != 0 {
			t.Errorf("expected antigravity billing_model=subscription and estimated_cost_usd=0, got %+v", agy)
		}
		if _, hadHistorical := agy.Models["gemini-4-hydrogen-medium"]; hadHistorical {
			t.Errorf("expected pre-existing historical transcript turn to be skipped, got %+v", agy.Models["gemini-4-hydrogen-medium"])
		}
		carbon, ok := agy.Models["gemini-4-carbon-medium"]
		if !ok {
			t.Fatalf("expected gemini-4-carbon-medium in SourcesBreakdown[antigravity], got: %+v", agy.Models)
		}
		// PLANNER_RESPONSE (in=120, cache=280, out=60 -> prompt=400, total=460) + CHECKPOINT (in=40, cache=60, out=20 -> prompt=100, total=120)
		if carbon.TotalReqs != 2 || carbon.PromptTokens != 500 || carbon.CachedTokens != 340 || carbon.OutputTokens != 80 || carbon.TotalTokens != 580 || carbon.EstimatedCostUSD != 0 {
			t.Errorf("unexpected gemini-4-carbon-medium totals: %+v", carbon)
		}
		g5, ok := snap.Models["gemini-5-neon"]
		if !ok || g5.TotalTokens != 75 || g5.TotalReqs != 1 {
			t.Errorf("expected gemini-5-neon proxy stats (reqs=1, tokens=75), got ok=%v %+v", ok, g5)
		}

		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	})

	t.Run("cli_flag_aliases_and_help", func(t *testing.T) {
		// 1. Verify both -h and --help exit cleanly with code 0 and print grouped flag pairs.
		for _, helpFlag := range []string{"-h", "--help"} {
			out, err := exec.Command(binPath, helpFlag).CombinedOutput()
			if err != nil {
				t.Fatalf("gemtop %s exited with error: %v\noutput:\n%s", helpFlag, err, string(out))
			}
			helpText := string(out)
			for _, pair := range []string{"-a, --auto-port", "-h, --help", "-p, --port int", "-P, --profile string", "-U, --agy-usage-interval int", "-w, --watch-antigravity"} {
				if !strings.Contains(helpText, pair) {
					t.Errorf("gemtop %s output missing %q\noutput:\n%s", helpFlag, pair, helpText)
				}
			}
		}

		// 2. Launch compiled binary using only single-letter short aliases (including -U 0 to disable agy usage subprocess).
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		fakeHome := t.TempDir()
		stateFile := filepath.Join(fakeHome, "state-aliases.json")
		missingConfig := filepath.Join(fakeHome, "missing.json")

		cmd := exec.Command(binPath,
			"-w",
			"-l",
			"-n",
			"-r",
			"-p", strconv.Itoa(port),
			"-P", "free",
			"-c", missingConfig,
			"-s", stateFile,
			"-t", upstream.URL,
			"-T", "15",
			"-U", "0",
		)
		cmd.Env = append(os.Environ(), "HOME="+fakeHome)
		var stdout, stderr syncBuffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop with short aliases: %v", err)
		}
		defer func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}()

		waitForTCPReady(t, fmt.Sprintf("localhost:%d", port), 5*time.Second, &stdout, &stderr)

		resp, err := http.Get(fmt.Sprintf("http://localhost:%d/__gemtop/status", port))
		if err != nil {
			t.Fatalf("GET /__gemtop/status failed: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status code = %d; want 200", resp.StatusCode)
		}

		var snap stats.StatusSnapshot
		if err := json.Unmarshal(body, &snap); err != nil {
			t.Fatalf("invalid status JSON: %v", err)
		}
		if snap.Profile != "free" {
			t.Errorf("Profile = %q; want \"free\"", snap.Profile)
		}
		if len(snap.Sources) != 2 || snap.Sources[0] != "Proxy" || snap.Sources[1] != "Antigravity" {
			t.Errorf("Sources = %v; want [Proxy Antigravity]", snap.Sources)
		}
		if snap.AntigravityQuotas == nil || snap.AntigravityQuotas.Available || snap.AntigravityQuotas.Reason != "CLI polling disabled" {
			t.Errorf("expected CLI polling disabled status when -U 0 passed, got %+v", snap.AntigravityQuotas)
		}

		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop with short aliases did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	})

	t.Run("usage_log_jsonl_export", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"usageMetadata":{"promptTokenCount":80,"candidatesTokenCount":20,"cachedContentTokenCount":30,"totalTokenCount":100}}`))
		}))
		defer upstream.Close()

		port := findFreeLocalPort(t)
		fakeHome := t.TempDir()
		stateFile := filepath.Join(fakeHome, "state-ulog.json")
		usageLogPath := filepath.Join(fakeHome, "usage.jsonl")
		missingConfig := filepath.Join(fakeHome, "missing.json")

		logDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "brain", "conv-ulog", ".system_generated", "logs")
		if err := os.MkdirAll(logDir, 0700); err != nil {
			t.Fatalf("mkdir logDir failed: %v", err)
		}
		transcriptPath := filepath.Join(logDir, "transcript.jsonl")
		if err := os.WriteFile(transcriptPath, nil, 0600); err != nil {
			t.Fatalf("create transcript failed: %v", err)
		}

		cmd := exec.Command(binPath,
			"-w",
			"-l",
			"-n",
			"-u", usageLogPath,
			"-p", strconv.Itoa(port),
			"-P", "free",
			"-c", missingConfig,
			"-s", stateFile,
			"-t", upstream.URL,
		)
		cmd.Env = append(os.Environ(), "HOME="+fakeHome, "GEMINI_API_KEY=dummy-secret-usage-key")
		var stdout, stderr syncBuffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("failed to start gemtop -u: %v", err)
		}
		defer func() {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}()

		waitForTCPReady(t, fmt.Sprintf("localhost:%d", port), 5*time.Second, &stdout, &stderr)
		time.Sleep(250 * time.Millisecond)

		// 1. Proxied Gemini request with synthetic key & prompt text that must never leak into usage.jsonl.
		client := &http.Client{Timeout: 5 * time.Second}
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("http://localhost:%d/v1beta/models/gemini-4-neon:generateContent?key=dummy-secret-usage-key", port), strings.NewReader(`{"contents":[{"parts":[{"text":"TOP_SECRET_PROMPT_TEXT"}]}]}`))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("proxy request failed: %v", err)
		}
		_, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		// 2. Live Antigravity transcript turn.
		f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatalf("open transcript failed: %v", err)
		}
		_, _ = f.WriteString(`{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-carbon-medium","input_tokens":100,"cache_read_tokens":50,"output_tokens":25,"content":"SENSITIVE_TRANSCRIPT_BODY"}` + "\n")
		_ = f.Close()

		// Wait for both entries to be recorded in usage.jsonl.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if b, readErr := os.ReadFile(usageLogPath); readErr == nil {
				lines := strings.Split(strings.TrimSpace(string(b)), "\n")
				if len(lines) >= 2 && lines[0] != "" {
					break
				}
			}
			time.Sleep(150 * time.Millisecond)
		}

		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("failed to send SIGINT: %v", err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("gemtop -u did not exit cleanly: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}

		info, err := os.Stat(usageLogPath)
		if err != nil {
			t.Fatalf("Stat usage log failed: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Errorf("usage log permissions = %04o; want 0600", perm)
		}

		raw, err := os.ReadFile(usageLogPath)
		if err != nil {
			t.Fatalf("ReadFile usage log after shutdown failed: %v", err)
		}
		content := string(raw)
		if strings.Contains(content, "dummy-secret-usage-key") || strings.Contains(content, "TOP_SECRET_PROMPT_TEXT") || strings.Contains(content, "SENSITIVE_TRANSCRIPT_BODY") {
			t.Fatalf("sensitive data leaked into usage.jsonl:\n%s", content)
		}

		lines := strings.Split(strings.TrimSpace(content), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 JSONL entries, got %d:\n%s", len(lines), content)
		}
		seenSources := make(map[string]stats.UsageLogEntry)
		for _, ln := range lines {
			var entry stats.UsageLogEntry
			if err := json.Unmarshal([]byte(ln), &entry); err != nil {
				t.Fatalf("invalid JSONL line %q: %v", ln, err)
			}
			seenSources[entry.Source] = entry
		}
		if p, ok := seenSources["proxy"]; !ok || p.Model != "gemini-4-neon" || p.TotalTokens != 100 || p.Profile != "free" {
			t.Errorf("unexpected proxy usage log entry: ok=%v %+v", ok, p)
		}
		if a, ok := seenSources["antigravity"]; !ok || a.Model != "gemini-4-carbon-medium" || a.TotalTokens != 175 || a.Profile != "free" {
			t.Errorf("unexpected antigravity usage log entry: ok=%v %+v", ok, a)
		}
	})

	t.Run("rejects_empty_target_host", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, binPath, "-port", strconv.Itoa(findFreeLocalPort(t)), "-target", "https://", "-plain")
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit for empty target host, got nil (output: %s)", string(out))
		}
		if !strings.Contains(string(out), "host must not be empty") {
			t.Errorf("expected empty-host error message, got:\n%s", string(out))
		}
	})
}

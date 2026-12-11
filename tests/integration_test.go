package tests

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/proxy"
	"gemtop/internal/stats"
	"gemtop/internal/tui"
)

// waitForCompletedRequests waits briefly for the asynchronous ReverseProxy server goroutine
// to finish its final EOF Read / Close hook (RecordCompletion) after the HTTP client receives the body.
func waitForCompletedRequests(t *testing.T, state *stats.GatewayState, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.RLock()
		got := state.Total2xx + state.Total4xx + state.Total5xx
		state.RUnlock()
		if got >= want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestE2EProxyPipeline tests the full reverse proxy pipeline with a mock upstream server:
// - Gzip stripping (Accept-Encoding removed by Director)
// - Non-blocking streaming and 64 KB tail tap for REST and SSE
// - Model name extraction from path
// - Decoupled accounting (requests always incremented, tokens only if metadata present)
// - 429 status and Retry-After duration tracking
func TestE2EProxyPipeline(t *testing.T) {
	var receivedAcceptEncoding string
	var mu sync.Mutex

	// Mock Upstream Gemini API
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		receivedAcceptEncoding = r.Header.Get("Accept-Encoding")
		mu.Unlock()

		switch {
		case strings.Contains(r.URL.Path, "generateContent"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			// Return REST response with usageMetadata
			_, _ = w.Write([]byte(`{
				"candidates": [{"content": {"parts": [{"text": "Testing 123"}]}}],
				"usageMetadata": {
					"promptTokenCount": 150,
					"candidatesTokenCount": 50,
					"totalTokenCount": 200,
					"cachedContentTokenCount": 25
				}
			}`))

		case strings.Contains(r.URL.Path, "streamGenerateContent"):
			// Return SSE stream
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, ok := w.(http.Flusher)
			_, _ = w.Write([]byte("data: {\"candidates\": [{\"content\": {\"parts\": [{\"text\": \"Chunk 1\"}]}}]}\n\n"))
			if ok {
				flusher.Flush()
			}
			time.Sleep(10 * time.Millisecond)
			_, _ = w.Write([]byte("data: {\"candidates\": [{\"content\": {\"parts\": [{\"text\": \"Chunk 2\"}]}}], \"usageMetadata\": {\"promptTokenCount\": 300, \"candidatesTokenCount\": 100, \"totalTokenCount\": 400, \"cachedContentTokenCount\": 0}}\n\n"))
			if ok {
				flusher.Flush()
			}

		case strings.Contains(r.URL.Path, "countTokens"):
			// Call without usageMetadata (only totalTokens count query)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"totalTokens": 85}`))

		case strings.Contains(r.URL.Path, "throttle"):
			w.Header().Set("Retry-After", "15")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error": {"code": 429, "message": "Resource has been exhausted", "status": "RESOURCE_EXHAUSTED"}}`))

		case strings.Contains(r.URL.Path, "badkey"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error": {"code": 403, "message": "API key not valid", "status": "PERMISSION_DENIED"}}`))

		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"models": []}`))
		}
	}))
	defer upstream.Close()

	// Initialize GatewayState
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		StartTime:      time.Now(),
		SortBy:         "tokens",
		CurrentProfile: "paid",
	}

	upstreamURL, _ := url.Parse(upstream.URL)
	proxyHandler := proxy.NewGatewayReverseProxy(upstreamURL, 10*time.Second, state)

	// Create test HTTP server with full gemtop host & origin guards matching main.go
	proxyServer := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if !proxy.IsAllowedHost(req.Host) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		if origin := req.Header.Get("Origin"); origin != "" && !proxy.IsAllowedOrigin(origin) {
			http.Error(rw, "Forbidden: Cross-origin request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		if fetchSite := req.Header.Get("Sec-Fetch-Site"); fetchSite == "cross-site" {
			http.Error(rw, "Forbidden: Cross-site request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		proxyHandler.ServeHTTP(rw, req)
	}))
	defer proxyServer.Close()

	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Test standard REST generateContent with active model gemini-3.8-flash
	req1, _ := http.NewRequest("POST", proxyServer.URL+"/v1beta/models/gemini-3.8-flash:generateContent?key=secret-key-123", bytes.NewBufferString("{}"))
	req1.Header.Set("Accept-Encoding", "gzip, deflate, br")
	resp1, err := client.Do(req1)
	if err != nil {
		t.Fatalf("req1 failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()

	if !strings.Contains(string(body1), "Testing 123") {
		t.Errorf("expected body to contain 'Testing 123', got: %s", string(body1))
	}

	mu.Lock()
	if receivedAcceptEncoding != "" {
		t.Errorf("expected Accept-Encoding to be stripped by Director, but upstream received: %q", receivedAcceptEncoding)
	}
	mu.Unlock()

	// Verify model stats for gemini-3.8-flash
	waitForCompletedRequests(t, state, 1)
	state.RLock()
	mFlash := state.Models["gemini-3.8-flash"]
	var flashReqs, flashRPD, flashTotal, flashPrompt, flashOut, flashCached int
	if mFlash != nil {
		flashReqs = mFlash.TotalReqs
		flashRPD = mFlash.RPD
		flashTotal = mFlash.TotalTokens
		flashPrompt = mFlash.PromptTokens
		flashOut = mFlash.OutputTokens
		flashCached = mFlash.CachedTokens
	}
	state.RUnlock()
	if mFlash == nil {
		t.Fatalf("expected gemini-3.8-flash to be recorded in state")
	}
	if flashReqs != 1 || flashRPD != 1 {
		t.Errorf("expected 1 req and 1 RPD, got reqs=%d rpd=%d", flashReqs, flashRPD)
	}
	if flashTotal != 200 || flashPrompt != 150 || flashOut != 50 || flashCached != 25 {
		t.Errorf("token accounting mismatch: total=%d prompt=%d out=%d cached=%d", flashTotal, flashPrompt, flashOut, flashCached)
	}

	// 2. Test SSE streaming streamGenerateContent with active model gemini-3.1-pro-preview
	req2, _ := http.NewRequest("POST", proxyServer.URL+"/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse", bytes.NewBufferString("{}"))
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("req2 failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	if !strings.Contains(string(body2), "Chunk 1") || !strings.Contains(string(body2), "Chunk 2") {
		t.Errorf("expected SSE body to contain Chunk 1 and Chunk 2, got: %s", string(body2))
	}

	// Verify model stats for gemini-3.1-pro-preview
	waitForCompletedRequests(t, state, 2)
	state.RLock()
	mPro := state.Models["gemini-3.1-pro-preview"]
	var proReqs, proTotal, proPrompt, proOut int
	if mPro != nil {
		proReqs = mPro.TotalReqs
		proTotal = mPro.TotalTokens
		proPrompt = mPro.PromptTokens
		proOut = mPro.OutputTokens
	}
	state.RUnlock()
	if mPro == nil {
		t.Fatalf("expected gemini-3.1-pro-preview to be recorded in state")
	}
	if proReqs != 1 || proTotal != 400 || proPrompt != 300 || proOut != 100 {
		t.Errorf("pro token accounting mismatch: reqs=%d total=%d prompt=%d out=%d", proReqs, proTotal, proPrompt, proOut)
	}

	// 3. Test decoupled accounting with active model gemini-3.5-flash-lite (countTokens: increments requests, 0 tokens)
	req3, _ := http.NewRequest("POST", proxyServer.URL+"/v1beta/models/gemini-3.5-flash-lite:countTokens", bytes.NewBufferString("{}"))
	resp3, err := client.Do(req3)
	if err != nil {
		t.Fatalf("req3 failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp3.Body)
	_ = resp3.Body.Close()

	waitForCompletedRequests(t, state, 3)
	state.RLock()
	m2Flash := state.Models["gemini-3.5-flash-lite"]
	var liteReqs, liteTotal int
	if m2Flash != nil {
		liteReqs = m2Flash.TotalReqs
		liteTotal = m2Flash.TotalTokens
	}
	state.RUnlock()
	if m2Flash == nil {
		t.Fatalf("expected gemini-3.5-flash-lite to be recorded")
	}
	if liteReqs != 1 || liteTotal != 0 {
		t.Errorf("decoupled accounting rule violated: TotalReqs=%d, TotalTokens=%d", liteReqs, liteTotal)
	}

	// 4. Test 429 Throttle & Retry-After
	req4, _ := http.NewRequest("POST", proxyServer.URL+"/v1beta/models/gemini-3.8-flash:throttle", bytes.NewBufferString("{}"))
	resp4, err := client.Do(req4)
	if err != nil {
		t.Fatalf("req4 failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp4.Body)
	_ = resp4.Body.Close()

	waitForCompletedRequests(t, state, 4)
	state.RLock()
	if state.Total429 != 1 {
		t.Errorf("expected Total429=1, got %d", state.Total429)
	}
	if state.Last429RetryIn != 15*time.Second {
		t.Errorf("expected Last429RetryIn=15s, got %v", state.Last429RetryIn)
	}
	state.RUnlock()

	// 5. Test 403 Client Error extraction
	req5, _ := http.NewRequest("GET", proxyServer.URL+"/v1beta/models/gemini-3.1-pro-preview:badkey", nil)
	resp5, err := client.Do(req5)
	if err != nil {
		t.Fatalf("req5 failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp5.Body)
	_ = resp5.Body.Close()

	waitForCompletedRequests(t, state, 5)
	state.RLock()
	if state.Total4xx < 2 {
		t.Errorf("expected Total4xx >= 2, got %d", state.Total4xx)
	}
	if !strings.Contains(state.LastClientError, "403 Forbidden") || !strings.Contains(state.LastClientError, "API key not valid") {
		t.Errorf("expected last client error to record 403 Forbidden and message, got: %q", state.LastClientError)
	}
	state.RUnlock()

	// 6. Test system-or-meta path
	req6, _ := http.NewRequest("GET", proxyServer.URL+"/v1beta/models", nil)
	resp6, err := client.Do(req6)
	if err != nil {
		t.Fatalf("req6 failed: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp6.Body)
	_ = resp6.Body.Close()

	waitForCompletedRequests(t, state, 6)

	state.RLock()
	mMeta := state.Models["system-or-meta"]
	if mMeta == nil || mMeta.TotalReqs != 1 {
		t.Errorf("expected system-or-meta model to be recorded with 1 req")
	}
	state.RUnlock()
}

// TestSecurityHostHeaderGuard tests DNS rebinding and Host header validation.
func TestSecurityHostHeaderGuard(t *testing.T) {
	handler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		if !proxy.IsAllowedHost(req.Host) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte("OK"))
	})

	testServer := httptest.NewServer(handler)
	defer testServer.Close()

	client := &http.Client{}

	// Valid localhost host
	reqValid, _ := http.NewRequest("GET", testServer.URL, nil)
	reqValid.Host = "localhost:8080"
	respValid, err := client.Do(reqValid)
	if err != nil || respValid.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 for localhost:8080, got: %v", respValid.StatusCode)
	}

	// Valid 127.0.0.1 host
	reqIP, _ := http.NewRequest("GET", testServer.URL, nil)
	reqIP.Host = "127.0.0.1:8080"
	respIP, err := client.Do(reqIP)
	if err != nil || respIP.StatusCode != http.StatusOK {
		t.Errorf("expected status 200 for 127.0.0.1:8080, got: %v", respIP.StatusCode)
	}

	// Malicious host
	reqEvil, _ := http.NewRequest("GET", testServer.URL, nil)
	reqEvil.Host = "attacker.evil.com:8080"
	respEvil, err := client.Do(reqEvil)
	if err != nil || respEvil.StatusCode != http.StatusForbidden {
		t.Errorf("expected status 403 Forbidden for attacker.evil.com, got: %v", respEvil.StatusCode)
	}
}

// TestLargeTailBufferBoundedSafety tests that the tail buffer does not exceed 64 KB.
func TestLargeTailBufferBoundedSafety(t *testing.T) {
	// Create a large 1 MB stream ending with usageMetadata
	largePrefix := bytes.Repeat([]byte("abcdefghij"), 100000) // 1,000,000 bytes
	trailingJSON := []byte(`{"usageMetadata": {"promptTokenCount": 50, "candidatesTokenCount": 25, "totalTokenCount": 75}}`)
	fullData := append(largePrefix, trailingJSON...)

	reader := io.NopCloser(bytes.NewReader(fullData))
	state := &stats.GatewayState{
		Models: make(map[string]*stats.ModelStats),
	}

	inspecting := proxy.NewInspectingReadCloser(reader, http.StatusOK, "gemini-3.8-flash", http.Header{}, state)

	buf := make([]byte, 8192)
	totalRead := 0
	for {
		n, err := inspecting.Read(buf)
		totalRead += n
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("unexpected read error: %v", err)
		}
	}

	tailLen := inspecting.TailBufferLen()
	_ = inspecting.Close()

	if totalRead != len(fullData) {
		t.Errorf("total read = %d; want %d", totalRead, len(fullData))
	}

	// Verify tail buffer length is bounded to MaxTailBuf (64 KB)
	if tailLen > proxy.MaxTailBuf {
		t.Errorf("tail buffer exceeded 64 KB limit: length = %d", tailLen)
	}

	// Verify usage was still correctly parsed from the tail
	state.RLock()
	m := state.Models["gemini-3.8-flash"]
	if m == nil || m.TotalTokens != 75 {
		t.Errorf("expected usage to be parsed from bounded tail buffer: %+v", m)
	}
	state.RUnlock()
}

// TestCustomProfilesLoading tests loading ~/.gemtop-profiles.json format.
func TestCustomProfilesLoading(t *testing.T) {
	tmpDir := t.TempDir()
	profileFile := filepath.Join(tmpDir, ".gemtop-profiles.json")

	customJSON := `{
		"ai-course-uk": {
			"description": "Google AI Professional Course (UK Elevated Free Tier)",
			"models": {
				"gemini-3.8-flash":        { "rpm": 60, "tpm": 3000000, "rpd": 4000 },
				"gemini-3.1-pro-preview":  { "rpm": 15, "tpm": 1000000, "rpd": 500 }
			}
		}
	}`

	if err := os.WriteFile(profileFile, []byte(customJSON), 0600); err != nil {
		t.Fatalf("failed to write custom profile: %v", err)
	}

	config.InitProfiles()
	config.LoadCustomProfiles(profileFile)

	limitsFlash := config.GetLimitsForModel("ai-course-uk", "gemini-3.8-flash")
	if limitsFlash.RPM != 60 || limitsFlash.TPM != 3000000 || limitsFlash.RPD != 4000 {
		t.Errorf("custom profile for flash failed: %+v", limitsFlash)
	}

	limitsPro := config.GetLimitsForModel("ai-course-uk", "gemini-3.1-pro-preview")
	if limitsPro.RPM != 15 || limitsPro.TPM != 1000000 || limitsPro.RPD != 500 {
		t.Errorf("custom profile for pro failed: %+v", limitsPro)
	}
}

// TestPacificMidnightRollover verifies the Pacific time date boundary rollover resets RPD.
func TestPacificMidnightRollover(t *testing.T) {
	loc, _ := time.LoadLocation("America/Los_Angeles")

	state := &stats.GatewayState{
		Models: make(map[string]*stats.ModelStats),
	}
	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name: "gemini-3.8-flash",
		RPD:  150,
	}

	// Yesterday's date
	lastDate := "2026-10-08"

	// When current date is evaluated, it should detect rollover and reset RPD to 0
	stats.CheckPacificMidnightRollover(state, &lastDate, loc, "")

	state.RLock()
	if state.Models["gemini-3.8-flash"].RPD != 0 {
		t.Errorf("expected RPD to be reset to 0 after Pacific midnight rollover, got: %d", state.Models["gemini-3.8-flash"].RPD)
	}
	state.RUnlock()
}

// TestPlainScreenReaderMode verifies output format for -plain flag.
func TestPlainScreenReaderMode(t *testing.T) {
	config.InitProfiles()

	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
	}

	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name: "gemini-3.8-flash",
		RPM:  12,
		TPM:  1100000,
		RPD:  1120,
	}

	var out bytes.Buffer
	tui.FprintPlainLog(&out, state, "gemini-3.8-flash", 200)
	outputStr := out.String()

	// Verify accessible -plain log output format: [12:15:00] gemini-3.8-flash: 12/15 RPM (80%), ... Status: WARN.
	if !strings.Contains(outputStr, "gemini-3.8-flash") || !strings.Contains(outputStr, "RPM") || !strings.Contains(outputStr, "TPM") || !strings.Contains(outputStr, "RPD") {
		t.Errorf("plain log output did not match expected screen reader format: %s", outputStr)
	}
}

// TestLayoutRendersWithoutCrash verifies TUI string templates compile and render cleanly.
func TestLayoutRendersWithoutCrash(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "ai-course-uk",
		StartTime:      time.Now().Add(-1 * time.Hour),
		SortBy:         "tokens",
	}

	// Empty state
	empty := tui.RenderEmptyState(state, 8080)
	if !strings.Contains(empty, "gemtop") || !strings.Contains(empty, "Ready for traffic") {
		t.Errorf("empty state render failure: %s", empty)
	}

	// Help overlay
	help := tui.RenderHelpOverlay()
	if !strings.Contains(help, "HELP & METRIC DEFINITIONS") {
		t.Errorf("help overlay render failure: %s", help)
	}

	// Active state with models
	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:          "gemini-3.8-flash",
		LastSeen:      time.Now(),
		TotalReqs:     1420,
		TotalTokens:   1100000,
		PromptTokens:  800000,
		OutputTokens:  300000,
		CachedTokens:  200000,
		RPM:           12,
		TPM:           550000,
		RPD:           1120,
		ChurnPercent:  18.0,
		WindowHistory: []stats.RequestSample{{Timestamp: time.Now(), Tokens: 1000}},
		History5m:     []stats.RequestSample{{Timestamp: time.Now(), Tokens: 1000}},
	}

	active := tui.RenderActiveDashboard(state, 8080)
	if (!strings.Contains(active, "TOP 2 ACTIVE MODELS") && !strings.Contains(active, "TOP 3 ACTIVE MODELS")) || !strings.Contains(active, "AGGREGATE TOTALS") {
		t.Errorf("active dashboard render failure: %s", active)
	}
}

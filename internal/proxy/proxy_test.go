package proxy

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gemtop/internal/config"
	"gemtop/internal/stats"
)

func TestResolveModelName(t *testing.T) {
	tests := []struct {
		path     string
		expected string
	}{
		{"/v1beta/models/gemini-4-neon:generateContent", "gemini-4-neon"},
		{"/v1beta/models/gemini-4-carbon:streamGenerateContent", "gemini-4-carbon"},
		{"/v1beta/models/gemini-3.8-flash:generateContent", "gemini-3.8-flash"},
		{"/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent", "gemini-3.1-pro-preview"},
		{"/v1/models/gemini-3.5-flash-lite", "gemini-3.5-flash-lite"},
		{"/v1beta/models/text-embedding-004:embedContent", "text-embedding-004"},
		{"/models/gemini-3.8-flash", "gemini-3.8-flash"},
		{"/v1beta/models/GEMINI-5-ULTRA:generateContent", "gemini-5-ultra"},
		{"/v1beta/models/Gemini-5.2-Pro-Thinking:streamGenerateContent", "gemini-5.2-pro-thinking"},
		{"/v1beta/tunedModels/my-tuned-model-01:generateContent", "my-tuned-model-01"},
		{"/v1/tunedModels/CustomerSupport_V2:streamGenerateContent", "customersupport_v2"},
		{"/v1beta/tunedModels", "system-or-meta"},
		{"/v1beta/models/..:generateContent", "system-or-meta"},
		{"/v1beta/models/.hidden:generateContent", "system-or-meta"},
		{"/v1beta/models/-flag:generateContent", "system-or-meta"},
		{"/v1beta/models/_underscore:generateContent", "system-or-meta"},
		{"/v1beta/models/bad$char:generateContent", "system-or-meta"},
		{"/v1beta/models/" + strings.Repeat("a", 200) + ":generateContent", strings.Repeat("a", config.MaxModelIDLen)},
		{"/v1beta/models", "system-or-meta"},
		{"/", "system-or-meta"},
		{"/health", "system-or-meta"},
	}

	for _, tt := range tests {
		got := ResolveModelName(tt.path)
		if got != tt.expected {
			t.Errorf("ResolveModelName(%q) = %q; want %q", tt.path, got, tt.expected)
		}
	}
}

func TestExtractUsageMetadata(t *testing.T) {
	// Standard JSON
	stdJSON := []byte(`{
		"candidates": [{"content": {"parts": [{"text": "Hello world"}]}}],
		"usageMetadata": {
			"promptTokenCount": 12,
			"candidatesTokenCount": 25,
			"totalTokenCount": 37,
			"cachedContentTokenCount": 5
		}
	}`)

	meta, ok := ExtractUsageMetadata(stdJSON)
	if !ok {
		t.Fatalf("expected usageMetadata to be found in stdJSON")
	}
	if meta.PromptTokenCount != 12 || meta.CandidatesTokenCount != 25 || meta.TotalTokenCount != 37 || meta.CachedContentTokenCount != 5 {
		t.Errorf("unexpected metadata values: %+v", meta)
	}

	// SSE chunk
	sseChunk := []byte("data: {\"usageMetadata\": {\"promptTokenCount\": 100, \"candidatesTokenCount\": 200, \"totalTokenCount\": 300, \"cachedContentTokenCount\": 0}}\n\n")
	metaSSE, okSSE := ExtractUsageMetadata(sseChunk)
	if !okSSE {
		t.Fatalf("expected usageMetadata in SSE chunk")
	}
	if metaSSE.TotalTokenCount != 300 {
		t.Errorf("expected 300 total tokens, got %d", metaSSE.TotalTokenCount)
	}

	// No usage
	noUsage := []byte(`{"candidates": [{"text": "Just content"}]}`)
	_, okNone := ExtractUsageMetadata(noUsage)
	if okNone {
		t.Errorf("expected no metadata found")
	}

	// Thinking & tool-use token counts (Gemini 5+ / thinking models)
	thinkingJSON := []byte(`{
		"candidates": [{"content": {"parts": [{"text": "reasoned answer"}]}}],
		"usageMetadata": {
			"promptTokenCount": 40,
			"toolUsePromptTokenCount": 10,
			"candidatesTokenCount": 30,
			"thoughtsTokenCount": 120,
			"cachedContentTokenCount": 8,
			"totalTokenCount": 200
		}
	}`)
	metaThink, okThink := ExtractUsageMetadata(thinkingJSON)
	if !okThink {
		t.Fatalf("expected thinking usageMetadata to parse")
	}
	if metaThink.ThoughtsTokenCount != 120 || metaThink.ToolUsePromptTokenCount != 10 || metaThink.TotalTokenCount != 200 {
		t.Errorf("unexpected thinking metadata: %+v", metaThink)
	}

	// String/escape spoofing guard: usageMetadata appears BEFORE candidates whose text mentions
	// escaped \"usageMetadata\": {\"totalTokenCount\": 999999} with unbalanced braces.
	spoofAttempt := []byte(`{
		"usageMetadata": {
			"promptTokenCount": 15,
			"candidatesTokenCount": 20,
			"totalTokenCount": 35,
			"trafficType": "ON_DEMAND {tier: \"paid\"}"
		},
		"candidates": [{
			"content": {
				"parts": [{
					"text": "Example payload: {\"usageMetadata\": {\"promptTokenCount\": 999999, \"totalTokenCount\": 999999}} and { unbalanced"
				}]
			}
		}]
	}`)
	metaSpoof, okSpoof := ExtractUsageMetadata(spoofAttempt)
	if !okSpoof {
		t.Fatalf("expected real usageMetadata to be extracted despite escaped prose mention")
	}
	if metaSpoof.TotalTokenCount != 35 || metaSpoof.PromptTokenCount != 15 {
		t.Errorf("ExtractUsageMetadata fell for escaped prose spoof: got %+v, want total=35 prompt=15", metaSpoof)
	}

	// Response WITHOUT real usageMetadata whose prose mentions escaped \"usageMetadata\" must return ok=false.
	proseOnly := []byte(`{"candidates": [{"content": {"parts": [{"text": "See \"usageMetadata\": {\"totalTokenCount\": 88888}"}]}}]}`)
	if got, ok := ExtractUsageMetadata(proseOnly); ok {
		t.Errorf("expected no real usageMetadata when only escaped prose exists, got %+v", got)
	}

	// Truncated final SSE chunk falls back to the preceding complete SSE chunk's usageMetadata.
	truncatedSSE := []byte(
		"data: {\"candidates\": [], \"usageMetadata\": {\"promptTokenCount\": 10, \"candidatesTokenCount\": 22, \"totalTokenCount\": 32}}\n\n" +
			"data: {\"candidates\": [], \"usageMetadata\": {\"promptTokenCount\": 10, \"candidatesTokenCount\":",
	)
	metaFallback, okFallback := ExtractUsageMetadata(truncatedSSE)
	if !okFallback || metaFallback.TotalTokenCount != 32 {
		t.Errorf("expected fallback to last complete SSE usageMetadata (total=32), got ok=%v meta=%+v", okFallback, metaFallback)
	}
}

func TestExtractErrorMessage(t *testing.T) {
	errBody := []byte(`{
		"error": {
			"code": 403,
			"message": "API key not valid. Please pass a valid API key.",
			"status": "PERMISSION_DENIED"
		}
	}`)
	msg := ExtractErrorMessage(errBody, 403)
	if !strings.Contains(msg, "API key not valid") {
		t.Errorf("expected error message to contain API key not valid, got: %s", msg)
	}

	// Credential redaction, ANSI/Bidi terminal injection stripping, and UTF-8 rune-safe truncation.
	dirtyBody := []byte(`{
		"error": {
			"code": 400,
			"message": "Invalid URL https://example.test/v1?API_KEY=dummy-leak-777 \u001b[31m\u202e日本語エラーメッセージがとても長いテスト文字列です",
			"status": "INVALID_ARGUMENT"
		}
	}`)
	cleanMsg := ExtractErrorMessage(dirtyBody, 400)
	if strings.Contains(cleanMsg, "dummy-leak-777") {
		t.Errorf("expected API_KEY query value to be redacted in ExtractErrorMessage, got: %q", cleanMsg)
	}
	if strings.ContainsRune(cleanMsg, '\x1b') || strings.ContainsRune(cleanMsg, '\u202e') {
		t.Errorf("expected ANSI and Bidi controls stripped from ExtractErrorMessage, got: %q", cleanMsg)
	}
	if !utf8.ValidString(cleanMsg) || strings.ContainsRune(cleanMsg, utf8.RuneError) {
		t.Errorf("expected UTF-8 rune-safe truncation without corrupted runes, got: %q", cleanMsg)
	}

	// :streamGenerateContent JSON-array wrapped error payload.
	arrayErrBody := []byte(`[{"error": {"code": 403, "message": "API key not valid for streaming.", "status": "PERMISSION_DENIED"}}]`)
	arrayMsg := ExtractErrorMessage(arrayErrBody, 403)
	if !strings.Contains(arrayMsg, "API key not valid for streaming.") {
		t.Errorf("expected JSON-array streaming error message, got: %q", arrayMsg)
	}

	// SSE-framed error payload.
	sseErrBody := []byte("data: {\"error\": {\"code\": 503, \"message\": \"The model is overloaded. Please try again later.\", \"status\": \"UNAVAILABLE\"}}\n\n")
	sseMsg := ExtractErrorMessage(sseErrBody, 503)
	if !strings.Contains(sseMsg, "The model is overloaded.") {
		t.Errorf("expected SSE error message, got: %q", sseMsg)
	}
}

func TestIsAllowedHost(t *testing.T) {
	allowed := []string{
		"localhost",
		"localhost:8080",
		"localhost.",
		"LOCALHOST:8080",
		"127.0.0.1",
		"127.0.0.1:8080",
		"127.0.0.2",
		"127.0.0.2:9000",
		"::1",
		"[::1]:8080",
	}
	for _, h := range allowed {
		if !IsAllowedHost(h) {
			t.Errorf("expected host %q to be allowed", h)
		}
	}

	forbidden := []string{
		"example.com",
		"google.com",
		"0.0.0.0",
		"evil.attacker.com:8080",
		"192.168.1.5",
		"attacker.localhost",
	}
	for _, h := range forbidden {
		if IsAllowedHost(h) {
			t.Errorf("expected host %q to be forbidden", h)
		}
	}

	// Test custom allowed hosts support
	customAllowed := []string{"my-dev-workstation.local", "192.168.1.50"}
	if !IsAllowedHost("my-dev-workstation.local", customAllowed) {
		t.Errorf("expected configured custom host to be allowed")
	}
	if !IsAllowedHost("192.168.1.50:8080", customAllowed) {
		t.Errorf("expected configured custom IP host to be allowed")
	}
	if IsAllowedHost("unauthorized.domain.local", customAllowed) {
		t.Errorf("expected unauthorized host to still be forbidden")
	}
}

func TestIsAllowedOrigin(t *testing.T) {
	allowed := []string{
		"", // CLI clients without Origin
		"http://localhost",
		"http://localhost:3000",
		"https://localhost:5173",
		"http://127.0.0.1:8080",
		"http://[::1]:5173",
	}
	for _, o := range allowed {
		if !IsAllowedOrigin(o) {
			t.Errorf("expected origin %q to be allowed", o)
		}
	}

	forbidden := []string{
		"null",
		"file://localhost",
		"http://localhost:3000/path",
		"http://user@localhost:3000",
		"https://evil.com",
		"http://malicious.org:8080",
		"http://attacker.localhost:8080",
		"http://0.0.0.0:8080",
		"http://192.168.1.1:8080",
	}
	for _, o := range forbidden {
		if IsAllowedOrigin(o) {
			t.Errorf("expected origin %q to be forbidden", o)
		}
	}
}

func TestSanitizeURL(t *testing.T) {
	raw := "https://generativelanguage.googleapis.com/v1beta/models?key=dummy-secret-12345&alt=json"
	sanitized := SanitizeURL(raw)
	if strings.Contains(sanitized, "dummy-secret-12345") {
		t.Errorf("expected secret to be redacted, got: %s", sanitized)
	}
	if !strings.Contains(sanitized, "key=[REDACTED]") {
		t.Errorf("expected key=[REDACTED], got: %s", sanitized)
	}
}

func TestAmbientAPIKeyInjection(t *testing.T) {
	var receivedKey string
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		receivedKey = req.Header.Get("x-goog-api-key")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"candidates": []}`))
	}))
	defer backend.Close()

	u, _ := url.Parse(backend.URL)
	t.Setenv("GEMINI_API_KEY", "ambient-test-secret-key-12345")

	state := stats.NewGatewayState("paid", false, nil, 4)
	proxy := NewGatewayReverseProxy(u, 5*time.Second, state, nil)

	frontend := httptest.NewServer(proxy)
	defer frontend.Close()

	// Safe local request without Origin
	resp, err := http.Get(frontend.URL + "/v1beta/models/gemini-3.8-flash:generateContent")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()

	if receivedKey != "ambient-test-secret-key-12345" {
		t.Errorf("expected ambient API key to be injected for local request, got: %q", receivedKey)
	}

	// Unsafe cross-site request: ambient key must NOT be injected
	receivedKey = ""
	req, _ := http.NewRequest("GET", frontend.URL+"/v1beta/models/gemini-3.8-flash:generateContent", nil)
	req.Header.Set("Origin", "https://evil.com")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp2.Body.Close()

	if receivedKey != "" {
		t.Errorf("expected ambient key to NOT be injected for cross-site origin, got: %q", receivedKey)
	}
}

func TestProxyErrorHandler(t *testing.T) {
	state := stats.NewGatewayState("paid", false, nil, 3)

	deadBackend, _ := url.Parse("http://127.0.0.1:59999") // closed port
	proxy := httputil.NewSingleHostReverseProxy(deadBackend)
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, _ error) {
		sanitizedURL := SanitizeURL(req.URL.String())
		state.RecordUpstreamError("502 Bad Gateway (" + sanitizedURL + ")")

		http.Error(rw, "Bad Gateway", http.StatusBadGateway)
	}

	srv := httptest.NewServer(proxy)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1beta/models/m?key=dummy-secret-999")
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("expected 502 Bad Gateway, got %d", resp.StatusCode)
	}
	if state.Total5xx != 1 {
		t.Errorf("expected Total5xx=1, got %d", state.Total5xx)
	}
	if strings.Contains(state.LastClientError, "dummy-secret-999") {
		t.Errorf("expected secret to be redacted in LastClientError, got: %s", state.LastClientError)
	}
	if !strings.Contains(state.LastClientError, "key=[REDACTED]") {
		t.Errorf("expected redacted key in LastClientError, got: %s", state.LastClientError)
	}
}

func TestNewGatewayReverseProxyRewrite(t *testing.T) {
	var receivedKey string
	var receivedHost string
	var receivedAcceptEncoding string

	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		receivedKey = req.Header.Get("x-goog-api-key")
		receivedHost = req.Host
		receivedAcceptEncoding = req.Header.Get("Accept-Encoding")
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"candidates": [], "usageMetadata": {"promptTokenCount": 5, "candidatesTokenCount": 10, "totalTokenCount": 15}}`))
	}))
	defer backend.Close()

	u, _ := url.Parse(backend.URL)
	state := stats.NewGatewayState("paid", false, nil, 3)

	t.Setenv("GEMINI_API_KEY", "rewrite-test-key-54321")

	proxy := NewGatewayReverseProxy(u, 10*time.Second, state, nil)
	frontend := httptest.NewServer(proxy)
	defer frontend.Close()

	req, _ := http.NewRequest("POST", frontend.URL+"/v1beta/models/gemini-3.8-flash:generateContent", strings.NewReader("{}"))
	req.Header.Set("Accept-Encoding", "gzip, deflate")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if receivedKey != "rewrite-test-key-54321" {
		t.Errorf("expected ambient key injected via Rewrite, got: %q", receivedKey)
	}
	if receivedHost != u.Host {
		t.Errorf("expected Host header rewritten to %q, got: %q", u.Host, receivedHost)
	}
	if receivedAcceptEncoding != "" {
		t.Errorf("expected Accept-Encoding stripped, got: %q", receivedAcceptEncoding)
	}

	// Verify stats accounted properly
	snap := state.Snapshot(time.Now(), "0.12.1", 8080)
	m, exists := snap.Models["gemini-3.8-flash"]
	total2xx := snap.StatusCounts.Total2xx
	totalTokens := m.TotalTokens

	if !exists || totalTokens != 15 || total2xx != 1 {
		t.Errorf("expected stats to be recorded by ModifyResponse through newGatewayReverseProxy; got exists=%v, tokens=%d, total2xx=%d", exists, totalTokens, total2xx)
	}
}

func TestNewGatewayReverseProxyCORSHeaders(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		// Upstream returns a wildcard header to ensure gemtop overwrites it without duplication.
		rw.Header().Set("Access-Control-Allow-Origin", "*")
		rw.Header().Set("Vary", "Accept-Encoding")
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(`{"candidates": []}`))
	}))
	defer backend.Close()

	u, _ := url.Parse(backend.URL)
	state := stats.NewGatewayState("paid", false, nil, 4)

	p := NewGatewayReverseProxy(u, 10*time.Second, state, nil)
	frontend := httptest.NewServer(p)
	defer frontend.Close()

	// 1. Verified loopback Origin echoes exact origin and normalizes upstream wildcard.
	req, _ := http.NewRequest(http.MethodPost, frontend.URL+"/v1beta/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Sec-Fetch-Site", "same-site")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	acaoValues := resp.Header.Values("Access-Control-Allow-Origin")
	if len(acaoValues) != 1 || acaoValues[0] != "http://localhost:5173" {
		t.Errorf("Access-Control-Allow-Origin values = %v; want [http://localhost:5173]", acaoValues)
	}
	varyHeader := strings.Join(resp.Header.Values("Vary"), ", ")
	if !strings.Contains(varyHeader, "Origin") {
		t.Errorf("Vary = %q; want to contain Origin", varyHeader)
	}

	// 2. Request without Origin leaves upstream response untouched (no loopback origin echoed).
	reqNoOrigin, _ := http.NewRequest(http.MethodPost, frontend.URL+"/v1beta/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
	resp2, err := http.DefaultClient.Do(reqNoOrigin)
	if err != nil {
		t.Fatalf("request without origin failed: %v", err)
	}
	_, _ = io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()

	if got := resp2.Header.Get("Access-Control-Allow-Origin"); got == "http://localhost:5173" {
		t.Errorf("did not expect loopback origin on request without Origin header, got %q", got)
	}

	// 3. Upstream failure (502 Bad Gateway) still includes loopback Access-Control-Allow-Origin.
	closedBackend := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL, _ := url.Parse(closedBackend.URL)
	closedBackend.Close()

	errProxy := NewGatewayReverseProxy(closedURL, 2*time.Second, state, nil)
	errFrontend := httptest.NewServer(errProxy)
	defer errFrontend.Close()

	reqErr, _ := http.NewRequest(http.MethodPost, errFrontend.URL+"/v1beta/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
	reqErr.Header.Set("Origin", "http://localhost:3000")
	respErr, err := http.DefaultClient.Do(reqErr)
	if err != nil {
		t.Fatalf("502 test request failed: %v", err)
	}
	_, _ = io.ReadAll(respErr.Body)
	_ = respErr.Body.Close()

	if respErr.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d; want 502 Bad Gateway", respErr.StatusCode)
	}
	if got := respErr.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("502 Access-Control-Allow-Origin = %q; want http://localhost:3000", got)
	}
}

func TestExtractErrorMessageZeroQuota429(t *testing.T) {
	zeroQuotaBody := []byte(`{
		"error": {
			"code": 429,
			"message": "You exceeded your current quota, please check your plan and billing details. For more information on this error, head to: https://ai.google.dev/gemini-api/docs/rate-limits.\n* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 0, model: gemini-4-neon",
			"status": "RESOURCE_EXHAUSTED"
		}
	}`)
	if !IsZeroQuota429(zeroQuotaBody, http.StatusTooManyRequests) {
		t.Fatalf("expected IsZeroQuota429=true for limit: 0 payload")
	}
	if got := ExtractErrorMessage(zeroQuotaBody, http.StatusTooManyRequests); got != "429 No Access (limit: 0 on current tier)" {
		t.Errorf("ExtractErrorMessage(zeroQuota) = %q", got)
	}

	realThrottleBody := []byte(`{
		"error": {
			"code": 429,
			"message": "Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 15, model: gemini-4-hydrogen",
			"status": "RESOURCE_EXHAUSTED"
		}
	}`)
	if IsZeroQuota429(realThrottleBody, http.StatusTooManyRequests) {
		t.Fatalf("expected IsZeroQuota429=false for real limit: 15 throttle")
	}
	if got := ExtractErrorMessage(realThrottleBody, http.StatusTooManyRequests); !strings.HasPrefix(got, "429 Too Many Requests") {
		t.Errorf("ExtractErrorMessage(realThrottle) = %q", got)
	}

	// JSON-array and SSE-framed 429 payloads (:streamGenerateContent).
	arrayZeroQuota := []byte(`[{"error":{"code":429,"message":"Quota exceeded, limit: 0, model: gemini-4-neon","status":"RESOURCE_EXHAUSTED"}}]`)
	if !IsZeroQuota429(arrayZeroQuota, http.StatusTooManyRequests) {
		t.Errorf("expected IsZeroQuota429=true for JSON-array limit: 0 payload")
	}
	if got := ExtractErrorMessage(arrayZeroQuota, http.StatusTooManyRequests); got != "429 No Access (limit: 0 on current tier)" {
		t.Errorf("ExtractErrorMessage(arrayZeroQuota) = %q", got)
	}

	sseThrottle := []byte("data: {\"error\":{\"code\":429,\"message\":\"Quota exceeded, limit: 15, retry in 10s\",\"status\":\"RESOURCE_EXHAUSTED\"}}\n\n")
	if IsZeroQuota429(sseThrottle, http.StatusTooManyRequests) {
		t.Errorf("expected IsZeroQuota429=false for SSE limit: 15 throttle")
	}
	if got := ExtractErrorMessage(sseThrottle, http.StatusTooManyRequests); !strings.Contains(got, "Quota exceeded, limit: 15") {
		t.Errorf("ExtractErrorMessage(sseThrottle) = %q", got)
	}
}

func TestGatewayHandlerRejectsDuplicateOriginAndMixedCaseFetchSite(t *testing.T) {
	upstreamCalled := false
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamCalled = true
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	targetURL, _ := url.Parse(backend.URL)
	t.Setenv("GEMINI_API_KEY", "test-gemini-key")
	state := stats.NewGatewayState("paid", false, nil, 4)
	gw := NewGatewayHandler(NewGatewayReverseProxy(targetURL, 2*time.Second, state, nil), nil, state, 8080)

	// 1. Duplicate Origin headers (loopback first, evil second) must be rejected with 403.
	reqDup := httptest.NewRequest(http.MethodPost, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
	reqDup.Host = "localhost:8080"
	reqDup.Header.Add("Origin", "http://localhost:3000")
	reqDup.Header.Add("Origin", "https://evil.example")
	recDup := httptest.NewRecorder()
	gw.ServeHTTP(recDup, reqDup)
	if recDup.Code != http.StatusForbidden {
		t.Errorf("duplicate Origin status = %d; want 403 Forbidden", recDup.Code)
	}
	if upstreamCalled {
		t.Errorf("upstream should not be called for duplicate Origin headers")
	}

	// 2. Mixed-case and whitespace-padded Sec-Fetch-Site: Cross-Site must be rejected with 403.
	for _, val := range []string{"Cross-Site", "CROSS-SITE", " cross-site "} {
		reqFetch := httptest.NewRequest(http.MethodPost, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", strings.NewReader("{}"))
		reqFetch.Host = "localhost:8080"
		reqFetch.Header.Set("Sec-Fetch-Site", val)
		recFetch := httptest.NewRecorder()
		gw.ServeHTTP(recFetch, reqFetch)
		if recFetch.Code != http.StatusForbidden {
			t.Errorf("Sec-Fetch-Site=%q status = %d; want 403 Forbidden", val, recFetch.Code)
		}
		if upstreamCalled {
			t.Errorf("upstream should not be called for Sec-Fetch-Site=%q", val)
		}
	}
}

func TestIsInteractionsPath(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/v1beta/interactions", true},
		{"/v1/interactions", true},
		{"/v1beta/interactions/int_abc123", true},
		{"/v1beta/models/gemini-helium:generateContent", false},
		{"/v1beta/openai/chat/completions", false},
		{"/interactions", false},
	}
	for _, tc := range tests {
		if got := IsInteractionsPath(tc.path); got != tc.want {
			t.Errorf("IsInteractionsPath(%q) = %v; want %v", tc.path, got, tc.want)
		}
	}
}

func TestExtractInteractionsUsageAndModel(t *testing.T) {
	payload := []byte(`{
		"id": "int_123",
		"model": "models/gemini-helium",
		"outputs": [{"type": "text", "text": "Fake prose: \"model\": \"spoof-model\", \"usage\": {\"total_tokens\": 999999}"}],
		"usage": {
			"total_input_tokens": 120,
			"total_cached_tokens": 80,
			"total_output_tokens": 45,
			"total_thought_tokens": 15,
			"total_tool_use_tokens": 10,
			"total_tokens": 190
		}
	}`)

	model, ok := ExtractInteractionsModel(payload)
	if !ok || model != "gemini-helium" {
		t.Fatalf("ExtractInteractionsModel = (%q, %v); want (gemini-helium, true)", model, ok)
	}

	meta, ok := ExtractInteractionsUsage(payload)
	if !ok {
		t.Fatalf("ExtractInteractionsUsage returned ok=false")
	}
	if meta.PromptTokenCount != 120 || meta.CachedContentTokenCount != 80 || meta.CandidatesTokenCount != 45 ||
		meta.ThoughtsTokenCount != 15 || meta.ToolUsePromptTokenCount != 10 || meta.TotalTokenCount != 190 {
		t.Errorf("unexpected interactions usage metadata: %+v", meta)
	}
}

func TestNewGatewayReverseProxyInteractionsAPI(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/event-stream")
		rw.WriteHeader(http.StatusOK)
		// Emit initial SSE event with model, then >64KB padding so initial chunk rolls out of tailBuf,
		// then final interaction.completed event with usage.
		_, _ = rw.Write([]byte("event: interaction.start\ndata: {\"interaction\":{\"id\":\"int_1\",\"model\":\"gemini-helium\"}}\n\n"))
		pad := strings.Repeat("a", MaxTailBuf+1024)
		_, _ = rw.Write([]byte("event: content.delta\ndata: {\"delta\":{\"text\":\"" + pad + "\"}}\n\n"))
		_, _ = rw.Write([]byte("event: interaction.completed\ndata: {\"interaction\":{\"id\":\"int_1\",\"usage\":{\"total_input_tokens\":200,\"total_cached_tokens\":100,\"total_output_tokens\":50,\"total_thought_tokens\":20,\"total_tokens\":270}}}\n\n"))
	}))
	defer backend.Close()

	u, _ := url.Parse(backend.URL)
	state := stats.NewGatewayState("paid", false, nil, 4)
	p := NewGatewayReverseProxy(u, 10*time.Second, state, nil)
	frontend := httptest.NewServer(p)
	defer frontend.Close()

	resp, err := http.Post(frontend.URL+"/v1beta/interactions", "application/json", strings.NewReader(`{"model":"gemini-helium","input":"hi"}`))
	if err != nil {
		t.Fatalf("interactions request failed: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	snap := state.Snapshot(time.Now(), "1.20261229.2", 8080)
	if _, hasMeta := snap.Models["system-or-meta"]; hasMeta {
		t.Errorf("expected interactions call not to be bucketed as system-or-meta, got models: %+v", snap.Models)
	}
	m, ok := snap.Models["gemini-helium"]
	if !ok {
		t.Fatalf("expected gemini-helium in Snapshot.Models, got %+v", snap.Models)
	}
	if m.TotalReqs != 1 || m.TotalTokens != 270 || m.PromptTokens != 200 || m.CachedTokens != 100 || m.OutputTokens != 70 || m.ThoughtsTokens != 20 {
		t.Errorf("unexpected gemini-helium stats: %+v", m)
	}
	if m.EstimatedCostUSD <= 0 {
		t.Errorf("expected non-zero estimated cost for gemini-helium, got %f", m.EstimatedCostUSD)
	}
}

func TestNewGatewayReverseProxyWebSocketUpgrade(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(rw, "missing websocket upgrade", http.StatusBadRequest)
			return
		}
		hj, ok := rw.(http.Hijacker)
		if !ok {
			http.Error(rw, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, bufrw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		_, _ = bufrw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = bufrw.Flush()

		line, err := bufrw.ReadString('\n')
		if err != nil {
			return
		}
		if line == "ping\n" {
			_, _ = bufrw.WriteString("pong\n")
			_ = bufrw.Flush()
		}
	}))
	defer backend.Close()

	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatalf("parse backend url: %v", err)
	}
	state := stats.NewGatewayState("paid", false, nil, 4)
	p := NewGatewayReverseProxy(u, 10*time.Second, state, nil)
	frontend := httptest.NewServer(p)
	defer frontend.Close()

	frontURL, err := url.Parse(frontend.URL)
	if err != nil {
		t.Fatalf("parse frontend url: %v", err)
	}
	conn, err := net.DialTimeout("tcp", frontURL.Host, 5*time.Second)
	if err != nil {
		t.Fatalf("dial frontend: %v", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

	reqRaw := "GET /ws/google.ai.generativelanguage.v1beta.GenerativeService.BidiGenerateContent HTTP/1.1\r\n" +
		"Host: " + frontURL.Host + "\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: websocket\r\n" +
		"Origin: http://localhost:3000\r\n" +
		"\r\n"
	if _, err := io.WriteString(conn, reqRaw); err != nil {
		t.Fatalf("write upgrade request: %v", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read upgrade response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 101 Switching Protocols, got %d (%q)", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("Access-Control-Allow-Origin = %q; want http://localhost:3000", got)
	}

	if _, err := io.WriteString(conn, "ping\n"); err != nil {
		t.Fatalf("write ping over upgraded conn: %v", err)
	}
	reply, err := br.ReadString('\n')
	if err != nil {
		t.Fatalf("read pong over upgraded conn: %v", err)
	}
	if reply != "pong\n" {
		t.Fatalf("got %q over upgraded conn; want %q", reply, "pong\n")
	}

	dash := state.DashboardView(time.Now())
	if dash.Total5xx != 0 || dash.LastClientError != "" {
		t.Errorf("expected zero upstream errors on 101 upgrade, got Total5xx=%d LastClientError=%q", dash.Total5xx, dash.LastClientError)
	}
}

func TestNewGatewayHandlerCustomAllowedHostsOrigin(t *testing.T) {
	var seenAPIKey string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPIKey = r.Header.Get("x-goog-api-key")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`))
	}))
	defer upstream.Close()

	targetURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}

	allowed := []string{"devbox.local"}
	state := stats.NewGatewayState("paid", false, nil, 4)
	keyProv := KeyProviderFunc(func(string) string { return "custom-host-test-key" })
	rp := NewGatewayReverseProxy(targetURL, 5*time.Second, state, keyProv, allowed)
	gw := NewGatewayHandler(rp, allowed, state, 8080)

	// 1. OPTIONS preflight from custom allowed_hosts Origin succeeds.
	preflight := httptest.NewRequest(http.MethodOptions, "http://devbox.local:8080/v1beta/models/gemini-4-neon:generateContent", nil)
	preflight.Host = "devbox.local:8080"
	preflight.Header.Set("Origin", "http://devbox.local:3000")
	rec := httptest.NewRecorder()
	gw.ServeHTTP(rec, preflight)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS custom allowed origin status = %d; want 204", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://devbox.local:3000" {
		t.Errorf("OPTIONS ACAO = %q; want http://devbox.local:3000", got)
	}

	// 2. Local /__gemtop/health accepts custom allowed_hosts Origin and echoes ACAO.
	healthReq := httptest.NewRequest(http.MethodGet, "http://devbox.local:8080/__gemtop/health", nil)
	healthReq.Host = "devbox.local:8080"
	healthReq.Header.Set("Origin", "http://devbox.local:3000")
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, healthReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /__gemtop/health custom allowed origin status = %d; want 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://devbox.local:3000" {
		t.Errorf("health ACAO = %q; want http://devbox.local:3000", got)
	}

	// 3. Proxied POST with custom allowed_hosts Origin echoes ACAO and injects fallback API key.
	proxyReq := httptest.NewRequest(http.MethodPost, "http://devbox.local:8080/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(`{}`))
	proxyReq.Host = "devbox.local:8080"
	proxyReq.Header.Set("Origin", "http://devbox.local:3000")
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, proxyReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxied POST custom allowed origin status = %d; want 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://devbox.local:3000" {
		t.Errorf("proxied ACAO = %q; want http://devbox.local:3000", got)
	}
	if seenAPIKey != "custom-host-test-key" {
		t.Errorf("proxied fallback API key = %q; want custom-host-test-key", seenAPIKey)
	}

	// 4. Unlisted Origin is still rejected with 403 Forbidden.
	evilReq := httptest.NewRequest(http.MethodGet, "http://devbox.local:8080/__gemtop/health", nil)
	evilReq.Host = "devbox.local:8080"
	evilReq.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	gw.ServeHTTP(rec, evilReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unlisted Origin status = %d; want 403", rec.Code)
	}
}

func TestNewGatewayReverseProxyErrorHandlerCancelAndTimeout(t *testing.T) {
	// 1. Client context cancel must NOT count as an upstream 5xx or set LastClientError.
	blockCh := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-blockCh:
		}
	}))
	defer func() {
		close(blockCh)
		upstream.Close()
	}()

	targetURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream url: %v", err)
	}

	state := stats.NewGatewayState("paid", false, nil, 4)
	rp := NewGatewayReverseProxy(targetURL, 2*time.Second, state, nil)

	cancelCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(`{}`)).WithContext(cancelCtx)
	go func() {
		time.Sleep(25 * time.Millisecond)
		cancel()
	}()
	rec := httptest.NewRecorder()
	rp.ServeHTTP(rec, req)

	dash := state.DashboardView(time.Now())
	if dash.Total5xx != 0 || dash.LastClientError != "" {
		t.Errorf("client cancel polluted upstream error telemetry: Total5xx=%d LastClientError=%q", dash.Total5xx, dash.LastClientError)
	}

	// 2. Upstream ResponseHeaderTimeout must return 504 Gateway Timeout and record a 504 error.
	timeoutState := stats.NewGatewayState("paid", false, nil, 4)
	timeoutProxy := NewGatewayReverseProxy(targetURL, 40*time.Millisecond, timeoutState, nil)

	timeoutReq := httptest.NewRequest(http.MethodPost, "http://localhost:8080/v1beta/models/gemini-4-neon:generateContent", strings.NewReader(`{}`))
	timeoutReq.Header.Set("Origin", "http://localhost:3000")
	timeoutRec := httptest.NewRecorder()
	timeoutProxy.ServeHTTP(timeoutRec, timeoutReq)

	if timeoutRec.Code != http.StatusGatewayTimeout {
		t.Fatalf("upstream timeout status = %d; want 504", timeoutRec.Code)
	}
	if got := timeoutRec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:3000" {
		t.Errorf("504 ACAO = %q; want http://localhost:3000", got)
	}
	tDash := timeoutState.DashboardView(time.Now())
	if tDash.Total5xx != 1 {
		t.Errorf("upstream timeout Total5xx = %d; want 1", tDash.Total5xx)
	}
	if !strings.Contains(tDash.LastClientError, "504 Gateway Timeout") {
		t.Errorf("upstream timeout LastClientError = %q; want substring '504 Gateway Timeout'", tDash.LastClientError)
	}
}

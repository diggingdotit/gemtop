package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestResolveModelName(t *testing.T) {
	tests := []struct {
		path     string
		expected string
	}{
		{"/v1beta/models/gemini-3.8-flash:generateContent", "gemini-3.8-flash"},
		{"/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent", "gemini-3.1-pro-preview"},
		{"/v1/models/gemini-3.5-flash-lite", "gemini-3.5-flash-lite"},
		{"/v1beta/models/text-embedding-004:embedContent", "text-embedding-004"},
		{"/models/gemini-3.8-flash", "gemini-3.8-flash"},
		{"/v1beta/models", "system-or-meta"},
		{"/", "system-or-meta"},
		{"/health", "system-or-meta"},
	}

	for _, tt := range tests {
		got := resolveModelName(tt.path)
		if got != tt.expected {
			t.Errorf("resolveModelName(%q) = %q; want %q", tt.path, got, tt.expected)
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

	meta, ok := extractUsageMetadata(stdJSON)
	if !ok {
		t.Fatalf("expected usageMetadata to be found in stdJSON")
	}
	if meta.PromptTokenCount != 12 || meta.CandidatesTokenCount != 25 || meta.TotalTokenCount != 37 || meta.CachedContentTokenCount != 5 {
		t.Errorf("unexpected metadata values: %+v", meta)
	}

	// SSE chunk
	sseChunk := []byte("data: {\"usageMetadata\": {\"promptTokenCount\": 100, \"candidatesTokenCount\": 200, \"totalTokenCount\": 300, \"cachedContentTokenCount\": 0}}\n\n")
	metaSSE, okSSE := extractUsageMetadata(sseChunk)
	if !okSSE {
		t.Fatalf("expected usageMetadata in SSE chunk")
	}
	if metaSSE.TotalTokenCount != 300 {
		t.Errorf("expected 300 total tokens, got %d", metaSSE.TotalTokenCount)
	}

	// No usage
	noUsage := []byte(`{"candidates": [{"text": "Just content"}]}`)
	_, okNone := extractUsageMetadata(noUsage)
	if okNone {
		t.Errorf("expected no metadata found")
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
	msg := extractErrorMessage(errBody, 403)
	if !strings.Contains(msg, "API key not valid") {
		t.Errorf("expected error message to contain API key not valid, got: %s", msg)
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
		if !isAllowedHost(h) {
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
		if isAllowedHost(h) {
			t.Errorf("expected host %q to be forbidden", h)
		}
	}

	// Test custom allowed hosts support
	appConfig.AllowedHosts = []string{"my-dev-workstation.local", "192.168.1.50"}
	if !isAllowedHost("my-dev-workstation.local") {
		t.Errorf("expected configured custom host to be allowed")
	}
	if !isAllowedHost("192.168.1.50:8080") {
		t.Errorf("expected configured custom IP host to be allowed")
	}
	if isAllowedHost("unauthorized.domain.local") {
		t.Errorf("expected unauthorized host to still be forbidden")
	}
	appConfig.AllowedHosts = nil // Reset
}

func TestIsAllowedOrigin(t *testing.T) {
	allowed := []string{
		"", // CLI clients without Origin
		"http://localhost",
		"http://localhost:3000",
		"http://127.0.0.1:8080",
		"http://127.0.0.1:8080",
		"http://[::1]:5173",
	}
	for _, o := range allowed {
		if !isAllowedOrigin(o) {
			t.Errorf("expected origin %q to be allowed", o)
		}
	}

	forbidden := []string{
		"https://evil.com",
		"http://malicious.org:8080",
		"http://attacker.localhost:8080",
		"http://0.0.0.0:8080",
		"http://192.168.1.1:8080",
	}
	for _, o := range forbidden {
		if isAllowedOrigin(o) {
			t.Errorf("expected origin %q to be forbidden", o)
		}
	}
}

func TestSanitizeTerminalStringInjection(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		// C0 control codes
		{"hello\x1b[31mworld\x07", "hello?[31mworld?"},
		// C1 8-bit controls (0x9B CSI, 0x9D OSC)
		{"test\x9bmodel\x9d", "test?model?"},
		// Unicode Bidi Override (RLO \u202E)
		{"model\u202Ereversed", "model?reversed"},
		// Line separator \u2028
		{"line\u2028split", "line?split"},
		// Valid UTF-8 printable runes should be preserved
		{"gemini-3.8-flash", "gemini-3.8-flash"},
		{"モデル-flash-日本語", "モデル-flash-日本語"},
	}

	for _, tt := range tests {
		got := sanitizeTerminalString(tt.input)
		if got != tt.expected {
			t.Errorf("sanitizeTerminalString(%q) = %q; want %q", tt.input, got, tt.expected)
		}
	}
}

func TestSanitizeURL(t *testing.T) {
	raw := "https://generativelanguage.googleapis.com/v1beta/models?key=AIzaSySecret12345&alt=json"
	sanitized := sanitizeURL(raw)
	if strings.Contains(sanitized, "AIzaSySecret12345") {
		t.Errorf("expected secret to be redacted, got: %s", sanitized)
	}
	if !strings.Contains(sanitized, "key=[REDACTED]") {
		t.Errorf("expected key=[REDACTED], got: %s", sanitized)
	}
}

func TestSlidingWindowAndChurn(t *testing.T) {
	state := &GatewayState{
		Models: make(map[string]*ModelStats),
	}

	model := "gemini-3.8-flash"
	now := time.Now()

	// Simulate 10 requests over the last 30 seconds
	for i := 0; i < 10; i++ {
		usage := UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 15, TotalTokenCount: 25}
		state.recordCompletion(model, 200, usage, true, 0, "")
	}

	state.recalculateWindows(now)

	m := state.Models[model]
	if m == nil {
		t.Fatalf("expected model stats for %s", model)
	}
	if m.RPM != 10 {
		t.Errorf("expected RPM=10, got %d", m.RPM)
	}
	if m.TPM != 250 {
		t.Errorf("expected TPM=250, got %d", m.TPM)
	}
	if m.TotalReqs != 10 {
		t.Errorf("expected TotalReqs=10, got %d", m.TotalReqs)
	}
	if m.RPD != 10 {
		t.Errorf("expected RPD=10, got %d", m.RPD)
	}
}

func TestProfileOverrides(t *testing.T) {
	cfg, err := loadAppConfig("nonexistent-file.json")
	if err != nil {
		t.Fatalf("failed to load default config: %v", err)
	}
	appConfig = *cfg
	initProfiles()
	applyOverride("paid", "gemini-3.8-flash:rpm=45,tpm=3000000,rpd=5000")

	limits := getLimitsForModel("paid", "gemini-3.8-flash")
	if limits.RPM != 45 {
		t.Errorf("expected RPM 45, got %d", limits.RPM)
	}
	if limits.TPM != 3000000 {
		t.Errorf("expected TPM 3000000, got %d", limits.TPM)
	}
	if limits.RPD != 5000 {
		t.Errorf("expected RPD 5000, got %d", limits.RPD)
	}
}

func TestLoadAppConfigEmbeddedDefaults(t *testing.T) {
	cfg, err := loadAppConfig("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("unexpected error loading embedded config: %v", err)
	}
	if cfg.Port != 8080 {
		t.Errorf("expected default port 8080, got %d", cfg.Port)
	}
	if cfg.DefaultProfile != "paid" {
		t.Errorf("expected default profile 'paid', got %q", cfg.DefaultProfile)
	}
	if cfg.RefreshIntervalMS != 1000 {
		t.Errorf("expected default refresh 1000ms, got %d", cfg.RefreshIntervalMS)
	}

	// Verify Gemini 3.8 and 3.5 models in paid profile
	paid, ok := cfg.Profiles["paid"]
	if !ok {
		t.Fatalf("missing paid profile")
	}
	g38f, has38f := paid.Models["gemini-3.8-flash"]
	if !has38f || g38f.RPM != 1000 || g38f.TPM != 4000000 {
		t.Errorf("missing or invalid gemini-3.8-flash in paid tier: %+v", g38f)
	}
	g35l, has35l := paid.Models["gemini-3.5-flash-lite"]
	if !has35l || g35l.RPM != 1000 || g35l.TPM != 4000000 {
		t.Errorf("missing or invalid gemini-3.5-flash-lite in paid tier: %+v", g35l)
	}
	g31p, has31p := paid.Models["gemini-3.1-pro-preview"]
	if !has31p || g31p.RPM != 360 || g31p.TPM != 2000000 {
		t.Errorf("missing or invalid gemini-3.1-pro-preview in paid tier: %+v", g31p)
	}

	// Verify Gemini 3.8 in free profile
	free, ok := cfg.Profiles["free"]
	if !ok {
		t.Fatalf("missing free profile")
	}
	free38f, hasFree38f := free.Models["gemini-3.8-flash"]
	if !hasFree38f || free38f.RPM != 15 || free38f.RPD != 1500 {
		t.Errorf("missing or invalid gemini-3.8-flash in free tier: %+v", free38f)
	}
}

func TestLoadAppConfigUserFileOverlay(t *testing.T) {
	tmpDir := t.TempDir()
	customPath := filepath.Join(tmpDir, ".gemtop.json")

	customJSON := `{
		"port": 9090,
		"refresh_interval_ms": 500,
		"default_profile": "custom-dev",
		"allowed_hosts": ["internal-dev.local"],
		"profiles": {
			"custom-dev": {
				"description": "Internal Dev Tier",
				"models": {
					"gemini-3.8-flash": { "rpm": 500, "tpm": 1000000, "rpd": 10000 }
				}
			}
		}
	}`
	if err := os.WriteFile(customPath, []byte(customJSON), 0644); err != nil {
		t.Fatalf("failed to write test config file: %v", err)
	}

	cfg, err := loadAppConfig(customPath)
	if err != nil {
		t.Fatalf("failed to load custom app config: %v", err)
	}
	if cfg.Port != 9090 {
		t.Errorf("expected port 9090, got %d", cfg.Port)
	}
	if cfg.RefreshIntervalMS != 500 {
		t.Errorf("expected refresh 500, got %d", cfg.RefreshIntervalMS)
	}
	if cfg.DefaultProfile != "custom-dev" {
		t.Errorf("expected default profile 'custom-dev', got %q", cfg.DefaultProfile)
	}

	customProf, ok := cfg.Profiles["custom-dev"]
	if !ok || customProf.Models["gemini-3.8-flash"].RPM != 500 {
		t.Errorf("expected custom-dev profile with gemini-3.8-flash, got: %+v", customProf)
	}
	// Verify base profiles still exist
	if _, ok := cfg.Profiles["paid"]; !ok {
		t.Errorf("expected paid profile to be retained")
	}
}

func TestConfigurationDriftDetector(t *testing.T) {
	tmpDir := t.TempDir()
	legacyConfigPath := filepath.Join(tmpDir, ".gemtop.json")

	legacyJSON := `{
		"port": 8080,
		"profiles": {
			"custom": {
				"description": "Legacy User Config",
				"models": {
					"gemini-1.5-flash": { "rpm": 15, "tpm": 1000000, "rpd": 1500 }
				}
			}
		}
	}`
	if err := os.WriteFile(legacyConfigPath, []byte(legacyJSON), 0644); err != nil {
		t.Fatalf("failed to write legacy test config: %v", err)
	}

	_, err := loadAppConfig(legacyConfigPath)
	if err != nil {
		t.Fatalf("failed to load app config: %v", err)
	}

	if !driftDetected {
		t.Errorf("expected driftDetected to be true when legacy models are configured")
	}

	if len(driftLegacyModels) == 0 || driftLegacyModels[0] != "gemini-1.5-flash" {
		t.Errorf("expected driftLegacyModels to contain 'gemini-1.5-flash', got: %v", driftLegacyModels)
	}

	state := &GatewayState{
		CurrentProfile:       "custom",
		HasDeprecatedModels:  driftDetected,
		DeprecatedModels:     driftLegacyModels,
		BaselineMajorVersion: driftBaselineMajor,
	}

	emptyOutput := renderEmptyState(state, 8080)
	if !strings.Contains(emptyOutput, "Notice: Your ~/.gemtop.json contains legacy models") {
		t.Errorf("expected empty state output to contain drift notice, got: %s", emptyOutput)
	}
}

func TestSaveAppConfigAtomicWrite(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, ".gemtop.json")

	cfg := AppConfig{
		Port:              8085,
		Target:            "https://generativelanguage.googleapis.com",
		APIKey:            "AIzaSy-test-global-key",
		RefreshIntervalMS: 1200,
		DefaultProfile:    "paid",
		AllowedHosts:      []string{"localhost", "127.0.0.1"},
		Profiles: map[string]Profile{
			"paid": {
				Description: "Paid Tier with custom key",
				APIKey:      "AIzaSy-test-profile-key",
				Models: map[string]ModelLimits{
					"gemini-3.8-flash": {RPM: 1000, TPM: 4000000, RPD: 0},
				},
			},
		},
	}

	if err := saveAppConfig(cfg, configPath); err != nil {
		t.Fatalf("saveAppConfig failed: %v", err)
	}

	// Verify file permissions (0600)
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("failed to stat config file: %v", err)
	}
	perm := info.Mode().Perm()
	if perm != 0600 {
		t.Errorf("expected permissions 0600, got %o", perm)
	}

	// Unmarshal and verify saved contents
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read saved config file: %v", err)
	}

	var savedCfg AppConfig
	if err := json.Unmarshal(data, &savedCfg); err != nil {
		t.Fatalf("failed to unmarshal saved config: %v", err)
	}

	if savedCfg.Port != 8085 || savedCfg.APIKey != "AIzaSy-test-global-key" {
		t.Errorf("saved config mismatch: %+v", savedCfg)
	}
	if savedCfg.Profiles["paid"].APIKey != "AIzaSy-test-profile-key" {
		t.Errorf("profile APIKey mismatch in saved config: %+v", savedCfg.Profiles["paid"])
	}
}

func TestAppConfigApiKeyField(t *testing.T) {
	jsonInput := `{
		"port": 8080,
		"api_key": "AIzaSy-top-level-key",
		"profiles": {
			"custom": {
				"description": "Custom Profile",
				"api_key": "AIzaSy-profile-key",
				"models": {
					"gemini-3.8-flash": { "rpm": 100, "tpm": 1000000, "rpd": 1000 }
				}
			}
		}
	}`

	var cfg AppConfig
	if err := json.Unmarshal([]byte(jsonInput), &cfg); err != nil {
		t.Fatalf("failed to unmarshal AppConfig with api_key: %v", err)
	}

	if cfg.APIKey != "AIzaSy-top-level-key" {
		t.Errorf("expected top-level APIKey 'AIzaSy-top-level-key', got %q", cfg.APIKey)
	}

	custom, ok := cfg.Profiles["custom"]
	if !ok || custom.APIKey != "AIzaSy-profile-key" {
		t.Errorf("expected profile APIKey 'AIzaSy-profile-key', got %+v", custom)
	}
}

func TestSaveAppConfigNonDestructiveDrift(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, ".gemtop.json")

	cfg := AppConfig{
		Port: 8080,
		Profiles: map[string]Profile{
			"paid": {
				Description: "Saved Paid Tier",
				Models: map[string]ModelLimits{
					"gemini-3.8-flash": {RPM: 1000, TPM: 4000000, RPD: 0},
				},
			},
		},
	}

	if err := saveAppConfig(cfg, configPath); err != nil {
		t.Fatalf("saveAppConfig failed: %v", err)
	}

	// Verify embedded baseline defaults remain intact
	loadedCfg, err := loadAppConfig(configPath)
	if err != nil {
		t.Fatalf("loadAppConfig failed after save: %v", err)
	}

	if driftBaselineMajor != 3 {
		t.Errorf("expected driftBaselineMajor to remain 3, got %d", driftBaselineMajor)
	}

	if _, ok := loadedCfg.Profiles["free"]; !ok {
		t.Errorf("expected embedded free profile to remain available after merging saved config")
	}
}

func TestAtomicDiskSaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile = filepath.Join(tmpDir, ".gemtop-state.json")

	var err error
	pacificLoc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pacificLoc = time.FixedZone("PST", -8*3600)
	}

	state := &GatewayState{
		Models:   make(map[string]*ModelStats),
		Total2xx: 42,
		Total4xx: 2,
		Total429: 1,
		Total5xx: 0,
	}

	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name:        "gemini-3.8-flash",
		RPD:         120,
		TotalReqs:   500,
		TotalTokens: 100000,
	}

	saveDiskState(state)

	// Verify file exists and has 0600 permissions
	fi, err := os.Stat(stateFile)
	if err != nil {
		t.Fatalf("failed to stat state file: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("expected 0600 permissions, got %v", fi.Mode().Perm())
	}

	// Create new state and load
	loadedState := &GatewayState{
		Models: make(map[string]*ModelStats),
	}
	loadDiskState(loadedState)

	if loadedState.Total2xx != 42 {
		t.Errorf("expected Total2xx 42, got %d", loadedState.Total2xx)
	}
	m := loadedState.Models["gemini-3.8-flash"]
	if m == nil {
		t.Fatalf("expected loaded model stats")
	}
	if m.RPD != 120 {
		t.Errorf("expected RPD 120, got %d", m.RPD)
	}
	if m.TotalTokens != 100000 {
		t.Errorf("expected TotalTokens 100000, got %d", m.TotalTokens)
	}
}

func TestStatusBadgeFormatting(t *testing.T) {
	colorEnabled = false // Strip ANSI
	b1 := renderStatusBadge(50)
	if !strings.Contains(b1, "[OK]") {
		t.Errorf("expected [OK], got %s", b1)
	}

	b2 := renderStatusBadge(85)
	if !strings.Contains(b2, "[WARN]") {
		t.Errorf("expected [WARN], got %s", b2)
	}

	b3 := renderStatusBadge(95)
	if !strings.Contains(b3, "[CRIT]") {
		t.Errorf("expected [CRIT], got %s", b3)
	}
}

func TestSparklineGeneration(t *testing.T) {
	samples := []RequestSample{
		{Timestamp: time.Now().Add(-10 * time.Second), Tokens: 500},
		{Timestamp: time.Now().Add(-60 * time.Second), Tokens: 1000},
	}
	spark := renderSparkline(samples, 10)
	if len([]rune(spark)) != 10 {
		t.Errorf("expected sparkline rune length 10, got %d", len([]rune(spark)))
	}
}

func TestBoxAlignmentAndWidths(t *testing.T) {
	state := &GatewayState{
		Models:         make(map[string]*ModelStats),
		CurrentProfile: "free",
		StartTime:      time.Now().Add(-5 * time.Minute),
		SortBy:         "tokens",
	}

	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name:          "gemini-3.8-flash",
		LastSeen:      time.Now(),
		TotalReqs:     42,
		TotalTokens:   125000,
		PromptTokens:  100000,
		OutputTokens:  25000,
		CachedTokens:  5000,
		RPM:           12,
		TPM:           85000,
		RPD:           150,
		ChurnPercent:  12.0,
		WindowHistory: []RequestSample{{Timestamp: time.Now(), Tokens: 85000}},
		History5m:     []RequestSample{{Timestamp: time.Now(), Tokens: 85000}},
	}

	screens := []struct {
		name string
		text string
	}{
		{"EmptyState", renderEmptyState(state, 8080)},
		{"HelpOverlay", renderHelpOverlay()},
		{"ActiveDashboard", renderActiveDashboard(state, 8080)},
	}

	for _, sc := range screens {
		lines := strings.Split(sc.text, "\n")
		for lineIdx, line := range lines {
			trimmed := strings.TrimSpace(line)
			// Check any box line (starts with ╭, │, or ╰)
			if strings.HasPrefix(trimmed, "╭") || strings.HasPrefix(trimmed, "│") || strings.HasPrefix(trimmed, "╰") {
				w := visibleWidth(trimmed)
				if w != 76 {
					t.Errorf("[%s:line %d] expected visible width 76, got %d: %q", sc.name, lineIdx+1, w, trimmed)
				}
			}
		}
	}
}

func TestVersionBanner(t *testing.T) {
	state := &GatewayState{
		Models:         make(map[string]*ModelStats),
		CurrentProfile: "free",
		StartTime:      time.Now(),
	}

	empty := renderEmptyState(state, 8080)
	if !strings.Contains(empty, "v0.8.0-local") {
		t.Errorf("expected empty state to feature v0.8.0-local banner, got: %s", empty)
	}

	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name:     "gemini-3.8-flash",
		LastSeen: time.Now(),
	}
	active := renderActiveDashboard(state, 8080)
	if !strings.Contains(active, "v0.8.0-local") {
		t.Errorf("expected active dashboard to feature v0.8.0-local banner, got: %s", active)
	}
}

func TestAntiGhostingFormatScreen(t *testing.T) {
	raw := "line1\nline2\nline3"
	formatted := formatScreen(raw)

	if !strings.Contains(formatted, "line1\033[K\n") {
		t.Errorf("expected line1 to have clear-line escape \\033[K, got: %q", formatted)
	}
	if !strings.HasSuffix(formatted, "\033[J") {
		t.Errorf("expected screen output to end with clear-screen escape \\033[J, got: %q", formatted)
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
	proxy := httputil.NewSingleHostReverseProxy(u)
	director := proxy.Director

	t.Setenv("GEMINI_API_KEY", "ambient-test-secret-key-12345")

	proxy.Director = func(req *http.Request) {
		director(req)
		if req.URL.Query().Get("key") == "" && req.Header.Get("x-goog-api-key") == "" && req.Header.Get("Authorization") == "" {
			if isAllowedOrigin(req.Header.Get("Origin")) && req.Header.Get("Sec-Fetch-Site") != "cross-site" {
				if envKey := os.Getenv("GEMINI_API_KEY"); envKey != "" {
					req.Header.Set("x-goog-api-key", envKey)
				}
			}
		}
	}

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
	state := &GatewayState{
		Models: make(map[string]*ModelStats),
	}

	deadBackend, _ := url.Parse("http://127.0.0.1:59999") // closed port
	proxy := httputil.NewSingleHostReverseProxy(deadBackend)
	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, _ error) {
		state.Lock()
		state.Total5xx++
		sanitizedURL := sanitizeURL(req.URL.String())
		state.LastClientError = "502 Bad Gateway (" + sanitizedURL + ")"
		state.LastClientTime = time.Now()
		state.Unlock()

		http.Error(rw, "Bad Gateway", http.StatusBadGateway)
	}

	srv := httptest.NewServer(proxy)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/v1beta/models/gemini-3.8-flash:generateContent?key=AIzaSySecret999")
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
	if strings.Contains(state.LastClientError, "AIzaSySecret999") {
		t.Errorf("expected secret to be redacted in LastClientError, got: %s", state.LastClientError)
	}
	if !strings.Contains(state.LastClientError, "key=[REDACTED]") {
		t.Errorf("expected redacted key in LastClientError, got: %s", state.LastClientError)
	}
}

func TestTerminalHeightResponsiveLayout(t *testing.T) {
	state := &GatewayState{
		Models:         make(map[string]*ModelStats),
		CurrentProfile: "paid",
		StartTime:      time.Now().Add(-1 * time.Hour),
	}
	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name:        "gemini-3.8-flash",
		TotalTokens: 500000,
		LastSeen:    time.Now(),
	}
	state.Models["gemini-3.1-pro-preview"] = &ModelStats{
		Name:        "gemini-3.1-pro-preview",
		TotalTokens: 250000,
		LastSeen:    time.Now(),
	}
	state.Models["gemini-3.5-flash-lite"] = &ModelStats{
		Name:        "gemini-3.5-flash-lite",
		TotalTokens: 100000,
		LastSeen:    time.Now(),
	}

	// 1. In standard 24-line mode (h = 24):
	dash24 := renderActiveDashboard(state, 8080, 24)
	if !strings.Contains(dash24, "TOP 2 ACTIVE MODELS") {
		t.Errorf("expected TOP 2 ACTIVE MODELS for h=24, got: %s", dash24)
	}
	if strings.Contains(dash24, "TOP 3 ACTIVE MODELS") {
		t.Errorf("unexpected TOP 3 ACTIVE MODELS for h=24")
	}
	if !strings.Contains(dash24, " Health:") {
		t.Errorf("expected condensed Health line for h=24")
	}
	if strings.Contains(dash24, "GATEWAY HEALTH & DIAGNOSTICS") {
		t.Errorf("did not expect multi-line diagnostics header for h=24")
	}

	// Verify no blank line between Header bottom and Aggregate Totals top
	if strings.Contains(dash24, "╰────────────────────────────────────────────────────────────────────────────╯\n\n╭─ [Σ]") {
		t.Errorf("unexpected blank line between Header and Aggregate Totals boxes")
	}
	// Verify no blank line between Aggregate Totals bottom and Top Models header
	if strings.Contains(dash24, "╰────────────────────────────────────────────────────────────────────────────╯\n\n TOP 2") {
		t.Errorf("unexpected blank line between Aggregate Totals and Top Models header")
	}

	lines24 := strings.Split(dash24, "\n")
	if len(lines24) > 24 {
		t.Errorf("renderActiveDashboard for h=24 exceeded 24 lines: got %d lines", len(lines24))
	}

	// 2. In expanded mode (h = 30):
	dash30 := renderActiveDashboard(state, 8080, 30)
	if !strings.Contains(dash30, "TOP 3 ACTIVE MODELS") {
		t.Errorf("expected TOP 3 ACTIVE MODELS for h=30, got: %s", dash30)
	}
	if !strings.Contains(dash30, "GATEWAY HEALTH & DIAGNOSTICS") {
		t.Errorf("expected full diagnostics section for h=30")
	}
}

func TestActiveDashboardLineBudget(t *testing.T) {
	// Test varying model counts under h=24 to ensure output strictly never exceeds 24 lines.
	for numModels := 0; numModels <= 8; numModels++ {
		state := &GatewayState{
			Models:          make(map[string]*ModelStats),
			CurrentProfile:  "free",
			StartTime:       time.Now().Add(-2 * time.Hour),
			Total2xx:        100,
			Total4xx:        2,
			Total429:        1,
			Total5xx:        0,
			LastClientError: "403 Forbidden (Invalid Key)",
			LastClientTime:  time.Now().Add(-45 * time.Second),
		}
		for i := 1; i <= numModels; i++ {
			name := "model-variant-" + strconv.Itoa(i)
			state.Models[name] = &ModelStats{
				Name:        name,
				TotalTokens: i * 10000,
				RPM:         i * 2,
				TPM:         i * 5000,
				RPD:         i * 50,
				LastSeen:    time.Now(),
			}
		}

		out := renderActiveDashboard(state, 8080, 24)
		lines := strings.Split(out, "\n")
		if len(lines) > 24 {
			t.Fatalf("with %d models, h=24 produced %d lines (must never exceed 24):\n%s", numModels, len(lines), out)
		}
	}
}

func TestEnsureSecureConfigPermissions(t *testing.T) {
	// Test missing file scenario
	missingPath := filepath.Join(t.TempDir(), "nonexistent.json")
	if err := ensureSecureConfigPermissions(missingPath); err != nil {
		t.Errorf("expected no error for nonexistent file, got: %v", err)
	}

	// Test file with wide permissions (0644)
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "gemtop.json")
	if err := os.WriteFile(configPath, []byte(`{"port": 8080}`), 0644); err != nil {
		t.Fatalf("failed to write test config file: %v", err)
	}

	// Verify initial permissions are 0644
	info, err := os.Stat(configPath)
	if err != nil || info.Mode().Perm() != 0644 {
		t.Fatalf("expected initial permissions 0644, got %04o (err: %v)", info.Mode().Perm(), err)
	}

	// Run ensureSecureConfigPermissions
	if err := ensureSecureConfigPermissions(configPath); err != nil {
		t.Fatalf("ensureSecureConfigPermissions failed: %v", err)
	}

	// Verify permissions were tightened to 0600
	infoAfter, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("failed to stat file after permissions check: %v", err)
	}
	if infoAfter.Mode().Perm() != 0600 {
		t.Errorf("expected permissions to be tightened to 0600, got: %04o", infoAfter.Mode().Perm())
	}
}

func TestExtractGeminiMajorVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected int
	}{
		// Active Gemini 3.x models
		{"active 3.8 flash", "gemini-3.8-flash", 3},
		{"active 3.5 flash lite", "gemini-3.5-flash-lite", 3},
		{"active 3.1 pro preview", "gemini-3.1-pro-preview", 3},
		{"active 3.0 flash", "gemini-3.0-flash", 3},

		// Legacy Gemini 1.x / 2.x models
		{"legacy 1.5 pro", "gemini-1.5-pro", 1},
		{"legacy 1.5 flash", "gemini-1.5-flash", 1},
		{"legacy 1.0 pro", "gemini-1.0-pro", 1},
		{"legacy 2.0 flash exp", "gemini-2.0-flash-exp", 2},

		// Uppercase & whitespace variations
		{"uppercase and padded", "  GEMINI-3.8-FLASH  ", 3},
		{"mixed case flash lite", "Gemini-3.5-Flash-Lite", 3},
		{"tabs and newlines", "\tgemini-1.5-pro\n", 1},

		// Non-standard & malformed strings
		{"text embedding model", "text-embedding-004", 0},
		{"system or meta", "system-or-meta", 0},
		{"legacy unversioned gemini-pro", "gemini-pro", 0},
		{"invalid prefix", "my-gemini-3.8", 0},
		{"empty string", "", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractGeminiMajorVersion(tt.input)
			if got != tt.expected {
				t.Errorf("extractGeminiMajorVersion(%q) = %d; want %d", tt.input, got, tt.expected)
			}
		})
	}
}

func TestResolveStateFilePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("failed to get user home dir: %v", err)
	}

	tests := []struct {
		name         string
		cliStateFile string
		port         int
		expected     string
	}{
		{
			name:         "default port 8080 uses standard ~/.gemtop-state.json",
			cliStateFile: "",
			port:         8080,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "zero port uses standard ~/.gemtop-state.json",
			cliStateFile: "",
			port:         0,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "non-default port 8081 auto-namespaces to ~/.gemtop-state-8081.json",
			cliStateFile: "",
			port:         8081,
			expected:     filepath.Join(home, ".gemtop-state-8081.json"),
		},
		{
			name:         "non-default port 9000 auto-namespaces to ~/.gemtop-state-9000.json",
			cliStateFile: "",
			port:         9000,
			expected:     filepath.Join(home, ".gemtop-state-9000.json"),
		},
		{
			name:         "explicit CLI state file overrides port namespacing",
			cliStateFile: "~/custom-project-state.json",
			port:         8081,
			expected:     filepath.Join(home, "custom-project-state.json"),
		},
		{
			name:         "explicit relative path is preserved",
			cliStateFile: "./local-state.json",
			port:         8082,
			expected:     "./local-state.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveStateFilePath(tt.cliStateFile, tt.port)
			if got != tt.expected {
				t.Errorf("resolveStateFilePath(%q, %d) = %q; want %q", tt.cliStateFile, tt.port, got, tt.expected)
			}
		})
	}
}

func TestRecoverWithTerminalRestoreOnError(t *testing.T) {
	onErrorCalled := false
	func() {
		defer recoverWithTerminalRestore("test source", func() {
			onErrorCalled = true
		})
		panic("simulated test panic")
	}()

	if !onErrorCalled {
		t.Errorf("expected onError to be called during panic recovery")
	}
}

func TestRecoverWithTerminalRestoreNoPanic(t *testing.T) {
	onErrorCalled := false
	func() {
		defer recoverWithTerminalRestore("test source", func() {
			onErrorCalled = true
		})
	}()

	if onErrorCalled {
		t.Errorf("expected onError NOT to be called when no panic occurs")
	}
}

func TestRestoreTerminalSafeExecution(t *testing.T) {
	// restoreTerminal should be safe to call multiple times even in test environments without a tty.
	for i := 0; i < 3; i++ {
		restoreTerminal()
	}
}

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

func TestPrintPlainLogConcurrentRace(t *testing.T) {
	state := &GatewayState{
		Models:         make(map[string]*ModelStats),
		CurrentProfile: "paid",
	}

	modelName := "gemini-3.8-flash"
	var wg sync.WaitGroup
	stop := make(chan struct{})

	// Redirect stdout to avoid polluting test output
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	oldStdout := os.Stdout
	os.Stdout = wPipe
	defer func() {
		_ = wPipe.Close()
		os.Stdout = oldStdout
	}()

	// Drain pipe concurrently so the os.Pipe buffer never fills and blocks
	go func() {
		buf := make([]byte, 2048)
		for {
			_, readErr := rPipe.Read(buf)
			if readErr != nil {
				return
			}
		}
	}()

	// 1. Writer goroutine: continuously records completions (updates RPD, tokens, history)
	wg.Add(1)
	go func() {
		defer wg.Done()
		usage := UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 20, TotalTokenCount: 30}
		for {
			select {
			case <-stop:
				return
			default:
				state.recordCompletion(modelName, 200, usage, true, 0, "")
			}
		}
	}()

	// 2. Writer goroutine: continuously recalculates sliding windows (updates RPM, TPM, churn)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				state.recalculateWindows(time.Now())
			}
		}
	}()

	// 3. Reader goroutines: continuously invoke printPlainLog concurrently
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					state.printPlainLog(modelName, 200, UsageMetadata{}, true)
				}
			}
		}()
	}

	// Run stress test under full concurrency
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestGetTerminalSizeDimensions(t *testing.T) {
	w, h := getTerminalSize()
	if w <= 0 || h <= 0 {
		t.Errorf("getTerminalSize() = (%d, %d); expected positive dimensions", w, h)
	}
	// Default or detected should at least be >= 10 columns and rows
	if w < 10 || h < 5 {
		t.Errorf("getTerminalSize() = (%d, %d); suspiciously small dimensions", w, h)
	}
}

func TestRestoreTerminalAlternateScreenBufferSequence(t *testing.T) {
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	oldStdout := os.Stdout
	os.Stdout = wPipe

	restoreTerminal()

	_ = wPipe.Close()
	os.Stdout = oldStdout

	buf := make([]byte, 1024)
	n, _ := rPipe.Read(buf)
	output := string(buf[:n])

	// Must contain both cursor reveal (\033[?25h) and alternate screen exit (\033[?1049l)
	if !strings.Contains(output, "\033[?25h") {
		t.Errorf("restoreTerminal() missing cursor reveal escape sequence; got: %q", output)
	}
	if !strings.Contains(output, "\033[?1049l") {
		t.Errorf("restoreTerminal() missing alternate screen buffer exit escape sequence; got: %q", output)
	}
}

func TestWinchSignalRegistration(t *testing.T) {
	winchChan := make(chan os.Signal, 1)
	signal.Notify(winchChan, syscall.SIGWINCH)
	defer signal.Stop(winchChan)

	// Send SIGWINCH to self to verify kernel delivery and channel receipt
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatalf("failed to send SIGWINCH: %v", err)
	}

	select {
	case sig := <-winchChan:
		if sig != syscall.SIGWINCH {
			t.Errorf("expected SIGWINCH, got: %v", sig)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for SIGWINCH signal delivery")
	}
}

func TestTimeoutConfiguration(t *testing.T) {
	// Test default embedded timeout is 60s
	cfg, err := loadAppConfig("/nonexistent/path")
	if err != nil {
		t.Fatalf("failed to load embedded config: %v", err)
	}
	if cfg.TimeoutSeconds != 60 {
		t.Errorf("expected default timeout 60s, got %d", cfg.TimeoutSeconds)
	}

	// Test user overlay can override timeout
	tmpDir := t.TempDir()
	customPath := filepath.Join(tmpDir, ".gemtop.json")
	customJSON := `{"timeout_seconds": 120}`
	if err := os.WriteFile(customPath, []byte(customJSON), 0644); err != nil {
		t.Fatalf("failed to write custom config: %v", err)
	}

	customCfg, err := loadAppConfig(customPath)
	if err != nil {
		t.Fatalf("failed to load custom config: %v", err)
	}
	if customCfg.TimeoutSeconds != 120 {
		t.Errorf("expected overridden timeout 120s, got %d", customCfg.TimeoutSeconds)
	}
}

func TestStorageDurabilityWithSync(t *testing.T) {
	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.json")
	stateFilePath := filepath.Join(tmpDir, "state.json")

	// Verify saveAppConfig writes and flushes cleanly
	testCfg := AppConfig{Port: 8888, TimeoutSeconds: 45}
	if err := saveAppConfig(testCfg, configFile); err != nil {
		t.Fatalf("saveAppConfig failed: %v", err)
	}

	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("failed to read persisted config file: %v", err)
	}
	var loadedCfg AppConfig
	if err := json.Unmarshal(data, &loadedCfg); err != nil {
		t.Fatalf("failed to parse persisted config: %v", err)
	}
	if loadedCfg.Port != 8888 || loadedCfg.TimeoutSeconds != 45 {
		t.Errorf("loaded config %+v does not match written config", loadedCfg)
	}

	// Verify saveDiskState writes and flushes cleanly
	oldStateFile := stateFile
	stateFile = stateFilePath
	defer func() { stateFile = oldStateFile }()

	gState := &GatewayState{
		Total2xx: 42,
		Models:   make(map[string]*ModelStats),
	}
	saveDiskState(gState)

	stateData, err := os.ReadFile(stateFilePath)
	if err != nil {
		t.Fatalf("failed to read persisted state file: %v", err)
	}
	var loadedDisk DiskState
	if err := json.Unmarshal(stateData, &loadedDisk); err != nil {
		t.Fatalf("failed to parse persisted state: %v", err)
	}
	if loadedDisk.Total2xx != 42 {
		t.Errorf("expected Total2xx = 42, got %d", loadedDisk.Total2xx)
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
	state := &GatewayState{
		Models:         make(map[string]*ModelStats),
		CurrentProfile: "paid",
	}

	t.Setenv("GEMINI_API_KEY", "rewrite-test-key-54321")

	proxy := newGatewayReverseProxy(u, 10*time.Second, state)
	frontend := httptest.NewServer(proxy)
	defer frontend.Close()

	req, _ := http.NewRequest("POST", frontend.URL+"/v1beta/models/gemini-3.8-flash:generateContent", strings.NewReader("{}"))
	req.Header.Set("Accept-Encoding", "gzip, deflate")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request failed: %v", err)
	}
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
	state.RLock()
	m, exists := state.Models["gemini-3.8-flash"]
	total2xx := state.Total2xx
	state.RUnlock()

	if !exists || m.TotalTokens != 15 || total2xx != 1 {
		t.Errorf("expected stats to be recorded by ModifyResponse through newGatewayReverseProxy; got exists=%v, tokens=%d, total2xx=%d", exists, m.TotalTokens, total2xx)
	}
}

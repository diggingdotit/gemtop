package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

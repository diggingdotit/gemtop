package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"gemtop/internal/fsutil"
)

func TestPacificLocation(t *testing.T) {
	t.Parallel()
	loc := PacificLocation()
	if loc == nil {
		t.Fatal("PacificLocation() returned nil")
	}
	if loc.String() != "America/Los_Angeles" {
		t.Errorf("PacificLocation() = %q; want America/Los_Angeles", loc.String())
	}
}

func TestProfileOverrides(t *testing.T) {
	t.Parallel()
	cat, err := LoadCatalog("nonexistent-file.json")
	if err != nil {
		t.Fatalf("failed to load default config: %v", err)
	}
	if err := cat.ApplyOverride("paid", "gemini-3.8-flash:rpm=45,tpm=3000000,rpd=5000"); err != nil {
		t.Fatalf("ApplyOverride failed: %v", err)
	}

	limits := cat.LimitsForModel("paid", "gemini-3.8-flash")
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
	t.Parallel()
	cat, err := LoadCatalog("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("unexpected error loading embedded config: %v", err)
	}
	cfg := cat.AppConfig()
	if cfg.Port != 8080 {
		t.Errorf("expected default port 8080, got %d", cfg.Port)
	}
	if cfg.DefaultProfile != "paid" {
		t.Errorf("expected default profile 'paid', got %q", cfg.DefaultProfile)
	}
	if cfg.RefreshIntervalMS != 1000 {
		t.Errorf("expected default refresh 1000ms, got %d", cfg.RefreshIntervalMS)
	}

	// Verify active Gemini 4 models in paid profile
	paid, ok := cfg.Profiles["paid"]
	if !ok {
		t.Fatalf("missing paid profile")
	}
	g4h, has4h := paid.Models["gemini-4-hydrogen"]
	if !has4h || g4h.RPM != 1000 || g4h.TPM != 4000000 {
		t.Errorf("missing or invalid gemini-4-hydrogen in paid tier: %+v", g4h)
	}
	g4n, has4n := paid.Models["gemini-4-neon"]
	if !has4n || g4n.RPM != 1000 || g4n.TPM != 4000000 {
		t.Errorf("missing or invalid gemini-4-neon in paid tier: %+v", g4n)
	}
	g4c, has4c := paid.Models["gemini-4-carbon"]
	if !has4c || g4c.RPM != 360 || g4c.TPM != 2000000 {
		t.Errorf("missing or invalid gemini-4-carbon in paid tier: %+v", g4c)
	}

	// Verify Gemini 4 baseline in free profile
	free, ok := cfg.Profiles["free"]
	if !ok {
		t.Fatalf("missing free profile")
	}
	free4h, hasFree4h := free.Models["gemini-4-hydrogen"]
	if !hasFree4h || free4h.RPM != 15 || free4h.RPD != 1500 {
		t.Errorf("missing or invalid gemini-4-hydrogen in free tier: %+v", free4h)
	}
}

func TestDefaultConfigNoDeprecatedModels(t *testing.T) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		t.Fatalf("unexpected error parsing DefaultConfigJSON: %v", err)
	}

	paid, hasPaid := cfg.Profiles["paid"]
	free, hasFree := cfg.Profiles["free"]
	if !hasPaid || !hasFree {
		t.Fatalf("DefaultConfigJSON must define both 'paid' and 'free' profiles")
	}
	if len(paid.Models) == 0 || len(free.Models) == 0 {
		t.Fatalf("DefaultConfigJSON 'paid' and 'free' profiles must not be empty")
	}
	if len(free.Models) >= len(paid.Models) {
		t.Errorf("expected free profile (%d models) to be a strict subset of paid profile (%d models), omitting paid-only models", len(free.Models), len(paid.Models))
	}
	for mName := range free.Models {
		if _, ok := paid.Models[mName]; !ok {
			t.Errorf("model %q is present in free profile but missing from paid profile", mName)
		}
	}
	for _, paidOnly := range []string{"gemini-4-neon", "gemini-4-carbon"} {
		if _, ok := paid.Models[paidOnly]; !ok {
			t.Errorf("expected paid-only model %q in paid profile", paidOnly)
		}
		if _, ok := free.Models[paidOnly]; ok {
			t.Errorf("paid-only model %q must not appear in free profile", paidOnly)
		}
	}

	for profileName, profile := range cfg.Profiles {
		for modelName, limits := range profile.Models {
			if _, isKnownDep := LookupDeprecatedModel(modelName); isKnownDep {
				t.Errorf("profile %q in DefaultConfigJSON contains known deprecated model %q", profileName, modelName)
			}
			if dep, _ := evaluateModelDeprecation(modelName, cfg.Profiles); dep {
				t.Errorf("profile %q in DefaultConfigJSON contains deprecated or legacy model %q", profileName, modelName)
			}
			if limits.RPM <= 0 || limits.TPM <= 0 || limits.RPD < 0 {
				t.Errorf("profile %q model %q has invalid quota limits: %+v", profileName, modelName, limits)
			}
		}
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

	cat, err := LoadCatalog(customPath)
	if err != nil {
		t.Fatalf("failed to load custom app config: %v", err)
	}
	cfg := cat.AppConfig()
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
	// Verify AllowedHosts preserves defaults and appends user host without duplication
	wantHosts := []string{"localhost", "127.0.0.1", "::1", "internal-dev.local"}
	if len(cfg.AllowedHosts) != len(wantHosts) {
		t.Fatalf("AllowedHosts = %v; want %v", cfg.AllowedHosts, wantHosts)
	}
	for i, h := range wantHosts {
		if cfg.AllowedHosts[i] != h {
			t.Errorf("AllowedHosts[%d] = %q; want %q (full: %v)", i, cfg.AllowedHosts[i], h, cfg.AllowedHosts)
		}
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

	cat, err := LoadCatalog(legacyConfigPath)
	if err != nil {
		t.Fatalf("failed to load app config: %v", err)
	}

	var defaultCfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &defaultCfg); err != nil {
		t.Fatalf("failed to parse DefaultConfigJSON: %v", err)
	}
	wantBaseline := computeMaxMajor(defaultCfg.Profiles)

	detected, legacyModels, baselineMajor := cat.DriftStatus()
	if !detected {
		t.Errorf("expected driftDetected to be true when legacy models are configured")
	}
	if baselineMajor != wantBaseline {
		t.Errorf("expected drift baselineMajor = %d, got %d", wantBaseline, baselineMajor)
	}

	if len(legacyModels) == 0 || legacyModels[0] != "gemini-1.5-flash" {
		t.Errorf("expected driftLegacyModels to contain 'gemini-1.5-flash', got: %v", legacyModels)
	}
}

func TestSaveAppConfigAtomicWrite(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, ".gemtop.json")

	cfg := AppConfig{
		Port:              8085,
		Target:            "https://generativelanguage.googleapis.com",
		APIKey:            "dummy-global-key",
		RefreshIntervalMS: 1200,
		DefaultProfile:    "paid",
		AllowedHosts:      []string{"localhost", "127.0.0.1"},
		Profiles: map[string]Profile{
			"paid": {
				Description: "Paid Tier with custom key",
				APIKey:      "dummy-profile-key",
				Models: map[string]ModelLimits{
					"gemini-3.8-flash": {RPM: 1000, TPM: 4000000, RPD: 0},
				},
			},
		},
	}

	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config failed: %v", err)
	}
	if err := fsutil.WriteFileAtomic0600(configPath, encoded); err != nil {
		t.Fatalf("WriteFileAtomic0600 failed: %v", err)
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

	if savedCfg.Port != 8085 || savedCfg.APIKey != "dummy-global-key" {
		t.Errorf("saved config mismatch: %+v", savedCfg)
	}
	if savedCfg.Profiles["paid"].APIKey != "dummy-profile-key" {
		t.Errorf("profile APIKey mismatch in saved config: %+v", savedCfg.Profiles["paid"])
	}
}

func TestAppConfigApiKeyField(t *testing.T) {
	jsonInput := `{
		"port": 8080,
		"api_key": "dummy-top-level-key",
		"profiles": {
			"custom": {
				"description": "Custom Profile",
				"api_key": "dummy-custom-profile-key",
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

	if cfg.APIKey != "dummy-top-level-key" {
		t.Errorf("expected top-level APIKey 'dummy-top-level-key', got %q", cfg.APIKey)
	}

	custom, ok := cfg.Profiles["custom"]
	if !ok || custom.APIKey != "dummy-custom-profile-key" {
		t.Errorf("expected profile APIKey 'dummy-custom-profile-key', got %+v", custom)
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
					"gemini-4-neon": {RPM: 1000, TPM: 4000000, RPD: 0},
				},
			},
		},
	}

	encoded, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal config failed: %v", err)
	}
	if err := fsutil.WriteFileAtomic0600(configPath, encoded); err != nil {
		t.Fatalf("WriteFileAtomic0600 failed: %v", err)
	}

	// Verify embedded baseline defaults remain intact
	loadedCat, err := LoadCatalog(configPath)
	if err != nil {
		t.Fatalf("LoadCatalog failed after save: %v", err)
	}
	loadedCfg := loadedCat.AppConfig()

	var defaultCfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &defaultCfg); err != nil {
		t.Fatalf("failed to parse DefaultConfigJSON: %v", err)
	}
	wantBaseline := computeMaxMajor(defaultCfg.Profiles)

	_, _, driftBaselineMajor := loadedCat.DriftStatus()
	if driftBaselineMajor != wantBaseline {
		t.Errorf("expected driftBaselineMajor to remain %d, got %d", wantBaseline, driftBaselineMajor)
	}

	if _, ok := loadedCfg.Profiles["free"]; !ok {
		t.Errorf("expected embedded free profile to remain available after merging saved config")
	}
}

func TestEnsureSecureConfigPermissions(t *testing.T) {
	// Test missing file scenario
	missingPath := filepath.Join(t.TempDir(), "nonexistent.json")
	if changed, prevPerm, err := EnsureSecureConfigPermissions(missingPath); err != nil || changed || prevPerm != 0 {
		t.Errorf("expected (false, 0, nil) for nonexistent file, got (%v, %04o, %v)", changed, prevPerm, err)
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

	// Run EnsureSecureConfigPermissions
	changed, prevPerm, err := EnsureSecureConfigPermissions(configPath)
	if err != nil {
		t.Fatalf("EnsureSecureConfigPermissions failed: %v", err)
	}
	if !changed || prevPerm != 0644 {
		t.Errorf("expected (true, 0644), got (%v, %04o)", changed, prevPerm)
	}

	// Verify permissions were tightened to 0600
	infoAfter, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("failed to stat file after permissions check: %v", err)
	}
	if infoAfter.Mode().Perm() != 0600 {
		t.Errorf("expected permissions to be tightened to 0600, got: %04o", infoAfter.Mode().Perm())
	}

	// Second call on already-0600 file reports changed=false.
	changedAgain, prevAgain, err := EnsureSecureConfigPermissions(configPath)
	if err != nil || changedAgain || prevAgain != 0600 {
		t.Errorf("expected (false, 0600, nil) on already-secure file, got (%v, %04o, %v)", changedAgain, prevAgain, err)
	}
}

func TestSpend10mWarnUSDConfigMerge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gemtop.json")
	if err := os.WriteFile(cfgPath, []byte(`{"spend_10m_warn_usd": 8.5}`), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cat, err := LoadCatalog(cfgPath)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	if got := cat.AppConfig().Spend10mWarnUSD; got != 8.5 {
		t.Fatalf("Spend10mWarnUSD = %v; want 8.5", got)
	}

	// Negative thresholds must be ignored (treated as disabled = 0).
	negPath := filepath.Join(dir, "neg.json")
	if err := os.WriteFile(negPath, []byte(`{"spend_10m_warn_usd": -5}`), 0600); err != nil {
		t.Fatalf("write neg config: %v", err)
	}
	catNeg, err := LoadCatalog(negPath)
	if err != nil {
		t.Fatalf("LoadCatalog neg: %v", err)
	}
	if got := catNeg.AppConfig().Spend10mWarnUSD; got != 0 {
		t.Fatalf("negative Spend10mWarnUSD = %v; want 0", got)
	}
}

func TestInitDefaultConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "gemtop.json")

	created, err := InitDefaultConfig(cfgPath)
	if err != nil {
		t.Fatalf("InitDefaultConfig first call: %v", err)
	}
	if created != cfgPath {
		t.Fatalf("created path = %q; want %q", created, cfgPath)
	}
	info, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat created config: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("created perm = %04o; want 0600", info.Mode().Perm())
	}

	// Generated config must parse cleanly via LoadCatalog.
	if _, err := LoadCatalog(cfgPath); err != nil {
		t.Fatalf("LoadCatalog on initialized config failed: %v", err)
	}

	// Second call must refuse to overwrite.
	if _, err := InitDefaultConfig(cfgPath); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected os.ErrExist on second InitDefaultConfig, got %v", err)
	}
}

func TestExtractGeminiMajorVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected int
	}{
		// Active Gemini 4.x element codenames
		{"active 4 hydrogen", "gemini-4-hydrogen", 4},
		{"active 4 neon", "gemini-4-neon", 4},
		{"active 4 argon", "gemini-4-argon", 4},
		{"active 4 carbon", "gemini-4-carbon", 4},

		// Prior Gemini 3.x models
		{"prior 3.8 flash", "gemini-3.8-flash", 3},
		{"prior 3.5 flash lite", "gemini-3.5-flash-lite", 3},
		{"prior 3.1 pro preview", "gemini-3.1-pro-preview", 3},
		{"prior 3.0 flash", "gemini-3.0-flash", 3},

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
			got := ExtractGeminiMajorVersion(tt.input)
			if got != tt.expected {
				t.Errorf("ExtractGeminiMajorVersion(%q) = %d; want %d", tt.input, got, tt.expected)
			}
		})
	}
}

func TestTimeoutConfiguration(t *testing.T) {
	t.Parallel()
	// Test default embedded timeout is 60s
	cat, err := LoadCatalog("/nonexistent/path")
	if err != nil {
		t.Fatalf("failed to load embedded config: %v", err)
	}
	cfg := cat.AppConfig()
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

	customCat, err := LoadCatalog(customPath)
	if err != nil {
		t.Fatalf("failed to load custom config: %v", err)
	}
	customCfg := customCat.AppConfig()
	if customCfg.TimeoutSeconds != 120 {
		t.Errorf("expected overridden timeout 120s, got %d", customCfg.TimeoutSeconds)
	}
}

func TestResolveStateFilePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("failed to resolve home dir: %v", err)
	}

	tests := []struct {
		name         string
		cliStateFile string
		port         int
		expected     string
	}{
		{
			name:         "explicit absolute path takes precedence",
			cliStateFile: "/tmp/custom-gemtop-state.json",
			port:         9090,
			expected:     "/tmp/custom-gemtop-state.json",
		},
		{
			name:         "explicit tilde path is expanded",
			cliStateFile: "~/my-state.json",
			port:         9090,
			expected:     filepath.Join(home, "my-state.json"),
		},
		{
			name:         "default port 8080 uses base state file",
			cliStateFile: "",
			port:         8080,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "zero port uses base state file",
			cliStateFile: "",
			port:         0,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "non-default port uses port-namespaced state file",
			cliStateFile: "",
			port:         8081,
			expected:     filepath.Join(home, ".gemtop-state-8081.json"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveStateFilePath(tt.cliStateFile, tt.port)
			if got != tt.expected {
				t.Errorf("ResolveStateFilePath(%q, %d) = %q; want %q", tt.cliStateFile, tt.port, got, tt.expected)
			}
		})
	}
}

func TestGetProfileAPIKey(t *testing.T) {
	t.Parallel()
	cat := NewDefaultCatalog()

	tmpDir := t.TempDir()
	profilesPath := filepath.Join(tmpDir, "profiles.json")
	profilesJSON := `{
		"keyed": {
			"description": "Profile with key",
			"api_key": "dummy-profile-secret",
			"models": {}
		},
		"keyless": {
			"description": "Profile without key",
			"models": {}
		}
	}`
	if err := os.WriteFile(profilesPath, []byte(profilesJSON), 0600); err != nil {
		t.Fatalf("failed to write profiles file: %v", err)
	}

	if err := cat.LoadCustomProfiles(profilesPath); err != nil {
		t.Fatalf("LoadCustomProfiles failed: %v", err)
	}

	if got := cat.ProfileAPIKey("keyed"); got != "dummy-profile-secret" {
		t.Errorf("ProfileAPIKey(keyed) = %q; want %q", got, "dummy-profile-secret")
	}
	if got := cat.ProfileAPIKey("keyless"); got != "" {
		t.Errorf("ProfileAPIKey(keyless) = %q; want empty string", got)
	}
	if got := cat.ProfileAPIKey("does-not-exist"); got != "" {
		t.Errorf("ProfileAPIKey(does-not-exist) = %q; want empty string", got)
	}

	// Verify top-level appConfig.APIKey fallback when profile lacks a dedicated key.
	cfgWithKey := cat.AppConfig()
	cfgWithKey.APIKey = "dummy-top-level-fallback"
	cat.SetAppConfig(cfgWithKey)
	if err := cat.LoadCustomProfiles(profilesPath); err != nil {
		t.Fatalf("LoadCustomProfiles failed: %v", err)
	}
	if got := cat.ProfileAPIKey("keyed"); got != "dummy-profile-secret" {
		t.Errorf("profile key should take precedence over top-level key, got %q", got)
	}
	if got := cat.ProfileAPIKey("keyless"); got != "dummy-top-level-fallback" {
		t.Errorf("ProfileAPIKey(keyless) = %q; want dummy-top-level-fallback", got)
	}
	if got := cat.ProfileAPIKey("does-not-exist"); got != "dummy-top-level-fallback" {
		t.Errorf("ProfileAPIKey(does-not-exist) = %q; want dummy-top-level-fallback", got)
	}

	// Verify malformed ~/.gemtop.json returns a descriptive parse error rather than silently succeeding.
	badConfigPath := filepath.Join(tmpDir, "malformed.json")
	if err := os.WriteFile(badConfigPath, []byte(`{"port": 8080,}`), 0600); err != nil {
		t.Fatalf("failed to write malformed config: %v", err)
	}
	if _, err := LoadCatalog(badConfigPath); err == nil {
		t.Errorf("expected LoadCatalog to return error on malformed JSON file")
	}
}

func TestNormalizeModelIDAndParseGeminiVersion(t *testing.T) {
	normTests := []struct {
		raw  string
		want string
	}{
		{"  GEMINI-5-ULTRA  ", "gemini-5-ultra"},
		{"models/Gemini-5.2-Pro-Preview", "gemini-5.2-pro-preview"},
		{"/v1beta/models/gemini-4-neon:generateContent", "gemini-4-neon"},
		{"/v1/tunedModels/My-Custom-Gem-01:streamGenerateContent", "my-custom-gem-01"},
		{"tunedModels/Customer-Support-V2", "customer-support-v2"},
		{strings.Repeat("A", 200), strings.Repeat("a", MaxModelIDLen)},
		{"   ", ""},
	}
	for _, tc := range normTests {
		if got := NormalizeModelID(tc.raw); got != tc.want {
			t.Errorf("NormalizeModelID(%q) = %q; want %q", tc.raw, got, tc.want)
		}
	}

	verTests := []struct {
		input     string
		wantMajor int
		wantMinor int
		wantOK    bool
	}{
		{"gemini-5", 5, 0, true},
		{"gemini-5-ultra", 5, 0, true},
		{"gemini-5-hydrogen", 5, 0, true},
		{"gemini-5.0-flash", 5, 0, true},
		{"gemini-5.2-pro-thinking", 5, 2, true},
		{"gemini-5.10.2-flash", 5, 10, true},
		{"gemini-10.1-omni", 10, 1, true},
		{"models/GEMINI-6.3-PRO", 6, 3, true},
		{"gemini-4-neon", 4, 0, true},
		{"gemini-3.8-flash", 3, 8, true},
		{"gemini-1.5-pro", 1, 5, true},
		{"gemini-pro", 0, 0, false},
		{"gemini-embedding-001", 0, 0, false},
		{"gemini-3d- asset", 0, 0, false},
		{"gemini-4a-test", 0, 0, false},
		{"gemini-0.5-test", 0, 0, false},
		{"text-embedding-004", 0, 0, false},
		{"my-tuned-model-123", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, tc := range verTests {
		maj, minor, ok := ParseGeminiVersion(tc.input)
		if maj != tc.wantMajor || minor != tc.wantMinor || ok != tc.wantOK {
			t.Errorf("ParseGeminiVersion(%q) = (%d, %d, %v); want (%d, %d, %v)",
				tc.input, maj, minor, ok, tc.wantMajor, tc.wantMinor, tc.wantOK)
		}
		wantExtract := 0
		if tc.wantOK {
			wantExtract = tc.wantMajor
		}
		if gotExtract := ExtractGeminiMajorVersion(tc.input); gotExtract != wantExtract {
			t.Errorf("ExtractGeminiMajorVersion(%q) = %d; want %d", tc.input, gotExtract, wantExtract)
		}
	}
}

func evaluateModelDeprecation(modelName string, activeDefaults map[string]Profile) (bool, string) {
	return evaluateDeprecationWithBaseline(modelName, buildDeprecationBaseline(activeDefaults))
}

func TestEvaluateModelDeprecationFutureSchemes(t *testing.T) {
	// 1. Against embedded defaults: Gemini 5+ and active codename/tuned models are allowed;
	//    deprecated same-major, unversioned retired, and older generations are flagged.
	embeddedCases := []struct {
		model           string
		wantDeprecated  bool
		wantReplacement string
	}{
		{"gemini-helium", false, ""},
		{"gemini-helium-001", false, ""},
		{"gemini-4-hydrogen", false, ""},
		{"gemini-4-neon", false, ""},
		{"gemini-4-carbon", false, ""},
		{"gemini-4.5-neon", false, ""},
		{"gemini-3.8-flash", false, ""},
		{"gemini-3.6-flash", false, ""},
		{"gemini-3.5-flash-lite", false, ""},
		{"gemini-3.5-flash-lite-001", false, ""},
		{"gemini-3.1-pro-preview", false, ""},
		{"gemini-3-flash-preview", false, ""},
		{"gemini-2.5-flash-lite", false, ""},
		{"gemini-2.5-flash-lite-001", false, ""},
		{"gemini-2.5-flash-image", false, ""},
		{"gemini-5-hydrogen", false, ""},
		{"gemini-5-ultra", false, ""},
		{"gemini-5.0-flash", false, ""},
		{"gemini-5.2-pro-thinking", false, ""},
		{"gemini-6-omni", false, ""},
		{"gemini-embedding-001", false, ""},
		{"gemma-3-27b-it", false, ""},
		{"my-tuned-classifier-v2", false, ""},
		{"system-or-meta", false, ""},
		{"gemini-4-argon", true, "gemini-4-carbon"},
		{"GEMINI-4-ARGON-001", true, "gemini-4-carbon"},
		{"models/gemini-4-argon", true, "gemini-4-carbon"},
		{"gemini-3.7-flash", true, "gemini-3.8-flash"},
		{"gemini-3.5-flash", true, "gemini-3.6-flash"},
		{"gemini-3.1-flash-lite", true, "gemini-3.5-flash-lite"},
		{"gemini-3-pro-preview", true, "gemini-3.1-pro-preview"},
		{"gemini-2.5-pro", true, "gemini-3.8-flash"},
		{"gemini-2.5-pro-preview-05-06", true, "gemini-3.8-flash"},
		{"gemini-2.5-flash", true, "gemini-3.5-flash-lite"},
		{"gemini-2.5-flash-preview-05-20", true, "gemini-3.5-flash-lite"},
		{"gemini-2.5-flash-lite-preview-09-2025", true, "gemini-3.5-flash-lite"},
		{"gemini-2.0-flash", true, "gemini-3.6-flash"},
		{"gemini-2.0-flash-lite", true, "gemini-3.5-flash-lite"},
		{"gemini-pro", true, "gemini-4-carbon"},
		{"gemini-pro-vision", true, "gemini-4-neon"},
		{"text-embedding-004", true, "gemini-embedding-001"},
		{"gemini-1.5-flash", true, ""},
	}
	cat := NewDefaultCatalog()
	for _, tc := range embeddedCases {
		dep, rep := cat.ModelDeprecationInfo(tc.model)
		if dep != tc.wantDeprecated || rep != tc.wantReplacement {
			t.Errorf("ModelDeprecationInfo(%q) = (%v, %q); want (%v, %q)",
				tc.model, dep, rep, tc.wantDeprecated, tc.wantReplacement)
		}
	}

	// 2. Multi-generation active defaults + intra-major minor rollovers (e.g., 4.5 LTS + 5.2 current).
	multiGenDefaults := map[string]Profile{
		"paid": {
			Models: map[string]ModelLimits{
				"gemini-4.5-hydrogen": {RPM: 1000, TPM: 4000000},
				"gemini-5.2-pro":      {RPM: 1000, TPM: 4000000},
			},
		},
	}
	multiCases := []struct {
		model string
		want  bool
	}{
		{"gemini-3.8-flash", true},    // < minMajor 4
		{"gemini-4-neon", true},       // 4.0 < 4.5
		{"gemini-4.0-hydrogen", true}, // 4.0 < 4.5
		{"gemini-4.5-hydrogen", false},
		{"gemini-4.6-neon", false},
		{"gemini-5.0-pro", true}, // 5.0 < 5.2 (intra-major 5 rollover)
		{"gemini-5.2-pro", false},
		{"gemini-5.5-ultra", false},
		{"gemini-6.0-pro", false},
	}
	for _, tc := range multiCases {
		got, _ := evaluateModelDeprecation(tc.model, multiGenDefaults)
		if got != tc.want {
			t.Errorf("multi-gen evaluateModelDeprecation(%q) = %v; want %v", tc.model, got, tc.want)
		}
	}

	// 3. Pure non-numeric codename defaults (e.g., if future lineup uses only codenames).
	codenameDefaults := map[string]Profile{
		"paid": {
			Models: map[string]ModelLimits{
				"gemini-nova":   {RPM: 1000, TPM: 4000000},
				"gemini-pulsar": {RPM: 500, TPM: 2000000},
			},
		},
	}
	if dep, _ := evaluateModelDeprecation("gemini-nova", codenameDefaults); dep {
		t.Errorf("expected active codename default gemini-nova not to be deprecated")
	}
	if dep, _ := evaluateModelDeprecation("gemini-quasar", codenameDefaults); dep {
		t.Errorf("expected unknown codename gemini-quasar not to be falsely deprecated")
	}
	if dep, rep := evaluateModelDeprecation("gemini-4-argon", codenameDefaults); !dep || rep != "gemini-4-carbon" {
		t.Errorf("expected KnownDeprecatedModels entry gemini-4-argon to remain deprecated under codename defaults")
	}
}

func TestGetLimitsForModelResolutionChain(t *testing.T) {
	t.Parallel()
	cat, err := LoadCatalog("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	// 1. Exact match with normalization.
	if lim := cat.LimitsForModel("paid", "models/GEMINI-4-CARBON"); lim.RPM != 360 || lim.TPM != 2000000 {
		t.Errorf("normalized exact match failed: %+v", lim)
	}

	// 2. Snapshot <key>-* prefix match (and longest prefix tie-breaking).
	if lim := cat.LimitsForModel("free", "gemini-3.5-flash-lite-001"); lim.RPM != 30 || lim.TPM != 1000000 || lim.RPD != 1500 {
		t.Errorf("expected gemini-3.5-flash-lite-001 to inherit gemini-3.5-flash-lite free limits, got %+v", lim)
	}
	if err := cat.ApplyOverride("paid", "gemini-5-flash:rpm=800,tpm=3000000,rpd=0"); err != nil {
		t.Fatalf("ApplyOverride failed: %v", err)
	}
	if err := cat.ApplyOverride("paid", "gemini-5-flash-lite:rpm=2000,tpm=8000000,rpd=0"); err != nil {
		t.Fatalf("ApplyOverride failed: %v", err)
	}
	if lim := cat.LimitsForModel("paid", "gemini-5-flash-lite-preview-09"); lim.RPM != 2000 || lim.TPM != 8000000 {
		t.Errorf("expected longest prefix gemini-5-flash-lite to win, got %+v", lim)
	}

	// 3. Deprecated model Replacement limits (gemini-4-argon -> gemini-4-carbon on paid; gemini-2.5-flash -> gemini-3.5-flash-lite on free).
	if lim := cat.LimitsForModel("paid", "gemini-4-argon"); lim.RPM != 360 || lim.TPM != 2000000 {
		t.Errorf("expected deprecated gemini-4-argon paid limits from replacement gemini-4-carbon, got %+v", lim)
	}
	if lim := cat.LimitsForModel("free", "gemini-2.5-flash-001"); lim.RPM != 30 || lim.TPM != 1000000 || lim.RPD != 1500 {
		t.Errorf("expected deprecated gemini-2.5-flash-001 free limits from replacement gemini-3.5-flash-lite, got %+v", lim)
	}

	// 4. Tier fallback for brand-new unlisted Gemini 5+ models.
	if lim := cat.LimitsForModel("paid", "gemini-5-ultra"); lim.RPM != 1000 || lim.TPM != 4000000 || lim.RPD != 0 {
		t.Errorf("expected paid tier fallback for unlisted gemini-5-ultra, got %+v", lim)
	}
	if lim := cat.LimitsForModel("free", "gemini-5-ultra"); lim.RPM != 15 || lim.TPM != 1000000 || lim.RPD != 1500 {
		t.Errorf("expected free tier fallback for unlisted gemini-5-ultra, got %+v", lim)
	}
}

func TestApplyOverrideEdgeCasesDeepCopyAndDrift(t *testing.T) {
	t.Parallel()
	cat, err := LoadCatalog("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	// 1. Custom profile with nil Models map in JSON must not panic on ApplyOverride.
	tmpDir := t.TempDir()
	profilesPath := filepath.Join(tmpDir, "nil-models-profiles.json")
	if err := os.WriteFile(profilesPath, []byte(`{"nilprof": {"description": "Nil Models Map", "models": null}}`), 0600); err != nil {
		t.Fatalf("failed to write custom profiles: %v", err)
	}
	if err := cat.LoadCustomProfiles(profilesPath); err != nil {
		t.Fatalf("LoadCustomProfiles failed: %v", err)
	}
	if err := cat.ApplyOverride("nilprof", "gemini-5-pro:rpm=75"); err != nil {
		t.Fatalf("ApplyOverride(nilprof) failed: %v", err)
	}
	if lim := cat.LimitsForModel("nilprof", "gemini-5-pro"); lim.RPM != 75 || lim.TPM != 4000000 {
		t.Errorf("expected partial override on nilprof to set RPM=75 and preserve baseline TPM=4000000, got %+v", lim)
	}

	// 2. Partial override on free tier unlisted Gemini 5+ model preserves free baseline TPM and RPD.
	if err := cat.ApplyOverride("free", "gemini-5-pro:rpm=25"); err != nil {
		t.Fatalf("ApplyOverride(free) failed: %v", err)
	}
	if lim := cat.LimitsForModel("free", "gemini-5-pro"); lim.RPM != 25 || lim.TPM != 1000000 || lim.RPD != 1500 {
		t.Errorf("expected partial free override to preserve TPM=1000000 and RPD=1500, got %+v", lim)
	}

	// 3. Deep-copy guarantee: ApplyOverride must not mutate appConfig.Profiles.
	appSnap := cat.AppConfig()
	if _, mutated := appSnap.Profiles["free"].Models["gemini-5-pro"]; mutated {
		t.Errorf("ApplyOverride mutated appConfig.Profiles map due to shallow copy")
	}

	// 4. Drift re-evaluation after LoadCustomProfiles and ApplyOverride with deterministic sorting.
	freshCat := NewDefaultCatalog()
	if detected, models, _ := freshCat.DriftStatus(); detected || len(models) != 0 {
		t.Fatalf("expected clean drift status on fresh catalog, got detected=%v models=%v", detected, models)
	}

	legacyProfilesPath := filepath.Join(tmpDir, "legacy-profiles.json")
	if err := os.WriteFile(legacyProfilesPath, []byte(`{
		"legacy-team": {
			"models": {
				"gemini-2.5-pro":   {"rpm": 60, "tpm": 1000000, "rpd": 1000},
				"gemini-3.8-flash": {"rpm": 60, "tpm": 1000000, "rpd": 1000},
				"gemini-pro":       {"rpm": 60, "tpm": 1000000, "rpd": 1000}
			}
		}
	}`), 0600); err != nil {
		t.Fatalf("failed to write legacy profiles: %v", err)
	}
	if err := freshCat.LoadCustomProfiles(legacyProfilesPath); err != nil {
		t.Fatalf("LoadCustomProfiles(legacy) failed: %v", err)
	}
	if err := freshCat.ApplyOverride("paid", "models/GEMINI-4-ARGON:rpm=10"); err != nil {
		t.Fatalf("ApplyOverride(argon) failed: %v", err)
	}

	detected, depModels, _ := freshCat.DriftStatus()
	wantSorted := []string{"gemini-2.5-pro", "gemini-4-argon", "gemini-pro"}
	if !detected || !reflect.DeepEqual(depModels, wantSorted) {
		t.Errorf("DriftStatus() after custom profiles + override = (%v, %v); want (true, %v)", detected, depModels, wantSorted)
	}

	// 5. Concurrent access safety under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if id%2 == 0 {
					_ = freshCat.ApplyOverride("paid", fmt.Sprintf("gemini-5-flash:rpm=%d", 100+i))
				} else {
					_ = freshCat.LimitsForModel("paid", "gemini-5-flash")
					_, _, _ = freshCat.DriftStatus()
					_ = freshCat.SortedProfileNames()
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestParseDeprecatedModelsFromDoc(t *testing.T) {
	sampleDoc := strings.Join([]string{
		"# Gemini API Deprecations",
		"",
		"Notice: `gemini-4-argon` is deprecated and will shut down soon. Migrate to `gemini-4-carbon`.",
		"Legacy alias `gemini-pro-vision` has been deprecated.",
		"",
		"## Current Models",
		"",
		"* `gemini-4-hydrogen`",
		"  * Release date: October 2026",
		"  * Shutdown date: No shutdown date announced",
		"* `gemini-4-neon`",
		"  * Release date: October 2026",
		"  * Shutdown date: No shutdown date announced",
		"* `gemini-3.8-flash`",
		"  * Release date: March 2026",
		"  * Shutdown date: June 15, 2027",
		"",
		"## Legacy Table",
		"",
		"| Model | Release date | Shutdown date | Recommended replacement |",
		"| --- | --- | --- | --- |",
		"| `gemini-4-carbon` | October 2026 | No shutdown date announced | - |",
		"| `text-embedding-004` | May 2024 | January 14, 2026 | `gemini-embedding-001` |",
		"",
		"## HTML Schedule Table",
		"<table><thead><tr><th>Model</th><th>Release date</th><th>Shutdown date</th><th>Recommended replacement</th></tr></thead>",
		"<tbody>",
		"<tr><th>`gemini-helium`</th><th>December 18, 2026</th><th>No shutdown date announced</th><th></th></tr>",
		"<tr><td>`gemini-3.1-flash-lite`</td><td>May 7, 2026</td><td>May 7, 2027</td><td>`gemini-3.5-flash-lite`</td></tr>",
		"</tbody></table>",
	}, "\r\n")

	got := ParseDeprecatedModelsFromDoc(sampleDoc)

	mustBeDeprecated := []string{"gemini-4-argon", "gemini-pro-vision", "gemini-3.8-flash", "text-embedding-004", "gemini-3.1-flash-lite"}
	for _, m := range mustBeDeprecated {
		if _, ok := got[m]; !ok {
			t.Errorf("expected %q to be parsed as deprecated from markdown doc; got=%v", m, got)
		}
	}

	mustBeActive := []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-4-carbon", "gemini-embedding-001", "gemini-helium"}
	for _, m := range mustBeActive {
		if reason, ok := got[m]; ok {
			t.Errorf("expected active model %q NOT to be parsed as deprecated (falsely matched: %q)", m, reason)
		}
	}
}

func fetchBoundedMarkdownDoc(client *http.Client, docURL string) (string, error) {
	const maxDocBytes = 4 << 20 // 4 MB bound
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
		}
		req, err := http.NewRequest(http.MethodGet, docURL, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDocBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if len(body) > maxDocBytes {
			return "", fmt.Errorf("document %s exceeded %d bytes", docURL, maxDocBytes)
		}
		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("upstream HTTP %d from %s", resp.StatusCode, docURL)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("unexpected HTTP %d from %s", resp.StatusCode, docURL)
		}
		text := string(body)
		if !strings.Contains(strings.ToLower(text), "gemini") {
			return "", fmt.Errorf("response from %s does not appear to be valid Gemini documentation", docURL)
		}
		return text, nil
	}
	return "", lastErr
}

func verifyDefaultConfigAgainstDocs(client *http.Client, deprecationsURL, modelsURL string) ([]string, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse DefaultConfigJSON: %w", err)
	}

	depDoc, err := fetchBoundedMarkdownDoc(client, deprecationsURL)
	if err != nil {
		return nil, err
	}
	deprecatedInDocs := ParseDeprecatedModelsFromDoc(depDoc)

	if modelsURL != "" {
		if modelsDoc, mErr := fetchBoundedMarkdownDoc(client, modelsURL); mErr == nil {
			for k, v := range ParseDeprecatedModelsFromDoc(modelsDoc) {
				if _, exists := deprecatedInDocs[k]; !exists {
					deprecatedInDocs[k] = v
				}
			}
		}
	}

	seen := make(map[string]bool)
	var offending []string
	for _, prof := range cfg.Profiles {
		for mName := range prof.Models {
			norm := NormalizeModelID(mName)
			if seen[norm] {
				continue
			}
			seen[norm] = true
			if reason, isDep := deprecatedInDocs[norm]; isDep {
				offending = append(offending, fmt.Sprintf("%s (%s)", norm, reason))
			}
		}
	}
	return offending, nil
}

func TestDefaultConfigLivePublicDocsHermeticServer(t *testing.T) {
	activeDoc := `# Deprecations
* ` + "`gemini-4-hydrogen`" + `
  * Release date: October 2026
  * Shutdown date: No shutdown date announced
* ` + "`gemini-4-neon`" + `
  * Release date: October 2026
  * Shutdown date: No shutdown date announced
* ` + "`gemini-4-carbon`" + `
  * Release date: October 2026
  * Shutdown date: No shutdown date announced
* ` + "`gemini-4-argon`" + `
  * Release date: October 2026
  * Shutdown date: March 31, 2027
`
	var mode int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch mode {
		case 0:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(activeDoc))
		case 1:
			// Simulate gemini-4-neon becoming deprecated in live docs.
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(activeDoc + "\n`gemini-4-neon` is deprecated.\n"))
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("empty captive portal"))
		}
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 3 * time.Second}

	// 1. Active defaults pass cleanly.
	offending, err := verifyDefaultConfigAgainstDocs(client, srv.URL+"/deprecations.md.txt", "")
	if err != nil || len(offending) != 0 {
		t.Fatalf("expected active defaults to pass live-doc check; err=%v offending=%v", err, offending)
	}

	// 2. Newly deprecated default model is caught.
	mode = 1
	offending, err = verifyDefaultConfigAgainstDocs(client, srv.URL+"/deprecations.md.txt", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(offending) != 1 || !strings.Contains(offending[0], "gemini-4-neon") {
		t.Fatalf("expected gemini-4-neon deprecation to be flagged, got %v", offending)
	}

	// 3. Invalid/non-Gemini response fails closed rather than silently passing.
	mode = 2
	if _, err := verifyDefaultConfigAgainstDocs(client, srv.URL+"/deprecations.md.txt", ""); err == nil {
		t.Fatalf("expected non-Gemini response body to fail validation")
	}
}

func TestDefaultConfigLivePublicDocs(t *testing.T) {
	if os.Getenv("GEMTOP_VERIFY_LIVE_DOCS") != "1" {
		t.Skip("skipping live public Gemini docs check (set GEMTOP_VERIFY_LIVE_DOCS=1 to enable)")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	offending, err := verifyDefaultConfigAgainstDocs(client, URLGeminiDeprecationsDoc, URLGeminiModelsDoc)
	if err != nil {
		t.Fatalf("live public Gemini docs verification failed (%s): %v", URLGeminiDeprecationsDoc, err)
	}
	if len(offending) > 0 {
		t.Fatalf("DefaultConfigJSON contains model(s) marked deprecated in %s: %v", URLGeminiDeprecationsDoc, offending)
	}
}

func TestParseActiveGAModelsFromDoc(t *testing.T) {
	sampleModelsDoc := `# Models

## All Gemini 4 models {#all-gemini-4-models}
<table><tbody>
<tr><th>[Gemini Carbon](/docs/models/gemini-4-carbon)</th><th>` + "`gemini-4-carbon`" + `</th></tr>
<tr><td>[Gemini Helium](/docs/models/gemini-helium)</td><td>` + "`gemini-helium`" + `</td></tr>
<tr><td>[Gemini Live 1](/docs/models/gemini-live-1)</td><td>` + "`gemini-live-1`" + `</td></tr>
<tr><td>[Gemini 4 Live](/docs/models/gemini-4-live)</td><td>` + "`gemini-4-live`" + `</td></tr>
</tbody></table>

## All Gemini 3 models {#all-gemini-3-models}
<table><tbody>
<tr><th>[Gemini 3.8 Flash](/docs/models/gemini-3.8-flash)</th><th>` + "`gemini-3.8-flash`" + `</th></tr>
<tr><td>[Gemini 3.8 Flash TTS](/docs/models/gemini-3.8-flash-tts)</td><td>` + "`gemini-3.8-flash-tts`" + `</td></tr>
<tr><td>[Nano Banana 3](/docs/models/gemini-nano-banana-3)</td><td>` + "`gemini-nano-banana-3`" + `</td></tr>
<tr><td>[Gemini 3.1 Pro](/docs/models/gemini-3.1-pro-preview)</td><td>` + "`gemini-3.1-pro-preview`" + `</td></tr>
<tr><td>[Gemini 3.5 Flash-Lite](/docs/models/gemini-3.5-flash-lite)</td><td>` + "`gemini-3.5-flash-lite`" + `</td></tr>
</tbody></table>
`
	got := ParseActiveGAModelsFromDoc(sampleModelsDoc)
	want := []string{"gemini-3.5-flash-lite", "gemini-3.8-flash", "gemini-4-carbon", "gemini-helium"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ParseActiveGAModelsFromDoc() = %v; want %v", got, want)
	}
}

func TestParseModelPricingFromDoc(t *testing.T) {
	samplePricingDoc := `# Gemini API Pricing

## Gemini Carbon {#gemini-4-carbon}
Standard
<table>
<thead><tr><th>Feature</th><th>Free Tier</th><th>Paid Tier, per 1M tokens in USD</th></tr></thead>
<tbody>
<tr><th>Input price</th><th>Not available</th><th>$4.00</th></tr>
<tr><td>Output price (including thinking tokens)</td><td>Not available</td><td>$20.00</td></tr>
<tr><td>Context caching price</td><td>Not available</td><td>$0.20 Implicit caching only</td></tr>
</tbody></table>

## Gemini 3.8 Flash {#gemini-3.8-flash}
Standard
<table>
<thead><tr><th>Feature</th><th>Free Tier</th><th>Paid Tier, per 1M tokens in USD</th></tr></thead>
<tbody>
<tr><th>Input price</th><th>Free of charge</th><th>$0.75 through December 31, 2026. $1.50 starting January 1, 2027.</th></tr>
<tr><td>Output price (including thinking tokens)</td><td>Free of charge</td><td>$3.75 through December 31, 2026. $7.50 starting January 1, 2027.</td></tr>
<tr><td>Context caching price</td><td>Free of charge</td><td>$0.075 through December 31, 2026. $0.15 starting January 1, 2027. $0.50 / 1,000,000 tokens per hour (storage price) through December 31, 2026.</td></tr>
</tbody></table>

## Gemini 2.5 Flash-Lite {#gemini-2.5-flash-lite}
Standard
<table>
<thead><tr><th>Feature</th><th>Free Tier</th><th>Paid Tier, per 1M tokens in USD</th></tr></thead>
<tbody>
<tr><th>Input price (text, image, video)</th><th>Free of charge</th><th>$0.10 (text / image / video) $0.30 (audio)</th></tr>
<tr><td>Output price (including thinking tokens)</td><td>Free of charge</td><td>$0.40</td></tr>
<tr><td>Context caching price</td><td>Not available</td><td>$0.01 (text / image / video) $0.03 (audio)</td></tr>
</tbody></table>
`
	beforeJan := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	gotBefore := ParseModelPricingFromDoc(samplePricingDoc, beforeJan)

	carbon, ok := gotBefore["gemini-4-carbon"]
	if !ok || carbon.FreeTierAvailable || carbon.Pricing.InputPer1M != 4.00 || carbon.Pricing.CachedInputPer1M != 0.20 || carbon.Pricing.OutputPer1M != 20.00 {
		t.Errorf("unexpected carbon pricing: ok=%v got=%+v", ok, carbon)
	}
	f38Before, ok := gotBefore["gemini-3.8-flash"]
	if !ok || !f38Before.FreeTierAvailable || f38Before.Pricing.InputPer1M != 0.75 || f38Before.Pricing.CachedInputPer1M != 0.075 || f38Before.Pricing.OutputPer1M != 3.75 {
		t.Errorf("unexpected 3.8-flash pre-2027 pricing: ok=%v got=%+v", ok, f38Before)
	}
	lite25, ok := gotBefore["gemini-2.5-flash-lite"]
	if !ok || !lite25.FreeTierAvailable || lite25.Pricing.InputPer1M != 0.10 || lite25.Pricing.CachedInputPer1M != 0.01 || lite25.Pricing.OutputPer1M != 0.40 {
		t.Errorf("unexpected 2.5-flash-lite pricing: ok=%v got=%+v", ok, lite25)
	}

	afterJan := time.Date(2027, 1, 2, 7, 0, 0, 0, time.UTC)
	gotAfter := ParseModelPricingFromDoc(samplePricingDoc, afterJan)
	f38After := gotAfter["gemini-3.8-flash"]
	if f38After.Pricing.InputPer1M != 1.50 || f38After.Pricing.CachedInputPer1M != 0.15 || f38After.Pricing.OutputPer1M != 7.50 {
		t.Errorf("unexpected 3.8-flash post-2027 pricing: got=%+v", f38After)
	}
}

func TestDefaultConfigLiveCatalogDriftHermeticServer(t *testing.T) {
	baseModels := `# Models
## All Gemini 4 models {#all-gemini-4-models}
<table><tbody>
<tr><td>Carbon</td><td>` + "`gemini-4-carbon`" + `</td></tr>
<tr><td>Neon</td><td>` + "`gemini-4-neon`" + `</td></tr>
<tr><td>Helium</td><td>` + "`gemini-helium`" + `</td></tr>
<tr><td>Hydrogen</td><td>` + "`gemini-4-hydrogen`" + `</td></tr>
</tbody></table>
`
	baseDep := `# Gemini Deprecations
<table><thead><tr><th>Model</th><th>Release date</th><th>Shutdown date</th></tr></thead><tbody>
<tr><td>` + "`gemini-helium`" + `</td><td>Dec 18, 2026</td><td>No shutdown date announced</td></tr>
</tbody></table>
`
	basePricing := `# Gemini Pricing
## Gemini Helium {#gemini-helium}
Standard
<table><thead><tr><th>Feature</th><th>Free Tier</th><th>Paid Tier</th></tr></thead><tbody>
<tr><th>Input price</th><th>Free of charge</th><th>$1.50</th></tr>
<tr><td>Output price</td><td>Free of charge</td><td>$7.50</td></tr>
<tr><td>Context caching price</td><td>Free of charge</td><td>$0.075</td></tr>
</tbody></table>
`
	modelsBody := baseModels
	depBody := baseDep
	pricingBody := basePricing

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models.md.txt":
			_, _ = w.Write([]byte(modelsBody))
		case "/deprecations.md.txt":
			_, _ = w.Write([]byte(depBody))
		case "/pricing.md.txt":
			_, _ = w.Write([]byte(pricingBody))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := &http.Client{Timeout: 3 * time.Second}
	now := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)

	// 1. Clean match produces zero findings.
	findings, err := verifyDefaultConfigCatalogDrift(client, srv.URL+"/models.md.txt", srv.URL+"/deprecations.md.txt", srv.URL+"/pricing.md.txt", now)
	if err != nil || len(findings) != 0 {
		t.Fatalf("expected clean catalog drift check; err=%v findings=%v", err, findings)
	}

	// 2. Newly launched GA model is caught.
	modelsBody = baseModels + "\n## All Gemini 5 models {#all-gemini-5-models}\n<table><tbody><tr><td>Lithium</td><td>`gemini-5-lithium`</td></tr></tbody></table>\n"
	findings, err = verifyDefaultConfigCatalogDrift(client, srv.URL+"/models.md.txt", srv.URL+"/deprecations.md.txt", srv.URL+"/pricing.md.txt", now)
	if err != nil || len(findings) == 0 || !strings.Contains(strings.Join(findings, "\n"), "gemini-5-lithium") {
		t.Fatalf("expected new GA model gemini-5-lithium drift finding; err=%v findings=%v", err, findings)
	}
	modelsBody = baseModels

	// 3. Price mismatch and Free Tier removal are caught.
	pricingBody = strings.ReplaceAll(basePricing, "$1.50", "$2.25")
	pricingBody = strings.ReplaceAll(pricingBody, "Free of charge", "Not available")
	findings, err = verifyDefaultConfigCatalogDrift(client, srv.URL+"/models.md.txt", srv.URL+"/deprecations.md.txt", srv.URL+"/pricing.md.txt", now)
	joined := strings.Join(findings, "\n")
	if err != nil || !strings.Contains(joined, "gemini-helium") || !strings.Contains(joined, "free tier") {
		t.Fatalf("expected pricing + free tier drift findings for gemini-helium; err=%v findings=%v", err, findings)
	}
}

func TestDefaultConfigLiveCatalogDrift(t *testing.T) {
	if os.Getenv("GEMTOP_VERIFY_LIVE_DOCS") != "1" {
		t.Skip("skipping live public Gemini catalog drift check (set GEMTOP_VERIFY_LIVE_DOCS=1 to enable)")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	findings, err := verifyDefaultConfigCatalogDrift(client, URLGeminiModelsDoc, URLGeminiDeprecationsDoc, URLGeminiPricingDoc, time.Now().UTC())
	if err != nil {
		t.Fatalf("live public Gemini catalog drift check failed: %v", err)
	}
	if len(findings) > 0 {
		t.Fatalf("Gemini catalog drift detected:\n- %s", strings.Join(findings, "\n- "))
	}
}

func TestLoadAppConfigRejectsOversizedAndNonRegularFiles(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()

	// 1. Directory path must be rejected as non-regular file.
	if _, err := LoadCatalog(tmpDir); err == nil {
		t.Errorf("expected LoadCatalog to reject directory path %s", tmpDir)
	}

	// 2. Oversized config (> maxConfigFileBytes) must be rejected before JSON parsing.
	oversizedPath := filepath.Join(tmpDir, "oversized.json")
	payload := make([]byte, maxConfigFileBytes+1)
	for i := range payload {
		payload[i] = ' '
	}
	if err := os.WriteFile(oversizedPath, payload, 0600); err != nil {
		t.Fatalf("failed to write oversized config: %v", err)
	}
	if _, err := LoadCatalog(oversizedPath); err == nil {
		t.Errorf("expected LoadCatalog to reject file exceeding %d bytes", maxConfigFileBytes)
	}

	// 3. LoadCustomProfiles must reject oversized files cleanly without mutating existing profiles.
	cat := NewDefaultCatalog()
	before := cat.SortedProfileNames()
	if err := cat.LoadCustomProfiles(oversizedPath); err == nil {
		t.Errorf("LoadCustomProfiles(oversized) = nil; want error")
	}
	after := cat.SortedProfileNames()
	if !reflect.DeepEqual(before, after) {
		t.Errorf("LoadCustomProfiles mutated profiles on oversized file: before=%v after=%v", before, after)
	}
}

func TestParseAntigravityWeekStart(t *testing.T) {
	unset, err := ParseAntigravityWeekStart("   ")
	if err != nil {
		t.Fatalf("empty spec returned unexpected error: %v", err)
	}
	if unset.Set {
		t.Fatalf("expected empty spec to return unset WeeklyAnchor")
	}

	utcAnchor, err := ParseAntigravityWeekStart("Thu 14:00 UTC")
	if err != nil {
		t.Fatalf("ParseAntigravityWeekStart(Thu 14:00 UTC) error: %v", err)
	}
	if !utcAnchor.Set || utcAnchor.Weekday != time.Thursday || utcAnchor.Hour != 14 || utcAnchor.Minute != 0 || utcAnchor.Location != time.UTC {
		t.Fatalf("unexpected UTC anchor: %+v", utcAnchor)
	}

	londonAnchor, err := ParseAntigravityWeekStart("thursday 09:30 Europe/London")
	if err != nil {
		t.Fatalf("ParseAntigravityWeekStart(Europe/London) error: %v", err)
	}
	if !londonAnchor.Set || londonAnchor.Weekday != time.Thursday || londonAnchor.Hour != 9 || londonAnchor.Minute != 30 || londonAnchor.Location.String() != "Europe/London" {
		t.Fatalf("unexpected London anchor: %+v", londonAnchor)
	}

	localAnchor, err := ParseAntigravityWeekStart("Mon 08:15")
	if err != nil {
		t.Fatalf("ParseAntigravityWeekStart(bare local) error: %v", err)
	}
	if !localAnchor.Set || localAnchor.Weekday != time.Monday || localAnchor.Hour != 8 || localAnchor.Minute != 15 || localAnchor.Location != time.Local {
		t.Fatalf("unexpected local anchor: %+v", localAnchor)
	}

	invalidSpecs := []string{
		"Thu",
		"Thu 14:00 UTC extra",
		"Funday 14:00 UTC",
		"Thu 24:00 UTC",
		"Thu 14:60 UTC",
		"Thu 14:5 UTC",
		"Thu 14-00 UTC",
		"Thu 14:00 Mars/Olympus",
	}
	for _, spec := range invalidSpecs {
		if a, err := ParseAntigravityWeekStart(spec); err == nil || a.Set {
			t.Errorf("ParseAntigravityWeekStart(%q) = (%+v, %v); want error and Set=false", spec, a, err)
		}
	}
}

func TestWeeklyAnchorWindowBounds(t *testing.T) {
	if _, _, ok := (WeeklyAnchor{}).WindowBounds(time.Now()); ok {
		t.Fatalf("expected unset WeeklyAnchor.WindowBounds to return ok=false")
	}

	utcAnchor, err := ParseAntigravityWeekStart("Thu 14:00 UTC")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Just before Thursday 14:00 UTC -> still in previous week's window.
	beforeBoundary := time.Date(2026, 12, 17, 13, 59, 59, 0, time.UTC)
	start, next, ok := utcAnchor.WindowBounds(beforeBoundary)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	wantStart := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)
	wantNext := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) || !next.Equal(wantNext) {
		t.Errorf("before boundary: got [%s, %s), want [%s, %s)", start, next, wantStart, wantNext)
	}

	// Exactly at Thursday 14:00 UTC -> rolls into the new weekly window.
	atBoundary := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	start, next, ok = utcAnchor.WindowBounds(atBoundary)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	wantStart = time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	wantNext = time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	if !start.Equal(wantStart) || !next.Equal(wantNext) {
		t.Errorf("at boundary: got [%s, %s), want [%s, %s)", start, next, wantStart, wantNext)
	}

	// DST transition in Europe/London (clocks spring forward on 2026-03-29 at 01:00 UTC):
	// Thu 2026-03-26 14:00 GMT (UTC+0) -> Thu 2026-04-02 14:00 BST (13:00 UTC).
	londonAnchor, err := ParseAntigravityWeekStart("Thu 14:00 Europe/London")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	dstMidweek := time.Date(2026, 3, 30, 12, 0, 0, 0, time.UTC)
	start, next, ok = londonAnchor.WindowBounds(dstMidweek)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	wantLondonStart := time.Date(2026, 3, 26, 14, 0, 0, 0, time.UTC)
	wantLondonNext := time.Date(2026, 4, 2, 13, 0, 0, 0, time.UTC)
	if !start.Equal(wantLondonStart) || !next.Equal(wantLondonNext) {
		t.Errorf("London spring-forward DST: got [%s, %s), want [%s, %s)", start, next, wantLondonStart, wantLondonNext)
	}
}

func TestGetPricingAndEstimateTokenCostUSD(t *testing.T) {
	t.Parallel()
	cat, err := LoadCatalog("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("LoadCatalog failed: %v", err)
	}

	// 1. Exact and prefix pricing resolution for Gemini 4 tiers.
	hRate := cat.PricingForModel("gemini-4-hydrogen")
	if hRate.InputPer1M != 1.50 || hRate.CachedInputPer1M != 0.075 || hRate.OutputPer1M != 7.50 {
		t.Errorf("unexpected hydrogen rates: %+v", hRate)
	}
	cRate := cat.PricingForModel("models/GEMINI-4-CARBON-001")
	if cRate.InputPer1M != 4.00 || cRate.CachedInputPer1M != 0.20 || cRate.OutputPer1M != 20.00 {
		t.Errorf("unexpected carbon snapshot rates: %+v", cRate)
	}
	// Unknown model falls back to Neon baseline ($3.00 / $0.15 / $15.00).
	uRate := cat.PricingForModel("gemini-5-unlisted-exp")
	if uRate.InputPer1M != 3.00 || uRate.CachedInputPer1M != 0.15 || uRate.OutputPer1M != 15.00 {
		t.Errorf("unexpected fallback rates: %+v", uRate)
	}

	// 2. Paid cost + cache savings calculation (1M uncached @ $3 + 2M cached @ $0.15 + 1M out @ $15 = $18.30 spend, $5.70 saved).
	spend, saved := cat.EstimateTokenCostUSD("paid", "gemini-4-neon", 1_000_000, 2_000_000, 1_000_000)
	if spend < 18.299 || spend > 18.301 {
		t.Errorf("paid spendUSD = %f; want 18.30", spend)
	}
	if saved < 5.699 || saved > 5.701 {
		t.Errorf("paid cache savedUSD = %f; want 5.70", saved)
	}

	// 3. Free tier reports $0.00 spend and full list value saved ($3*3M + $15*1M = $24.00).
	freeSpend, freeSaved := cat.EstimateTokenCostUSD("free", "gemini-4-neon", 1_000_000, 2_000_000, 1_000_000)
	if freeSpend != 0 {
		t.Errorf("free spendUSD = %f; want 0", freeSpend)
	}
	if freeSaved < 23.999 || freeSaved > 24.001 {
		t.Errorf("free savedUSD = %f; want 24.00", freeSaved)
	}

	// 4. User config pricing overlay overrides default model rates without affecting other Catalog instances.
	tmpDir := t.TempDir()
	customPath := filepath.Join(tmpDir, ".gemtop.json")
	if err := os.WriteFile(customPath, []byte(`{
		"pricing": {
			"gemini-4-neon": { "input_per_1m": 2.50, "cached_input_per_1m": 0.125, "output_per_1m": 12.50 }
		}
	}`), 0600); err != nil {
		t.Fatalf("failed to write custom pricing config: %v", err)
	}
	overlaidCat, err := LoadCatalog(customPath)
	if err != nil {
		t.Fatalf("LoadCatalog custom pricing failed: %v", err)
	}
	ov := overlaidCat.PricingForModel("gemini-4-neon")
	if ov.InputPer1M != 2.50 || ov.OutputPer1M != 12.50 {
		t.Errorf("expected overridden neon pricing, got %+v", ov)
	}
	if orig := cat.PricingForModel("gemini-4-neon"); orig.InputPer1M != 3.00 {
		t.Errorf("isolated catalog pricing was unexpectedly mutated: %+v", orig)
	}
}

func TestCurrentModelCatalogPricingAndAutoRouteFallbacks(t *testing.T) {
	t.Parallel()
	cat := NewDefaultCatalog()
	cfg := cat.AppConfig()

	wantPaidModels := []string{
		"gemini-4-carbon",
		"gemini-4-neon",
		"gemini-helium",
		"gemini-4-hydrogen",
		"gemini-3.8-flash",
		"gemini-3.6-flash",
		"gemini-3.5-flash-lite",
		"gemini-2.5-flash-lite",
	}
	for _, m := range wantPaidModels {
		if _, ok := cfg.Profiles["paid"].Models[m]; !ok {
			t.Errorf("expected active model %q in embedded paid profile", m)
		}
	}

	wantFreeModels := []string{
		"gemini-helium",
		"gemini-4-hydrogen",
		"gemini-3.8-flash",
		"gemini-3.6-flash",
		"gemini-3.5-flash-lite",
		"gemini-2.5-flash-lite",
	}
	for _, m := range wantFreeModels {
		if _, ok := cfg.Profiles["free"].Models[m]; !ok {
			t.Errorf("expected free-tier model %q in embedded free profile", m)
		}
	}

	pricingCases := []struct {
		model      string
		wantInput  float64
		wantCached float64
		wantOutput float64
	}{
		{"gemini-helium", 1.50, 0.075, 7.50},
		{"models/GEMINI-HELIUM-001", 1.50, 0.075, 7.50},
		{"gemini-3.8-flash", 0.75, 0.075, 3.75},
		{"gemini-3.6-flash", 0.75, 0.075, 3.75},
		{"gemini-3.5-flash-lite", 0.30, 0.03, 2.50},
		{"gemini-3.1-pro-preview", 2.00, 0.20, 12.00},
		{"gemini-3.1-flash-lite", 0.25, 0.025, 1.50},
		{"gemini-3-flash-preview", 0.50, 0.05, 3.00},
		{"gemini-2.5-flash-lite", 0.10, 0.01, 0.40},
		// Deprecated auto-routed models inherit replacement pricing:
		{"gemini-2.5-pro", 0.75, 0.075, 3.75},
		{"gemini-2.5-flash", 0.30, 0.03, 2.50},
	}
	for _, tc := range pricingCases {
		got := cat.PricingForModel(tc.model)
		if got.InputPer1M != tc.wantInput || got.CachedInputPer1M != tc.wantCached || got.OutputPer1M != tc.wantOutput {
			t.Errorf("PricingForModel(%q) = %+v; want {Input:%.3f Cached:%.3f Output:%.3f}",
				tc.model, got, tc.wantInput, tc.wantCached, tc.wantOutput)
		}
	}
}

func TestAntigravityUsagePollIntervalResolution(t *testing.T) {
	intPtr := func(v int) *int { return &v }

	tests := []struct {
		name        string
		cfgVal      *int
		cliOverride int
		want        time.Duration
	}{
		{"nil defaults to 15s", nil, -1, 15 * time.Second},
		{"zero disables polling", intPtr(0), -1, 0},
		{"negative disables polling", intPtr(-5), -1, 0},
		{"sub-floor config clamps to 5s", intPtr(2), -1, 5 * time.Second},
		{"custom 30s config preserved", intPtr(30), -1, 30 * time.Second},
		{"CLI zero overrides config", intPtr(15), 0, 0},
		{"CLI 1s clamps to 5s floor", intPtr(15), 1, 5 * time.Second},
		{"CLI 10s overrides 15s config", intPtr(15), 10, 10 * time.Second},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := AppConfig{AntigravityUsagePollSeconds: tc.cfgVal}
			got := cfg.ResolveAntigravityUsagePollSeconds(tc.cliOverride)
			if got != tc.want {
				t.Errorf("ResolveAntigravityUsagePollSeconds(%d) = %v; want %v", tc.cliOverride, got, tc.want)
			}
		})
	}
}

func TestNormalizeModelIDStripsV1Alpha(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"v1alpha/models/gemini-4-neon:generateContent": "gemini-4-neon",
		"/v1alpha/gemini-4-carbon":                     "gemini-4-carbon",
		"V1ALPHA/tunedModels/my-model:stream":          "my-model",
	}
	for raw, want := range cases {
		if got := NormalizeModelID(raw); got != want {
			t.Errorf("NormalizeModelID(%q) = %q; want %q", raw, got, want)
		}
	}
}

func TestLoadCustomProfilesAndApplyOverrideReturnErrors(t *testing.T) {
	t.Parallel()
	cat := NewDefaultCatalog()

	// Missing optional custom profiles file returns nil.
	if err := cat.LoadCustomProfiles(filepath.Join(t.TempDir(), "does-not-exist.json")); err != nil {
		t.Errorf("LoadCustomProfiles(missing) = %v; want nil", err)
	}

	// Malformed JSON returns a descriptive error.
	badPath := filepath.Join(t.TempDir(), "bad-profiles.json")
	if err := os.WriteFile(badPath, []byte(`{"broken":`), 0600); err != nil {
		t.Fatalf("write bad profiles: %v", err)
	}
	if err := cat.LoadCustomProfiles(badPath); err == nil {
		t.Errorf("LoadCustomProfiles(malformed JSON) = nil; want error")
	}

	// Empty override is a no-op returning nil.
	if err := cat.ApplyOverride("paid", "   "); err != nil {
		t.Errorf("ApplyOverride(empty) = %v; want nil", err)
	}

	// Malformed overrides return errors instead of being silently dropped.
	for _, bad := range []string{
		"no-colon",
		":rpm=10",
		"gemini-4-neon:",
		"gemini-4-neon:rpm=-5",
		"gemini-4-neon:rpm=abc",
		"gemini-4-neon:unknown=10",
		"gemini-4-neon:rpm=10,bogus",
	} {
		if err := cat.ApplyOverride("paid", bad); err == nil {
			t.Errorf("ApplyOverride(%q) = nil; want error", bad)
		}
	}
}

func TestAntigravityWarnThresholdsMergeAndClamp(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "gemtop.json")
	raw := `{
  "antigravity_warn_thresholds": {
    "gemini_5h_used_pct": 120,
    "claude_5h_used_pct": 70,
    "weekly_used_pct": -5
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cat, err := LoadCatalog(cfgPath)
	if err != nil {
		t.Fatalf("LoadCatalog: %v", err)
	}
	thr := cat.AppConfig().AntigravityWarnThresholds
	if thr.Gemini5hUsedPct != 100 {
		t.Errorf("Gemini5hUsedPct = %d; want 100 (clamped)", thr.Gemini5hUsedPct)
	}
	if thr.Claude5hUsedPct != 70 {
		t.Errorf("Claude5hUsedPct = %d; want 70", thr.Claude5hUsedPct)
	}
	if thr.WeeklyUsedPct != 0 {
		t.Errorf("WeeklyUsedPct = %d; want 0 (clamped)", thr.WeeklyUsedPct)
	}
	if got := CritThreshold(70); got != 90 {
		t.Errorf("CritThreshold(70) = %d; want 90", got)
	}
	if got := CritThreshold(90); got != 95 {
		t.Errorf("CritThreshold(90) = %d; want 95", got)
	}
}

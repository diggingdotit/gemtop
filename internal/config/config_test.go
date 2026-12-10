package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestProfileOverrides(t *testing.T) {
	cfg, err := LoadAppConfig("nonexistent-file.json")
	if err != nil {
		t.Fatalf("failed to load default config: %v", err)
	}
	SetCurrentAppConfig(*cfg)
	InitProfiles()
	ApplyOverride("paid", "gemini-3.8-flash:rpm=45,tpm=3000000,rpd=5000")

	limits := GetLimitsForModel("paid", "gemini-3.8-flash")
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
	cfg, err := LoadAppConfig("/nonexistent/path/to/.gemtop.json")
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
	cfg, err := LoadAppConfig("/nonexistent/path/to/.gemtop.json")
	if err != nil {
		t.Fatalf("unexpected error loading embedded config: %v", err)
	}

	deprecatedModels := map[string]bool{
		"gemini-4-argon": true,
	}

	maxMajor := 0
	for _, profile := range cfg.Profiles {
		for modelName := range profile.Models {
			if v := ExtractGeminiMajorVersion(modelName); v > maxMajor {
				maxMajor = v
			}
		}
	}
	if maxMajor == 0 {
		t.Fatalf("DefaultConfigJSON contains no parseable Gemini model versions")
	}

	for profileName, profile := range cfg.Profiles {
		for modelName := range profile.Models {
			if deprecatedModels[modelName] {
				t.Errorf("profile %q in DefaultConfigJSON contains deprecated model %q", profileName, modelName)
			}
			if major := ExtractGeminiMajorVersion(modelName); major < maxMajor {
				t.Errorf("profile %q in DefaultConfigJSON contains legacy model %q (major=%d < %d)", profileName, modelName, major, maxMajor)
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

	cfg, err := LoadAppConfig(customPath)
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

	_, err := LoadAppConfig(legacyConfigPath)
	if err != nil {
		t.Fatalf("failed to load app config: %v", err)
	}

	detected, legacyModels, baselineMajor := GetDriftStatus()
	if !detected {
		t.Errorf("expected driftDetected to be true when legacy models are configured")
	}
	if baselineMajor != 4 {
		t.Errorf("expected drift baselineMajor = 4, got %d", baselineMajor)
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

	if err := SaveAppConfig(cfg, configPath); err != nil {
		t.Fatalf("SaveAppConfig failed: %v", err)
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

	if err := SaveAppConfig(cfg, configPath); err != nil {
		t.Fatalf("SaveAppConfig failed: %v", err)
	}

	// Verify embedded baseline defaults remain intact
	loadedCfg, err := LoadAppConfig(configPath)
	if err != nil {
		t.Fatalf("LoadAppConfig failed after save: %v", err)
	}

	_, _, driftBaselineMajor := GetDriftStatus()
	if driftBaselineMajor != 4 {
		t.Errorf("expected driftBaselineMajor to remain 4, got %d", driftBaselineMajor)
	}

	if _, ok := loadedCfg.Profiles["free"]; !ok {
		t.Errorf("expected embedded free profile to remain available after merging saved config")
	}
}

func TestEnsureSecureConfigPermissions(t *testing.T) {
	// Test missing file scenario
	missingPath := filepath.Join(t.TempDir(), "nonexistent.json")
	if err := EnsureSecureConfigPermissions(missingPath); err != nil {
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

	// Run EnsureSecureConfigPermissions
	if err := EnsureSecureConfigPermissions(configPath); err != nil {
		t.Fatalf("EnsureSecureConfigPermissions failed: %v", err)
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
	// Test default embedded timeout is 60s
	cfg, err := LoadAppConfig("/nonexistent/path")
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

	customCfg, err := LoadAppConfig(customPath)
	if err != nil {
		t.Fatalf("failed to load custom config: %v", err)
	}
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
	InitProfiles()
	t.Cleanup(InitProfiles)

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

	LoadCustomProfiles(profilesPath)

	if got := GetProfileAPIKey("keyed"); got != "dummy-profile-secret" {
		t.Errorf("GetProfileAPIKey(keyed) = %q; want %q", got, "dummy-profile-secret")
	}
	if got := GetProfileAPIKey("keyless"); got != "" {
		t.Errorf("GetProfileAPIKey(keyless) = %q; want empty string", got)
	}
	if got := GetProfileAPIKey("does-not-exist"); got != "" {
		t.Errorf("GetProfileAPIKey(does-not-exist) = %q; want empty string", got)
	}
}

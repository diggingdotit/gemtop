// Package config handles embedded defaults, user configuration file overlays (~/.gemtop.json),
// profile quotas, drift detection, and secure file permission enforcement.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Application version metadata.
const (
	AppVersion       = "0.8.6"
	AppVersionBanner = "v0.8.6-local"
)

// External service and documentation URLs.
const (
	URLAIStudioAPIKey = "https://aistudio.google.com/app/apikey"
	URLCloudQuotas    = "https://console.cloud.google.com/iam-admin/quotas"
	URLGeminiPricing  = "https://ai.google.dev/pricing"
)

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description,omitempty"`
	APIKey      string                 `json:"api_key,omitempty"`
	Models      map[string]ModelLimits `json:"models"`
}

// AppConfig represents unified configuration for gemtop.
type AppConfig struct {
	Port              int                `json:"port,omitempty"`
	Target            string             `json:"target,omitempty"`
	APIKey            string             `json:"api_key,omitempty"`
	RefreshIntervalMS int                `json:"refresh_interval_ms,omitempty"`
	DefaultProfile    string             `json:"default_profile,omitempty"`
	DefaultSortBy     string             `json:"default_sort_by,omitempty"`
	TimeoutSeconds    int                `json:"timeout_seconds,omitempty"`
	AllowedHosts      []string           `json:"allowed_hosts,omitempty"`
	Profiles          map[string]Profile `json:"profiles,omitempty"`
}

// DefaultConfigJSON contains the embedded default configuration with active Gemini 4 models
// (Hydrogen, Neon, Argon, Carbon). Exact project-level rate limits vary by Google AI Studio
// billing tier and can be customized via ~/.gemtop.json or -override.
const DefaultConfigJSON = `{
  "port": 8080,
  "target": "https://generativelanguage.googleapis.com",
  "refresh_interval_ms": 1000,
  "default_profile": "paid",
  "default_sort_by": "tokens",
  "timeout_seconds": 60,
  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],
  "profiles": {
    "paid": {
      "description": "Google Gemini Paid Tier (Default)",
      "models": {
        "gemini-4-hydrogen": { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-4-neon":     { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-4-argon":    { "rpm": 360,  "tpm": 2000000, "rpd": 0 },
        "gemini-4-carbon":   { "rpm": 360,  "tpm": 2000000, "rpd": 0 }
      }
    },
    "free": {
      "description": "Google Gemini Free Tier",
      "models": {
        "gemini-4-hydrogen": { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-4-neon":     { "rpm": 5,  "tpm": 250000,  "rpd": 100 },
        "gemini-4-argon":    { "rpm": 2,  "tpm": 32000,   "rpd": 50 },
        "gemini-4-carbon":   { "rpm": 2,  "tpm": 32000,   "rpd": 50 }
      }
    }
  }
}`

var (
	profiles           = make(map[string]Profile)
	profilesLock       sync.RWMutex
	appConfig          AppConfig
	geminiMajorRegex   = regexp.MustCompile(`^gemini-(\d+)(?:\.[0-9]+)?`)
	driftDetected      bool
	driftLegacyModels  []string
	driftBaselineMajor int
)

// ExtractGeminiMajorVersion extracts the major generation number from a model identifier
// (e.g., returns 3 for "gemini-3.8-flash", 1 for "gemini-1.5-flash", or 0 if unparseable).
func ExtractGeminiMajorVersion(modelName string) int {
	m := geminiMajorRegex.FindStringSubmatch(strings.ToLower(strings.TrimSpace(modelName)))
	if len(m) >= 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			return v
		}
	}
	return 0
}

// GetDriftStatus returns model drift detection findings.
func GetDriftStatus() (detected bool, legacyModels []string, baselineMajor int) {
	return driftDetected, driftLegacyModels, driftBaselineMajor
}

// LoadAppConfig loads unified settings from embedded JSON defaults and optional ~/.gemtop.json.
func LoadAppConfig(configPath string) (*AppConfig, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse embedded default config: %w", err)
	}

	// Compute baseline major version across embedded default models
	baselineMajor := 0
	for _, prof := range cfg.Profiles {
		for mName := range prof.Models {
			if v := ExtractGeminiMajorVersion(mName); v > baselineMajor {
				baselineMajor = v
			}
		}
	}
	driftBaselineMajor = baselineMajor
	driftDetected = false
	driftLegacyModels = nil

	resolvedPath := ExpandHome(configPath)
	// #nosec G304 -- configPath is explicitly provided by the local CLI operator.
	if data, err := os.ReadFile(resolvedPath); err == nil {
		// Attempt to unmarshal user config over defaults.
		var userCfg AppConfig
		if err := json.Unmarshal(data, &userCfg); err == nil {
			// Drift Detection: inspect all user-configured model names
			var offending []string
			seenOffending := make(map[string]bool)
			for _, prof := range userCfg.Profiles {
				for mName := range prof.Models {
					if v := ExtractGeminiMajorVersion(mName); v > 0 && v < baselineMajor {
						if !seenOffending[mName] {
							seenOffending[mName] = true
							offending = append(offending, mName)
						}
					}
				}
			}
			if len(offending) > 0 {
				driftDetected = true
				driftLegacyModels = offending
			}

			if userCfg.Port > 0 {
				cfg.Port = userCfg.Port
			}
			if userCfg.Target != "" {
				cfg.Target = userCfg.Target
			}
			if userCfg.APIKey != "" {
				cfg.APIKey = userCfg.APIKey
			}
			if userCfg.RefreshIntervalMS > 0 {
				cfg.RefreshIntervalMS = userCfg.RefreshIntervalMS
			}
			if userCfg.DefaultProfile != "" {
				cfg.DefaultProfile = userCfg.DefaultProfile
			}
			if userCfg.DefaultSortBy != "" {
				cfg.DefaultSortBy = userCfg.DefaultSortBy
			}
			if userCfg.TimeoutSeconds > 0 {
				cfg.TimeoutSeconds = userCfg.TimeoutSeconds
			}
			if len(userCfg.AllowedHosts) > 0 {
				cfg.AllowedHosts = append(cfg.AllowedHosts, userCfg.AllowedHosts...)
			}
			if len(userCfg.Profiles) > 0 {
				if cfg.Profiles == nil {
					cfg.Profiles = make(map[string]Profile)
				}
				for pName, pDef := range userCfg.Profiles {
					existing, exists := cfg.Profiles[pName]
					if !exists {
						cfg.Profiles[pName] = pDef
					} else {
						// Merge models
						if existing.Models == nil {
							existing.Models = make(map[string]ModelLimits)
						}
						for mName, mLimit := range pDef.Models {
							existing.Models[mName] = mLimit
						}
						if pDef.Description != "" {
							existing.Description = pDef.Description
						}
						if pDef.APIKey != "" {
							existing.APIKey = pDef.APIKey
						}
						cfg.Profiles[pName] = existing
					}
				}
			}
		}
	}

	appConfig = cfg
	return &cfg, nil
}

// SetCurrentAppConfig updates the global configuration in the config package.
func SetCurrentAppConfig(cfg AppConfig) {
	appConfig = cfg
}

// GetCurrentAppConfig returns the current configuration.
func GetCurrentAppConfig() AppConfig {
	return appConfig
}

// SaveAppConfig serializes config into formatted JSON and writes it atomically to ~/.gemtop.json
// (or targetPath if specified) with secure POSIX permissions 0600.
func SaveAppConfig(config AppConfig, targetPath ...string) error {
	filePath := ExpandHome("~/.gemtop.json")
	if len(targetPath) > 0 && targetPath[0] != "" {
		filePath = ExpandHome(targetPath[0])
	}

	// #nosec G117 -- SaveAppConfig intentionally persists local ~/.gemtop.json with strict 0600 owner-only permissions.
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize app config: %w", err)
	}

	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".gemtop-config-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary config file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set 0600 permissions on temp config: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write config bytes: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temp config to disk: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temp config file: %w", err)
	}

	if err := os.Rename(tmpName, filePath); err != nil {
		return fmt.Errorf("failed to atomically commit config file: %w", err)
	}

	return nil
}

// EnsureSecureConfigPermissions verifies and secures POSIX permissions on ~/.gemtop.json during application shutdown.
// If the file exists and its permissions are wider than 0600 (owner read/write only), it locks down the file to 0600
// and prints a security log.
func EnsureSecureConfigPermissions(targetPath ...string) error {
	filePath := ExpandHome("~/.gemtop.json")
	if len(targetPath) > 0 && targetPath[0] != "" {
		filePath = ExpandHome(targetPath[0])
	}

	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to stat config file: %w", err)
	}

	perm := info.Mode().Perm()
	if perm != 0600 {
		if err := os.Chmod(filePath, 0600); err != nil {
			return fmt.Errorf("failed to lock down config permissions: %w", err)
		}
		fmt.Printf("🔒 Secured %s permissions to 0600 (was %04o)\n", filePath, perm)
	}
	return nil
}

// InitProfiles populates built-in paid and free quota presets from appConfig.
func InitProfiles() {
	profilesLock.Lock()
	defer profilesLock.Unlock()

	for k := range profiles {
		delete(profiles, k)
	}
	for pName, pDef := range appConfig.Profiles {
		profiles[pName] = pDef
	}
}

// LoadCustomProfiles loads custom quota profiles from the specified JSON file.
func LoadCustomProfiles(filePath string) {
	resolved := ExpandHome(filePath)
	// #nosec G304 -- filePath is explicitly provided by the local CLI operator.
	data, err := os.ReadFile(resolved)
	if err != nil {
		return // Custom profiles file is optional.
	}

	var custom map[string]Profile
	if err := json.Unmarshal(data, &custom); err != nil {
		return
	}

	profilesLock.Lock()
	defer profilesLock.Unlock()
	for name, p := range custom {
		profiles[name] = p
	}
}

// ApplyOverride parses and applies ad-hoc model quota overrides.
func ApplyOverride(activeProfile, overrideStr string) {
	if overrideStr == "" {
		return
	}

	// Expected syntax: model:rpm=30,tpm=2000000,rpd=3000
	parts := strings.Split(overrideStr, ":")
	if len(parts) != 2 {
		return
	}
	model := strings.TrimSpace(parts[0])
	rules := strings.Split(parts[1], ",")

	profilesLock.Lock()
	defer profilesLock.Unlock()

	p, exists := profiles[activeProfile]
	if !exists {
		p = Profile{Description: "Custom Active Profile", Models: make(map[string]ModelLimits)}
	}
	limits := p.Models[model]

	for _, rule := range rules {
		kv := strings.Split(strings.TrimSpace(rule), "=")
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil {
			continue
		}
		switch key {
		case "rpm":
			limits.RPM = val
		case "tpm":
			limits.TPM = val
		case "rpd":
			limits.RPD = val
		}
	}

	p.Models[model] = limits
	profiles[activeProfile] = p
}

// GetLimitsForModel returns quota limits for a model within the given profile.
func GetLimitsForModel(profileName, modelName string) ModelLimits {
	profilesLock.RLock()
	defer profilesLock.RUnlock()

	if prof, ok := profiles[profileName]; ok {
		if limits, found := prof.Models[modelName]; found {
			return limits
		}
	}

	// Safe fallback limits if model is unlisted.
	if profileName == "free" {
		return ModelLimits{RPM: 15, TPM: 1000000, RPD: 1500}
	}
	return ModelLimits{RPM: 1000, TPM: 4000000, RPD: 0}
}

// GetProfileDescription returns the human-readable description for a profile.
func GetProfileDescription(profileName string) string {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	if p, ok := profiles[profileName]; ok && p.Description != "" {
		return p.Description
	}
	return profileName
}

// GetProfileAPIKey returns any API key configured specifically for this profile.
func GetProfileAPIKey(profileName string) string {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	if p, ok := profiles[profileName]; ok {
		return p.APIKey
	}
	return ""
}

// GetSortedProfileNames returns alphabetically sorted profile names.
func GetSortedProfileNames() []string {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	var names []string
	for k := range profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// ExpandHome expands leading tilde characters to the user's home directory.
func ExpandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// ResolveStateFilePath returns the isolated session state file path for an instance.
func ResolveStateFilePath(cliStateFile string, port int) string {
	if cliStateFile != "" {
		return ExpandHome(cliStateFile)
	}
	if port > 0 && port != 8080 {
		return ExpandHome(fmt.Sprintf("~/.gemtop-state-%d.json", port))
	}
	return ExpandHome("~/.gemtop-state.json")
}

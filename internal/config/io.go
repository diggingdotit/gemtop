package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gemtop/internal/fsutil"
)

// LoadAppConfig loads unified settings from embedded JSON defaults and optional ~/.gemtop.json.
func LoadAppConfig(configPath string) (*AppConfig, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse embedded default config: %w", err)
	}
	cfg.Profiles = cloneProfilesMap(cfg.Profiles)
	cfg.Pricing = clonePricingMap(cfg.Pricing)

	resolvedPath := ExpandHome(configPath)
	data, readErr := fsutil.ReadBoundedRegularFile(resolvedPath, maxConfigFileBytes)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to read %s: %w", resolvedPath, readErr)
	}
	if readErr == nil {
		var userCfg AppConfig
		if err := json.Unmarshal(data, &userCfg); err != nil {
			return nil, fmt.Errorf("invalid JSON in %s: %w", resolvedPath, err)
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
		if userCfg.WatchAntigravity != nil {
			v := *userCfg.WatchAntigravity
			cfg.WatchAntigravity = &v
		}
		if trimmed := strings.TrimSpace(userCfg.AntigravityWeekStart); trimmed != "" {
			cfg.AntigravityWeekStart = trimmed
		}
		if userCfg.AntigravityUsagePollSeconds != nil {
			v := *userCfg.AntigravityUsagePollSeconds
			cfg.AntigravityUsagePollSeconds = &v
		}
		if len(userCfg.Pricing) > 0 {
			if cfg.Pricing == nil {
				cfg.Pricing = make(map[string]ModelPricing)
			}
			for mName, mPrice := range clonePricingMap(userCfg.Pricing) {
				cfg.Pricing[mName] = mPrice
			}
		}
		if userCfg.UsageLog != "" {
			cfg.UsageLog = userCfg.UsageLog
		}
		if len(userCfg.AllowedHosts) > 0 {
			seenHosts := make(map[string]bool, len(cfg.AllowedHosts))
			for _, h := range cfg.AllowedHosts {
				seenHosts[strings.ToLower(strings.TrimSpace(h))] = true
			}
			for _, h := range userCfg.AllowedHosts {
				key := strings.ToLower(strings.TrimSpace(h))
				if key != "" && !seenHosts[key] {
					seenHosts[key] = true
					cfg.AllowedHosts = append(cfg.AllowedHosts, h)
				}
			}
		}
		if len(userCfg.Profiles) > 0 {
			if cfg.Profiles == nil {
				cfg.Profiles = make(map[string]Profile)
			}
			for pName, pDef := range userCfg.Profiles {
				cleanDef := cloneProfile(pDef)
				existing, exists := cfg.Profiles[pName]
				if !exists {
					cfg.Profiles[pName] = cleanDef
				} else {
					if existing.Models == nil {
						existing.Models = make(map[string]ModelLimits)
					}
					for mName, mLimit := range cleanDef.Models {
						existing.Models[mName] = mLimit
					}
					if cleanDef.Description != "" {
						existing.Description = cleanDef.Description
					}
					if cleanDef.APIKey != "" {
						existing.APIKey = cleanDef.APIKey
					}
					cfg.Profiles[pName] = existing
				}
			}
		}
	}

	profilesLock.Lock()
	appConfig = cloneAppConfig(cfg)
	pricingCatalog = clonePricingMap(cfg.Pricing)
	recomputeDriftLocked(appConfig.Profiles)
	profilesLock.Unlock()

	ret := cloneAppConfig(cfg)
	return &ret, nil
}

// SetCurrentAppConfig updates the global configuration in the config package.
func SetCurrentAppConfig(cfg AppConfig) {
	profilesLock.Lock()
	defer profilesLock.Unlock()
	appConfig = cloneAppConfig(cfg)
	if len(appConfig.Pricing) > 0 {
		pricingCatalog = clonePricingMap(appConfig.Pricing)
	} else {
		pricingCatalog = clonePricingMap(embeddedDefaultPricing)
	}
}

// GetCurrentAppConfig returns a deep copy of the current configuration.
func GetCurrentAppConfig() AppConfig {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	return cloneAppConfig(appConfig)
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

	if err := fsutil.WriteFileAtomic0600(filePath, data); err != nil {
		return fmt.Errorf("failed to persist app config: %w", err)
	}
	return nil
}

// EnsureSecureConfigPermissions verifies and secures POSIX permissions on ~/.gemtop.json during application shutdown.
// If the file exists and its permissions are wider than 0600 (owner read/write only), it locks down the file to 0600
// via an os.OpenRoot-confined descriptor and prints a security log.
func EnsureSecureConfigPermissions(targetPath ...string) error {
	filePath := ExpandHome("~/.gemtop.json")
	if len(targetPath) > 0 && targetPath[0] != "" {
		filePath = ExpandHome(targetPath[0])
	}

	changed, prevPerm, err := fsutil.EnsureFilePermissions0600(filePath)
	if err != nil {
		return fmt.Errorf("failed to secure config permissions: %w", err)
	}
	if changed {
		fmt.Printf("🔒 Secured %s permissions to 0600 (was %04o)\n", filePath, prevPerm)
	}
	return nil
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

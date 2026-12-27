package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"

	"gemtop/internal/fsutil"
)

// Catalog encapsulates runtime application configuration, merged quota profiles,
// USD token pricing, model deprecation baseline, drift diagnostics, and weekly quota anchor.
// All exported methods are safe for concurrent use by multiple goroutines.
type Catalog struct {
	mu                      sync.RWMutex
	appConfig               AppConfig
	profiles                map[string]Profile
	pricing                 map[string]ModelPricing
	embeddedDefaultProfiles map[string]Profile
	embeddedDefaultPricing  map[string]ModelPricing
	embeddedDepBaseline     deprecationBaseline
	driftDetected           bool
	driftLegacyModels       []string
	driftBaselineMajor      int
	weeklyAnchor            WeeklyAnchor
}

// NewDefaultCatalog constructs an isolated Catalog initialized strictly from embedded defaults.
func NewDefaultCatalog() *Catalog {
	var defaultCfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &defaultCfg); err != nil {
		panic(fmt.Sprintf("gemtop: embedded DefaultConfigJSON is invalid: %v", err))
	}
	defaultCfg.Profiles = cloneProfilesMap(defaultCfg.Profiles)
	defaultCfg.Pricing = clonePricingMap(defaultCfg.Pricing)

	embProfiles := cloneProfilesMap(defaultCfg.Profiles)
	embPricing := clonePricingMap(defaultCfg.Pricing)
	baseline := buildDeprecationBaseline(embProfiles)

	c := &Catalog{
		appConfig:               cloneAppConfig(defaultCfg),
		profiles:                cloneProfilesMap(defaultCfg.Profiles),
		pricing:                 clonePricingMap(defaultCfg.Pricing),
		embeddedDefaultProfiles: embProfiles,
		embeddedDefaultPricing:  embPricing,
		embeddedDepBaseline:     baseline,
		driftBaselineMajor:      computeMaxMajor(embProfiles),
	}
	c.recomputeDriftLocked(c.profiles)
	return c
}

// LoadCatalog loads unified settings from embedded JSON defaults overlaid with an optional
// JSON configuration file at configPath (e.g. ~/.gemtop.json).
func LoadCatalog(configPath string) (*Catalog, error) {
	c := NewDefaultCatalog()
	cfg := c.AppConfig()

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
		mergeUserConfig(&cfg, userCfg)
	}

	c.SetAppConfig(cfg)
	if cfg.AntigravityWeekStart != "" {
		if anchor, err := ParseAntigravityWeekStart(cfg.AntigravityWeekStart); err == nil && anchor.Set {
			c.SetWeeklyAnchor(anchor)
		}
	}
	return c, nil
}

func mergeUserConfig(cfg *AppConfig, userCfg AppConfig) {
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
	if userCfg.Spend10mWarnUSD > 0 && !math.IsNaN(userCfg.Spend10mWarnUSD) && !math.IsInf(userCfg.Spend10mWarnUSD, 0) {
		cfg.Spend10mWarnUSD = userCfg.Spend10mWarnUSD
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

// AppConfig returns a deep copy of the catalog's active AppConfig.
func (c *Catalog) AppConfig() AppConfig {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return cloneAppConfig(c.appConfig)
}

// SetAppConfig replaces the catalog's AppConfig and refreshes its active profiles,
// pricing catalog, and drift detection state.
func (c *Catalog) SetAppConfig(cfg AppConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.appConfig = cloneAppConfig(cfg)
	if len(c.appConfig.Profiles) > 0 {
		c.profiles = cloneProfilesMap(c.appConfig.Profiles)
	} else {
		c.profiles = cloneProfilesMap(c.embeddedDefaultProfiles)
	}
	if len(c.appConfig.Pricing) > 0 {
		c.pricing = clonePricingMap(c.appConfig.Pricing)
	} else {
		c.pricing = clonePricingMap(c.embeddedDefaultPricing)
	}
	c.recomputeDriftLocked(c.profiles)
}

// WeeklyAnchor returns the catalog's configured Antigravity weekly reset anchor (if set).
func (c *Catalog) WeeklyAnchor() WeeklyAnchor {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.weeklyAnchor
}

// SetWeeklyAnchor stores a parsed Antigravity weekly reset anchor on the catalog.
func (c *Catalog) SetWeeklyAnchor(a WeeklyAnchor) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.weeklyAnchor = a
}

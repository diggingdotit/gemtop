package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"gemtop/internal/fsutil"
)

func cloneProfile(p Profile) Profile {
	cp := Profile{
		Description: p.Description,
		APIKey:      p.APIKey,
		Models:      make(map[string]ModelLimits, len(p.Models)),
	}
	for k, v := range p.Models {
		norm := NormalizeModelID(k)
		if norm == "" {
			continue
		}
		cp.Models[norm] = v
	}
	return cp
}

func cloneProfilesMap(src map[string]Profile) map[string]Profile {
	dst := make(map[string]Profile, len(src))
	for name, prof := range src {
		dst[name] = cloneProfile(prof)
	}
	return dst
}

func cloneAppConfig(cfg AppConfig) AppConfig {
	cp := cfg
	if cfg.WatchAntigravity != nil {
		v := *cfg.WatchAntigravity
		cp.WatchAntigravity = &v
	}
	if cfg.AntigravityUsagePollSeconds != nil {
		v := *cfg.AntigravityUsagePollSeconds
		cp.AntigravityUsagePollSeconds = &v
	}
	if cfg.AllowedHosts != nil {
		cp.AllowedHosts = append([]string(nil), cfg.AllowedHosts...)
	}
	cp.Pricing = clonePricingMap(cfg.Pricing)
	cp.Profiles = cloneProfilesMap(cfg.Profiles)
	return cp
}

// LoadCustomProfiles loads custom quota profiles from the specified JSON file
// into the catalog and refreshes drift detection state. Missing files are
// treated as optional and return nil.
func (c *Catalog) LoadCustomProfiles(filePath string) error {
	resolved := ExpandHome(filePath)
	data, err := fsutil.ReadBoundedRegularFile(resolved, maxConfigFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // Custom profiles file is optional.
		}
		return fmt.Errorf("custom profiles %s: %w", resolved, err)
	}

	var custom map[string]Profile
	if err := json.Unmarshal(data, &custom); err != nil {
		return fmt.Errorf("invalid JSON in custom profiles %s: %w", resolved, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	for name, p := range custom {
		c.profiles[name] = cloneProfile(p)
	}
	c.recomputeDriftLocked(c.profiles)
	return nil
}

// ApplyOverride parses and applies ad-hoc model quota overrides (e.g., "model:rpm=30,tpm=2000000,rpd=3000"),
// preserving baseline TPM/RPD limits for partial overrides and refreshing drift detection state.
func (c *Catalog) ApplyOverride(activeProfile, overrideStr string) error {
	trimmed := strings.TrimSpace(overrideStr)
	if trimmed == "" {
		return nil
	}

	idx := strings.LastIndex(trimmed, ":")
	if idx <= 0 || idx >= len(trimmed)-1 {
		return fmt.Errorf("malformed override %q: expected model:key=value", overrideStr)
	}
	model := NormalizeModelID(trimmed[:idx])
	if model == "" {
		return fmt.Errorf("malformed override %q: empty model name", overrideStr)
	}
	rules := strings.Split(trimmed[idx+1:], ",")

	c.mu.Lock()
	defer c.mu.Unlock()

	p, exists := c.profiles[activeProfile]
	if !exists {
		p = Profile{Description: "Custom Active Profile", Models: make(map[string]ModelLimits)}
	} else if p.Models == nil {
		p.Models = make(map[string]ModelLimits)
	}

	limits, hasModel := p.Models[model]
	if !hasModel {
		limits = c.resolveLimitsLocked(activeProfile, model)
	}

	applied := false
	for _, rule := range rules {
		kv := strings.Split(strings.TrimSpace(rule), "=")
		if len(kv) != 2 {
			return fmt.Errorf("malformed override rule %q: expected key=value", strings.TrimSpace(rule))
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil || val < 0 {
			return fmt.Errorf("invalid value for %q in override %q: must be a non-negative integer", key, overrideStr)
		}
		switch key {
		case "rpm":
			limits.RPM = val
			applied = true
		case "tpm":
			limits.TPM = val
			applied = true
		case "rpd":
			limits.RPD = val
			applied = true
		default:
			return fmt.Errorf("unknown override key %q: expected rpm, tpm, or rpd", key)
		}
	}
	if !applied {
		return fmt.Errorf("malformed override %q: no quota limits specified", overrideStr)
	}

	p.Models[model] = limits
	c.profiles[activeProfile] = p
	c.recomputeDriftLocked(c.profiles)
	return nil
}

func (c *Catalog) resolveLimitsLocked(profileName, modelName string) ModelLimits {
	normModel := NormalizeModelID(modelName)

	if prof, ok := c.profiles[profileName]; ok {
		// 1 & 2. Exact match or longest <key>-* snapshot prefix match in active profile.
		if limits, found := lookupModelOrPrefix(prof.Models, normModel); found {
			return limits
		}
		// 3. Deprecated model replacement limits in active profile.
		if info, dep := LookupDeprecatedModel(normModel); dep && info.Replacement != "" {
			repNorm := NormalizeModelID(info.Replacement)
			if limits, found := lookupModelOrPrefix(prof.Models, repNorm); found {
				return limits
			}
		}
	}

	// If active profile is built-in tier or missing replacement entry, check embedded tier replacement.
	if info, dep := LookupDeprecatedModel(normModel); dep && info.Replacement != "" {
		repNorm := NormalizeModelID(info.Replacement)
		tierKey := "paid"
		if strings.EqualFold(profileName, "free") {
			tierKey = "free"
		}
		if embProf, ok := c.embeddedDefaultProfiles[tierKey]; ok {
			if limits, found := lookupModelOrPrefix(embProf.Models, repNorm); found {
				return limits
			}
		}
	}

	// 4. Tier baseline fallback for brand-new or custom unlisted models (e.g., Gemini 5+).
	if strings.EqualFold(profileName, "free") {
		return ModelLimits{RPM: 15, TPM: 1000000, RPD: 1500}
	}
	return ModelLimits{RPM: 1000, TPM: 4000000, RPD: 0}
}

// LimitsForModel returns quota limits for a model within the given profile using
// exact match -> longest <key>-* prefix match -> deprecated Replacement limits -> tier fallback.
func (c *Catalog) LimitsForModel(profileName, modelName string) ModelLimits {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.resolveLimitsLocked(profileName, modelName)
}

// ProfileDescription returns the human-readable description for a profile.
func (c *Catalog) ProfileDescription(profileName string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if p, ok := c.profiles[profileName]; ok && p.Description != "" {
		return p.Description
	}
	return profileName
}

// ProfileAPIKey returns any API key configured specifically for this profile,
// falling back to the top-level appConfig.APIKey when no profile-specific key is set.
func (c *Catalog) ProfileAPIKey(profileName string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if p, ok := c.profiles[profileName]; ok && p.APIKey != "" {
		return p.APIKey
	}
	return c.appConfig.APIKey
}

// SortedProfileNames returns alphabetically sorted profile names.
func (c *Catalog) SortedProfileNames() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	names := make([]string, 0, len(c.profiles))
	for k := range c.profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

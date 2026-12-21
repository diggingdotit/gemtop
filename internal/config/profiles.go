package config

import (
	"encoding/json"
	"errors"
	"log"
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

// InitProfiles populates built-in paid, free, and overlaid quota presets from appConfig
// using deep-copied model maps and refreshes drift detection state.
func InitProfiles() {
	profilesLock.Lock()
	defer profilesLock.Unlock()

	source := appConfig.Profiles
	if len(source) == 0 {
		source = embeddedDefaultProfiles
	}
	profiles = cloneProfilesMap(source)
	recomputeDriftLocked(profiles)
}

// LoadCustomProfiles loads custom quota profiles from the specified JSON file
// and refreshes drift detection state.
func LoadCustomProfiles(filePath string) {
	resolved := ExpandHome(filePath)
	data, err := fsutil.ReadBoundedRegularFile(resolved, maxConfigFileBytes)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("Warning: skipping custom profiles file %s: %v", resolved, err)
		}
		return // Custom profiles file is optional.
	}

	var custom map[string]Profile
	if err := json.Unmarshal(data, &custom); err != nil {
		log.Printf("Warning: invalid JSON in custom profiles file %s: %v", resolved, err)
		return
	}

	profilesLock.Lock()
	defer profilesLock.Unlock()
	for name, p := range custom {
		profiles[name] = cloneProfile(p)
	}
	recomputeDriftLocked(profiles)
}

// ApplyOverride parses and applies ad-hoc model quota overrides (e.g., "model:rpm=30,tpm=2000000,rpd=3000"),
// preserving baseline TPM/RPD limits for partial overrides and refreshing drift detection state.
func ApplyOverride(activeProfile, overrideStr string) {
	if strings.TrimSpace(overrideStr) == "" {
		return
	}

	idx := strings.LastIndex(overrideStr, ":")
	if idx <= 0 || idx >= len(overrideStr)-1 {
		return
	}
	model := NormalizeModelID(overrideStr[:idx])
	if model == "" {
		return
	}
	rules := strings.Split(overrideStr[idx+1:], ",")

	profilesLock.Lock()
	defer profilesLock.Unlock()

	p, exists := profiles[activeProfile]
	if !exists {
		p = Profile{Description: "Custom Active Profile", Models: make(map[string]ModelLimits)}
	} else if p.Models == nil {
		p.Models = make(map[string]ModelLimits)
	}

	limits, hasModel := p.Models[model]
	if !hasModel {
		limits = resolveLimitsLocked(activeProfile, model)
	}

	applied := false
	for _, rule := range rules {
		kv := strings.Split(strings.TrimSpace(rule), "=")
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil || val < 0 {
			continue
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
		}
	}
	if !applied {
		return
	}

	p.Models[model] = limits
	profiles[activeProfile] = p
	recomputeDriftLocked(profiles)
}

func resolveLimitsLocked(profileName, modelName string) ModelLimits {
	normModel := NormalizeModelID(modelName)

	if prof, ok := profiles[profileName]; ok {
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
		if embProf, ok := embeddedDefaultProfiles[tierKey]; ok {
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

// GetLimitsForModel returns quota limits for a model within the given profile using
// exact match -> longest <key>-* prefix match -> deprecated Replacement limits -> tier fallback.
func GetLimitsForModel(profileName, modelName string) ModelLimits {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	return resolveLimitsLocked(profileName, modelName)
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

// GetProfileAPIKey returns any API key configured specifically for this profile,
// falling back to the top-level appConfig.APIKey when no profile-specific key is set.
func GetProfileAPIKey(profileName string) string {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	if p, ok := profiles[profileName]; ok && p.APIKey != "" {
		return p.APIKey
	}
	return appConfig.APIKey
}

// GetSortedProfileNames returns alphabetically sorted profile names.
func GetSortedProfileNames() []string {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	names := make([]string, 0, len(profiles))
	for k := range profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

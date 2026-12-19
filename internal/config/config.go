// Package config handles embedded defaults, user configuration file overlays (~/.gemtop.json),
// profile quotas, generation-agnostic model deprecation/drift detection, and secure file permissions.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"
)

// Application version metadata.
const (
	AppVersion       = "0.13.0"
	AppVersionBanner = "v0.13.0-local"
)

// Antigravity CLI polling bounds in seconds.
const (
	DefaultAntigravityUsagePollSeconds = 15
	MinAntigravityUsagePollSeconds     = 5
)

// MaxModelIDLen bounds normalized model identifiers to prevent unbounded map keys and layout abuse.
const MaxModelIDLen = 128

// maxConfigFileBytes bounds config and custom profile JSON file reads to 1 MB to prevent memory exhaustion.
const maxConfigFileBytes = 1 << 20

// External service and documentation URLs.
const (
	URLAIStudioPortal        = "https://aistudio.google.com/app/apikey"
	URLCloudQuotas           = "https://console.cloud.google.com/iam-admin/quotas"
	URLGeminiPricing         = "https://ai.google.dev/pricing"
	URLGeminiModelsDoc       = "https://ai.google.dev/gemini-api/docs/models.md.txt"
	URLGeminiDeprecationsDoc = "https://ai.google.dev/gemini-api/docs/deprecations.md.txt"
)

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// ModelPricing specifies USD token rates per 1 million tokens for a model family.
// OutputPer1M applies to both visible output tokens and hidden thinking tokens.
type ModelPricing struct {
	InputPer1M       float64 `json:"input_per_1m"`
	CachedInputPer1M float64 `json:"cached_input_per_1m"`
	OutputPer1M      float64 `json:"output_per_1m"`
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description,omitempty"`
	APIKey      string                 `json:"api_key,omitempty"`
	Models      map[string]ModelLimits `json:"models"`
}

// AppConfig represents unified configuration for gemtop.
type AppConfig struct {
	Port                        int                     `json:"port,omitempty"`
	Target                      string                  `json:"target,omitempty"`
	APIKey                      string                  `json:"api_key,omitempty"`
	RefreshIntervalMS           int                     `json:"refresh_interval_ms,omitempty"`
	DefaultProfile              string                  `json:"default_profile,omitempty"`
	DefaultSortBy               string                  `json:"default_sort_by,omitempty"`
	TimeoutSeconds              int                     `json:"timeout_seconds,omitempty"`
	WatchAntigravity            *bool                   `json:"watch_antigravity,omitempty"`
	AntigravityWeekStart        string                  `json:"antigravity_week_start,omitempty"`
	AntigravityUsagePollSeconds *int                    `json:"antigravity_usage_poll_seconds,omitempty"`
	UsageLog                    string                  `json:"usage_log,omitempty"`
	AllowedHosts                []string                `json:"allowed_hosts,omitempty"`
	Pricing                     map[string]ModelPricing `json:"pricing,omitempty"`
	Profiles                    map[string]Profile      `json:"profiles,omitempty"`
}

// ShouldWatchAntigravity reports whether passive Antigravity transcript watching is enabled
// (defaults to true unless explicitly set to false in configuration).
func (c AppConfig) ShouldWatchAntigravity() bool {
	if c.WatchAntigravity == nil {
		return true
	}
	return *c.WatchAntigravity
}

// ResolveAntigravityUsagePollInterval resolves the effective `agy usage` polling interval
// from configuration (default 15s, 0 to disable subprocess polling, minimum 5s safety floor).
func (c AppConfig) ResolveAntigravityUsagePollInterval() time.Duration {
	if c.AntigravityUsagePollSeconds == nil {
		return time.Duration(DefaultAntigravityUsagePollSeconds) * time.Second
	}
	secs := *c.AntigravityUsagePollSeconds
	if secs <= 0 {
		return 0
	}
	if secs < MinAntigravityUsagePollSeconds {
		secs = MinAntigravityUsagePollSeconds
	}
	return time.Duration(secs) * time.Second
}

// ResolveAntigravityUsagePollSeconds applies an optional CLI override (>=0) on top of config.
// Negative values defer to config; 0 disables polling; 1..4 clamps to MinAntigravityUsagePollSeconds.
func (c AppConfig) ResolveAntigravityUsagePollSeconds(cliOverride int) time.Duration {
	if cliOverride < 0 {
		return c.ResolveAntigravityUsagePollInterval()
	}
	if cliOverride == 0 {
		return 0
	}
	if cliOverride < MinAntigravityUsagePollSeconds {
		cliOverride = MinAntigravityUsagePollSeconds
	}
	return time.Duration(cliOverride) * time.Second
}

// DeprecatedModelInfo describes an explicitly deprecated or retired model identifier
// and its recommended active replacement (when applicable).
type DeprecatedModelInfo struct {
	Replacement string
	Reason      string
	MatchPrefix bool
}

// KnownDeprecatedModels maps explicitly retired or deprecated model IDs (including same-major
// models and unversioned codename aliases) to their recommended active replacements.
var KnownDeprecatedModels = map[string]DeprecatedModelInfo{
	"gemini-4-argon":     {Replacement: "gemini-4-carbon", Reason: "deprecated Gemini 4 model", MatchPrefix: true},
	"gemini-pro":         {Replacement: "gemini-4-carbon", Reason: "retired Gemini 1.0 Pro alias", MatchPrefix: false},
	"gemini-pro-vision":  {Replacement: "gemini-4-neon", Reason: "retired Gemini 1.0 Pro Vision alias", MatchPrefix: true},
	"gemini-ultra":       {Replacement: "gemini-4-carbon", Reason: "retired Gemini 1.0 Ultra alias", MatchPrefix: false},
	"text-embedding-004": {Replacement: "gemini-embedding-001", Reason: "deprecated text embedding model", MatchPrefix: true},
	"embedding-001":      {Replacement: "gemini-embedding-001", Reason: "retired legacy embedding model", MatchPrefix: false},
	"aqa":                {Replacement: "gemini-4-hydrogen", Reason: "retired AQA model", MatchPrefix: false},
	"chat-bison":         {Replacement: "gemini-4-hydrogen", Reason: "retired PaLM 2 chat model", MatchPrefix: true},
	"text-bison":         {Replacement: "gemini-4-hydrogen", Reason: "retired PaLM 2 text model", MatchPrefix: true},
	"codechat-bison":     {Replacement: "gemini-4-carbon", Reason: "retired Codey chat model", MatchPrefix: true},
	"code-bison":         {Replacement: "gemini-4-carbon", Reason: "retired Codey completion model", MatchPrefix: true},
}

// DefaultConfigJSON contains the embedded default configuration with active Gemini 4 models
// (Hydrogen, Neon, Carbon). Exact project-level rate limits vary by Google AI Studio
// billing tier and can be customized via ~/.gemtop.json or -override.
const DefaultConfigJSON = `{
  "port": 8080,
  "target": "https://generativelanguage.googleapis.com",
  "refresh_interval_ms": 1000,
  "default_profile": "paid",
  "default_sort_by": "tokens",
  "timeout_seconds": 60,
  "antigravity_usage_poll_seconds": 15,
  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],
  "pricing": {
    "gemini-4-hydrogen": { "input_per_1m": 1.50, "cached_input_per_1m": 0.075, "output_per_1m": 7.50 },
    "gemini-4-neon":     { "input_per_1m": 3.00, "cached_input_per_1m": 0.15,  "output_per_1m": 15.00 },
    "gemini-4-carbon":   { "input_per_1m": 4.00, "cached_input_per_1m": 0.20,  "output_per_1m": 20.00 }
  },
  "profiles": {
    "paid": {
      "description": "Google Gemini Paid Tier (Default)",
      "models": {
        "gemini-4-hydrogen": { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-4-neon":     { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-4-carbon":   { "rpm": 360,  "tpm": 2000000, "rpd": 0 }
      }
    },
    "free": {
      "description": "Google Gemini Free Tier",
      "models": {
        "gemini-4-hydrogen": { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-4-neon":     { "rpm": 5,  "tpm": 250000,  "rpd": 100 },
        "gemini-4-carbon":   { "rpm": 2,  "tpm": 32000,   "rpd": 50 }
      }
    }
  }
}`

var (
	profilesLock            sync.RWMutex
	profiles                = make(map[string]Profile)
	pricingCatalog          = make(map[string]ModelPricing)
	appConfig               AppConfig
	driftDetected           bool
	driftLegacyModels       []string
	driftBaselineMajor      int
	embeddedDefaultProfiles map[string]Profile
	embeddedDefaultPricing  map[string]ModelPricing
	embeddedDepBaseline     deprecationBaseline

	geminiVersionRegex = regexp.MustCompile(`^gemini-(\d+)(?:\.(\d+))?(?:\.\d+)*(?:$|[-_])`)
)

type deprecationBaseline struct {
	activeExact     map[string]bool
	minMajor        int
	minMinor        int
	hasBaseline     bool
	minMinorByMajor map[int]int
}

func buildDeprecationBaseline(activeDefaults map[string]Profile) deprecationBaseline {
	b := deprecationBaseline{
		activeExact:     make(map[string]bool),
		minMinorByMajor: make(map[int]int),
	}
	for _, prof := range activeDefaults {
		for mName := range prof.Models {
			mNorm := NormalizeModelID(mName)
			if mNorm == "" {
				continue
			}
			b.activeExact[mNorm] = true
			maj, min, ok := ParseGeminiVersion(mNorm)
			if !ok {
				continue
			}
			if !b.hasBaseline || maj < b.minMajor || (maj == b.minMajor && min < b.minMinor) {
				b.minMajor = maj
				b.minMinor = min
				b.hasBaseline = true
			}
			if curMin, exists := b.minMinorByMajor[maj]; !exists || min < curMin {
				b.minMinorByMajor[maj] = min
			}
		}
	}
	return b
}

func init() {
	var defaultCfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &defaultCfg); err == nil {
		embeddedDefaultProfiles = cloneProfilesMap(defaultCfg.Profiles)
		embeddedDefaultPricing = clonePricingMap(defaultCfg.Pricing)
		embeddedDepBaseline = buildDeprecationBaseline(embeddedDefaultProfiles)
		appConfig = cloneAppConfig(defaultCfg)
		profiles = cloneProfilesMap(defaultCfg.Profiles)
		pricingCatalog = clonePricingMap(defaultCfg.Pricing)
		driftBaselineMajor = computeMaxMajor(embeddedDefaultProfiles)
	}
}

// NormalizeModelID canonicalizes a model identifier by trimming whitespace, lowercasing,
// stripping optional API resource prefixes ("models/", "tunedModels/") and ":action" suffixes,
// and capping length to MaxModelIDLen.
func NormalizeModelID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "/")
	if strings.HasPrefix(s, "v1beta/") {
		s = strings.TrimPrefix(s, "v1beta/")
	} else if strings.HasPrefix(s, "v1/") {
		s = strings.TrimPrefix(s, "v1/")
	}
	if strings.HasPrefix(s, "models/") {
		s = strings.TrimPrefix(s, "models/")
	} else if strings.HasPrefix(s, "tunedmodels/") {
		s = strings.TrimPrefix(s, "tunedmodels/")
	}
	if idx := strings.IndexByte(s, ':'); idx != -1 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > MaxModelIDLen {
		s = s[:MaxModelIDLen]
	}
	return s
}

// IsValidModelID reports whether id is a canonical, non-empty model identifier
// starting with an ASCII letter or digit and containing only [a-z0-9.-_] within MaxModelIDLen.
func IsValidModelID(id string) bool {
	if len(id) == 0 || len(id) > MaxModelIDLen {
		return false
	}
	first := id[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		valid := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
		if !valid {
			return false
		}
	}
	return true
}

// ParseGeminiVersion extracts the (major, minor) generation numbers from a Gemini model ID
// (e.g., (4, 0, true) for "gemini-4-neon", (3, 8, true) for "gemini-3.8-flash",
// (5, 2, true) for "gemini-5.2-pro"). It returns ok=false for non-numeric codenames
// (e.g., "gemini-pro") or other model families (e.g., "text-embedding-004").
func ParseGeminiVersion(modelName string) (major, minor int, ok bool) {
	norm := NormalizeModelID(modelName)
	m := geminiVersionRegex.FindStringSubmatch(norm)
	if len(m) < 2 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(m[1])
	if err != nil || maj <= 0 {
		return 0, 0, false
	}
	min := 0
	if len(m) >= 3 && m[2] != "" {
		parsedMin, errMin := strconv.Atoi(m[2])
		if errMin != nil || parsedMin < 0 {
			return 0, 0, false
		}
		min = parsedMin
	}
	return maj, min, true
}

// ExtractGeminiMajorVersion extracts the major generation number from a model identifier
// (e.g., returns 4 for "gemini-4-neon", 3 for "gemini-3.8-flash", or 0 if unparseable).
func ExtractGeminiMajorVersion(modelName string) int {
	major, _, ok := ParseGeminiVersion(modelName)
	if !ok {
		return 0
	}
	return major
}

// LookupDeprecatedModel checks whether modelName matches KnownDeprecatedModels (exact or snapshot prefix).
func LookupDeprecatedModel(modelName string) (DeprecatedModelInfo, bool) {
	norm := NormalizeModelID(modelName)
	if norm == "" || norm == "system-or-meta" {
		return DeprecatedModelInfo{}, false
	}
	if info, ok := KnownDeprecatedModels[norm]; ok {
		return info, true
	}
	var bestKey string
	var bestInfo DeprecatedModelInfo
	for key, info := range KnownDeprecatedModels {
		if !info.MatchPrefix {
			continue
		}
		if strings.HasPrefix(norm, key+"-") || strings.HasPrefix(norm, key+"_") {
			if len(key) > len(bestKey) || (len(key) == len(bestKey) && key < bestKey) {
				bestKey = key
				bestInfo = info
			}
		}
	}
	if bestKey != "" {
		return bestInfo, true
	}
	return DeprecatedModelInfo{}, false
}

func evaluateDeprecationWithBaseline(modelName string, b deprecationBaseline) (deprecated bool, replacement string) {
	norm := NormalizeModelID(modelName)
	if norm == "" || norm == "system-or-meta" {
		return false, ""
	}
	if info, ok := LookupDeprecatedModel(norm); ok {
		return true, info.Replacement
	}
	if b.activeExact[norm] {
		return false, ""
	}
	maj, min, ok := ParseGeminiVersion(norm)
	if !ok || !b.hasBaseline {
		return false, ""
	}
	if maj < b.minMajor || (maj == b.minMajor && min < b.minMinor) {
		return true, ""
	}
	if reqMin, exists := b.minMinorByMajor[maj]; exists && min < reqMin {
		return true, ""
	}
	return false, ""
}

// EvaluateModelDeprecation evaluates whether modelName is deprecated or legacy relative to
// the provided active default profiles and KnownDeprecatedModels. It supports multi-generation
// active defaults, intra-major minor rollovers, future major versions (e.g., Gemini 5+), and
// unversioned/codename models.
func EvaluateModelDeprecation(modelName string, activeDefaults map[string]Profile) (deprecated bool, replacement string) {
	return evaluateDeprecationWithBaseline(modelName, buildDeprecationBaseline(activeDefaults))
}

// ModelDeprecationInfo reports whether modelName is deprecated or legacy against gemtop's
// embedded active baseline and returns any recommended replacement model ID.
func ModelDeprecationInfo(modelName string) (deprecated bool, replacement string) {
	return evaluateDeprecationWithBaseline(modelName, embeddedDepBaseline)
}

// IsModelDeprecated reports whether modelName is deprecated or legacy against gemtop's
// embedded active baseline.
func IsModelDeprecated(modelName string) bool {
	dep, _ := ModelDeprecationInfo(modelName)
	return dep
}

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

func clonePricingMap(src map[string]ModelPricing) map[string]ModelPricing {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]ModelPricing, len(src))
	for k, v := range src {
		norm := NormalizeModelID(k)
		if norm == "" {
			continue
		}
		if v.InputPer1M < 0 {
			v.InputPer1M = 0
		}
		if v.CachedInputPer1M < 0 {
			v.CachedInputPer1M = 0
		}
		if v.OutputPer1M < 0 {
			v.OutputPer1M = 0
		}
		dst[norm] = v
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

func computeMaxMajor(profs map[string]Profile) int {
	maxMaj := 0
	for _, prof := range profs {
		for mName := range prof.Models {
			if v := ExtractGeminiMajorVersion(mName); v > maxMaj {
				maxMaj = v
			}
		}
	}
	return maxMaj
}

func recomputeDriftLocked(profs map[string]Profile) {
	driftBaselineMajor = computeMaxMajor(embeddedDefaultProfiles)
	seen := make(map[string]bool)
	var offending []string
	for _, prof := range profs {
		for mName := range prof.Models {
			norm := NormalizeModelID(mName)
			if norm == "" || seen[norm] {
				continue
			}
			if dep, _ := evaluateDeprecationWithBaseline(norm, embeddedDepBaseline); dep {
				seen[norm] = true
				offending = append(offending, norm)
			}
		}
	}
	sort.Strings(offending)
	driftDetected = len(offending) > 0
	driftLegacyModels = offending
}

// GetDriftStatus returns thread-safe, deterministically sorted model drift/deprecation findings.
func GetDriftStatus() (detected bool, legacyModels []string, baselineMajor int) {
	profilesLock.RLock()
	defer profilesLock.RUnlock()
	var cp []string
	if len(driftLegacyModels) > 0 {
		cp = append([]string(nil), driftLegacyModels...)
	}
	return driftDetected, cp, driftBaselineMajor
}

func readBoundedConfigFile(resolvedPath string) ([]byte, error) {
	if resolvedPath == "" {
		return nil, os.ErrNotExist
	}
	clean := filepath.Clean(resolvedPath)
	info, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("path %s is not a regular file", clean)
	}
	f, err := os.DirFS(filepath.Dir(clean)).Open(filepath.Base(clean))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxConfigFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxConfigFileBytes {
		return nil, fmt.Errorf("file %s exceeds %d byte limit", clean, maxConfigFileBytes)
	}
	return data, nil
}

// LoadAppConfig loads unified settings from embedded JSON defaults and optional ~/.gemtop.json.
func LoadAppConfig(configPath string) (*AppConfig, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse embedded default config: %w", err)
	}
	cfg.Profiles = cloneProfilesMap(cfg.Profiles)
	cfg.Pricing = clonePricingMap(cfg.Pricing)

	resolvedPath := ExpandHome(configPath)
	data, readErr := readBoundedConfigFile(resolvedPath)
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
	data, err := readBoundedConfigFile(resolved)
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

func lookupProfileModelOrPrefix(models map[string]ModelLimits, normModel string) (ModelLimits, bool) {
	if len(models) == 0 || normModel == "" {
		return ModelLimits{}, false
	}
	if limits, found := models[normModel]; found {
		return limits, true
	}
	var bestKey string
	var bestLimits ModelLimits
	for key, lim := range models {
		normKey := NormalizeModelID(key)
		if normKey == "" {
			continue
		}
		if normKey == normModel {
			return lim, true
		}
		if strings.HasPrefix(normModel, normKey+"-") {
			if len(normKey) > len(bestKey) || (len(normKey) == len(bestKey) && normKey < bestKey) {
				bestKey = normKey
				bestLimits = lim
			}
		}
	}
	if bestKey != "" {
		return bestLimits, true
	}
	return ModelLimits{}, false
}

func resolveLimitsLocked(profileName, modelName string) ModelLimits {
	normModel := NormalizeModelID(modelName)

	if prof, ok := profiles[profileName]; ok {
		// 1 & 2. Exact match or longest <key>-* snapshot prefix match in active profile.
		if limits, found := lookupProfileModelOrPrefix(prof.Models, normModel); found {
			return limits
		}
		// 3. Deprecated model replacement limits in active profile.
		if info, dep := LookupDeprecatedModel(normModel); dep && info.Replacement != "" {
			repNorm := NormalizeModelID(info.Replacement)
			if limits, found := lookupProfileModelOrPrefix(prof.Models, repNorm); found {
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
			if limits, found := lookupProfileModelOrPrefix(embProf.Models, repNorm); found {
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

func lookupPricingOrPrefix(catalog map[string]ModelPricing, normModel string) (ModelPricing, bool) {
	if len(catalog) == 0 || normModel == "" {
		return ModelPricing{}, false
	}
	if price, ok := catalog[normModel]; ok {
		return price, true
	}
	var bestKey string
	var bestPrice ModelPricing
	for key, p := range catalog {
		normKey := NormalizeModelID(key)
		if normKey == "" {
			continue
		}
		if normKey == normModel {
			return p, true
		}
		if strings.HasPrefix(normModel, normKey+"-") {
			if len(normKey) > len(bestKey) || (len(normKey) == len(bestKey) && normKey < bestKey) {
				bestKey = normKey
				bestPrice = p
			}
		}
	}
	if bestKey != "" {
		return bestPrice, true
	}
	return ModelPricing{}, false
}

// GetPricingForModel resolves USD per-1M token pricing for a model using exact match,
// longest <key>-* prefix match, deprecated replacement fallback, or Neon baseline rates.
func GetPricingForModel(modelName string) ModelPricing {
	normModel := NormalizeModelID(modelName)

	profilesLock.RLock()
	defer profilesLock.RUnlock()

	if p, ok := lookupPricingOrPrefix(pricingCatalog, normModel); ok {
		return p
	}
	if p, ok := lookupPricingOrPrefix(embeddedDefaultPricing, normModel); ok {
		return p
	}
	if info, dep := LookupDeprecatedModel(normModel); dep && info.Replacement != "" {
		repNorm := NormalizeModelID(info.Replacement)
		if p, ok := lookupPricingOrPrefix(pricingCatalog, repNorm); ok {
			return p
		}
		if p, ok := lookupPricingOrPrefix(embeddedDefaultPricing, repNorm); ok {
			return p
		}
	}
	if p, ok := lookupPricingOrPrefix(embeddedDefaultPricing, "gemini-4-neon"); ok {
		return p
	}
	return ModelPricing{InputPer1M: 3.00, CachedInputPer1M: 0.15, OutputPer1M: 15.00}
}

// EstimateTokenCostUSD computes USD spend and savings for a single token payload.
// On the free profile, spendUSD is $0.00 and savedUSD reflects the full API list value saved.
// On paid/custom profiles, savedUSD tracks prompt-cache savings relative to uncached input pricing.
func EstimateTokenCostUSD(profileName, modelName string, uncachedPrompt, cachedPrompt, outputIncludingThoughts int) (spendUSD, savedUSD float64) {
	if uncachedPrompt < 0 {
		uncachedPrompt = 0
	}
	if cachedPrompt < 0 {
		cachedPrompt = 0
	}
	if outputIncludingThoughts < 0 {
		outputIncludingThoughts = 0
	}
	rate := GetPricingForModel(modelName)
	uncachedUSD := (float64(uncachedPrompt) / 1_000_000.0) * rate.InputPer1M
	cachedUSD := (float64(cachedPrompt) / 1_000_000.0) * rate.CachedInputPer1M
	outputUSD := (float64(outputIncludingThoughts) / 1_000_000.0) * rate.OutputPer1M
	fullUncachedListUSD := (float64(uncachedPrompt+cachedPrompt) / 1_000_000.0) * rate.InputPer1M

	if strings.EqualFold(strings.TrimSpace(profileName), "free") {
		return 0, fullUncachedListUSD + outputUSD
	}
	cacheSaved := math.Max(0, ((float64(cachedPrompt)/1_000_000.0)*rate.InputPer1M)-cachedUSD)
	return uncachedUSD + cachedUSD + outputUSD, cacheSaved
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

// WeeklyAnchor represents a timezone-aware weekly reset boundary for Antigravity quotas.
type WeeklyAnchor struct {
	Weekday  time.Weekday
	Hour     int
	Minute   int
	Location *time.Location
	Raw      string
	Set      bool
}

var weekdayAliases = map[string]time.Weekday{
	"sun":       time.Sunday,
	"sunday":    time.Sunday,
	"mon":       time.Monday,
	"monday":    time.Monday,
	"tue":       time.Tuesday,
	"tues":      time.Tuesday,
	"tuesday":   time.Tuesday,
	"wed":       time.Wednesday,
	"wednesday": time.Wednesday,
	"thu":       time.Thursday,
	"thur":      time.Thursday,
	"thurs":     time.Thursday,
	"thursday":  time.Thursday,
	"fri":       time.Friday,
	"friday":    time.Friday,
	"sat":       time.Saturday,
	"saturday":  time.Saturday,
}

// ParseAntigravityWeekStart parses "Day HH:MM [TZ]" (e.g. "Thu 14:00 UTC",
// "Thu 14:00 Europe/London", or bare "Thu 14:00" interpreted in time.Local).
// An empty or whitespace-only spec returns an unset WeeklyAnchor and nil error.
func ParseAntigravityWeekStart(spec string) (WeeklyAnchor, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return WeeklyAnchor{}, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || len(fields) > 3 {
		return WeeklyAnchor{}, fmt.Errorf("invalid antigravity_week_start %q: expected \"Day HH:MM [TZ]\"", trimmed)
	}

	wd, ok := weekdayAliases[strings.ToLower(fields[0])]
	if !ok {
		return WeeklyAnchor{}, fmt.Errorf("invalid weekday %q in antigravity_week_start", fields[0])
	}

	hm := strings.Split(fields[1], ":")
	if len(hm) != 2 || len(hm[1]) != 2 || len(hm[0]) == 0 || len(hm[0]) > 2 {
		return WeeklyAnchor{}, fmt.Errorf("invalid time %q in antigravity_week_start: expected HH:MM", fields[1])
	}
	hour, err := strconv.Atoi(hm[0])
	if err != nil || hour < 0 || hour > 23 {
		return WeeklyAnchor{}, fmt.Errorf("invalid hour %q in antigravity_week_start", hm[0])
	}
	minute, err := strconv.Atoi(hm[1])
	if err != nil || minute < 0 || minute > 59 {
		return WeeklyAnchor{}, fmt.Errorf("invalid minute %q in antigravity_week_start", hm[1])
	}

	loc := time.Local
	if len(fields) == 3 {
		loaded, err := time.LoadLocation(fields[2])
		if err != nil {
			return WeeklyAnchor{}, fmt.Errorf("invalid timezone %q in antigravity_week_start: %w", fields[2], err)
		}
		loc = loaded
	}

	return WeeklyAnchor{
		Weekday:  wd,
		Hour:     hour,
		Minute:   minute,
		Location: loc,
		Raw:      trimmed,
		Set:      true,
	}, nil
}

// WindowBounds returns the UTC [start, nextReset) boundaries of the weekly cycle
// containing now. Returns ok=false when the anchor is unset.
func (a WeeklyAnchor) WindowBounds(now time.Time) (start, nextReset time.Time, ok bool) {
	if !a.Set || a.Location == nil {
		return time.Time{}, time.Time{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowLoc := now.In(a.Location)
	daysBack := (int(nowLoc.Weekday()) - int(a.Weekday) + 7) % 7
	candidate := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day()-daysBack, a.Hour, a.Minute, 0, 0, a.Location)
	if candidate.After(nowLoc) {
		candidate = time.Date(candidate.Year(), candidate.Month(), candidate.Day()-7, a.Hour, a.Minute, 0, 0, a.Location)
	}
	nextLoc := time.Date(candidate.Year(), candidate.Month(), candidate.Day()+7, a.Hour, a.Minute, 0, 0, a.Location)
	return candidate.UTC(), nextLoc.UTC(), true
}

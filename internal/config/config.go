// Package config handles embedded defaults, user configuration file overlays (~/.gemtop.json),
// profile quotas, generation-agnostic model deprecation/drift detection, and secure file permissions.
package config

import (
	"encoding/json"
	"regexp"
	"sync"
	"time"
	_ "time/tzdata"
)

// Application version metadata.
const (
	AppVersion       = "0.13.1"
	AppVersionBanner = "v0.13.1-local"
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

// Canonical telemetry, model, and dashboard sort-order constants.
const (
	ModelIDSystemOrMeta = "system-or-meta"

	SourceProxy       = "proxy"
	SourceAntigravity = "antigravity"

	SortByTokens   = "tokens"
	SortByRequests = "requests"
	SortByCost     = "cost"
)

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

// Package config handles embedded defaults, user configuration file overlays (~/.gemtop.json),
// profile quotas, generation-agnostic model deprecation/drift detection, and secure file permissions.
package config

import (
	"regexp"
	"time"
	// Embed IANA timezone database so America/Los_Angeles works on minimal containers.
	_ "time/tzdata"
)

// Application version metadata.
const (
	AppVersion       = "1.20261230.1"
	AppVersionBanner = "v1.20261230.1-local"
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
	URLGeminiPricing         = "https://aistudio.google.com/docs/pricing"
	URLGeminiModelsDoc       = "https://ai.google.dev/gemini-api/docs/models.md.txt"
	URLGeminiDeprecationsDoc = "https://ai.google.dev/gemini-api/docs/deprecations.md.txt"
	URLGeminiPricingDoc      = "https://ai.google.dev/gemini-api/docs/pricing.md.txt"
	URLGeminiRateLimitsDoc   = "https://aistudio.google.com/docs/rate-limits.md"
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

// AntigravityWarnThresholds configures used-percentage warning thresholds (1..100; 0 disables)
// for Antigravity 5-hour and weekly quota pools.
type AntigravityWarnThresholds struct {
	Gemini5hUsedPct int `json:"gemini_5h_used_pct,omitempty"`
	Claude5hUsedPct int `json:"claude_5h_used_pct,omitempty"`
	WeeklyUsedPct   int `json:"weekly_used_pct,omitempty"`
}

// Normalize clamps each threshold to [0, 100] (0 disables that warning).
func (t AntigravityWarnThresholds) Normalize() AntigravityWarnThresholds {
	return AntigravityWarnThresholds{
		Gemini5hUsedPct: clampPct(t.Gemini5hUsedPct),
		Claude5hUsedPct: clampPct(t.Claude5hUsedPct),
		WeeklyUsedPct:   clampPct(t.WeeklyUsedPct),
	}
}

// CritThreshold returns the automatic critical escalation threshold (>= 90% used,
// or >= 95% used when warnPct >= 90).
func CritThreshold(warnPct int) int {
	if warnPct >= 90 {
		return 95
	}
	return 90
}

func clampPct(v int) int {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// AppConfig represents unified configuration for gemtop.
type AppConfig struct {
	Port                        int                       `json:"port,omitempty"`
	Target                      string                    `json:"target,omitempty"`
	APIKey                      string                    `json:"api_key,omitempty"`
	RefreshIntervalMS           int                       `json:"refresh_interval_ms,omitempty"`
	DefaultProfile              string                    `json:"default_profile,omitempty"`
	DefaultSortBy               string                    `json:"default_sort_by,omitempty"`
	TimeoutSeconds              int                       `json:"timeout_seconds,omitempty"`
	WatchAntigravity            *bool                     `json:"watch_antigravity,omitempty"`
	AntigravityWeekStart        string                    `json:"antigravity_week_start,omitempty"`
	AntigravityUsagePollSeconds *int                      `json:"antigravity_usage_poll_seconds,omitempty"`
	AntigravityWarnThresholds   AntigravityWarnThresholds `json:"antigravity_warn_thresholds,omitempty"`
	UsageLog                    string                    `json:"usage_log,omitempty"`
	Spend10mWarnUSD             float64                   `json:"spend_10m_warn_usd,omitempty"`
	AllowedHosts                []string                  `json:"allowed_hosts,omitempty"`
	Pricing                     map[string]ModelPricing   `json:"pricing,omitempty"`
	Profiles                    map[string]Profile        `json:"profiles,omitempty"`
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

// DefaultConfigJSON contains the embedded default configuration with active Gemini 4,
// Gemini Helium, and active Gemini 3.x / 2.5 Flash-Lite models. Paid-only models
// (gemini-4-carbon, gemini-4-neon) are omitted from the free profile. Note that
// gemini-3.8-flash and gemini-3.6-flash reflect promotional pricing ($0.75 / $0.075 / $3.75)
// through Dec 31, 2026 (transitioning to $1.50 / $0.15 / $7.50 on Jan 1, 2027).
// Exact project-level rate limits vary by Google AI Studio billing tier and can be
// customized via ~/.gemtop.json or -override.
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
    "gemini-4-carbon":        { "input_per_1m": 4.00, "cached_input_per_1m": 0.20,  "output_per_1m": 20.00 },
    "gemini-4-neon":          { "input_per_1m": 3.00, "cached_input_per_1m": 0.15,  "output_per_1m": 15.00 },
    "gemini-helium":          { "input_per_1m": 1.50, "cached_input_per_1m": 0.075, "output_per_1m": 7.50 },
    "gemini-4-hydrogen":      { "input_per_1m": 1.50, "cached_input_per_1m": 0.075, "output_per_1m": 7.50 },
    "gemini-3.8-flash":       { "input_per_1m": 0.75, "cached_input_per_1m": 0.075, "output_per_1m": 3.75 },
    "gemini-3.6-flash":       { "input_per_1m": 0.75, "cached_input_per_1m": 0.075, "output_per_1m": 3.75 },
    "gemini-3.5-flash-lite":  { "input_per_1m": 0.30, "cached_input_per_1m": 0.03,  "output_per_1m": 2.50 },
    "gemini-3.1-pro-preview": { "input_per_1m": 2.00, "cached_input_per_1m": 0.20,  "output_per_1m": 12.00 },
    "gemini-3.1-flash-lite":  { "input_per_1m": 0.25, "cached_input_per_1m": 0.025, "output_per_1m": 1.50 },
    "gemini-3-flash-preview": { "input_per_1m": 0.50, "cached_input_per_1m": 0.05,  "output_per_1m": 3.00 },
    "gemini-2.5-flash-lite":  { "input_per_1m": 0.10, "cached_input_per_1m": 0.01,  "output_per_1m": 0.40 }
  },
  "profiles": {
    "paid": {
      "description": "Google Gemini Paid Tier (Default)",
      "models": {
        "gemini-4-carbon":       { "rpm": 360,  "tpm": 2000000, "rpd": 0 },
        "gemini-4-neon":         { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-helium":         { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-4-hydrogen":     { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-3.8-flash":      { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-3.6-flash":      { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-3.5-flash-lite": { "rpm": 2000, "tpm": 4000000, "rpd": 0 },
        "gemini-2.5-flash-lite": { "rpm": 2000, "tpm": 4000000, "rpd": 0 }
      }
    },
    "free": {
      "description": "Google Gemini Free Tier",
      "models": {
        "gemini-helium":         { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-4-hydrogen":     { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-3.8-flash":      { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-3.6-flash":      { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-3.5-flash-lite": { "rpm": 30, "tpm": 1000000, "rpd": 1500 },
        "gemini-2.5-flash-lite": { "rpm": 30, "tpm": 1000000, "rpd": 1500 }
      }
    }
  }
}`

var geminiVersionRegex = regexp.MustCompile(`^gemini-(\d+)(?:\.(\d+))?(?:\.\d+)*(?:$|[-_])`)

var pacificLocation = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PST", -8*3600)
	}
	return loc
}()

// PacificLocation returns the America/Los_Angeles IANA time zone used for
// Gemini API daily RPD midnight rollovers, falling back to fixed PST (-08:00).
func PacificLocation() *time.Location {
	return pacificLocation
}

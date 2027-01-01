// Package stats implements the in-memory capacity metric engine, sliding rate windows (RPM/TPM),
// 5-minute activity churn calculation, and atomic disk persistence with APFS/ext4 fsync durability.
package stats

import (
	"sort"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/terminal"
)

const (
	// maxTrackedModels bounds in-memory and restored model map cardinality.
	maxTrackedModels = 64
	// maxDiskStateBytes bounds state file reads to 1 MB to prevent memory exhaustion.
	maxDiskStateBytes = 1 << 20
	// maxClientErrorRunes caps sanitized diagnostic error strings stored in GatewayState.
	maxClientErrorRunes = 80
	// maxAntigravityBuckets bounds persisted 7-day hourly buckets in memory and on disk.
	maxAntigravityBuckets = 2048
)

// HourlyBucket stores strictly numeric, sanitized per-hour Antigravity telemetry
// used to compute rolling 5-hour and 7-day usage windows across restarts.
type HourlyBucket struct {
	HourUnix int64  `json:"hour_unix"`
	Model    string `json:"model"`
	Turns    int    `json:"turns"`
	Tokens   int    `json:"tokens"`
	Prompt   int    `json:"prompt"`
	Output   int    `json:"output"`
	Thoughts int    `json:"thoughts,omitempty"`
	Cached   int    `json:"cached"`
}

type hourlyKey struct {
	hourUnix int64
	model    string
}

// AntigravityPoolLimit represents an official remaining quota percentage and reset timestamp
// reported by `agy usage --output-format json`.
type AntigravityPoolLimit struct {
	RemainingPercent int       `json:"remaining_percentage"`
	ResetTime        time.Time `json:"reset_time,omitempty"`
	Omitted          bool      `json:"omitted,omitempty"`
}

// AntigravityQuotaGroup captures 5-hour and weekly quota pool headroom for an official
// `agy /usage` model group (e.g., "Gemini Models" or "Claude and GPT models").
type AntigravityQuotaGroup struct {
	GroupName string               `json:"group_name"`
	FiveHour  AntigravityPoolLimit `json:"five_hour_limit"`
	Weekly    AntigravityPoolLimit `json:"weekly_limit"`
}

// AntigravityQuotaSnapshot stores the latest official `agy /usage` quota state or
// explicit fallback metadata when CLI polling is unavailable or disabled.
type AntigravityQuotaSnapshot struct {
	Available bool                    `json:"available"`
	Source    string                  `json:"source,omitempty"`
	Reason    string                  `json:"reason,omitempty"`
	UpdatedAt time.Time               `json:"updated_at,omitempty"`
	Groups    []AntigravityQuotaGroup `json:"groups,omitempty"`
}

// AntigravityAlert represents an active threshold warning or critical escalation
// for an Antigravity quota pool window.
type AntigravityAlert struct {
	Pool        string    `json:"pool"`
	GroupName   string    `json:"group_name"`
	Window      string    `json:"window"`
	Severity    string    `json:"severity"`
	UsedPercent int       `json:"used_percent"`
	Threshold   int       `json:"threshold"`
	ResetTime   time.Time `json:"reset_time,omitempty"`
}

// AntigravityAlertRecord persists edge-triggered alert state per (pool, window, reset_time)
// in ~/.gemtop-state.json so alerts fire once per reset window across restarts.
type AntigravityAlertRecord struct {
	Pool      string    `json:"pool"`
	Window    string    `json:"window"`
	Severity  string    `json:"severity"`
	ResetTime time.Time `json:"reset_time,omitempty"`
	AlertedAt time.Time `json:"alerted_at"`
}

// UsageMetadata represents trailing token usage metadata returned by the Gemini API.
type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	ThoughtsTokenCount      int `json:"thoughtsTokenCount,omitempty"`
	ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount,omitempty"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// RequestSample records a discrete timestamped request sample used for rolling window metrics.
type RequestSample struct {
	Timestamp      time.Time
	Tokens         int
	UncachedPrompt int
	CachedTokens   int
	OutputTokens   int
	ThoughtsTokens int
	SpendUSD       float64
	SavedUSD       float64
}

// ModelStats holds real-time telemetry, sliding-window rates, cost burn, and cumulative quotas for a model.
type ModelStats struct {
	Name                string
	LastSeen            time.Time
	TotalReqs           int
	TotalTokens         int
	PromptTokens        int
	OutputTokens        int
	ThoughtsTokens      int
	ToolUsePromptTokens int
	CachedTokens        int
	SpendUSD            float64
	SavedUSD            float64

	// Rolling 10-minute sample history powering 60s RPM/TPM/$/hr, 5m sparkline/churn, and 10m spend.
	Samples        []RequestSample
	RPM            int
	TPM            int
	CostPerHourUSD float64
	PeakRPM        int
	PeakTPM        int
	Spend10mUSD    float64
	ChurnPercent   float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// PricingAndDeprecationCatalog provides model deprecation and USD pricing lookups
// for GatewayState without coupling stats to package-level config globals.
type PricingAndDeprecationCatalog interface {
	IsModelDeprecated(modelName string) bool
	EstimateTokenCostUSD(profileName, modelName string, uncachedPrompt, cachedPrompt, outputIncludingThoughts int) (spendUSD, savedUSD float64)
}

// ModelView is an immutable per-model telemetry snapshot used by TUI renderers.
type ModelView struct {
	Name                string
	LastSeen            time.Time
	TotalReqs           int
	TotalTokens         int
	PromptTokens        int
	OutputTokens        int
	ThoughtsTokens      int
	ToolUsePromptTokens int
	CachedTokens        int
	SpendUSD            float64
	SavedUSD            float64
	Spend10mUSD         float64
	CostPerHourUSD      float64
	RPM                 int
	TPM                 int
	PeakRPM             int
	PeakTPM             int
	RPD                 int
	ChurnPercent        float64
	History5m           []RequestSample
	Window5hTurns       int
	Window5hTokens      int
	Window5hPrompt      int
	Window5hOutput      int
	Window5hThoughts    int
	Window5hCached      int
	Window7dTurns       int
	Window7dTokens      int
	Window7dPrompt      int
	Window7dOutput      int
	Window7dThoughts    int
	Window7dCached      int
}

// DashboardSnapshot is an immutable, lock-free snapshot of GatewayState for a single render frame.
type DashboardSnapshot struct {
	Profile              string
	TargetHost           string
	Sources              []string
	StartTime            time.Time
	Total2xx             int
	Total4xx             int
	Total429             int
	Total5xx             int
	Last429Time          time.Time
	Last429RetryIn       time.Duration
	Throttled            bool
	RetryRemainingSec    int
	LastClientError      string
	LastClientTime       time.Time
	HasDeprecatedModels  bool
	DeprecatedModels     []string
	ProxyModels          []ModelView
	AntigravityModels    []ModelView
	AntigravityQuotas    AntigravityQuotaSnapshot
	AntigravityAlerts    []AntigravityAlert
	AntigravityAnchored  bool
	AntigravityNextReset time.Time
	Antigravity5hRolloff time.Time
	TodaySpendUSD        float64
	Spend10mUSD          float64
	Spend10mWarnUSD      float64
	Spend10mWarnExceeded bool
	CacheSavedUSD        float64
	CostPerHourUSD       float64
	ConfigWarning        string
}

// ModelSnapshot represents a JSON-serializable telemetry snapshot for a single model.
type ModelSnapshot struct {
	Name                string    `json:"name"`
	LastSeen            time.Time `json:"last_seen,omitempty"`
	TotalReqs           int       `json:"total_reqs"`
	TotalTokens         int       `json:"total_tokens"`
	PromptTokens        int       `json:"prompt_tokens"`
	OutputTokens        int       `json:"output_tokens"`
	ThoughtsTokens      int       `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens int       `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens        int       `json:"cached_tokens"`
	EstimatedCostUSD    float64   `json:"estimated_cost_usd"`
	CacheSavedUSD       float64   `json:"cache_saved_usd"`
	Spend10mUSD         float64   `json:"spend_10m_usd"`
	CostPerHourUSD      float64   `json:"cost_per_hour_usd"`
	RPM                 int       `json:"rpm"`
	TPM                 int       `json:"tpm"`
	PeakRPM             int       `json:"peak_rpm,omitempty"`
	PeakTPM             int       `json:"peak_tpm,omitempty"`
	RPD                 int       `json:"rpd"`
	ChurnPercent        float64   `json:"churn_percent"`
}

// StatusCounters groups aggregate HTTP status counts across all proxied traffic.
type StatusCounters struct {
	Total2xx int `json:"total_2xx"`
	Total4xx int `json:"total_4xx"`
	Total429 int `json:"total_429"`
	Total5xx int `json:"total_5xx"`
}

// SourceSummary aggregates strictly numeric telemetry for a single source ("proxy" or "antigravity").
type SourceSummary struct {
	BillingModel        string                   `json:"billing_model,omitempty"`
	TotalRequests       int                      `json:"total_requests"`
	TotalTokens         int                      `json:"total_tokens"`
	PromptTokens        int                      `json:"prompt_tokens"`
	OutputTokens        int                      `json:"output_tokens"`
	ThoughtsTokens      int                      `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens int                      `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens        int                      `json:"cached_tokens"`
	EstimatedCostUSD    float64                  `json:"estimated_cost_usd"`
	CacheSavedUSD       float64                  `json:"cache_saved_usd"`
	Spend10mUSD         float64                  `json:"spend_10m_usd"`
	CostPerHourUSD      float64                  `json:"cost_per_hour_usd"`
	Window5hTurns       int                      `json:"window_5h_turns,omitempty"`
	Window5hTokens      int                      `json:"window_5h_tokens,omitempty"`
	Window7dTurns       int                      `json:"window_7d_turns,omitempty"`
	Window7dTokens      int                      `json:"window_7d_tokens,omitempty"`
	Models              map[string]ModelSnapshot `json:"models"`
}

// StatusSnapshot represents a live JSON-serializable telemetry snapshot of GatewayState.
type StatusSnapshot struct {
	Version              string                    `json:"version"`
	Port                 int                       `json:"port"`
	Profile              string                    `json:"profile"`
	Sources              []string                  `json:"sources,omitempty"`
	UptimeSeconds        int64                     `json:"uptime_seconds"`
	TotalRequests        int                       `json:"total_requests"`
	TotalTokens          int                       `json:"total_tokens"`
	PromptTokens         int                       `json:"prompt_tokens"`
	OutputTokens         int                       `json:"output_tokens"`
	ThoughtsTokens       int                       `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens  int                       `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens         int                       `json:"cached_tokens"`
	EstimatedCostUSD     float64                   `json:"estimated_cost_usd"`
	CacheSavedUSD        float64                   `json:"cache_saved_usd"`
	Spend10mUSD          float64                   `json:"spend_10m_usd"`
	Spend10mWarnUSD      float64                   `json:"spend_10m_warn_usd,omitempty"`
	Spend10mWarnExceeded bool                      `json:"spend_10m_warn_exceeded,omitempty"`
	CostPerHourUSD       float64                   `json:"cost_per_hour_usd"`
	StatusCounts         StatusCounters            `json:"status_counts"`
	Models               map[string]ModelSnapshot  `json:"models"`
	SourcesBreakdown     map[string]SourceSummary  `json:"sources_breakdown,omitempty"`
	AntigravityQuotas    *AntigravityQuotaSnapshot `json:"antigravity_quotas,omitempty"`
	AntigravityAlerts    []AntigravityAlert        `json:"antigravity_alerts,omitempty"`
	HasDeprecatedModels  bool                      `json:"has_deprecated_models,omitempty"`
	DeprecatedModels     []string                  `json:"deprecated_models,omitempty"`
	AntigravityAnchored  bool                      `json:"antigravity_anchored,omitempty"`
	AntigravityNextReset time.Time                 `json:"antigravity_next_reset,omitempty"`
	Antigravity5hRolloff time.Time                 `json:"antigravity_5h_rolloff,omitempty"`
	LastClientErr        string                    `json:"last_client_error,omitempty"`
	ConfigWarning        string                    `json:"config_warning,omitempty"`
	Last429RetryIn       int64                     `json:"last_429_retry_seconds,omitempty"`
}

func sanitizeDeprecatedList(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		norm := config.NormalizeModelID(terminal.SanitizeTerminalString(item))
		if norm == "" || !config.IsValidModelID(norm) || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil
	}
	return out
}

// SanitizeClientError strips terminal control/Bidi sequences and truncates s cleanly on UTF-8 rune boundaries.
func SanitizeClientError(s string, maxRunes int) string {
	if s == "" || maxRunes <= 0 {
		return ""
	}
	clean := terminal.SanitizeTerminalString(s)
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

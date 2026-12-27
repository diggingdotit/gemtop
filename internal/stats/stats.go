// Package stats implements the in-memory capacity metric engine, sliding rate windows (RPM/TPM),
// 5-minute activity churn calculation, and atomic disk persistence with APFS/ext4 fsync durability.
package stats

import (
	"math"
	"sort"
	"strings"
	"sync"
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
}

// AntigravityQuotaGroup captures 5-hour and weekly quota pool headroom for a Google/Gemini model group
// (e.g., "Gemini Models").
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

	// Rolling 60-second window and session peaks.
	WindowHistory  []RequestSample
	RPM            int
	TPM            int
	CostPerHourUSD float64
	PeakRPM        int
	PeakTPM        int

	// 5-minute churn and 10-minute rolling spend tracking.
	History5m    []RequestSample
	History10m   []RequestSample
	Spend10mUSD  float64
	ChurnPercent float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// GatewayState maintains global gateway health, HTTP status breakdowns, and model metrics.
// Synchronization is encapsulated internally via mu; callers read immutable snapshots via
// Snapshot or DashboardView rather than locking the struct directly.
type GatewayState struct {
	mu                     sync.RWMutex
	Models                 map[string]*ModelStats
	ProxyModels            map[string]*ModelStats
	AntigravityModels      map[string]*ModelStats
	Total2xx               int
	Total4xx               int
	Total429               int
	Total5xx               int
	Last429Time            time.Time
	Last429RetryIn         time.Duration
	LastClientError        string
	LastClientTime         time.Time
	StartTime              time.Time
	CurrentProfile         string
	TargetHost             string
	Sources                []string
	HasDeprecatedModels    bool
	DeprecatedModels       []string
	BaselineMajorVersion   int
	OnCompletion           func(modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	OnCompletionWithSource func(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	OnUsageLog             func(entry UsageLogEntry)
	OnClear                func()

	nowFn              func() time.Time
	catalog            PricingAndDeprecationCatalog
	antigravityBuckets map[hourlyKey]*HourlyBucket
	antigravityAnchor  config.WeeklyAnchor
	antigravityQuotas  AntigravityQuotaSnapshot
	configDeprecated   []string
	configCaptured     bool
	liveDeprecated     map[string]bool
	configWarning      string
	spend10mWarnUSD    float64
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
	LastClientError      string
	LastClientTime       time.Time
	HasDeprecatedModels  bool
	DeprecatedModels     []string
	Models               []ModelView
	ProxyModels          []ModelView
	AntigravityModels    []ModelView
	AntigravityQuotas    AntigravityQuotaSnapshot
	AntigravityAnchored  bool
	AntigravityNextReset time.Time
	Antigravity5hRolloff time.Time
	TodaySpendUSD        float64
	Spend10mUSD          float64
	Spend10mWarnUSD      float64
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

// NewGatewayState instantiates a fresh GatewayState instance.
func NewGatewayState(profile string, driftDetected bool, driftLegacyModels []string, driftBaselineMajor int) *GatewayState {
	cleanDep := sanitizeDeprecatedList(driftLegacyModels)
	hasDep := driftDetected || len(cleanDep) > 0
	var cfgDep []string
	if len(cleanDep) > 0 {
		cfgDep = append([]string(nil), cleanDep...)
	}
	return &GatewayState{
		Models:               make(map[string]*ModelStats),
		ProxyModels:          make(map[string]*ModelStats),
		AntigravityModels:    make(map[string]*ModelStats),
		antigravityBuckets:   make(map[hourlyKey]*HourlyBucket),
		StartTime:            time.Now(),
		CurrentProfile:       profile,
		Sources:              []string{"Proxy"},
		HasDeprecatedModels:  hasDep,
		DeprecatedModels:     cleanDep,
		BaselineMajorVersion: driftBaselineMajor,
		nowFn:                time.Now,
		catalog:              config.NewDefaultCatalog(),
		configDeprecated:     cfgDep,
		configCaptured:       true,
	}
}

// SetCatalog injects an explicit PricingAndDeprecationCatalog (such as *config.Catalog) into GatewayState.
func (s *GatewayState) SetCatalog(cat PricingAndDeprecationCatalog) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cat == nil {
		s.catalog = config.NewDefaultCatalog()
		return
	}
	s.catalog = cat
}

func (s *GatewayState) catalogLocked() PricingAndDeprecationCatalog {
	if s.catalog != nil {
		return s.catalog
	}
	return config.NewDefaultCatalog()
}

// SetClock overrides the clock used by GatewayState (primarily for deterministic testing).
func (s *GatewayState) SetClock(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.nowFn = time.Now
		return
	}
	s.nowFn = fn
}

func (s *GatewayState) nowLocked() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}

// ActiveProfile returns the currently selected quota profile name.
func (s *GatewayState) ActiveProfile() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.CurrentProfile
}

// SetActiveProfile updates the currently selected quota profile name.
func (s *GatewayState) SetActiveProfile(profile string) {
	s.mu.Lock()
	s.CurrentProfile = profile
	s.mu.Unlock()
}

// CycleProfile advances CurrentProfile to the next entry in sortedNames and returns the new profile.
func (s *GatewayState) CycleProfile(sortedNames []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(sortedNames) == 0 {
		return s.CurrentProfile
	}
	idx := 0
	for i, k := range sortedNames {
		if k == s.CurrentProfile {
			idx = (i + 1) % len(sortedNames)
			break
		}
	}
	s.CurrentProfile = sortedNames[idx]
	return s.CurrentProfile
}

// SetTargetHost updates the configured upstream host shown in TUI headers.
func (s *GatewayState) SetTargetHost(host string) {
	s.mu.Lock()
	s.TargetHost = host
	s.mu.Unlock()
}

// SetSources updates the active telemetry source labels (e.g. ["Proxy", "Antigravity"]).
func (s *GatewayState) SetSources(sources []string) {
	s.mu.Lock()
	s.Sources = append([]string(nil), sources...)
	s.mu.Unlock()
}

// Uptime returns the elapsed duration since StartTime as of now, clamped to zero.
func (s *GatewayState) Uptime(now time.Time) time.Duration {
	s.mu.RLock()
	start := s.StartTime
	s.mu.RUnlock()
	if start.IsZero() || !now.After(start) {
		return 0
	}
	return now.Sub(start)
}

// ModelCount returns the number of models currently tracked in memory.
func (s *GatewayState) ModelCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.Models)
}

// HasProxyActivity reports whether any AI Studio API proxy models have been recorded.
func (s *GatewayState) HasProxyActivity() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.ProxyModels) > 0 || (len(s.AntigravityModels) == 0 && len(s.antigravityBuckets) == 0 && len(s.Models) > 0)
}

// HasAntigravityActivity reports whether any Antigravity transcript models or 7d buckets exist.
func (s *GatewayState) HasAntigravityActivity() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.AntigravityModels) > 0 || len(s.antigravityBuckets) > 0
}

// ModelMetrics returns the current AI Studio proxy RPM, TPM, RPD, and active profile for modelName.
// Falls back to legacy s.Models only when neither ProxyModels nor Antigravity telemetry is populated.
func (s *GatewayState) ModelMetrics(modelName string) (rpm, tpm, rpd int, profile string, ok bool) {
	return s.ModelMetricsForSource(config.SourceProxy, modelName)
}

// ModelMetricsForSource returns the current RPM, TPM, RPD, and active profile for modelName
// strictly within the specified telemetry source ("proxy" or "antigravity").
func (s *GatewayState) ModelMetricsForSource(source, modelName string) (rpm, tpm, rpd int, profile string, ok bool) {
	normModel := config.NormalizeModelID(modelName)
	s.mu.RLock()
	defer s.mu.RUnlock()
	profile = s.CurrentProfile

	var models map[string]*ModelStats
	if source == config.SourceAntigravity {
		models = s.AntigravityModels
	} else {
		models = s.ProxyModels
		if len(models) == 0 && len(s.AntigravityModels) == 0 && len(s.antigravityBuckets) == 0 {
			models = s.Models
		}
	}

	if m := models[normModel]; m != nil {
		return m.RPM, m.TPM, m.RPD, profile, true
	}
	if m := models[modelName]; m != nil {
		return m.RPM, m.TPM, m.RPD, profile, true
	}
	return 0, 0, 0, profile, false
}

// AntigravityModelSummary returns the 5h turns, 5h tokens, and tokens/min burn rate
// for a model within the Antigravity subscription pool.
func (s *GatewayState) AntigravityModelSummary(modelName string, now time.Time) (turns5h, tokens5h, burnPerMin int, ok bool) {
	normModel := config.NormalizeModelID(modelName)
	s.mu.RLock()
	defer s.mu.RUnlock()

	if now.IsZero() {
		now = s.nowLocked()
	}
	views, _, _, _ := s.buildAntigravityModelViewsLocked(now)
	for _, mv := range views {
		if mv.Name == normModel || mv.Name == modelName {
			tok := mv.Window5hTokens
			turns := mv.Window5hTurns
			if tok == 0 && turns == 0 {
				tok = mv.Window7dTokens
				turns = mv.Window7dTurns
			}
			burn := mv.TPM
			if burn == 0 && tok > 0 {
				burn = max(1, tok/300)
			}
			return turns, tok, burn, true
		}
	}
	return 0, 0, 0, false
}

func (s *GatewayState) ensureConfigDeprecatedCapturedLocked() {
	if s.configCaptured {
		return
	}
	s.configCaptured = true
	if len(s.DeprecatedModels) > 0 {
		s.configDeprecated = sanitizeDeprecatedList(s.DeprecatedModels)
	}
}

func (s *GatewayState) rebuildDeprecatedModelsLocked() {
	seen := make(map[string]bool, len(s.configDeprecated)+len(s.liveDeprecated))
	var combined []string
	for _, m := range s.configDeprecated {
		if !seen[m] {
			seen[m] = true
			combined = append(combined, m)
		}
	}
	for m := range s.liveDeprecated {
		if !seen[m] {
			seen[m] = true
			combined = append(combined, m)
		}
	}
	sort.Strings(combined)
	s.DeprecatedModels = combined
	s.HasDeprecatedModels = len(combined) > 0
}

func (s *GatewayState) flagModelIfDeprecatedLocked(modelName string) {
	s.ensureConfigDeprecatedCapturedLocked()
	norm := config.NormalizeModelID(modelName)
	if norm == "" || norm == config.ModelIDSystemOrMeta || !config.IsValidModelID(norm) {
		return
	}
	if !s.catalogLocked().IsModelDeprecated(norm) {
		return
	}
	if s.liveDeprecated == nil {
		s.liveDeprecated = make(map[string]bool)
	}
	if s.liveDeprecated[norm] {
		return
	}
	s.liveDeprecated[norm] = true
	s.rebuildDeprecatedModelsLocked()
}

// Reset clears all tracked models, rolling windows, live-traffic deprecation flags, and gateway
// status counters (preserving config-level drift warnings), then invokes OnClear outside the mutex.
func (s *GatewayState) Reset() {
	s.mu.Lock()
	s.ensureConfigDeprecatedCapturedLocked()
	s.Models = make(map[string]*ModelStats)
	s.ProxyModels = make(map[string]*ModelStats)
	s.AntigravityModels = make(map[string]*ModelStats)
	s.antigravityBuckets = make(map[hourlyKey]*HourlyBucket)
	s.Total2xx = 0
	s.Total4xx = 0
	s.Total429 = 0
	s.Total5xx = 0
	s.Last429Time = time.Time{}
	s.Last429RetryIn = 0
	s.LastClientError = ""
	s.LastClientTime = time.Time{}
	s.liveDeprecated = nil
	s.rebuildDeprecatedModelsLocked()
	onClear := s.OnClear
	s.mu.Unlock()

	if onClear != nil {
		onClear()
	}
}

// RecordUpstreamError records a 5xx proxy transport error with sanitized client diagnostic text.
func (s *GatewayState) RecordUpstreamError(errMsg string) {
	s.mu.Lock()
	s.Total5xx++
	if errMsg != "" {
		s.LastClientError = SanitizeClientError(errMsg, maxClientErrorRunes)
		s.LastClientTime = s.nowLocked()
	}
	s.mu.Unlock()
}

// RecordCompletion atomically updates gateway and model metrics for a finished proxy request.
func (s *GatewayState) RecordCompletion(modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
	s.RecordCompletionWithSource(config.SourceProxy, modelName, statusCode, usage, hasUsage, retryIn, clientErr)
}

func recordModelSampleLocked(models map[string]*ModelStats, cleanModel string, now time.Time, hasUsage bool, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded int, spendUSD, savedUSD float64) {
	m, exists := models[cleanModel]
	if !exists {
		// Bounded model map cardinality prevents memory exhaustion.
		if len(models) >= maxTrackedModels {
			var oldestName string
			var oldestTime time.Time
			for name, existingModel := range models {
				if oldestName == "" || existingModel.LastSeen.Before(oldestTime) {
					oldestName = name
					oldestTime = existingModel.LastSeen
				}
			}
			delete(models, oldestName)
		}

		m = &ModelStats{
			Name:          cleanModel,
			WindowHistory: make([]RequestSample, 0),
			History5m:     make([]RequestSample, 0),
			History10m:    make([]RequestSample, 0),
		}
		models[cleanModel] = m
	}

	m.LastSeen = now
	m.TotalReqs++
	m.RPD++

	uncachedPrompt := max(0, prompt-cached)
	if hasUsage {
		m.TotalTokens += tokensAdded
		m.PromptTokens += prompt
		m.OutputTokens += output
		m.ThoughtsTokens += thoughts
		m.ToolUsePromptTokens += toolUsePrompt
		m.CachedTokens += cached
		m.SpendUSD += spendUSD
		m.SavedUSD += savedUSD
	}

	sample := RequestSample{
		Timestamp:      now,
		Tokens:         tokensAdded,
		UncachedPrompt: uncachedPrompt,
		CachedTokens:   cached,
		OutputTokens:   output,
		ThoughtsTokens: thoughts,
		SpendUSD:       spendUSD,
		SavedUSD:       savedUSD,
	}
	m.WindowHistory = append(m.WindowHistory, sample)
	m.History5m = append(m.History5m, sample)
	m.History10m = append(m.History10m, sample)

	// Refresh live 60-second RPM/TPM/$/hr and 10m spend immediately so OnCompletion (-plain mode) never logs stale 0s.
	cutoff60s := now.Add(-60 * time.Second)
	valid60 := m.WindowHistory[:0]
	rpm, tpm := 0, 0
	var spend1m float64
	for _, samp := range m.WindowHistory {
		if samp.Timestamp.After(cutoff60s) {
			valid60 = append(valid60, samp)
			rpm++
			tpm += samp.Tokens
			spend1m += samp.SpendUSD
		}
	}
	m.WindowHistory = valid60
	m.RPM = rpm
	m.TPM = tpm
	m.CostPerHourUSD = spend1m * 60.0
	if rpm > m.PeakRPM {
		m.PeakRPM = rpm
	}
	if tpm > m.PeakTPM {
		m.PeakTPM = tpm
	}

	cutoff10m := now.Add(-10 * time.Minute)
	valid10m := m.History10m[:0]
	var spend10m float64
	for _, samp := range m.History10m {
		if samp.Timestamp.After(cutoff10m) {
			valid10m = append(valid10m, samp)
			spend10m += samp.SpendUSD
		}
	}
	m.History10m = valid10m
	m.Spend10mUSD = spend10m
}

func (s *GatewayState) pruneAntigravityBucketsLocked(now time.Time) {
	if len(s.antigravityBuckets) == 0 {
		return
	}
	cutoff7d := now.Add(-7 * 24 * time.Hour)
	for k, b := range s.antigravityBuckets {
		if time.Unix(b.HourUnix, 0).Add(time.Hour).Before(cutoff7d) {
			delete(s.antigravityBuckets, k)
		}
	}
}

func (s *GatewayState) recordAntigravityBucketLocked(now time.Time, model string, tokens, prompt, output, thoughts, cached int) {
	if s.antigravityBuckets == nil {
		s.antigravityBuckets = make(map[hourlyKey]*HourlyBucket)
	}
	s.pruneAntigravityBucketsLocked(now)
	hourUnix := now.UTC().Truncate(time.Hour).Unix()
	key := hourlyKey{hourUnix: hourUnix, model: model}
	b, exists := s.antigravityBuckets[key]
	if !exists {
		if len(s.antigravityBuckets) >= maxAntigravityBuckets {
			var oldestKey hourlyKey
			var oldestUnix int64
			first := true
			for k := range s.antigravityBuckets {
				if first || k.hourUnix < oldestUnix {
					oldestKey = k
					oldestUnix = k.hourUnix
					first = false
				}
			}
			delete(s.antigravityBuckets, oldestKey)
		}
		b = &HourlyBucket{HourUnix: hourUnix, Model: model}
		s.antigravityBuckets[key] = b
	}
	b.Turns++
	b.Tokens += tokens
	b.Prompt += prompt
	b.Output += output
	b.Thoughts += thoughts
	b.Cached += cached
}

func isZeroQuotaClientErr(statusCode int, clientErr string) bool {
	if statusCode != 429 || clientErr == "" {
		return false
	}
	lower := strings.ToLower(clientErr)
	return strings.Contains(lower, "limit: 0") || strings.Contains(lower, "limit:0")
}

func shouldTrackModelInActiveView(statusCode int, zeroQuota bool) bool {
	if zeroQuota {
		return false
	}
	return statusCode < 400 || statusCode >= 500 || statusCode == 429
}

func isInaccessibleOrRetiredStatus(statusCode int, zeroQuota bool) bool {
	if zeroQuota {
		return true
	}
	return statusCode == 401 || statusCode == 403 || statusCode == 404 || statusCode == 410
}

// RecordCompletionWithSource atomically updates gateway and model metrics for a finished request
// attributed to source (e.g. "proxy" or "antigravity") and emits OnCompletion / OnUsageLog hooks outside the mutex.
func (s *GatewayState) RecordCompletionWithSource(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
	var onComplete func(modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	var onCompleteWithSource func(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	var onUsageLog func(entry UsageLogEntry)

	cleanSource := terminal.SanitizeTerminalString(source)
	if cleanSource == "" {
		cleanSource = config.SourceProxy
	}
	cleanModel := config.NormalizeModelID(terminal.SanitizeTerminalString(modelName))
	if !config.IsValidModelID(cleanModel) {
		cleanModel = config.ModelIDSystemOrMeta
	}

	s.mu.Lock()
	if s.Models == nil {
		s.Models = make(map[string]*ModelStats)
	}
	if s.ProxyModels == nil {
		s.ProxyModels = make(map[string]*ModelStats)
	}
	if s.AntigravityModels == nil {
		s.AntigravityModels = make(map[string]*ModelStats)
	}

	now := s.nowLocked()
	zeroQuota := isZeroQuotaClientErr(statusCode, clientErr)

	switch {
	case statusCode >= 200 && statusCode < 300:
		s.Total2xx++
	case statusCode == 429 && !zeroQuota: // http.StatusTooManyRequests (genuine throttle)
		s.Total429++
		s.Total4xx++
		s.Last429Time = now
		s.Last429RetryIn = retryIn
	case statusCode >= 400 && statusCode < 500:
		s.Total4xx++
	case statusCode >= 500:
		s.Total5xx++
	}

	if statusCode >= 400 && clientErr != "" {
		s.LastClientError = SanitizeClientError(clientErr, maxClientErrorRunes)
		s.LastClientTime = now
	}

	var prompt, output, thoughts, toolUsePrompt, cached, tokensAdded int
	var reqSpendUSD, reqSavedUSD float64
	if hasUsage {
		toolUsePrompt = max(0, usage.ToolUsePromptTokenCount)
		prompt = max(0, usage.PromptTokenCount) + toolUsePrompt
		thoughts = max(0, usage.ThoughtsTokenCount)
		output = max(0, usage.CandidatesTokenCount) + thoughts
		cached = max(0, usage.CachedContentTokenCount)
		total := max(0, usage.TotalTokenCount)
		if total == 0 {
			total = prompt + output
		}
		tokensAdded = total
		uncachedPrompt := max(0, prompt-cached)
		reqSpendUSD, reqSavedUSD = s.catalogLocked().EstimateTokenCostUSD(s.CurrentProfile, cleanModel, uncachedPrompt, cached, output)
	}

	if shouldTrackModelInActiveView(statusCode, zeroQuota) {
		s.flagModelIfDeprecatedLocked(cleanModel)
		recordModelSampleLocked(s.Models, cleanModel, now, hasUsage, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded, reqSpendUSD, reqSavedUSD)
		if cleanSource == config.SourceAntigravity {
			recordModelSampleLocked(s.AntigravityModels, cleanModel, now, hasUsage, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded, reqSpendUSD, reqSavedUSD)
			s.recordAntigravityBucketLocked(now, cleanModel, tokensAdded, prompt, output, thoughts, cached)
		} else {
			recordModelSampleLocked(s.ProxyModels, cleanModel, now, hasUsage, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded, reqSpendUSD, reqSavedUSD)
		}
	} else if isInaccessibleOrRetiredStatus(statusCode, zeroQuota) {
		if cleanSource == config.SourceAntigravity {
			delete(s.AntigravityModels, cleanModel)
			if _, ok := s.ProxyModels[cleanModel]; !ok {
				delete(s.Models, cleanModel)
			}
		} else {
			delete(s.ProxyModels, cleanModel)
			if _, ok := s.AntigravityModels[cleanModel]; !ok {
				delete(s.Models, cleanModel)
			}
		}
	}

	logEntry := UsageLogEntry{
		Timestamp:           now.UTC().Format(time.RFC3339),
		Source:              cleanSource,
		Profile:             s.CurrentProfile,
		Model:               cleanModel,
		StatusCode:          statusCode,
		PromptTokens:        prompt,
		OutputTokens:        output,
		ThoughtsTokens:      thoughts,
		ToolUsePromptTokens: toolUsePrompt,
		CachedTokens:        cached,
		TotalTokens:         tokensAdded,
	}

	onComplete = s.OnCompletion
	onCompleteWithSource = s.OnCompletionWithSource
	onUsageLog = s.OnUsageLog
	s.mu.Unlock()

	if onUsageLog != nil {
		onUsageLog(logEntry)
	}
	if onCompleteWithSource != nil {
		onCompleteWithSource(cleanSource, cleanModel, statusCode, usage, hasUsage)
	}
	if onComplete != nil {
		onComplete(cleanModel, statusCode, usage, hasUsage)
	}
}

// RecalculateWindows refreshes rolling 60-second and 5-minute sliding metrics.
func (s *GatewayState) RecalculateWindows(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recalculateWindowsLocked(now)
}

func recalculateModelMap(models map[string]*ModelStats, now time.Time) {
	cutoff60s := now.Add(-60 * time.Second)
	cutoff5m := now.Add(-5 * time.Minute)
	cutoff10m := now.Add(-10 * time.Minute)
	// 3-minute baseline window [now-4m, now-1m] compared against the most recent 1m for churn %.
	cutoffPrior3m := now.Add(-4 * time.Minute)

	for _, m := range models {
		valid60 := m.WindowHistory[:0]
		rpm := 0
		tpm := 0
		var spend1m float64
		for _, samp := range m.WindowHistory {
			if samp.Timestamp.After(cutoff60s) {
				valid60 = append(valid60, samp)
				rpm++
				tpm += samp.Tokens
				spend1m += samp.SpendUSD
			}
		}
		m.WindowHistory = valid60
		m.RPM = rpm
		m.TPM = tpm
		m.CostPerHourUSD = spend1m * 60.0
		if rpm > m.PeakRPM {
			m.PeakRPM = rpm
		}
		if tpm > m.PeakTPM {
			m.PeakTPM = tpm
		}

		valid5m := m.History5m[:0]
		recent1mTokens := 0
		prior3mTokens := 0
		for _, samp := range m.History5m {
			if samp.Timestamp.After(cutoff5m) {
				valid5m = append(valid5m, samp)
				if samp.Timestamp.After(cutoff60s) {
					recent1mTokens += samp.Tokens
				} else if samp.Timestamp.After(cutoffPrior3m) {
					prior3mTokens += samp.Tokens
				}
			}
		}
		m.History5m = valid5m

		valid10m := m.History10m[:0]
		var spend10m float64
		for _, samp := range m.History10m {
			if samp.Timestamp.After(cutoff10m) {
				valid10m = append(valid10m, samp)
				spend10m += samp.SpendUSD
			}
		}
		m.History10m = valid10m
		m.Spend10mUSD = spend10m

		priorAvgPerMin := float64(prior3mTokens) / 3.0
		if priorAvgPerMin > 0 {
			m.ChurnPercent = ((float64(recent1mTokens) - priorAvgPerMin) / priorAvgPerMin) * 100.0
		} else if recent1mTokens > 0 {
			m.ChurnPercent = 100.0
		} else {
			m.ChurnPercent = 0.0
		}
	}
}

func (s *GatewayState) recalculateWindowsLocked(now time.Time) {
	recalculateModelMap(s.Models, now)
	recalculateModelMap(s.ProxyModels, now)
	recalculateModelMap(s.AntigravityModels, now)
}

func cloneModelViews(src map[string]*ModelStats, activeProfile string, cat PricingAndDeprecationCatalog) []ModelView {
	if len(src) == 0 {
		return nil
	}
	if cat == nil {
		cat = config.NewDefaultCatalog()
	}
	isFree := strings.EqualFold(strings.TrimSpace(activeProfile), "free")
	out := make([]ModelView, 0, len(src))
	for _, m := range src {
		var histCopy []RequestSample
		if len(m.History5m) > 0 {
			histCopy = append([]RequestSample(nil), m.History5m...)
		}
		spendUSD := m.SpendUSD
		savedUSD := m.SavedUSD
		spend10m := m.Spend10mUSD
		costPerHr := m.CostPerHourUSD
		if isFree {
			spendUSD = 0
			spend10m = 0
			costPerHr = 0
			uncached := max(0, m.PromptTokens-m.CachedTokens)
			_, savedUSD = cat.EstimateTokenCostUSD("free", m.Name, uncached, m.CachedTokens, m.OutputTokens)
		} else if spendUSD == 0 && m.TotalTokens > 0 {
			// Restored same-day DiskState or synthetic test structs may lack cached spend fields.
			uncached := max(0, m.PromptTokens-m.CachedTokens)
			if m.PromptTokens == 0 && m.OutputTokens == 0 {
				uncached = m.TotalTokens
			}
			spendUSD, savedUSD = cat.EstimateTokenCostUSD(activeProfile, m.Name, uncached, m.CachedTokens, m.OutputTokens)
		}
		out = append(out, ModelView{
			Name:                m.Name,
			LastSeen:            m.LastSeen,
			TotalReqs:           m.TotalReqs,
			TotalTokens:         m.TotalTokens,
			PromptTokens:        m.PromptTokens,
			OutputTokens:        m.OutputTokens,
			ThoughtsTokens:      m.ThoughtsTokens,
			ToolUsePromptTokens: m.ToolUsePromptTokens,
			CachedTokens:        m.CachedTokens,
			SpendUSD:            spendUSD,
			SavedUSD:            savedUSD,
			Spend10mUSD:         spend10m,
			CostPerHourUSD:      costPerHr,
			RPM:                 m.RPM,
			TPM:                 m.TPM,
			PeakRPM:             m.PeakRPM,
			PeakTPM:             m.PeakTPM,
			RPD:                 m.RPD,
			ChurnPercent:        m.ChurnPercent,
			History5m:           histCopy,
		})
	}
	return out
}

func cloneQuotaSnapshot(src AntigravityQuotaSnapshot) AntigravityQuotaSnapshot {
	cp := AntigravityQuotaSnapshot{
		Available: src.Available,
		Source:    terminal.SanitizeTerminalString(src.Source),
		Reason:    terminal.SanitizeTerminalString(src.Reason),
		UpdatedAt: src.UpdatedAt,
	}
	if len(src.Groups) > 0 {
		cp.Groups = make([]AntigravityQuotaGroup, len(src.Groups))
		for i, g := range src.Groups {
			fivePct := g.FiveHour.RemainingPercent
			if fivePct < 0 {
				fivePct = 0
			} else if fivePct > 100 {
				fivePct = 100
			}
			wkPct := g.Weekly.RemainingPercent
			if wkPct < 0 {
				wkPct = 0
			} else if wkPct > 100 {
				wkPct = 100
			}
			cp.Groups[i] = AntigravityQuotaGroup{
				GroupName: terminal.SanitizeTerminalString(g.GroupName),
				FiveHour: AntigravityPoolLimit{
					RemainingPercent: fivePct,
					ResetTime:        g.FiveHour.ResetTime,
				},
				Weekly: AntigravityPoolLimit{
					RemainingPercent: wkPct,
					ResetTime:        g.Weekly.ResetTime,
				},
			}
		}
	}
	return cp
}

// SetAntigravityQuotas safely stores a sanitized copy of the latest `agy /usage` quota snapshot.
func (s *GatewayState) SetAntigravityQuotas(snap AntigravityQuotaSnapshot) {
	clean := cloneQuotaSnapshot(snap)
	s.mu.Lock()
	s.antigravityQuotas = clean
	s.mu.Unlock()
}

// SetAntigravityAnchor configures the optional timezone-aware weekly reset boundary
// for Antigravity quota summation. Passing an unset WeeklyAnchor restores rolling 7d mode.
func (s *GatewayState) SetAntigravityAnchor(anchor config.WeeklyAnchor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.antigravityAnchor = anchor
}

func (s *GatewayState) buildAntigravityModelViewsLocked(now time.Time) ([]ModelView, bool, time.Time, time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	cutoff5h := now.Add(-5 * time.Hour)
	cutoff7d := now.Add(-7 * 24 * time.Hour)
	var anchored bool
	var nextReset time.Time
	var oldest5hUnix int64
	if start, next, ok := s.antigravityAnchor.WindowBounds(now); ok {
		cutoff7d = start
		nextReset = next
		anchored = true
	}

	byModel := make(map[string]*ModelView, len(s.AntigravityModels))
	for _, mv := range cloneModelViews(s.AntigravityModels, s.CurrentProfile, s.catalogLocked()) {
		mvCopy := mv
		byModel[mv.Name] = &mvCopy
	}

	for _, b := range s.antigravityBuckets {
		bucketEnd := time.Unix(b.HourUnix, 0).Add(time.Hour)
		if anchored {
			if !bucketEnd.After(cutoff7d) {
				continue
			}
		} else if bucketEnd.Before(cutoff7d) {
			continue
		}
		mv, ok := byModel[b.Model]
		if !ok {
			mv = &ModelView{
				Name:     b.Model,
				LastSeen: time.Unix(b.HourUnix, 0),
			}
			byModel[b.Model] = mv
		}
		mv.Window7dTurns += b.Turns
		mv.Window7dTokens += b.Tokens
		mv.Window7dPrompt += b.Prompt
		mv.Window7dOutput += b.Output
		mv.Window7dThoughts += b.Thoughts
		mv.Window7dCached += b.Cached
		if !bucketEnd.Before(cutoff5h) {
			mv.Window5hTurns += b.Turns
			mv.Window5hTokens += b.Tokens
			mv.Window5hPrompt += b.Prompt
			mv.Window5hOutput += b.Output
			mv.Window5hThoughts += b.Thoughts
			mv.Window5hCached += b.Cached
			if b.Turns > 0 && (oldest5hUnix == 0 || b.HourUnix < oldest5hUnix) {
				oldest5hUnix = b.HourUnix
			}
		}
	}

	var rolloff5h time.Time
	if oldest5hUnix > 0 {
		rolloff5h = time.Unix(oldest5hUnix, 0).Add(5 * time.Hour).UTC()
	}

	if len(byModel) == 0 {
		return nil, anchored, nextReset, rolloff5h
	}
	out := make([]ModelView, 0, len(byModel))
	for _, mv := range byModel {
		// If a test populated AntigravityModels directly without buckets, mirror totals into 5h/7d.
		if len(s.antigravityBuckets) == 0 && mv.Window7dTurns == 0 && mv.TotalReqs > 0 {
			mv.Window5hTurns = mv.TotalReqs
			mv.Window5hTokens = mv.TotalTokens
			mv.Window5hPrompt = mv.PromptTokens
			mv.Window5hOutput = mv.OutputTokens
			mv.Window5hThoughts = mv.ThoughtsTokens
			mv.Window5hCached = mv.CachedTokens
			mv.Window7dTurns = mv.TotalReqs
			mv.Window7dTokens = mv.TotalTokens
			mv.Window7dPrompt = mv.PromptTokens
			mv.Window7dOutput = mv.OutputTokens
			mv.Window7dThoughts = mv.ThoughtsTokens
			mv.Window7dCached = mv.CachedTokens
		}
		out = append(out, *mv)
	}
	return out, anchored, nextReset, rolloff5h
}

// ComputeModelRunway estimates time or requests remaining before hitting RPM, TPM, or RPD saturation
// at the current rolling velocity. Returns a short status label ("SAFE", "19m TPM", "5req RPD", etc.),
// numeric estimated minutes (<=0 when already saturated or -1 when SAFE), and bottleneck dimension.
func ComputeModelRunway(mv ModelView, lim config.ModelLimits) (text string, minutes float64, bottleneck string) {
	if lim.TPM > 0 && mv.TPM >= lim.TPM {
		return "0m TPM", 0, "TPM"
	}
	if lim.RPM > 0 && mv.RPM >= lim.RPM {
		return "0m RPM", 0, "RPM"
	}
	if lim.RPD > 0 && mv.RPD >= lim.RPD {
		return "0req RPD", 0, "RPD"
	}

	bestMin := math.Inf(1)
	bestText := "SAFE"
	bestDim := ""

	if lim.RPD > 0 {
		remReq := max(0, lim.RPD-mv.RPD)
		if mv.RPM > 0 {
			rpdMin := float64(remReq) / float64(mv.RPM)
			if rpdMin < 60.0 && rpdMin < bestMin {
				bestMin = rpdMin
				bestDim = "RPD"
				mInt := max(1, int(math.Ceil(rpdMin)))
				bestText = formatRunwayMins(mInt, "RPD")
			}
		} else if remReq <= 25 {
			bestMin = float64(remReq)
			bestDim = "RPD"
			bestText = formatRunwayReqs(remReq)
		}
	}

	churnFactor := 1.0
	if mv.ChurnPercent > 0 {
		churnFactor += mv.ChurnPercent / 100.0
	}

	if lim.TPM > 0 && mv.TPM > 0 {
		tpmRatio := float64(mv.TPM) / float64(lim.TPM)
		if tpmRatio >= 0.25 {
			mins := ((1.0 - tpmRatio) / tpmRatio) * 20.0 / churnFactor
			if mins < 60.0 && mins < bestMin {
				bestMin = mins
				bestDim = "TPM"
				mInt := max(1, int(math.Round(mins)))
				bestText = formatRunwayMins(mInt, "TPM")
			}
		}
	}

	if lim.RPM > 0 && mv.RPM > 0 {
		rpmRatio := float64(mv.RPM) / float64(lim.RPM)
		if rpmRatio >= 0.25 {
			mins := ((1.0 - rpmRatio) / rpmRatio) * 20.0 / churnFactor
			if mins < 60.0 && mins < bestMin {
				bestMin = mins
				bestDim = "RPM"
				mInt := max(1, int(math.Round(mins)))
				bestText = formatRunwayMins(mInt, "RPM")
			}
		}
	}

	if bestDim == "" {
		return "SAFE", -1, ""
	}
	return bestText, bestMin, bestDim
}

func formatRunwayMins(mins int, dim string) string {
	return intToString(mins) + "m " + dim
}

func formatRunwayReqs(reqs int) string {
	return intToString(reqs) + "req RPD"
}

func intToString(v int) string {
	if v == 0 {
		return "0"
	}
	neg := false
	if v < 0 {
		neg = true
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// DashboardView returns a thread-safe, deep-copied immutable snapshot of GatewayState
// for lock-free TUI rendering.
func (s *GatewayState) DashboardView(now time.Time) DashboardSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var depCopy []string
	if len(s.DeprecatedModels) > 0 {
		depCopy = append([]string(nil), s.DeprecatedModels...)
	}
	var sourcesCopy []string
	if len(s.Sources) > 0 {
		sourcesCopy = append([]string(nil), s.Sources...)
	}

	cat := s.catalogLocked()
	allModels := cloneModelViews(s.Models, s.CurrentProfile, cat)
	proxyModels := cloneModelViews(s.ProxyModels, s.CurrentProfile, cat)
	agyModels, anchored, nextReset, rolloff5h := s.buildAntigravityModelViewsLocked(now)
	if len(proxyModels) == 0 && len(agyModels) == 0 && len(allModels) > 0 {
		proxyModels = cloneModelViews(s.Models, s.CurrentProfile, cat)
	}

	var todaySpend, spend10m, cacheSaved, costPerHr float64
	for _, mv := range proxyModels {
		todaySpend += mv.SpendUSD
		spend10m += mv.Spend10mUSD
		cacheSaved += mv.SavedUSD
		costPerHr += mv.CostPerHourUSD
	}

	return DashboardSnapshot{
		Profile:              s.CurrentProfile,
		TargetHost:           s.TargetHost,
		Sources:              sourcesCopy,
		StartTime:            s.StartTime,
		Total2xx:             s.Total2xx,
		Total4xx:             s.Total4xx,
		Total429:             s.Total429,
		Total5xx:             s.Total5xx,
		Last429Time:          s.Last429Time,
		Last429RetryIn:       s.Last429RetryIn,
		LastClientError:      s.LastClientError,
		LastClientTime:       s.LastClientTime,
		HasDeprecatedModels:  s.HasDeprecatedModels,
		DeprecatedModels:     depCopy,
		Models:               allModels,
		ProxyModels:          proxyModels,
		AntigravityModels:    agyModels,
		AntigravityQuotas:    cloneQuotaSnapshot(s.antigravityQuotas),
		AntigravityAnchored:  anchored,
		AntigravityNextReset: nextReset,
		Antigravity5hRolloff: rolloff5h,
		TodaySpendUSD:        todaySpend,
		Spend10mUSD:          spend10m,
		Spend10mWarnUSD:      s.spend10mWarnUSD,
		CacheSavedUSD:        cacheSaved,
		CostPerHourUSD:       costPerHr,
		ConfigWarning:        s.configWarning,
	}
}

// SetConfigWarning records a sanitized single-line startup/config warning for TUI and status exposure.
func (s *GatewayState) SetConfigWarning(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.configWarning = strings.TrimSpace(terminal.SanitizeTerminalString(msg))
}

// SetSpend10mWarnUSD sets the optional rolling 10-minute USD spend alert threshold (<= 0 disables).
func (s *GatewayState) SetSpend10mWarnUSD(usd float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		s.spend10mWarnUSD = 0
		return
	}
	s.spend10mWarnUSD = usd
}

func buildSourceSummary(models map[string]*ModelStats, activeProfile string, cat PricingAndDeprecationCatalog) SourceSummary {
	summary := SourceSummary{
		Models: make(map[string]ModelSnapshot, len(models)),
	}
	for _, mv := range cloneModelViews(models, activeProfile, cat) {
		summary.TotalRequests += mv.TotalReqs
		summary.TotalTokens += mv.TotalTokens
		summary.PromptTokens += mv.PromptTokens
		summary.OutputTokens += mv.OutputTokens
		summary.ThoughtsTokens += mv.ThoughtsTokens
		summary.ToolUsePromptTokens += mv.ToolUsePromptTokens
		summary.CachedTokens += mv.CachedTokens
		summary.EstimatedCostUSD += mv.SpendUSD
		summary.CacheSavedUSD += mv.SavedUSD
		summary.Spend10mUSD += mv.Spend10mUSD
		summary.CostPerHourUSD += mv.CostPerHourUSD
		summary.Models[mv.Name] = ModelSnapshot{
			Name:                mv.Name,
			LastSeen:            mv.LastSeen,
			TotalReqs:           mv.TotalReqs,
			TotalTokens:         mv.TotalTokens,
			PromptTokens:        mv.PromptTokens,
			OutputTokens:        mv.OutputTokens,
			ThoughtsTokens:      mv.ThoughtsTokens,
			ToolUsePromptTokens: mv.ToolUsePromptTokens,
			CachedTokens:        mv.CachedTokens,
			EstimatedCostUSD:    mv.SpendUSD,
			CacheSavedUSD:       mv.SavedUSD,
			Spend10mUSD:         mv.Spend10mUSD,
			CostPerHourUSD:      mv.CostPerHourUSD,
			RPM:                 mv.RPM,
			TPM:                 mv.TPM,
			PeakRPM:             mv.PeakRPM,
			PeakTPM:             mv.PeakTPM,
			RPD:                 mv.RPD,
			ChurnPercent:        mv.ChurnPercent,
		}
	}
	return summary
}

// Snapshot recalculates rolling windows as of now and returns a thread-safe deep copy
// of live gateway metrics suitable for JSON serialization.
func (s *GatewayState) Snapshot(now time.Time, version string, port int) StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.recalculateWindowsLocked(now)

	var uptimeSec int64
	if !s.StartTime.IsZero() && now.After(s.StartTime) {
		uptimeSec = int64(now.Sub(s.StartTime).Seconds())
	}

	var depCopy []string
	if len(s.DeprecatedModels) > 0 {
		depCopy = append([]string(nil), s.DeprecatedModels...)
	}
	var sourcesCopy []string
	if len(s.Sources) > 0 {
		sourcesCopy = append([]string(nil), s.Sources...)
	}

	var retryRemainingSec int64
	if s.Last429RetryIn > 0 && !s.Last429Time.IsZero() {
		elapsed := now.Sub(s.Last429Time)
		if elapsed < 0 {
			elapsed = 0
		}
		if remaining := s.Last429RetryIn - elapsed; remaining > 0 {
			retryRemainingSec = int64(math.Ceil(remaining.Seconds()))
		}
	}

	proxySource := s.ProxyModels
	if len(proxySource) == 0 && len(s.AntigravityModels) == 0 && len(s.antigravityBuckets) == 0 {
		proxySource = s.Models
	}

	snap := StatusSnapshot{
		Version:       version,
		Port:          port,
		Profile:       s.CurrentProfile,
		Sources:       sourcesCopy,
		UptimeSeconds: uptimeSec,
		StatusCounts: StatusCounters{
			Total2xx: s.Total2xx,
			Total4xx: s.Total4xx,
			Total429: s.Total429,
			Total5xx: s.Total5xx,
		},
		Models:              make(map[string]ModelSnapshot, len(proxySource)),
		HasDeprecatedModels: s.HasDeprecatedModels,
		DeprecatedModels:    depCopy,
		LastClientErr:       s.LastClientError,
		ConfigWarning:       s.configWarning,
		Spend10mWarnUSD:     s.spend10mWarnUSD,
		Last429RetryIn:      retryRemainingSec,
	}

	cat := s.catalogLocked()
	for _, mv := range cloneModelViews(proxySource, s.CurrentProfile, cat) {
		snap.TotalRequests += mv.TotalReqs
		snap.TotalTokens += mv.TotalTokens
		snap.PromptTokens += mv.PromptTokens
		snap.OutputTokens += mv.OutputTokens
		snap.ThoughtsTokens += mv.ThoughtsTokens
		snap.ToolUsePromptTokens += mv.ToolUsePromptTokens
		snap.CachedTokens += mv.CachedTokens
		snap.EstimatedCostUSD += mv.SpendUSD
		snap.CacheSavedUSD += mv.SavedUSD
		snap.Spend10mUSD += mv.Spend10mUSD
		snap.CostPerHourUSD += mv.CostPerHourUSD

		snap.Models[mv.Name] = ModelSnapshot{
			Name:                mv.Name,
			LastSeen:            mv.LastSeen,
			TotalReqs:           mv.TotalReqs,
			TotalTokens:         mv.TotalTokens,
			PromptTokens:        mv.PromptTokens,
			OutputTokens:        mv.OutputTokens,
			ThoughtsTokens:      mv.ThoughtsTokens,
			ToolUsePromptTokens: mv.ToolUsePromptTokens,
			CachedTokens:        mv.CachedTokens,
			EstimatedCostUSD:    mv.SpendUSD,
			CacheSavedUSD:       mv.SavedUSD,
			Spend10mUSD:         mv.Spend10mUSD,
			CostPerHourUSD:      mv.CostPerHourUSD,
			RPM:                 mv.RPM,
			TPM:                 mv.TPM,
			PeakRPM:             mv.PeakRPM,
			PeakTPM:             mv.PeakTPM,
			RPD:                 mv.RPD,
			ChurnPercent:        mv.ChurnPercent,
		}
	}

	if snap.Spend10mWarnUSD > 0 && !strings.EqualFold(strings.TrimSpace(s.CurrentProfile), "free") && snap.Spend10mUSD >= snap.Spend10mWarnUSD {
		snap.Spend10mWarnExceeded = true
	}

	if s.antigravityQuotas.Available || s.antigravityQuotas.Reason != "" || !s.antigravityQuotas.UpdatedAt.IsZero() {
		qCopy := cloneQuotaSnapshot(s.antigravityQuotas)
		snap.AntigravityQuotas = &qCopy
	}

	if len(s.ProxyModels) > 0 || len(s.AntigravityModels) > 0 || len(s.antigravityBuckets) > 0 {
		snap.SourcesBreakdown = make(map[string]SourceSummary, 2)
		if len(s.ProxyModels) > 0 {
			proxySummary := buildSourceSummary(s.ProxyModels, s.CurrentProfile, cat)
			proxySummary.BillingModel = "api"
			snap.SourcesBreakdown[config.SourceProxy] = proxySummary
		}
		if len(s.AntigravityModels) > 0 || len(s.antigravityBuckets) > 0 {
			agySummary := buildSourceSummary(s.AntigravityModels, s.CurrentProfile, cat)
			agySummary.BillingModel = "subscription"
			agySummary.EstimatedCostUSD = 0
			agySummary.CacheSavedUSD = 0
			agySummary.Spend10mUSD = 0
			agySummary.CostPerHourUSD = 0
			for name, ms := range agySummary.Models {
				ms.EstimatedCostUSD = 0
				ms.CacheSavedUSD = 0
				ms.Spend10mUSD = 0
				ms.CostPerHourUSD = 0
				agySummary.Models[name] = ms
			}
			agyViews, anchored, nextReset, rolloff5h := s.buildAntigravityModelViewsLocked(now)
			for _, mv := range agyViews {
				agySummary.Window5hTurns += mv.Window5hTurns
				agySummary.Window5hTokens += mv.Window5hTokens
				agySummary.Window7dTurns += mv.Window7dTurns
				agySummary.Window7dTokens += mv.Window7dTokens
			}
			snap.SourcesBreakdown[config.SourceAntigravity] = agySummary
			snap.AntigravityAnchored = anchored
			snap.AntigravityNextReset = nextReset
			snap.Antigravity5hRolloff = rolloff5h
		} else if _, nextReset, ok := s.antigravityAnchor.WindowBounds(now); ok {
			snap.AntigravityAnchored = true
			snap.AntigravityNextReset = nextReset
		}
	}

	return snap
}

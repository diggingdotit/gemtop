package stats

import (
	"maps"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/terminal"
)

// GatewayState maintains global gateway health, HTTP status breakdowns, and model metrics.
// Synchronization is encapsulated internally via mu; callers read immutable snapshots via
// Snapshot or DashboardView rather than locking the struct directly.
type GatewayState struct {
	mu                     sync.RWMutex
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
	OnCompletionWithSource func(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	OnUsageLog             func(entry UsageLogEntry)
	OnClear                func()

	nowFn                 func() time.Time
	catalog               PricingAndDeprecationCatalog
	antigravityBuckets    map[hourlyKey]*HourlyBucket
	antigravityAnchor     config.WeeklyAnchor
	antigravityQuotas     AntigravityQuotaSnapshot
	antigravityThresholds config.AntigravityWarnThresholds
	antigravityAlerted    map[alertWindowKey]AntigravityAlertRecord
	configDeprecated      []string
	configCaptured        bool
	liveDeprecated        map[string]bool
	configWarning         string
	spend10mWarnUSD       float64
}

// NewGatewayState instantiates a fresh GatewayState instance.
func NewGatewayState(profile string, driftDetected bool, driftLegacyModels []string) *GatewayState {
	cleanDep := sanitizeDeprecatedList(driftLegacyModels)
	hasDep := driftDetected || len(cleanDep) > 0
	var cfgDep []string
	if len(cleanDep) > 0 {
		cfgDep = append([]string(nil), cleanDep...)
	}
	return &GatewayState{
		ProxyModels:         make(map[string]*ModelStats),
		AntigravityModels:   make(map[string]*ModelStats),
		antigravityBuckets:  make(map[hourlyKey]*HourlyBucket),
		antigravityAlerted:  make(map[alertWindowKey]AntigravityAlertRecord),
		StartTime:           time.Now(),
		CurrentProfile:      profile,
		Sources:             []string{"Proxy"},
		HasDeprecatedModels: hasDep,
		DeprecatedModels:    cleanDep,
		nowFn:               time.Now,
		catalog:             config.NewDefaultCatalog(),
		configDeprecated:    cfgDep,
		configCaptured:      true,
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

// ModelCount returns the number of distinct models currently tracked across proxy and Antigravity pools.
func (s *GatewayState) ModelCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.AntigravityModels) == 0 {
		return len(s.ProxyModels)
	}
	if len(s.ProxyModels) == 0 {
		return len(s.AntigravityModels)
	}
	seen := make(map[string]struct{}, len(s.ProxyModels)+len(s.AntigravityModels))
	for name := range s.ProxyModels {
		seen[name] = struct{}{}
	}
	for name := range s.AntigravityModels {
		seen[name] = struct{}{}
	}
	return len(seen)
}

// ModelMetrics returns the current AI Studio proxy RPM, TPM, RPD, and active profile for modelName.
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

	models := s.ProxyModels
	if source == config.SourceAntigravity {
		models = s.AntigravityModels
	}

	if m := models[normModel]; m != nil {
		return m.RPM, m.TPM, m.RPD, profile, true
	}
	if m := models[modelName]; m != nil {
		return m.RPM, m.TPM, m.RPD, profile, true
	}
	return 0, 0, 0, profile, false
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
// attributed to source (e.g. "proxy" or "antigravity") and emits OnCompletionWithSource / OnUsageLog hooks outside the mutex.
func (s *GatewayState) RecordCompletionWithSource(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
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
	if s.ProxyModels == nil {
		s.ProxyModels = make(map[string]*ModelStats)
	}
	if s.AntigravityModels == nil {
		s.AntigravityModels = make(map[string]*ModelStats)
	}

	now := s.nowLocked()
	zeroQuota := isZeroQuotaClientErr(statusCode, clientErr)

	if cleanSource == config.SourceProxy {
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
		if cleanSource == config.SourceAntigravity {
			recordModelSampleLocked(s.AntigravityModels, cleanModel, now, hasUsage, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded, reqSpendUSD, reqSavedUSD)
			s.recordAntigravityBucketLocked(now, cleanModel, tokensAdded, prompt, output, thoughts, cached)
		} else {
			recordModelSampleLocked(s.ProxyModels, cleanModel, now, hasUsage, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded, reqSpendUSD, reqSavedUSD)
		}
	} else if isInaccessibleOrRetiredStatus(statusCode, zeroQuota) {
		if cleanSource == config.SourceAntigravity {
			delete(s.AntigravityModels, cleanModel)
		} else {
			delete(s.ProxyModels, cleanModel)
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

	onCompleteWithSource = s.OnCompletionWithSource
	onUsageLog = s.OnUsageLog
	s.mu.Unlock()

	if onUsageLog != nil {
		onUsageLog(logEntry)
	}
	if onCompleteWithSource != nil {
		onCompleteWithSource(cleanSource, cleanModel, statusCode, usage, hasUsage)
	}
}

// RecalculateWindows refreshes rolling 60-second, 5-minute, and 10-minute sliding metrics.
func (s *GatewayState) RecalculateWindows(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recalculateWindowsLocked(now)
}

func (s *GatewayState) recalculateWindowsLocked(now time.Time) {
	recalculateModelMap(s.ProxyModels, now)
	recalculateModelMap(s.AntigravityModels, now)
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
	proxyModels := cloneModelViews(s.ProxyModels, s.CurrentProfile, cat, now)
	agyModels, anchored, nextReset, rolloff5h := s.buildAntigravityModelViewsLocked(now)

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
		Throttled:            isThrottled429(s.Total429, s.Last429Time, now),
		RetryRemainingSec:    computeRetryRemainingSec(s.Last429Time, s.Last429RetryIn, now),
		LastClientError:      s.LastClientError,
		LastClientTime:       s.LastClientTime,
		HasDeprecatedModels:  s.HasDeprecatedModels,
		DeprecatedModels:     depCopy,
		ProxyModels:          proxyModels,
		AntigravityModels:    agyModels,
		AntigravityQuotas:    cloneQuotaSnapshot(s.antigravityQuotas),
		AntigravityAlerts:    EvaluateQuotaAlerts(s.antigravityQuotas, s.antigravityThresholds),
		AntigravityAnchored:  anchored,
		AntigravityNextReset: nextReset,
		Antigravity5hRolloff: rolloff5h,
		TodaySpendUSD:        todaySpend,
		Spend10mUSD:          spend10m,
		Spend10mWarnUSD:      s.spend10mWarnUSD,
		Spend10mWarnExceeded: isSpend10mWarnExceeded(s.CurrentProfile, spend10m, s.spend10mWarnUSD),
		CacheSavedUSD:        cacheSaved,
		CostPerHourUSD:       costPerHr,
		ConfigWarning:        s.configWarning,
	}
}

func isThrottled429(total429 int, last429Time, now time.Time) bool {
	return total429 > 0 && !last429Time.IsZero() && now.Sub(last429Time) < 5*time.Minute
}

func computeRetryRemainingSec(last429Time time.Time, retryIn time.Duration, now time.Time) int {
	if retryIn <= 0 || last429Time.IsZero() {
		return 0
	}
	elapsed := max(time.Duration(0), now.Sub(last429Time))
	remaining := retryIn - elapsed
	if remaining <= 0 {
		return 0
	}
	return int(math.Ceil(remaining.Seconds()))
}

func isSpend10mWarnExceeded(profile string, spend10mUSD, warnUSD float64) bool {
	return warnUSD > 0 && !strings.EqualFold(strings.TrimSpace(profile), "free") && spend10mUSD >= warnUSD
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

func buildSourceSummary(models map[string]*ModelStats, activeProfile string, cat PricingAndDeprecationCatalog, now time.Time) SourceSummary {
	summary := SourceSummary{
		Models: make(map[string]ModelSnapshot, len(models)),
	}
	for _, mv := range cloneModelViews(models, activeProfile, cat, now) {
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

	retryRemainingSec := int64(computeRetryRemainingSec(s.Last429Time, s.Last429RetryIn, now))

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
		HasDeprecatedModels: s.HasDeprecatedModels,
		DeprecatedModels:    depCopy,
		LastClientErr:       s.LastClientError,
		ConfigWarning:       s.configWarning,
		Spend10mWarnUSD:     s.spend10mWarnUSD,
		Last429RetryIn:      retryRemainingSec,
	}

	cat := s.catalogLocked()
	topSummary := buildSourceSummary(s.ProxyModels, s.CurrentProfile, cat, now)
	snap.TotalRequests = topSummary.TotalRequests
	snap.TotalTokens = topSummary.TotalTokens
	snap.PromptTokens = topSummary.PromptTokens
	snap.OutputTokens = topSummary.OutputTokens
	snap.ThoughtsTokens = topSummary.ThoughtsTokens
	snap.ToolUsePromptTokens = topSummary.ToolUsePromptTokens
	snap.CachedTokens = topSummary.CachedTokens
	snap.EstimatedCostUSD = topSummary.EstimatedCostUSD
	snap.CacheSavedUSD = topSummary.CacheSavedUSD
	snap.Spend10mUSD = topSummary.Spend10mUSD
	snap.CostPerHourUSD = topSummary.CostPerHourUSD
	snap.Models = topSummary.Models
	snap.Spend10mWarnExceeded = isSpend10mWarnExceeded(s.CurrentProfile, snap.Spend10mUSD, snap.Spend10mWarnUSD)

	if s.antigravityQuotas.Available || s.antigravityQuotas.Reason != "" || !s.antigravityQuotas.UpdatedAt.IsZero() {
		qCopy := cloneQuotaSnapshot(s.antigravityQuotas)
		snap.AntigravityQuotas = &qCopy
		snap.AntigravityAlerts = EvaluateQuotaAlerts(qCopy, s.antigravityThresholds)
	}

	if len(s.ProxyModels) > 0 || len(s.AntigravityModels) > 0 || len(s.antigravityBuckets) > 0 {
		snap.SourcesBreakdown = make(map[string]SourceSummary, 2)
		if len(s.ProxyModels) > 0 {
			proxySummary := topSummary
			proxySummary.Models = maps.Clone(topSummary.Models)
			proxySummary.BillingModel = "api"
			snap.SourcesBreakdown[config.SourceProxy] = proxySummary
		}
		if len(s.AntigravityModels) > 0 || len(s.antigravityBuckets) > 0 {
			agySummary := buildSourceSummary(s.AntigravityModels, s.CurrentProfile, cat, now)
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

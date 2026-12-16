// Package stats implements the in-memory capacity metric engine, sliding rate windows (RPM/TPM),
// 5-minute activity churn calculation, and atomic disk persistence with APFS/ext4 fsync durability.
package stats

import (
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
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
)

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
	Timestamp time.Time
	Tokens    int
}

// ModelStats holds real-time telemetry, sliding-window rates, and cumulative quotas for a model.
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

	// Rolling 60-second window.
	WindowHistory []RequestSample
	RPM           int
	TPM           int

	// 5-minute churn tracking.
	History5m    []RequestSample
	ChurnPercent float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// GatewayState maintains global gateway health, HTTP status breakdowns, and model metrics.
type GatewayState struct {
	sync.RWMutex
	Models               map[string]*ModelStats
	Total2xx             int
	Total4xx             int
	Total429             int
	Total5xx             int
	Last429Time          time.Time
	Last429RetryIn       time.Duration
	LastClientError      string
	LastClientTime       time.Time
	StartTime            time.Time
	IsPaused             bool
	SortBy               string // "tokens" or "requests"
	ShowHelp             bool
	ShowQuotas           bool
	ScrollOffset         int
	CurrentProfile       string
	TargetHost           string
	Sources              []string
	HasDeprecatedModels  bool
	DeprecatedModels     []string
	BaselineMajorVersion int
	OnCompletion         func(modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	OnUsageLog           func(entry UsageLogEntry)
	OnClear              func()

	configDeprecated []string
	configCaptured   bool
	liveDeprecated   map[string]bool
}

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state.json.
type DiskState struct {
	Date      string         `json:"date"` // YYYY-MM-DD in Pacific Time.
	RPDCounts map[string]int `json:"rpdCounts"`
	TotalReqs map[string]int `json:"totalReqs"`
	Tokens    map[string]int `json:"tokens"`
	Total2xx  int            `json:"total2xx"`
	Total4xx  int            `json:"total4xx"`
	Total429  int            `json:"total429"`
	Total5xx  int            `json:"total5xx"`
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
	RPM                 int       `json:"rpm"`
	TPM                 int       `json:"tpm"`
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

// StatusSnapshot represents a live JSON-serializable telemetry snapshot of GatewayState.
type StatusSnapshot struct {
	Version             string                   `json:"version"`
	Port                int                      `json:"port"`
	Profile             string                   `json:"profile"`
	Sources             []string                 `json:"sources,omitempty"`
	UptimeSeconds       int64                    `json:"uptime_seconds"`
	TotalRequests       int                      `json:"total_requests"`
	TotalTokens         int                      `json:"total_tokens"`
	PromptTokens        int                      `json:"prompt_tokens"`
	OutputTokens        int                      `json:"output_tokens"`
	ThoughtsTokens      int                      `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens int                      `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens        int                      `json:"cached_tokens"`
	StatusCounts        StatusCounters           `json:"status_counts"`
	Models              map[string]ModelSnapshot `json:"models"`
	HasDeprecatedModels bool                     `json:"has_deprecated_models,omitempty"`
	DeprecatedModels    []string                 `json:"deprecated_models,omitempty"`
	LastClientErr       string                   `json:"last_client_error,omitempty"`
	Last429RetryIn      int64                    `json:"last_429_retry_seconds,omitempty"`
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
func NewGatewayState(profile, sortBy string, driftDetected bool, driftLegacyModels []string, driftBaselineMajor int) *GatewayState {
	cleanDep := sanitizeDeprecatedList(driftLegacyModels)
	hasDep := driftDetected || len(cleanDep) > 0
	var cfgDep []string
	if len(cleanDep) > 0 {
		cfgDep = append([]string(nil), cleanDep...)
	}
	return &GatewayState{
		Models:               make(map[string]*ModelStats),
		StartTime:            time.Now(),
		SortBy:               sortBy,
		CurrentProfile:       profile,
		Sources:              []string{"Proxy"},
		HasDeprecatedModels:  hasDep,
		DeprecatedModels:     cleanDep,
		BaselineMajorVersion: driftBaselineMajor,
		configDeprecated:     cfgDep,
		configCaptured:       true,
	}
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
	if norm == "" || norm == "system-or-meta" || !config.IsValidModelID(norm) {
		return
	}
	if !config.IsModelDeprecated(norm) {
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

// SaveDiskState writes gateway metrics to disk atomically with permissions 0600.
func SaveDiskState(state *GatewayState, stateFile string, loc *time.Location) error {
	if stateFile == "" {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}

	state.RLock()
	nowPacific := time.Now().In(loc)
	todayStr := nowPacific.Format("2006-01-02")

	disk := DiskState{
		Date:      todayStr,
		RPDCounts: make(map[string]int),
		TotalReqs: make(map[string]int),
		Tokens:    make(map[string]int),
		Total2xx:  state.Total2xx,
		Total4xx:  state.Total4xx,
		Total429:  state.Total429,
		Total5xx:  state.Total5xx,
	}

	for name, m := range state.Models {
		disk.RPDCounts[name] = m.RPD
		disk.TotalReqs[name] = m.TotalReqs
		disk.Tokens[name] = m.TotalTokens
	}
	state.RUnlock()

	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(stateFile)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".gemtop-state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // Clean up if rename fails
	}()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, stateFile)
}

// LoadDiskState loads bounded, validated same-day session statistics from ~/.gemtop-state.json.
// When the persisted file is from a previous Pacific date, it starts with a clean daily slate
// so stale historical models do not repopulate the dashboard with zero traffic.
func LoadDiskState(state *GatewayState, stateFile string, loc *time.Location) {
	if stateFile == "" {
		return
	}
	if loc == nil {
		loc = time.UTC
	}

	clean := filepath.Clean(stateFile)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()

	if info, statErr := root.Lstat(base); statErr != nil || !info.Mode().IsRegular() {
		return
	}
	f, err := root.Open(base)
	if err != nil {
		return
	}
	finfo, statErr := f.Stat()
	if statErr != nil || !finfo.Mode().IsRegular() {
		_ = f.Close()
		return
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxDiskStateBytes+1))
	_ = f.Close()
	if readErr != nil || len(data) > maxDiskStateBytes {
		return
	}

	var disk DiskState
	if err := json.Unmarshal(data, &disk); err != nil {
		return
	}

	nowPacific := time.Now().In(loc)
	todayStr := nowPacific.Format("2006-01-02")
	if disk.Date != todayStr {
		// Previous Pacific day's state: start fresh instead of reviving stale models.
		return
	}

	type restoredModel struct {
		name   string
		rpd    int
		reqs   int
		tokens int
	}
	merged := make(map[string]*restoredModel)
	for rawName, rpd := range disk.RPDCounts {
		if rpd <= 0 {
			continue
		}
		if terminal.SanitizeTerminalString(rawName) != rawName {
			continue
		}
		norm := config.NormalizeModelID(rawName)
		if !config.IsValidModelID(norm) {
			continue
		}
		reqs := max(0, disk.TotalReqs[rawName])
		toks := max(0, disk.Tokens[rawName])
		if existing, ok := merged[norm]; ok {
			existing.rpd += rpd
			existing.reqs += reqs
			existing.tokens += toks
		} else {
			merged[norm] = &restoredModel{
				name:   norm,
				rpd:    rpd,
				reqs:   reqs,
				tokens: toks,
			}
		}
	}

	ordered := make([]*restoredModel, 0, len(merged))
	for _, entry := range merged {
		ordered = append(ordered, entry)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].tokens != ordered[j].tokens {
			return ordered[i].tokens > ordered[j].tokens
		}
		if ordered[i].rpd != ordered[j].rpd {
			return ordered[i].rpd > ordered[j].rpd
		}
		return ordered[i].name < ordered[j].name
	})
	if len(ordered) > maxTrackedModels {
		ordered = ordered[:maxTrackedModels]
	}

	state.Lock()
	defer state.Unlock()

	if state.Models == nil {
		state.Models = make(map[string]*ModelStats)
	}
	state.Total2xx = max(0, disk.Total2xx)
	state.Total4xx = max(0, disk.Total4xx)
	state.Total429 = max(0, disk.Total429)
	state.Total5xx = max(0, disk.Total5xx)

	now := time.Now()
	for _, entry := range ordered {
		m, exists := state.Models[entry.name]
		if !exists {
			if len(state.Models) >= maxTrackedModels {
				continue
			}
			m = &ModelStats{
				Name:          entry.name,
				LastSeen:      now,
				WindowHistory: make([]RequestSample, 0),
				History5m:     make([]RequestSample, 0),
			}
			state.Models[entry.name] = m
		}
		m.RPD = entry.rpd
		m.TotalReqs = entry.reqs
		m.TotalTokens = entry.tokens
		state.flagModelIfDeprecatedLocked(entry.name)
	}
}

// Reset clears all tracked models, rolling windows, live-traffic deprecation flags, and gateway
// status counters (preserving config-level drift warnings), then invokes OnClear outside the mutex.
func (s *GatewayState) Reset() {
	s.Lock()
	s.ensureConfigDeprecatedCapturedLocked()
	s.Models = make(map[string]*ModelStats)
	s.Total2xx = 0
	s.Total4xx = 0
	s.Total429 = 0
	s.Total5xx = 0
	s.Last429Time = time.Time{}
	s.Last429RetryIn = 0
	s.LastClientError = ""
	s.LastClientTime = time.Time{}
	s.ScrollOffset = 0
	s.liveDeprecated = nil
	s.rebuildDeprecatedModelsLocked()
	onClear := s.OnClear
	s.Unlock()

	if onClear != nil {
		onClear()
	}
}

// CheckPacificMidnightRollover resets daily RPD counters when Pacific date changes.
func CheckPacificMidnightRollover(state *GatewayState, lastDate *string, loc *time.Location, stateFile string) {
	if loc == nil {
		loc = time.UTC
	}
	nowPacific := time.Now().In(loc)
	currentDate := nowPacific.Format("2006-01-02")

	if *lastDate != "" && *lastDate != currentDate {
		state.Lock()
		for _, m := range state.Models {
			m.RPD = 0
		}
		state.Unlock()
		_ = SaveDiskState(state, stateFile, loc)
	}
	*lastDate = currentDate
}

// RecordUpstreamError records a 5xx proxy transport error with sanitized client diagnostic text.
func (s *GatewayState) RecordUpstreamError(errMsg string) {
	s.Lock()
	s.Total5xx++
	if errMsg != "" {
		s.LastClientError = SanitizeClientError(errMsg, maxClientErrorRunes)
		s.LastClientTime = time.Now()
	}
	s.Unlock()
}

// RecordCompletion atomically updates gateway and model metrics for a finished proxy request.
func (s *GatewayState) RecordCompletion(modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
	s.RecordCompletionWithSource("proxy", modelName, statusCode, usage, hasUsage, retryIn, clientErr)
}

// RecordCompletionWithSource atomically updates gateway and model metrics for a finished request
// attributed to source (e.g. "proxy" or "antigravity") and emits OnCompletion / OnUsageLog hooks outside the mutex.
func (s *GatewayState) RecordCompletionWithSource(source, modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
	var onComplete func(modelName string, statusCode int, usage UsageMetadata, hasUsage bool)
	var onUsageLog func(entry UsageLogEntry)

	cleanSource := terminal.SanitizeTerminalString(source)
	if cleanSource == "" {
		cleanSource = "proxy"
	}
	cleanModel := config.NormalizeModelID(terminal.SanitizeTerminalString(modelName))
	if !config.IsValidModelID(cleanModel) {
		cleanModel = "system-or-meta"
	}

	s.Lock()
	if s.Models == nil {
		s.Models = make(map[string]*ModelStats)
	}

	now := time.Now()

	switch {
	case statusCode >= 200 && statusCode < 300:
		s.Total2xx++
	case statusCode == 429: // http.StatusTooManyRequests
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

	s.flagModelIfDeprecatedLocked(cleanModel)

	m, exists := s.Models[cleanModel]
	if !exists {
		// Bounded model map cardinality prevents memory exhaustion.
		if len(s.Models) >= maxTrackedModels {
			var oldestName string
			var oldestTime time.Time
			for name, existingModel := range s.Models {
				if oldestName == "" || existingModel.LastSeen.Before(oldestTime) {
					oldestName = name
					oldestTime = existingModel.LastSeen
				}
			}
			delete(s.Models, oldestName)
		}

		m = &ModelStats{
			Name:          cleanModel,
			WindowHistory: make([]RequestSample, 0),
			History5m:     make([]RequestSample, 0),
		}
		s.Models[cleanModel] = m
	}

	m.LastSeen = now
	m.TotalReqs++
	m.RPD++

	var prompt, output, thoughts, toolUsePrompt, cached, tokensAdded int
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
		m.TotalTokens += total
		m.PromptTokens += prompt
		m.OutputTokens += output
		m.ThoughtsTokens += thoughts
		m.ToolUsePromptTokens += toolUsePrompt
		m.CachedTokens += cached
	}

	sample := RequestSample{
		Timestamp: now,
		Tokens:    tokensAdded,
	}
	m.WindowHistory = append(m.WindowHistory, sample)
	m.History5m = append(m.History5m, sample)

	// Refresh live 60-second RPM/TPM immediately so OnCompletion (-plain mode) never logs stale 0s.
	cutoff60s := now.Add(-60 * time.Second)
	valid60 := m.WindowHistory[:0]
	rpm, tpm := 0, 0
	for _, samp := range m.WindowHistory {
		if samp.Timestamp.After(cutoff60s) {
			valid60 = append(valid60, samp)
			rpm++
			tpm += samp.Tokens
		}
	}
	m.WindowHistory = valid60
	m.RPM = rpm
	m.TPM = tpm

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
	onUsageLog = s.OnUsageLog
	s.Unlock()

	if onUsageLog != nil {
		onUsageLog(logEntry)
	}
	if onComplete != nil {
		onComplete(cleanModel, statusCode, usage, hasUsage)
	}
}

// RecalculateWindows refreshes rolling 60-second and 5-minute sliding metrics.
func (s *GatewayState) RecalculateWindows(now time.Time) {
	s.Lock()
	defer s.Unlock()
	s.recalculateWindowsLocked(now)
}

func (s *GatewayState) recalculateWindowsLocked(now time.Time) {
	cutoff60s := now.Add(-60 * time.Second)
	cutoff5m := now.Add(-5 * time.Minute)
	// 3-minute baseline window [now-4m, now-1m] compared against the most recent 1m for churn %.
	cutoffPrior3m := now.Add(-4 * time.Minute)

	for _, m := range s.Models {
		valid60 := m.WindowHistory[:0]
		rpm := 0
		tpm := 0
		for _, samp := range m.WindowHistory {
			if samp.Timestamp.After(cutoff60s) {
				valid60 = append(valid60, samp)
				rpm++
				tpm += samp.Tokens
			}
		}
		m.WindowHistory = valid60
		m.RPM = rpm
		m.TPM = tpm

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

// Snapshot recalculates rolling windows as of now and returns a thread-safe deep copy
// of live gateway metrics suitable for JSON serialization.
func (s *GatewayState) Snapshot(now time.Time, version string, port int) StatusSnapshot {
	s.Lock()
	defer s.Unlock()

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
		Models:              make(map[string]ModelSnapshot, len(s.Models)),
		HasDeprecatedModels: s.HasDeprecatedModels,
		DeprecatedModels:    depCopy,
		LastClientErr:       s.LastClientError,
		Last429RetryIn:      retryRemainingSec,
	}

	for name, m := range s.Models {
		snap.TotalRequests += m.TotalReqs
		snap.TotalTokens += m.TotalTokens
		snap.PromptTokens += m.PromptTokens
		snap.OutputTokens += m.OutputTokens
		snap.ThoughtsTokens += m.ThoughtsTokens
		snap.ToolUsePromptTokens += m.ToolUsePromptTokens
		snap.CachedTokens += m.CachedTokens

		snap.Models[name] = ModelSnapshot{
			Name:                m.Name,
			LastSeen:            m.LastSeen,
			TotalReqs:           m.TotalReqs,
			TotalTokens:         m.TotalTokens,
			PromptTokens:        m.PromptTokens,
			OutputTokens:        m.OutputTokens,
			ThoughtsTokens:      m.ThoughtsTokens,
			ToolUsePromptTokens: m.ToolUsePromptTokens,
			CachedTokens:        m.CachedTokens,
			RPM:                 m.RPM,
			TPM:                 m.TPM,
			RPD:                 m.RPD,
			ChurnPercent:        m.ChurnPercent,
		}
	}

	return snap
}

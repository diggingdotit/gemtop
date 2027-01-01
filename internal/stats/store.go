package stats

import (
	"encoding/json"
	"sort"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/fsutil"
	"gemtop/internal/terminal"
)

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state.json.
type DiskState struct {
	Date              string                   `json:"date"` // YYYY-MM-DD in Pacific Time (AI Studio daily RPD reset).
	RPDCounts         map[string]int           `json:"rpdCounts"`
	TotalReqs         map[string]int           `json:"totalReqs"`
	Tokens            map[string]int           `json:"tokens"`
	PromptTokens      map[string]int           `json:"promptTokens,omitempty"`
	OutputTokens      map[string]int           `json:"outputTokens,omitempty"`
	ThoughtsTokens    map[string]int           `json:"thoughtsTokens,omitempty"`
	CachedTokens      map[string]int           `json:"cachedTokens,omitempty"`
	SpendUSD          map[string]float64       `json:"spendUsd,omitempty"`
	SavedUSD          map[string]float64       `json:"savedUsd,omitempty"`
	Total2xx          int                      `json:"total2xx"`
	Total4xx          int                      `json:"total4xx"`
	Total429          int                      `json:"total429"`
	Total5xx          int                      `json:"total5xx"`
	AntigravityHourly []HourlyBucket           `json:"antigravity_hourly,omitempty"`
	AntigravityAlerts []AntigravityAlertRecord `json:"antigravity_alerts,omitempty"`
}

// StateStore manages atomic 0600 disk persistence and Pacific midnight rollover for GatewayState.
type StateStore struct {
	path  string
	loc   *time.Location
	nowFn func() time.Time
}

// NewStateStore constructs a StateStore writing to path and evaluating daily rollovers in loc.
func NewStateStore(path string, loc *time.Location) *StateStore {
	if loc == nil {
		loc = time.UTC
	}
	return &StateStore{
		path:  path,
		loc:   loc,
		nowFn: time.Now,
	}
}

// SetClock overrides the clock used by StateStore (primarily for deterministic testing).
func (st *StateStore) SetClock(fn func() time.Time) {
	if fn == nil {
		st.nowFn = time.Now
		return
	}
	st.nowFn = fn
}

func (st *StateStore) now() time.Time {
	if st != nil && st.nowFn != nil {
		return st.nowFn()
	}
	return time.Now()
}

// Save writes gateway metrics to disk atomically with permissions 0600.
func (st *StateStore) Save(state *GatewayState) error {
	if st == nil || st.path == "" || state == nil {
		return nil
	}
	loc := st.loc
	if loc == nil {
		loc = time.UTC
	}

	now := st.now()
	nowPacific := now.In(loc)
	todayStr := nowPacific.Format("2006-01-02")
	cutoff7d := now.Add(-7 * 24 * time.Hour)

	state.mu.RLock()
	proxySource := state.ProxyModels
	disk := DiskState{
		Date:           todayStr,
		RPDCounts:      make(map[string]int, len(proxySource)),
		TotalReqs:      make(map[string]int, len(proxySource)),
		Tokens:         make(map[string]int, len(proxySource)),
		PromptTokens:   make(map[string]int, len(proxySource)),
		OutputTokens:   make(map[string]int, len(proxySource)),
		ThoughtsTokens: make(map[string]int, len(proxySource)),
		CachedTokens:   make(map[string]int, len(proxySource)),
		SpendUSD:       make(map[string]float64, len(proxySource)),
		SavedUSD:       make(map[string]float64, len(proxySource)),
		Total2xx:       state.Total2xx,
		Total4xx:       state.Total4xx,
		Total429:       state.Total429,
		Total5xx:       state.Total5xx,
	}
	for name, m := range proxySource {
		disk.RPDCounts[name] = m.RPD
		disk.TotalReqs[name] = m.TotalReqs
		disk.Tokens[name] = m.TotalTokens
		if m.PromptTokens > 0 {
			disk.PromptTokens[name] = m.PromptTokens
		}
		if m.OutputTokens > 0 {
			disk.OutputTokens[name] = m.OutputTokens
		}
		if m.ThoughtsTokens > 0 {
			disk.ThoughtsTokens[name] = m.ThoughtsTokens
		}
		if m.CachedTokens > 0 {
			disk.CachedTokens[name] = m.CachedTokens
		}
		if m.SpendUSD > 0 {
			disk.SpendUSD[name] = m.SpendUSD
		}
		if m.SavedUSD > 0 {
			disk.SavedUSD[name] = m.SavedUSD
		}
	}
	if len(state.antigravityBuckets) > 0 {
		buckets := make([]HourlyBucket, 0, len(state.antigravityBuckets))
		for _, b := range state.antigravityBuckets {
			if !time.Unix(b.HourUnix, 0).Add(time.Hour).Before(cutoff7d) {
				buckets = append(buckets, *b)
			}
		}
		sort.Slice(buckets, func(i, j int) bool {
			if buckets[i].HourUnix != buckets[j].HourUnix {
				return buckets[i].HourUnix < buckets[j].HourUnix
			}
			return buckets[i].Model < buckets[j].Model
		})
		if len(buckets) > maxAntigravityBuckets {
			buckets = buckets[len(buckets)-maxAntigravityBuckets:]
		}
		disk.AntigravityHourly = buckets
	}
	if len(state.antigravityAlerted) > 0 {
		alerts := make([]AntigravityAlertRecord, 0, len(state.antigravityAlerted))
		for _, rec := range state.antigravityAlerted {
			if !rec.ResetTime.IsZero() && !now.Before(rec.ResetTime) {
				continue
			}
			alerts = append(alerts, rec)
		}
		sort.Slice(alerts, func(i, j int) bool {
			if alerts[i].Pool != alerts[j].Pool {
				return alerts[i].Pool < alerts[j].Pool
			}
			if alerts[i].Window != alerts[j].Window {
				return alerts[i].Window < alerts[j].Window
			}
			return alerts[i].ResetTime.Before(alerts[j].ResetTime)
		})
		disk.AntigravityAlerts = alerts
	}
	state.mu.RUnlock()

	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}

	return fsutil.WriteFileAtomic0600(st.path, data)
}

// Load reads bounded, validated same-day session statistics from disk into state.
// When the persisted file is from a previous Pacific date, it starts with a clean daily slate
// so stale historical models do not repopulate the dashboard with zero traffic.
func (st *StateStore) Load(state *GatewayState) {
	if st == nil || st.path == "" || state == nil {
		return
	}
	loc := st.loc
	if loc == nil {
		loc = time.UTC
	}

	data, readErr := fsutil.ReadBoundedRegularFile(st.path, maxDiskStateBytes)
	if readErr != nil {
		return
	}

	var disk DiskState
	if err := json.Unmarshal(data, &disk); err != nil {
		return
	}

	now := st.now()
	cutoff7d := now.Add(-7 * 24 * time.Hour)

	// Restore rolling 7-day Antigravity hourly buckets independently of Pacific midnight rollover.
	if len(disk.AntigravityHourly) > 0 {
		state.mu.Lock()
		if state.antigravityBuckets == nil {
			state.antigravityBuckets = make(map[hourlyKey]*HourlyBucket)
		}
		for _, raw := range disk.AntigravityHourly {
			if raw.Turns <= 0 && raw.Tokens <= 0 {
				continue
			}
			if time.Unix(raw.HourUnix, 0).Add(time.Hour).Before(cutoff7d) {
				continue
			}
			if terminal.SanitizeTerminalString(raw.Model) != raw.Model {
				continue
			}
			norm := config.NormalizeModelID(raw.Model)
			if !config.IsValidModelID(norm) {
				continue
			}
			if len(state.antigravityBuckets) >= maxAntigravityBuckets {
				break
			}
			key := hourlyKey{hourUnix: raw.HourUnix, model: norm}
			b, exists := state.antigravityBuckets[key]
			if !exists {
				b = &HourlyBucket{HourUnix: raw.HourUnix, Model: norm}
				state.antigravityBuckets[key] = b
			}
			b.Turns += max(0, raw.Turns)
			b.Tokens += max(0, raw.Tokens)
			b.Prompt += max(0, raw.Prompt)
			b.Output += max(0, raw.Output)
			b.Thoughts += max(0, raw.Thoughts)
			b.Cached += max(0, raw.Cached)
		}
		state.mu.Unlock()
	}

	// Restore edge-triggered Antigravity alert records independently of Pacific midnight rollover.
	if len(disk.AntigravityAlerts) > 0 {
		state.mu.Lock()
		if state.antigravityAlerted == nil {
			state.antigravityAlerted = make(map[alertWindowKey]AntigravityAlertRecord)
		}
		for _, raw := range disk.AntigravityAlerts {
			if !raw.ResetTime.IsZero() && !now.Before(raw.ResetTime) {
				continue
			}
			if raw.Pool == "" || (raw.Window != "5h" && raw.Window != "7d") || (raw.Severity != "warn" && raw.Severity != "crit") {
				continue
			}
			if terminal.SanitizeTerminalString(raw.Pool) != raw.Pool {
				continue
			}
			key := alertWindowKey{
				pool:      raw.Pool,
				window:    raw.Window,
				resetUnix: raw.ResetTime.UTC().Unix(),
			}
			state.antigravityAlerted[key] = raw
		}
		state.mu.Unlock()
	}

	todayStr := now.In(loc).Format("2006-01-02")
	if disk.Date != todayStr {
		// Previous Pacific day's AI Studio state: start fresh instead of reviving stale models.
		return
	}

	type restoredModel struct {
		name     string
		rpd      int
		reqs     int
		tokens   int
		prompt   int
		output   int
		thoughts int
		cached   int
		spendUSD float64
		savedUSD float64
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
		prompt := max(0, disk.PromptTokens[rawName])
		output := max(0, disk.OutputTokens[rawName])
		thoughts := max(0, disk.ThoughtsTokens[rawName])
		cached := max(0, disk.CachedTokens[rawName])
		spend := disk.SpendUSD[rawName]
		if spend < 0 {
			spend = 0
		}
		saved := disk.SavedUSD[rawName]
		if saved < 0 {
			saved = 0
		}
		if existing, ok := merged[norm]; ok {
			existing.rpd += rpd
			existing.reqs += reqs
			existing.tokens += toks
			existing.prompt += prompt
			existing.output += output
			existing.thoughts += thoughts
			existing.cached += cached
			existing.spendUSD += spend
			existing.savedUSD += saved
		} else {
			merged[norm] = &restoredModel{
				name:     norm,
				rpd:      rpd,
				reqs:     reqs,
				tokens:   toks,
				prompt:   prompt,
				output:   output,
				thoughts: thoughts,
				cached:   cached,
				spendUSD: spend,
				savedUSD: saved,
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

	state.mu.Lock()
	defer state.mu.Unlock()

	if state.ProxyModels == nil {
		state.ProxyModels = make(map[string]*ModelStats)
	}
	state.Total2xx = max(0, disk.Total2xx)
	state.Total4xx = max(0, disk.Total4xx)
	state.Total429 = max(0, disk.Total429)
	state.Total5xx = max(0, disk.Total5xx)

	for _, entry := range ordered {
		pm, pmExists := state.ProxyModels[entry.name]
		if !pmExists {
			if len(state.ProxyModels) >= maxTrackedModels {
				continue
			}
			pm = &ModelStats{
				Name:     entry.name,
				LastSeen: now,
				Samples:  make([]RequestSample, 0),
			}
			state.ProxyModels[entry.name] = pm
		}
		pm.RPD = entry.rpd
		pm.TotalReqs = entry.reqs
		pm.TotalTokens = entry.tokens
		pm.PromptTokens = entry.prompt
		pm.OutputTokens = entry.output
		pm.ThoughtsTokens = entry.thoughts
		pm.CachedTokens = entry.cached
		pm.SpendUSD = entry.spendUSD
		pm.SavedUSD = entry.savedUSD
		state.flagModelIfDeprecatedLocked(entry.name)
	}
}

func resetDailyModelStats(m *ModelStats) {
	if m == nil {
		return
	}
	m.RPD = 0
	m.TotalReqs = 0
	m.TotalTokens = 0
	m.PromptTokens = 0
	m.OutputTokens = 0
	m.ThoughtsTokens = 0
	m.ToolUsePromptTokens = 0
	m.CachedTokens = 0
	m.SpendUSD = 0
	m.SavedUSD = 0
}

// CheckMidnightRollover resets daily AI Studio counters, status totals, and RPD
// when the configured timezone date changes, while preserving Antigravity's
// rolling 5h/7d hourly buckets.
func (st *StateStore) CheckMidnightRollover(state *GatewayState, lastDate *string) {
	if st == nil || state == nil || lastDate == nil {
		return
	}
	loc := st.loc
	if loc == nil {
		loc = time.UTC
	}
	currentDate := st.now().In(loc).Format("2006-01-02")

	if *lastDate != "" && *lastDate != currentDate {
		now := st.now()
		cutoff7d := now.Add(-7 * 24 * time.Hour)
		state.mu.Lock()
		for name, m := range state.ProxyModels {
			refreshModelWindows(m, now)
			if len(m.Samples) == 0 {
				delete(state.ProxyModels, name)
			} else {
				resetDailyModelStats(m)
			}
		}
		for name, m := range state.AntigravityModels {
			refreshModelWindows(m, now)
			if len(m.Samples) == 0 && !m.LastSeen.IsZero() && m.LastSeen.Before(cutoff7d) {
				delete(state.AntigravityModels, name)
			} else {
				m.RPD = 0
			}
		}
		state.Total2xx = 0
		state.Total4xx = 0
		state.Total429 = 0
		state.Total5xx = 0
		state.mu.Unlock()
		_ = st.Save(state)
	}
	*lastDate = currentDate
}

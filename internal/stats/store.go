package stats

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/terminal"
)

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state.json.
type DiskState struct {
	Date              string             `json:"date"` // YYYY-MM-DD in Pacific Time (AI Studio daily RPD reset).
	RPDCounts         map[string]int     `json:"rpdCounts"`
	TotalReqs         map[string]int     `json:"totalReqs"`
	Tokens            map[string]int     `json:"tokens"`
	PromptTokens      map[string]int     `json:"promptTokens,omitempty"`
	OutputTokens      map[string]int     `json:"outputTokens,omitempty"`
	ThoughtsTokens    map[string]int     `json:"thoughtsTokens,omitempty"`
	CachedTokens      map[string]int     `json:"cachedTokens,omitempty"`
	SpendUSD          map[string]float64 `json:"spendUsd,omitempty"`
	SavedUSD          map[string]float64 `json:"savedUsd,omitempty"`
	Total2xx          int                `json:"total2xx"`
	Total4xx          int                `json:"total4xx"`
	Total429          int                `json:"total429"`
	Total5xx          int                `json:"total5xx"`
	AntigravityHourly []HourlyBucket     `json:"antigravity_hourly,omitempty"`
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
	disk := DiskState{
		Date:           todayStr,
		RPDCounts:      make(map[string]int, len(state.Models)),
		TotalReqs:      make(map[string]int, len(state.Models)),
		Tokens:         make(map[string]int, len(state.Models)),
		PromptTokens:   make(map[string]int, len(state.Models)),
		OutputTokens:   make(map[string]int, len(state.Models)),
		ThoughtsTokens: make(map[string]int, len(state.Models)),
		CachedTokens:   make(map[string]int, len(state.Models)),
		SpendUSD:       make(map[string]float64, len(state.Models)),
		SavedUSD:       make(map[string]float64, len(state.Models)),
		Total2xx:       state.Total2xx,
		Total4xx:       state.Total4xx,
		Total429:       state.Total429,
		Total5xx:       state.Total5xx,
	}
	for name, m := range state.Models {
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
	state.mu.RUnlock()

	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return err
	}

	dir := filepath.Dir(st.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".gemtop-state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // Clean up if rename fails.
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
	return os.Rename(tmpName, st.path)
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

	clean := filepath.Clean(st.path)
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

	if state.Models == nil {
		state.Models = make(map[string]*ModelStats)
	}
	if state.ProxyModels == nil {
		state.ProxyModels = make(map[string]*ModelStats)
	}
	state.Total2xx = max(0, disk.Total2xx)
	state.Total4xx = max(0, disk.Total4xx)
	state.Total429 = max(0, disk.Total429)
	state.Total5xx = max(0, disk.Total5xx)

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
				History10m:    make([]RequestSample, 0),
			}
			state.Models[entry.name] = m
		}
		m.RPD = entry.rpd
		m.TotalReqs = entry.reqs
		m.TotalTokens = entry.tokens
		m.PromptTokens = entry.prompt
		m.OutputTokens = entry.output
		m.ThoughtsTokens = entry.thoughts
		m.CachedTokens = entry.cached
		m.SpendUSD = entry.spendUSD
		m.SavedUSD = entry.savedUSD
		pm, pmExists := state.ProxyModels[entry.name]
		if !pmExists && len(state.ProxyModels) < maxTrackedModels {
			pm = &ModelStats{
				Name:          entry.name,
				LastSeen:      now,
				WindowHistory: make([]RequestSample, 0),
				History5m:     make([]RequestSample, 0),
				History10m:    make([]RequestSample, 0),
			}
			state.ProxyModels[entry.name] = pm
		}
		if pm != nil {
			pm.RPD = entry.rpd
			pm.TotalReqs = entry.reqs
			pm.TotalTokens = entry.tokens
			pm.PromptTokens = entry.prompt
			pm.OutputTokens = entry.output
			pm.ThoughtsTokens = entry.thoughts
			pm.CachedTokens = entry.cached
			pm.SpendUSD = entry.spendUSD
			pm.SavedUSD = entry.savedUSD
		}
		state.flagModelIfDeprecatedLocked(entry.name)
	}
}

// CheckMidnightRollover resets daily RPD counters and flushes state when the configured timezone date changes.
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
		state.mu.Lock()
		for _, m := range state.Models {
			m.RPD = 0
		}
		for _, m := range state.ProxyModels {
			m.RPD = 0
		}
		for _, m := range state.AntigravityModels {
			m.RPD = 0
		}
		state.mu.Unlock()
		_ = st.Save(state)
	}
	*lastDate = currentDate
}

// SaveDiskState writes gateway metrics to disk atomically with permissions 0600.
func SaveDiskState(state *GatewayState, stateFile string, loc *time.Location) error {
	st := NewStateStore(stateFile, loc)
	if state != nil && state.nowFn != nil {
		st.SetClock(state.nowFn)
	}
	return st.Save(state)
}

// LoadDiskState loads bounded, validated same-day session statistics from stateFile.
func LoadDiskState(state *GatewayState, stateFile string, loc *time.Location) {
	st := NewStateStore(stateFile, loc)
	if state != nil && state.nowFn != nil {
		st.SetClock(state.nowFn)
	}
	st.Load(state)
}

// CheckPacificMidnightRollover resets daily RPD counters when Pacific date changes.
func CheckPacificMidnightRollover(state *GatewayState, lastDate *string, loc *time.Location, stateFile string) {
	st := NewStateStore(stateFile, loc)
	if state != nil && state.nowFn != nil {
		st.SetClock(state.nowFn)
	}
	st.CheckMidnightRollover(state, lastDate)
}

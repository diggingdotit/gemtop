package stats

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"gemtop/internal/config"
)

func TestSlidingWindowAndChurn(t *testing.T) {
	state := &GatewayState{
		ProxyModels: make(map[string]*ModelStats),
	}

	model := "gemini-3.8-flash"
	now := time.Now()

	// Simulate 10 requests over the last 30 seconds
	for i := 0; i < 10; i++ {
		usage := UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 15, TotalTokenCount: 25}
		state.RecordCompletion(model, 200, usage, true, 0, "")
	}

	state.RecalculateWindows(now)

	m := state.ProxyModels[model]
	if m == nil {
		t.Fatalf("expected model stats for %s", model)
	}
	if m.RPM != 10 {
		t.Errorf("expected RPM=10, got %d", m.RPM)
	}
	if m.TPM != 250 {
		t.Errorf("expected TPM=250, got %d", m.TPM)
	}
	if m.TotalReqs != 10 {
		t.Errorf("expected TotalReqs=10, got %d", m.TotalReqs)
	}
	if m.RPD != 10 {
		t.Errorf("expected RPD=10, got %d", m.RPD)
	}
}

func TestConfigWarningAndSpend10mWarnThreshold(t *testing.T) {
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.nowFn = func() time.Time { return now }
	state.SetConfigWarning("invalid JSON\x1b[31m in ~/.gemtop.json\n")
	state.SetSpend10mWarnUSD(1.0)

	// Record 1M prompt tokens on gemini-4-neon ($3.00 / 1M -> $3.00 > $1.00 threshold).
	state.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount: 1_000_000,
		TotalTokenCount:  1_000_000,
	}, true, 0, "")
	state.RecalculateWindows(now)

	dv := state.DashboardView(now)
	if strings.Contains(dv.ConfigWarning, "\x1b") || strings.Contains(dv.ConfigWarning, "\n") {
		t.Fatalf("ConfigWarning not sanitized: %q", dv.ConfigWarning)
	}
	if !strings.Contains(dv.ConfigWarning, "invalid JSON") {
		t.Fatalf("ConfigWarning = %q; want substring %q", dv.ConfigWarning, "invalid JSON")
	}
	if dv.Spend10mWarnUSD != 1.0 {
		t.Fatalf("DashboardView Spend10mWarnUSD = %v; want 1.0", dv.Spend10mWarnUSD)
	}

	ss := state.Snapshot(now, "1.20270102.1", 8080)
	if !ss.Spend10mWarnExceeded {
		t.Fatalf("expected Spend10mWarnExceeded=true when spend=%.2f >= warn=%.2f", ss.Spend10mUSD, ss.Spend10mWarnUSD)
	}
	if ss.ConfigWarning == "" {
		t.Fatal("expected ConfigWarning in StatusSnapshot")
	}

	// On free profile, spend warning must never fire.
	state.CurrentProfile = "free"
	ssFree := state.Snapshot(now, "1.20270102.1", 8080)
	if ssFree.Spend10mWarnExceeded {
		t.Fatal("expected Spend10mWarnExceeded=false on free profile")
	}
}

func TestAtomicDiskSaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, ".gemtop-state.json")
	loc := time.FixedZone("PST", -8*3600)

	state := &GatewayState{
		ProxyModels: make(map[string]*ModelStats),
		Total2xx:    42,
		Total4xx:    2,
		Total429:    1,
		Total5xx:    0,
	}

	state.ProxyModels["gemini-3.8-flash"] = &ModelStats{
		Name:        "gemini-3.8-flash",
		RPD:         120,
		TotalReqs:   500,
		TotalTokens: 100000,
	}

	store := NewStateStore(stateFile, loc)
	if err := store.Save(state); err != nil {
		t.Fatalf("StateStore.Save failed: %v", err)
	}

	// Verify file exists and has 0600 permissions
	fi, err := os.Stat(stateFile)
	if err != nil {
		t.Fatalf("failed to stat state file: %v", err)
	}
	if fi.Mode().Perm() != 0600 {
		t.Errorf("expected 0600 permissions, got %v", fi.Mode().Perm())
	}

	// Create new state and load
	loadedState := &GatewayState{
		ProxyModels: make(map[string]*ModelStats),
	}
	store.Load(loadedState)

	if loadedState.Total2xx != 42 {
		t.Errorf("expected Total2xx 42, got %d", loadedState.Total2xx)
	}
	m := loadedState.ProxyModels["gemini-3.8-flash"]
	if m == nil {
		t.Fatalf("expected loaded model stats")
	}
	if m.RPD != 120 {
		t.Errorf("expected RPD 120, got %d", m.RPD)
	}
	if m.TotalTokens != 100000 {
		t.Errorf("expected TotalTokens 100000, got %d", m.TotalTokens)
	}
}

func TestPacificMidnightRollover(t *testing.T) {
	loc := time.FixedZone("PST", -8*3600)
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, "state.json")

	state := &GatewayState{
		ProxyModels: make(map[string]*ModelStats),
	}
	state.ProxyModels["gemini-3.8-flash"] = &ModelStats{
		Name: "gemini-3.8-flash",
		RPD:  150,
	}

	lastDate := "2026-10-08" // Old date
	NewStateStore(stateFile, loc).CheckMidnightRollover(state, &lastDate)

	state.mu.RLock()
	if _, exists := state.ProxyModels["gemini-3.8-flash"]; exists {
		t.Errorf("expected idle yesterday proxy model to be pruned after rollover, still present: %+v", state.ProxyModels["gemini-3.8-flash"])
	}
	state.mu.RUnlock()
}

func TestStorageDurabilityWithSync(t *testing.T) {
	tmpDir := t.TempDir()
	stateFilePath := filepath.Join(tmpDir, "state.json")
	loc := time.UTC

	gState := &GatewayState{
		Total2xx:    42,
		ProxyModels: make(map[string]*ModelStats),
	}
	if err := NewStateStore(stateFilePath, loc).Save(gState); err != nil {
		t.Fatalf("StateStore.Save failed: %v", err)
	}

	stateData, err := os.ReadFile(stateFilePath)
	if err != nil {
		t.Fatalf("failed to read persisted state file: %v", err)
	}
	var loadedDisk DiskState
	if err := json.Unmarshal(stateData, &loadedDisk); err != nil {
		t.Fatalf("failed to parse persisted state: %v", err)
	}
	if loadedDisk.Total2xx != 42 {
		t.Errorf("expected Total2xx = 42, got %d", loadedDisk.Total2xx)
	}
}

func TestLoadDiskStatePrunesPreviousDayModels(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, ".gemtop-state.json")
	loc := time.FixedZone("PST", -8*3600)

	yesterday := time.Now().In(loc).AddDate(0, 0, -1).Format("2006-01-02")
	stale := DiskState{
		Date:      yesterday,
		RPDCounts: map[string]int{"gemini-2.0-flash": 25},
		TotalReqs: map[string]int{"gemini-2.0-flash": 25},
		Tokens:    map[string]int{"gemini-2.0-flash": 50000},
		Total2xx:  25,
		Total4xx:  3,
	}
	raw, err := json.Marshal(stale)
	if err != nil {
		t.Fatalf("failed to marshal stale state: %v", err)
	}
	if err := os.WriteFile(stateFile, raw, 0600); err != nil {
		t.Fatalf("failed to write stale state file: %v", err)
	}

	loaded := &GatewayState{ProxyModels: make(map[string]*ModelStats)}
	NewStateStore(stateFile, loc).Load(loaded)

	if len(loaded.ProxyModels) != 0 {
		t.Errorf("expected 0 models loaded from previous day's state, got %d (%v)", len(loaded.ProxyModels), loaded.ProxyModels)
	}
	if loaded.Total2xx != 0 || loaded.Total4xx != 0 {
		t.Errorf("expected zeroed status counters from previous day's state, got 2xx=%d 4xx=%d", loaded.Total2xx, loaded.Total4xx)
	}
}

func TestLoadDiskStateSkipsZeroRPDModelsSameDay(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, ".gemtop-state.json")
	loc := time.FixedZone("PST", -8*3600)

	today := time.Now().In(loc).Format("2006-01-02")
	sameDay := DiskState{
		Date: today,
		RPDCounts: map[string]int{
			"gemini-4-neon":    12,
			"gemini-2.0-flash": 0,
		},
		TotalReqs: map[string]int{
			"gemini-4-neon":    12,
			"gemini-2.0-flash": 50,
		},
		Tokens: map[string]int{
			"gemini-4-neon":    24000,
			"gemini-2.0-flash": 90000,
		},
		Total2xx: 12,
	}
	raw, err := json.Marshal(sameDay)
	if err != nil {
		t.Fatalf("failed to marshal same-day state: %v", err)
	}
	if err := os.WriteFile(stateFile, raw, 0600); err != nil {
		t.Fatalf("failed to write same-day state file: %v", err)
	}

	loaded := &GatewayState{ProxyModels: make(map[string]*ModelStats)}
	NewStateStore(stateFile, loc).Load(loaded)

	if _, exists := loaded.ProxyModels["gemini-2.0-flash"]; exists {
		t.Errorf("expected zero-RPD ghost model gemini-2.0-flash to be skipped")
	}
	m, ok := loaded.ProxyModels["gemini-4-neon"]
	if !ok || m.RPD != 12 || m.TotalTokens != 24000 {
		t.Errorf("expected active gemini-4-neon to be loaded with RPD=12, Tokens=24000, got %+v", m)
	}
}

func TestGatewayStateReset(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, "state.json")
	loc := time.UTC

	clearedCallbackFired := false
	state := &GatewayState{
		ProxyModels:     make(map[string]*ModelStats),
		Total2xx:        10,
		Total4xx:        2,
		Total429:        1,
		Total5xx:        1,
		LastClientError: "bad key",
	}
	state.ProxyModels["gemini-4-neon"] = &ModelStats{
		Name:        "gemini-4-neon",
		RPD:         10,
		TotalReqs:   10,
		TotalTokens: 5000,
	}
	state.OnClear = func() {
		clearedCallbackFired = true
		_ = NewStateStore(stateFile, loc).Save(state)
	}

	state.Reset()

	if !clearedCallbackFired {
		t.Errorf("expected OnClear callback to be invoked on Reset")
	}
	if len(state.ProxyModels) != 0 {
		t.Errorf("expected 0 models after Reset, got %d", len(state.ProxyModels))
	}
	if state.Total2xx != 0 || state.Total4xx != 0 || state.Total429 != 0 || state.Total5xx != 0 || state.LastClientError != "" {
		t.Errorf("expected all gateway counters and errors cleared after Reset")
	}

	raw, err := os.ReadFile(stateFile)
	if err != nil {
		t.Fatalf("expected OnClear to flush state file: %v", err)
	}
	var disk DiskState
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("failed to parse flushed state: %v", err)
	}
	if len(disk.RPDCounts) != 0 || disk.Total2xx != 0 {
		t.Errorf("expected empty persisted DiskState after Reset, got %+v", disk)
	}
}

func TestGatewayStateSnapshot(t *testing.T) {
	now := time.Now()
	state := &GatewayState{
		ProxyModels:    make(map[string]*ModelStats),
		StartTime:      now.Add(-42 * time.Second),
		CurrentProfile: "paid",
	}

	// Empty snapshot should encode models as empty non-nil map.
	emptySnap := state.Snapshot(now, "1.20270102.1", 8080)
	if emptySnap.Models == nil || len(emptySnap.Models) != 0 {
		t.Fatalf("expected non-nil empty Models map, got %#v", emptySnap.Models)
	}
	if emptySnap.UptimeSeconds != 42 {
		t.Errorf("UptimeSeconds = %d; want 42", emptySnap.UptimeSeconds)
	}

	// Record completions and take live snapshot without calling RecalculateWindows separately.
	state.RecordCompletion("gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount:        100,
		CandidatesTokenCount:    50,
		TotalTokenCount:         150,
		CachedContentTokenCount: 20,
	}, true, 0, "")
	state.RecordCompletion("gemini-4-carbon", 429, UsageMetadata{}, false, 15*time.Second, "429 Too Many Requests")

	snap := state.Snapshot(time.Now(), "1.20270102.1", 8081)
	if snap.Version != "1.20270102.1" || snap.Port != 8081 || snap.Profile != "paid" {
		t.Errorf("unexpected snapshot metadata: %+v", snap)
	}
	if snap.TotalRequests != 2 || snap.TotalTokens != 150 || snap.PromptTokens != 100 || snap.OutputTokens != 50 || snap.CachedTokens != 20 {
		t.Errorf("unexpected aggregate totals: %+v", snap)
	}
	if snap.StatusCounts.Total2xx != 1 || snap.StatusCounts.Total4xx != 1 || snap.StatusCounts.Total429 != 1 || snap.StatusCounts.Total5xx != 0 {
		t.Errorf("unexpected status counts: %+v", snap.StatusCounts)
	}
	if snap.Last429RetryIn != 15 || snap.LastClientErr != "429 Too Many Requests" {
		t.Errorf("unexpected error metadata: retry=%d err=%q", snap.Last429RetryIn, snap.LastClientErr)
	}
	neon, ok := snap.Models["gemini-4-neon"]
	if !ok {
		t.Fatalf("expected gemini-4-neon in snapshot models")
	}
	if neon.RPM != 1 || neon.TPM != 150 || neon.RPD != 1 || neon.TotalReqs != 1 || neon.TotalTokens != 150 {
		t.Errorf("unexpected neon snapshot: %+v", neon)
	}
}

func TestRecordCompletionThinkingAndToolUseTokens(t *testing.T) {
	state := NewGatewayState("paid", false, nil)

	// 1. Thinking + tool-use prompt tokens with explicit TotalTokenCount.
	state.RecordCompletion("gemini-5.2-pro-thinking", 200, UsageMetadata{
		PromptTokenCount:        100,
		ToolUsePromptTokenCount: 25,
		CandidatesTokenCount:    75,
		ThoughtsTokenCount:      300,
		CachedContentTokenCount: 40,
		TotalTokenCount:         500,
	}, true, 0, "")

	m := state.ProxyModels["gemini-5.2-pro-thinking"]
	if m == nil {
		t.Fatalf("expected gemini-5.2-pro-thinking to be recorded")
	}
	if m.PromptTokens != 125 || m.ToolUsePromptTokens != 25 {
		t.Errorf("expected PromptTokens=125 (100+25), ToolUsePromptTokens=25; got prompt=%d tool=%d", m.PromptTokens, m.ToolUsePromptTokens)
	}
	if m.OutputTokens != 375 || m.ThoughtsTokens != 300 {
		t.Errorf("expected OutputTokens=375 (75+300), ThoughtsTokens=300; got out=%d thoughts=%d", m.OutputTokens, m.ThoughtsTokens)
	}
	if m.TotalTokens != 500 || m.CachedTokens != 40 {
		t.Errorf("expected TotalTokens=500, CachedTokens=40; got total=%d cached=%d", m.TotalTokens, m.CachedTokens)
	}

	// 2. Fallback total calculation when TotalTokenCount is omitted (0) + negative guard.
	state.RecordCompletion("gemini-5.2-pro-thinking", 200, UsageMetadata{
		PromptTokenCount:        20,
		ToolUsePromptTokenCount: 10,
		CandidatesTokenCount:    15,
		ThoughtsTokenCount:      55,
		CachedContentTokenCount: -5,
		TotalTokenCount:         0,
	}, true, 0, "")

	if m.TotalTokens != 600 || m.ThoughtsTokens != 355 || m.CachedTokens != 40 {
		t.Errorf("unexpected cumulative counts after fallback total: %+v", m)
	}

	snap := state.Snapshot(time.Now(), "0.8.6", 8080)
	if snap.ThoughtsTokens != 355 || snap.Models["gemini-5.2-pro-thinking"].ThoughtsTokens != 355 {
		t.Errorf("expected Snapshot to report ThoughtsTokens=355, got agg=%d model=%d",
			snap.ThoughtsTokens, snap.Models["gemini-5.2-pro-thinking"].ThoughtsTokens)
	}
}

func TestLiveTrafficDeprecationAndReset(t *testing.T) {
	// 1. Zero-config mode: starts clean, Gemini 5+ stays clean, deprecated traffic flags warning, Reset() clears it.
	zeroCfgState := NewGatewayState("paid", false, nil)
	zeroCfgState.RecordCompletion("gemini-5-ultra", 200, UsageMetadata{TotalTokenCount: 50}, true, 0, "")
	if zeroCfgState.HasDeprecatedModels || len(zeroCfgState.DeprecatedModels) != 0 {
		t.Fatalf("expected gemini-5-ultra NOT to flag deprecation: has=%v models=%v",
			zeroCfgState.HasDeprecatedModels, zeroCfgState.DeprecatedModels)
	}

	zeroCfgState.RecordCompletion("models/GEMINI-4-ARGON", 200, UsageMetadata{TotalTokenCount: 30}, true, 0, "")
	zeroCfgState.RecordCompletion("gemini-pro", 200, UsageMetadata{TotalTokenCount: 20}, true, 0, "")
	if !zeroCfgState.HasDeprecatedModels {
		t.Fatalf("expected live traffic to gemini-4-argon and gemini-pro to flag HasDeprecatedModels=true")
	}
	wantLive := []string{"gemini-4-argon", "gemini-pro"}
	if !reflect.DeepEqual(zeroCfgState.DeprecatedModels, wantLive) {
		t.Errorf("DeprecatedModels = %v; want %v", zeroCfgState.DeprecatedModels, wantLive)
	}

	snap := zeroCfgState.Snapshot(time.Now(), "0.8.6", 8080)
	if !snap.HasDeprecatedModels || !reflect.DeepEqual(snap.DeprecatedModels, wantLive) {
		t.Errorf("Snapshot deprecation = (%v, %v); want (true, %v)", snap.HasDeprecatedModels, snap.DeprecatedModels, wantLive)
	}

	zeroCfgState.Reset()
	if zeroCfgState.HasDeprecatedModels || len(zeroCfgState.DeprecatedModels) != 0 {
		t.Errorf("expected Reset() in zero-config mode to clear live deprecation flags, got has=%v models=%v",
			zeroCfgState.HasDeprecatedModels, zeroCfgState.DeprecatedModels)
	}

	// 2. Config-drift mode: Reset() clears live-traffic deprecated models while preserving config-level drift models.
	cfgState := NewGatewayState("paid", true, []string{"gemini-1.5-flash"})
	cfgState.RecordCompletion("gemini-4-argon", 200, UsageMetadata{TotalTokenCount: 10}, true, 0, "")
	wantCombined := []string{"gemini-1.5-flash", "gemini-4-argon"}
	if !reflect.DeepEqual(cfgState.DeprecatedModels, wantCombined) {
		t.Errorf("combined DeprecatedModels = %v; want %v", cfgState.DeprecatedModels, wantCombined)
	}
	cfgState.Reset()
	wantPreserved := []string{"gemini-1.5-flash"}
	if !cfgState.HasDeprecatedModels || !reflect.DeepEqual(cfgState.DeprecatedModels, wantPreserved) {
		t.Errorf("after Reset(), expected config drift %v preserved, got has=%v models=%v",
			wantPreserved, cfgState.HasDeprecatedModels, cfgState.DeprecatedModels)
	}

	// 3. LastClientError sanitization and UTF-8 rune-safe truncation in RecordCompletion.
	zeroCfgState.RecordCompletion("gemini-4-neon", 400, UsageMetadata{}, false, 0,
		"400 Bad Request \x1b[31m\u202e"+strings.Repeat("あ", 100))
	if strings.ContainsRune(zeroCfgState.LastClientError, '\x1b') || strings.ContainsRune(zeroCfgState.LastClientError, '\u202e') {
		t.Errorf("expected terminal controls stripped from LastClientError, got %q", zeroCfgState.LastClientError)
	}
	if !utf8.ValidString(zeroCfgState.LastClientError) || len([]rune(zeroCfgState.LastClientError)) > maxClientErrorRunes {
		t.Errorf("expected valid UTF-8 rune-bounded LastClientError, got len=%d %q",
			len([]rune(zeroCfgState.LastClientError)), zeroCfgState.LastClientError)
	}
}

func TestLoadDiskStateBoundsNormalizationAndSanitization(t *testing.T) {
	tmpDir := t.TempDir()
	loc := time.UTC
	today := time.Now().In(loc).Format("2006-01-02")

	// 1. Oversized (> 1 MB) state file is safely rejected.
	hugeFile := filepath.Join(tmpDir, "huge-state.json")
	hugePayload := append([]byte(`{"date":"`+today+`","pad":"`), bytes.Repeat([]byte("x"), maxDiskStateBytes+1024)...)
	hugePayload = append(hugePayload, []byte(`"}`)...)
	if err := os.WriteFile(hugeFile, hugePayload, 0600); err != nil {
		t.Fatalf("failed to write huge state file: %v", err)
	}
	hugeState := NewGatewayState("paid", false, nil)
	NewStateStore(hugeFile, loc).Load(hugeState)
	if len(hugeState.ProxyModels) != 0 {
		t.Errorf("expected oversized state file to be ignored, got %d models", len(hugeState.ProxyModels))
	}

	// 2. Sanitization, case normalization/merging, 64-model cardinality cap, and same-day deprecated flagging.
	normFile := filepath.Join(tmpDir, "norm-state.json")
	disk := DiskState{
		Date:      today,
		RPDCounts: make(map[string]int),
		TotalReqs: make(map[string]int),
		Tokens:    make(map[string]int),
		Total2xx:  -10, // negative tampered value must clamp to 0
	}
	disk.RPDCounts["GEMINI-4-NEON"] = 5
	disk.Tokens["GEMINI-4-NEON"] = 500
	disk.RPDCounts["gemini-4-neon"] = 7
	disk.Tokens["gemini-4-neon"] = 700
	disk.RPDCounts["gemini-4-argon"] = 3
	disk.Tokens["gemini-4-argon"] = 100000
	disk.RPDCounts[".."] = 10
	disk.RPDCounts["-bad"] = 10
	disk.RPDCounts["bad\x1b[31mmodel"] = 10

	for i := 0; i < 80; i++ {
		mName := fmt.Sprintf("gemini-5-variant-%02d", i)
		disk.RPDCounts[mName] = 1
		disk.Tokens[mName] = i + 1
	}

	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatalf("failed to marshal disk state: %v", err)
	}
	if err := os.WriteFile(normFile, raw, 0600); err != nil {
		t.Fatalf("failed to write norm state file: %v", err)
	}

	loaded := NewGatewayState("paid", false, nil)
	NewStateStore(normFile, loc).Load(loaded)

	if len(loaded.ProxyModels) != maxTrackedModels {
		t.Errorf("expected loaded models capped to %d, got %d", maxTrackedModels, len(loaded.ProxyModels))
	}
	if loaded.Total2xx != 0 {
		t.Errorf("expected negative Total2xx clamped to 0, got %d", loaded.Total2xx)
	}
	for _, invalid := range []string{"..", "-bad", "bad\x1b[31mmodel", "bad?[31mmodel"} {
		if _, exists := loaded.ProxyModels[invalid]; exists {
			t.Errorf("invalid/injected model key %q should have been rejected", invalid)
		}
	}
	neon := loaded.ProxyModels["gemini-4-neon"]
	if neon == nil || neon.RPD != 12 || neon.TotalTokens != 1200 {
		t.Errorf("expected merged gemini-4-neon (RPD=12, Tokens=1200), got %+v", neon)
	}
	if !loaded.HasDeprecatedModels || !reflect.DeepEqual(loaded.DeprecatedModels, []string{"gemini-4-argon"}) {
		t.Errorf("expected restored active gemini-4-argon to flag deprecation, got has=%v models=%v",
			loaded.HasDeprecatedModels, loaded.DeprecatedModels)
	}
}

func TestSnapshotRetryDecayAndToolUseTokens(t *testing.T) {
	state := NewGatewayState("paid", false, nil)

	state.RecordCompletion("gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount:        100,
		ToolUsePromptTokenCount: 45,
		CandidatesTokenCount:    30,
		ThoughtsTokenCount:      20,
		TotalTokenCount:         195,
	}, true, 0, "")
	state.RecordCompletion("gemini-4-neon", 429, UsageMetadata{}, false, 15*time.Second, "429 Too Many Requests")

	state.mu.RLock()
	t429 := state.Last429Time
	state.mu.RUnlock()

	snapMid := state.Snapshot(t429.Add(5*time.Second), "1.20270102.1", 8080)
	if snapMid.Last429RetryIn != 10 {
		t.Errorf("Last429RetryIn at +5s = %d; want 10", snapMid.Last429RetryIn)
	}
	if snapMid.ToolUsePromptTokens != 45 {
		t.Errorf("aggregate ToolUsePromptTokens = %d; want 45", snapMid.ToolUsePromptTokens)
	}
	if carbon := snapMid.Models["gemini-4-carbon"]; carbon.ToolUsePromptTokens != 45 {
		t.Errorf("model ToolUsePromptTokens = %d; want 45", carbon.ToolUsePromptTokens)
	}

	snapFrac := state.Snapshot(t429.Add(14*time.Second+200*time.Millisecond), "1.20270102.1", 8080)
	if snapFrac.Last429RetryIn != 1 {
		t.Errorf("Last429RetryIn at +14.2s = %d; want 1", snapFrac.Last429RetryIn)
	}

	snapExpired := state.Snapshot(t429.Add(15*time.Second), "1.20270102.1", 8080)
	if snapExpired.Last429RetryIn != 0 {
		t.Errorf("Last429RetryIn at +15s = %d; want 0", snapExpired.Last429RetryIn)
	}

	snapLongAfter := state.Snapshot(t429.Add(2*time.Minute), "1.20270102.1", 8080)
	if snapLongAfter.Last429RetryIn != 0 {
		t.Errorf("Last429RetryIn at +2m = %d; want 0", snapLongAfter.Last429RetryIn)
	}
}

func TestGatewayStateDeterministicClockAndDashboardView(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })
	state.SetTargetHost("proxy.internal:8443")
	state.SetSources([]string{"Proxy", "Antigravity"})

	state.RecordCompletion("gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount:     100,
		CandidatesTokenCount: 50,
		TotalTokenCount:      150,
	}, true, 0, "")

	view := state.DashboardView(now)
	if view.Profile != "paid" || view.TargetHost != "proxy.internal:8443" || len(view.Sources) != 2 {
		t.Fatalf("unexpected DashboardView metadata: %+v", view)
	}
	if len(view.ProxyModels) != 1 || view.ProxyModels[0].RPM != 1 || view.ProxyModels[0].TotalTokens != 150 {
		t.Fatalf("unexpected DashboardView models: %+v", view.ProxyModels)
	}
	if !view.ProxyModels[0].LastSeen.Equal(now) {
		t.Errorf("LastSeen = %v; want %v", view.ProxyModels[0].LastSeen, now)
	}

	// Mutating the snapshot slice must not affect GatewayState internals.
	view.Sources[0] = "MUTATED"
	view.ProxyModels[0].History5m[0].Tokens = 999999
	view2 := state.DashboardView(now)
	if view2.Sources[0] != "Proxy" {
		t.Errorf("DashboardView Sources not deep-copied: got %q", view2.Sources[0])
	}
	if view2.ProxyModels[0].History5m[0].Tokens != 150 {
		t.Errorf("DashboardView History5m not deep-copied: got %d", view2.ProxyModels[0].History5m[0].Tokens)
	}

	// Advance deterministic clock past 60s window and verify RPM/TPM decay to 0.
	now = now.Add(61 * time.Second)
	state.RecalculateWindows(now)
	rpm, tpm, rpd, prof, ok := state.ModelMetrics("gemini-4-neon")
	if !ok || prof != "paid" || rpm != 0 || tpm != 0 || rpd != 1 {
		t.Errorf("unexpected metrics after 61s: ok=%v prof=%q rpm=%d tpm=%d rpd=%d", ok, prof, rpm, tpm, rpd)
	}
}

func TestStateStoreMidnightRolloverDeterministic(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*3600)
	}
	tmpFile := filepath.Join(t.TempDir(), "state.json")

	clock := time.Date(2026, 12, 16, 23, 59, 50, 0, loc)
	store := NewStateStore(tmpFile, loc)
	store.SetClock(func() time.Time { return clock })

	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return clock })
	state.RecordCompletion("gemini-4-carbon", 200, UsageMetadata{TotalTokenCount: 40}, true, 0, "")

	lastDate := clock.Format("2006-01-02")
	store.CheckMidnightRollover(state, &lastDate)
	if _, _, rpd, _, _ := state.ModelMetrics("gemini-4-carbon"); rpd != 1 {
		t.Fatalf("expected RPD=1 before midnight, got %d", rpd)
	}

	// Advance 20 seconds across Pacific midnight into 2026-12-17.
	clock = clock.Add(20 * time.Second)
	store.CheckMidnightRollover(state, &lastDate)
	if lastDate != "2026-12-17" {
		t.Errorf("lastDate = %q; want 2026-12-17", lastDate)
	}
	if _, _, rpd, _, _ := state.ModelMetrics("gemini-4-carbon"); rpd != 0 {
		t.Errorf("expected RPD reset to 0 across midnight, got %d", rpd)
	}
}

func TestSourceSeparatedModelsAndStatusBreakdown(t *testing.T) {
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })

	state.RecordCompletionWithSource("proxy", "gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount: 100, CandidatesTokenCount: 50, TotalTokenCount: 150,
	}, true, 0, "")
	state.RecordCompletionWithSource("antigravity", "gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount: 400, CachedContentTokenCount: 300, CandidatesTokenCount: 100, TotalTokenCount: 500,
	}, true, 0, "")

	view := state.DashboardView(now)
	if len(view.ProxyModels) != 1 || view.ProxyModels[0].TotalTokens != 150 || view.ProxyModels[0].RPM != 1 {
		t.Fatalf("unexpected ProxyModels: %+v", view.ProxyModels)
	}
	if len(view.AntigravityModels) != 1 || view.AntigravityModels[0].TotalTokens != 500 || view.AntigravityModels[0].CachedTokens != 300 {
		t.Fatalf("unexpected AntigravityModels: %+v", view.AntigravityModels)
	}

	snap := state.Snapshot(now, "1.20270102.1", 8080)
	if snap.TotalTokens != 150 || snap.TotalRequests != 1 {
		t.Errorf("expected top-level proxy-only totals 150/1, got %d/%d", snap.TotalTokens, snap.TotalRequests)
	}
	if len(snap.Models) != 1 || snap.Models["gemini-4-neon"].TotalTokens != 150 {
		t.Errorf("expected top-level Models to reflect proxy-only gemini-4-neon (150 tok), got %+v", snap.Models)
	}
	if len(snap.SourcesBreakdown) != 2 {
		t.Fatalf("expected 2 sources in SourcesBreakdown, got %+v", snap.SourcesBreakdown)
	}
	if p := snap.SourcesBreakdown["proxy"]; p.TotalTokens != 150 || p.TotalRequests != 1 || p.BillingModel != "api" {
		t.Errorf("unexpected proxy breakdown: %+v", p)
	}
	if a := snap.SourcesBreakdown["antigravity"]; a.TotalTokens != 500 || a.CachedTokens != 300 || a.TotalRequests != 1 || a.Window5hTokens != 500 || a.Window7dTokens != 500 || a.BillingModel != "subscription" || a.EstimatedCostUSD != 0 || a.Spend10mUSD != 0 || a.CostPerHourUSD != 0 {
		t.Errorf("unexpected antigravity breakdown: %+v", a)
	}
}

func TestSnapshotAntigravityOnlyZeroAPISpend(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 30, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })

	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount: 2000, CachedContentTokenCount: 1500, CandidatesTokenCount: 500, TotalTokenCount: 2500,
	}, true, 0, "")

	snap := state.Snapshot(now, "1.20270102.1", 8080)
	if snap.TotalRequests != 0 || snap.TotalTokens != 0 || snap.EstimatedCostUSD != 0 || snap.Spend10mUSD != 0 || snap.CostPerHourUSD != 0 {
		t.Errorf("expected zero top-level AI Studio aggregates for antigravity-only session, got reqs=%d tok=%d cost=%f", snap.TotalRequests, snap.TotalTokens, snap.EstimatedCostUSD)
	}
	if len(snap.Models) != 0 {
		t.Errorf("expected empty top-level Models for antigravity-only session, got %+v", snap.Models)
	}
	agy, ok := snap.SourcesBreakdown["antigravity"]
	if !ok {
		t.Fatalf("expected antigravity breakdown in SourcesBreakdown, got %+v", snap.SourcesBreakdown)
	}
	if agy.BillingModel != "subscription" {
		t.Errorf("expected antigravity BillingModel='subscription', got %q", agy.BillingModel)
	}
	if agy.TotalRequests != 1 || agy.TotalTokens != 2500 || agy.Window5hTurns != 1 || agy.Window5hTokens != 2500 {
		t.Errorf("unexpected antigravity telemetry: %+v", agy)
	}
	if agy.EstimatedCostUSD != 0 || agy.CacheSavedUSD != 0 || agy.Spend10mUSD != 0 || agy.CostPerHourUSD != 0 {
		t.Errorf("expected zero USD spend on subscription antigravity breakdown, got %+v", agy)
	}
	if m := agy.Models["gemini-4-carbon"]; m.EstimatedCostUSD != 0 || m.Spend10mUSD != 0 || m.CostPerHourUSD != 0 {
		t.Errorf("expected zero USD spend on antigravity model snapshot, got %+v", m)
	}
	if _, _, rpd, _, ok := state.ModelMetrics("gemini-4-carbon"); ok || rpd != 0 {
		t.Errorf("expected proxy-scoped ModelMetrics to exclude antigravity-only model, got ok=%v rpd=%d", ok, rpd)
	}
}

func TestAntigravity5h7dBucketsAndCrossMidnightPersistence(t *testing.T) {
	loc := time.UTC
	tmpFile := filepath.Join(t.TempDir(), "state.json")

	base := time.Date(2026, 12, 17, 12, 0, 0, 0, loc)
	clock := base
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return clock })

	// 1. Old turn (8 days ago): should be pruned on save/load.
	clock = base.Add(-8 * 24 * time.Hour)
	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon", 200, UsageMetadata{TotalTokenCount: 9999}, true, 0, "")

	// 2. Turn 10 hours ago: inside 7d, outside 5h.
	clock = base.Add(-10 * time.Hour)
	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount: 1000, CachedContentTokenCount: 600, CandidatesTokenCount: 200, TotalTokenCount: 1200,
	}, true, 0, "")

	// 3. Turn 2 hours ago: inside both 5h and 7d.
	clock = base.Add(-2 * time.Hour)
	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount: 400, CachedContentTokenCount: 300, CandidatesTokenCount: 100, TotalTokenCount: 500,
	}, true, 0, "")

	// Also record an AI Studio proxy request on yesterday's date (base - 1 day) to verify cross-midnight behavior.
	store := NewStateStore(tmpFile, loc)
	saveTime := base.Add(-24 * time.Hour)
	store.SetClock(func() time.Time { return saveTime })
	if err := store.Save(state); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Reload on a new day (base): AI Studio daily slate resets, but Antigravity 5h/7d buckets persist!
	reloaded := NewGatewayState("paid", false, nil)
	store.SetClock(func() time.Time { return base })
	store.Load(reloaded)

	view := reloaded.DashboardView(base)
	if len(view.ProxyModels) != 0 {
		t.Errorf("expected AI Studio proxy models empty on new day, got %+v", view.ProxyModels)
	}
	if len(view.AntigravityModels) != 1 {
		t.Fatalf("expected 1 restored Antigravity model, got %+v", view.AntigravityModels)
	}
	mv := view.AntigravityModels[0]
	if mv.Window5hTurns != 1 || mv.Window5hTokens != 500 {
		t.Errorf("expected 5h = 1 turn / 500 tokens, got %d / %d", mv.Window5hTurns, mv.Window5hTokens)
	}
	if mv.Window7dTurns != 2 || mv.Window7dTokens != 1700 {
		t.Errorf("expected 7d = 2 turns / 1700 tokens, got %d / %d", mv.Window7dTurns, mv.Window7dTokens)
	}
}

func TestInaccessibleAndRetiredModelsExcludedFromActiveViews(t *testing.T) {
	now := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	state := NewGatewayState("free", false, nil)
	state.SetClock(func() time.Time { return now })

	// 1. Inaccessible / non-existent / retired / malformed requests (including 429 limit: 0) must not pollute active models.
	state.RecordCompletion("gemini-no-access", 403, UsageMetadata{}, false, 0, "403 Forbidden")
	state.RecordCompletion("gemini-unauth", 401, UsageMetadata{}, false, 0, "401 Unauthorized")
	state.RecordCompletion("gemini-missing", 404, UsageMetadata{}, false, 0, "404 Not Found")
	state.RecordCompletion("gemini-retired", 410, UsageMetadata{}, false, 0, "410 Gone")
	state.RecordCompletion("gemini-bad-req", 400, UsageMetadata{}, false, 0, "400 Bad Request")
	state.RecordCompletion("gemini-tier-locked", 429, UsageMetadata{}, false, 0, "429 No Access (limit: 0 on current tier)")

	// 2. Valid 200 and genuine 429 throttle models DO appear in active views.
	state.RecordCompletion("gemini-4-hydrogen", 200, UsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 25, TotalTokenCount: 125}, true, 0, "")
	state.RecordCompletion("gemini-4-neon", 429, UsageMetadata{}, false, 10*time.Second, "429 RESOURCE_EXHAUSTED")

	// 3. A 400 bad payload on an already-working model preserves its existing 200 stats.
	state.RecordCompletion("gemini-4-hydrogen", 400, UsageMetadata{}, false, 0, "400 Invalid JSON")

	// 4. A previously working model that later returns 404/403/410 is removed from active views.
	state.RecordCompletion("gemini-was-working", 200, UsageMetadata{PromptTokenCount: 50, TotalTokenCount: 50}, true, 0, "")
	state.RecordCompletion("gemini-was-working", 404, UsageMetadata{}, false, 0, "404 Not Found")

	dash := state.DashboardView(now)
	snap := state.Snapshot(now, "1.20270102.1", 8080)

	if dash.Total4xx != 9 || dash.Total429 != 1 || dash.Total2xx != 2 {
		t.Fatalf("unexpected status totals: 2xx=%d 4xx=%d 429=%d", dash.Total2xx, dash.Total4xx, dash.Total429)
	}
	if len(dash.ProxyModels) != 2 || len(snap.Models) != 2 {
		t.Fatalf("expected exactly 2 active models (hydrogen + neon), got proxy=%d snap=%d", len(dash.ProxyModels), len(snap.Models))
	}
	for _, excluded := range []string{"gemini-no-access", "gemini-unauth", "gemini-missing", "gemini-retired", "gemini-bad-req", "gemini-tier-locked", "gemini-was-working"} {
		if _, exists := snap.Models[excluded]; exists {
			t.Errorf("expected %q to be excluded from active Snapshot().Models", excluded)
		}
	}
	h, ok := snap.Models["gemini-4-hydrogen"]
	if !ok || h.RPD != 1 || h.TotalTokens != 125 {
		t.Errorf("expected gemini-4-hydrogen to preserve RPD=1 Tokens=125 after later 400, got ok=%v %+v", ok, h)
	}
}

func TestGatewayStateAntigravityWeeklyAnchor(t *testing.T) {
	// Anchor: Thursday 14:00 UTC.
	anchor, err := config.ParseAntigravityWeekStart("Thu 14:00 UTC")
	if err != nil {
		t.Fatalf("ParseAntigravityWeekStart error: %v", err)
	}

	state := NewGatewayState("paid", false, nil)

	// Record one pre-reset turn (Thu 10 Dec 13:30 UTC -> 13:00 bucket)
	// and two post-reset turns (Thu 10 Dec 14:15 UTC, Fri 11 Dec 09:00 UTC).
	preReset := time.Date(2026, 12, 10, 13, 30, 0, 0, time.UTC)
	postReset1 := time.Date(2026, 12, 10, 14, 15, 0, 0, time.UTC)
	postReset2 := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

	state.SetClock(func() time.Time { return preReset })
	state.RecordCompletionWithSource("antigravity", "gemini-4-hydrogen", 200, UsageMetadata{PromptTokenCount: 100, TotalTokenCount: 100}, true, 0, "")
	state.SetClock(func() time.Time { return postReset1 })
	state.RecordCompletionWithSource("antigravity", "gemini-4-hydrogen", 200, UsageMetadata{PromptTokenCount: 200, TotalTokenCount: 200}, true, 0, "")
	state.SetClock(func() time.Time { return postReset2 })
	state.RecordCompletionWithSource("antigravity", "gemini-4-hydrogen", 200, UsageMetadata{PromptTokenCount: 300, TotalTokenCount: 300}, true, 0, "")

	// Without anchor: rolling 7d at Fri 11 Dec 10:00 UTC includes all 3 turns (600 tokens).
	nowMidweek := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	rollingView := state.DashboardView(nowMidweek)
	if rollingView.AntigravityAnchored {
		t.Fatalf("expected AntigravityAnchored=false before SetAntigravityAnchor")
	}
	if len(rollingView.AntigravityModels) != 1 || rollingView.AntigravityModels[0].Window7dTokens != 600 {
		t.Fatalf("expected rolling 7d = 600 tokens, got %+v", rollingView.AntigravityModels)
	}

	// With anchor: excludes preReset (13:00–14:00) and includes only postReset1+2 (500 tokens).
	state.SetAntigravityAnchor(anchor)
	anchoredView := state.DashboardView(nowMidweek)
	wantNext := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	if !anchoredView.AntigravityAnchored || !anchoredView.AntigravityNextReset.Equal(wantNext) {
		t.Fatalf("unexpected anchor metadata: anchored=%v next=%s (want %s)", anchoredView.AntigravityAnchored, anchoredView.AntigravityNextReset, wantNext)
	}
	if len(anchoredView.AntigravityModels) != 1 || anchoredView.AntigravityModels[0].Window7dTurns != 2 || anchoredView.AntigravityModels[0].Window7dTokens != 500 {
		t.Fatalf("expected anchored week = 2 turns / 500 tokens, got %+v", anchoredView.AntigravityModels)
	}

	// StatusSnapshot also reflects anchored state and next reset.
	snap := state.Snapshot(nowMidweek, "1.20270102.1", 8080)
	if !snap.AntigravityAnchored || !snap.AntigravityNextReset.Equal(wantNext) {
		t.Fatalf("Snapshot anchor metadata mismatch: anchored=%v next=%s", snap.AntigravityAnchored, snap.AntigravityNextReset)
	}
	if snap.SourcesBreakdown["antigravity"].Window7dTokens != 500 {
		t.Fatalf("Snapshot antigravity Window7dTokens = %d; want 500", snap.SourcesBreakdown["antigravity"].Window7dTokens)
	}

	// After nextReset (Thu 17 Dec 14:05 UTC), weekly window resets to 0 turns/tokens and nextReset advances 7d.
	afterRollover := time.Date(2026, 12, 17, 14, 5, 0, 0, time.UTC)
	rolledView := state.DashboardView(afterRollover)
	wantNextAfter := time.Date(2026, 12, 24, 14, 0, 0, 0, time.UTC)
	if !rolledView.AntigravityNextReset.Equal(wantNextAfter) {
		t.Fatalf("after rollover: nextReset=%s, want %s", rolledView.AntigravityNextReset, wantNextAfter)
	}
	if len(rolledView.AntigravityModels) != 0 {
		t.Fatalf("expected expired prior-week Antigravity ghost rows omitted after rollover, got %+v", rolledView.AntigravityModels)
	}
}

func TestAntigravityModelSummaryZeroWhenIdlePast5h(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return t0.Add(-4 * 24 * time.Hour) })
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-older-model", 200, UsageMetadata{
		PromptTokenCount:        200_000,
		CachedContentTokenCount: 150_000,
		CandidatesTokenCount:    100_000,
		TotalTokenCount:         300_000,
	}, true, 0, "")

	turns5h, tokens5h, burnPerMin, ok := state.AntigravityModelSummary("gemini-older-model", t0)
	if !ok {
		t.Fatalf("expected AntigravityModelSummary ok=true for active 7d model")
	}
	if turns5h != 0 || tokens5h != 0 || burnPerMin != 0 {
		t.Errorf("AntigravityModelSummary(idle >5h) = (%d, %d, %d); want (0, 0, 0)", turns5h, tokens5h, burnPerMin)
	}
}

func TestPeakRPMTPMAndAntigravity5hRolloff(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 10, 15, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return t0 })

	state.RecordCompletionWithSource("proxy", "gemini-4-hydrogen", 200, UsageMetadata{
		PromptTokenCount: 1000, CandidatesTokenCount: 500, TotalTokenCount: 1500,
	}, true, 0, "")
	state.RecordCompletionWithSource("proxy", "gemini-4-hydrogen", 200, UsageMetadata{
		PromptTokenCount: 2000, CandidatesTokenCount: 500, TotalTokenCount: 2500,
	}, true, 0, "")
	state.RecordCompletionWithSource("antigravity", "gemini-4-hydrogen", 200, UsageMetadata{
		PromptTokenCount: 300, TotalTokenCount: 300,
	}, true, 0, "")

	// Advance 90s so 60s RPM/TPM decay to 0, while PeakRPM/PeakTPM stay at 2 / 4000.
	t1 := t0.Add(90 * time.Second)
	state.RecalculateWindows(t1)
	view := state.DashboardView(t1)
	if len(view.ProxyModels) != 1 {
		t.Fatalf("expected 1 proxy model, got %+v", view.ProxyModels)
	}
	pm := view.ProxyModels[0]
	if pm.RPM != 0 || pm.TPM != 0 || pm.PeakRPM != 2 || pm.PeakTPM != 4000 {
		t.Fatalf("unexpected RPM/TPM/Peak: %+v", pm)
	}

	// Oldest 5h bucket was 10:00 UTC -> 5h rolloff is 15:00 UTC.
	wantRolloff := time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	if !view.Antigravity5hRolloff.Equal(wantRolloff) {
		t.Fatalf("Antigravity5hRolloff = %s; want %s", view.Antigravity5hRolloff, wantRolloff)
	}
}

func TestCostSplit10mSpendFreeProfileAndPersistence(t *testing.T) {
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clock := t0
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return clock })

	// Request at t0 (outside 10m window once we advance +12m):
	// 1M uncached prompt ($3) + 1M cached ($0.15) + 0.5M visible + 0.5M thoughts = 1M out ($15) => $18.15 spend, $2.85 cache saved.
	state.RecordCompletion("gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount:        2_000_000,
		CachedContentTokenCount: 1_000_000,
		CandidatesTokenCount:    500_000,
		ThoughtsTokenCount:      500_000,
		TotalTokenCount:         3_000_000,
	}, true, 0, "")

	// Advance +12m so the first request exits the 10m window and 1m $/hr decays to 0.
	clock = t0.Add(12 * time.Minute)
	state.RecordCompletion("gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount:     1_000_000,
		CandidatesTokenCount: 0,
		TotalTokenCount:      1_000_000,
	}, true, 0, "") // $3.00 in last 60s -> $180/hr burn

	dash := state.DashboardView(clock)
	if dash.TodaySpendUSD < 21.14 || dash.TodaySpendUSD > 21.16 {
		t.Errorf("TodaySpendUSD = %f; want ~21.15", dash.TodaySpendUSD)
	}
	if dash.Spend10mUSD < 2.99 || dash.Spend10mUSD > 3.01 {
		t.Errorf("Spend10mUSD = %f; want ~3.00 (first request aged out of 10m window)", dash.Spend10mUSD)
	}
	if dash.CacheSavedUSD < 2.84 || dash.CacheSavedUSD > 2.86 {
		t.Errorf("CacheSavedUSD = %f; want ~2.85", dash.CacheSavedUSD)
	}
	if dash.CostPerHourUSD < 179.9 || dash.CostPerHourUSD > 180.1 {
		t.Errorf("CostPerHourUSD = %f; want ~180.0", dash.CostPerHourUSD)
	}

	// Switch to free profile -> spend becomes $0.00 while API list value saved increases.
	state.SetActiveProfile("free")
	freeDash := state.DashboardView(clock)
	if freeDash.TodaySpendUSD != 0 || freeDash.Spend10mUSD != 0 || freeDash.CostPerHourUSD != 0 {
		t.Errorf("expected zero spend on free profile, got today=%f 10m=%f hr=%f",
			freeDash.TodaySpendUSD, freeDash.Spend10mUSD, freeDash.CostPerHourUSD)
	}
	if freeDash.CacheSavedUSD <= dash.CacheSavedUSD {
		t.Errorf("expected free profile list-value saved (%f) > paid cache saved (%f)",
			freeDash.CacheSavedUSD, dash.CacheSavedUSD)
	}

	// Switch back to paid and verify same-day DiskState save/load restores 4-way token breakdown & USD totals.
	state.SetActiveProfile("paid")
	loc := time.UTC
	stateFile := filepath.Join(t.TempDir(), "state.json")
	store := NewStateStore(stateFile, loc)
	store.SetClock(func() time.Time { return clock })
	if err := store.Save(state); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	restored := NewGatewayState("paid", false, nil)
	store.Load(restored)
	rm := restored.ProxyModels["gemini-4-neon"]
	if rm == nil || rm.ThoughtsTokens != 500_000 || rm.CachedTokens != 1_000_000 || rm.SpendUSD < 21.14 {
		t.Fatalf("expected restored breakdown & SpendUSD, got %+v", rm)
	}
}

func TestComputeModelRunwayAndAntigravityQuotas(t *testing.T) {
	lim := config.ModelLimits{RPM: 1000, TPM: 4_000_000, RPD: 0}
	if txt, _, _ := ComputeModelRunway(ModelView{RPM: 10, TPM: 200_000}, lim); txt != "SAFE" {
		t.Errorf("low usage runway = %q; want SAFE", txt)
	}
	txt, _, dim := ComputeModelRunway(ModelView{RPM: 140, TPM: 1_920_000, ChurnPercent: 14}, lim)
	if dim != "TPM" || !strings.HasSuffix(txt, "m TPM") {
		t.Errorf("48%% TPM runway = (%q, %q); want *m TPM", txt, dim)
	}
	if satTxt, mins, satDim := ComputeModelRunway(ModelView{TPM: 4_000_000}, lim); satTxt != "0m TPM" || mins != 0 || satDim != "TPM" {
		t.Errorf("saturated TPM runway = (%q, %f, %q); want 0m TPM", satTxt, mins, satDim)
	}
	freeLim := config.ModelLimits{RPM: 2, TPM: 32000, RPD: 50}
	if rpdTxt, _, rpdDim := ComputeModelRunway(ModelView{RPM: 1, RPD: 45}, freeLim); rpdDim != "RPD" || rpdTxt != "5m RPD" {
		t.Errorf("RPD runway = (%q, %q); want (5m RPD, RPD)", rpdTxt, rpdDim)
	}

	// Sanitization and clamping in SetAntigravityQuotas + StatusSnapshot exposure.
	state := NewGatewayState("paid", false, nil)
	state.SetAntigravityQuotas(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy\x1b[31m /usage",
		UpdatedAt: time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC),
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Gemini\u202e models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 120},
				Weekly:    AntigravityPoolLimit{RemainingPercent: -5},
			},
		},
	})
	snap := state.Snapshot(time.Now(), "1.20270102.1", 8080)
	if snap.AntigravityQuotas == nil || !snap.AntigravityQuotas.Available {
		t.Fatalf("expected AntigravityQuotas present in StatusSnapshot: %+v", snap.AntigravityQuotas)
	}
	g := snap.AntigravityQuotas.Groups[0]
	if strings.ContainsRune(g.GroupName, '\u202e') || g.FiveHour.RemainingPercent != 100 || g.Weekly.RemainingPercent != 0 {
		t.Errorf("expected sanitized & clamped quota group, got %+v", g)
	}
}

func TestStateStoreLoadPreservesProxyVsAntigravitySeparation(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return t0 })

	// Record only Antigravity completions (zero AI Studio proxy traffic).
	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount:     100_000,
		CandidatesTokenCount: 25_000,
		TotalTokenCount:      125_000,
	}, true, 0, "")

	stateFile := filepath.Join(t.TempDir(), "state.json")
	store := NewStateStore(stateFile, time.UTC)
	store.SetClock(func() time.Time { return t0 })
	if err := store.Save(state); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	reloaded := NewGatewayState("paid", false, nil)
	reloaded.SetClock(func() time.Time { return t0 })
	store.Load(reloaded)

	dash := reloaded.DashboardView(t0)
	if len(dash.ProxyModels) != 0 {
		t.Fatalf("expected 0 ProxyModels after reload of Antigravity-only state, got %+v", dash.ProxyModels)
	}
	if dash.TodaySpendUSD != 0 {
		t.Fatalf("expected TodaySpendUSD=0 for Antigravity-only reload, got %f", dash.TodaySpendUSD)
	}
	if len(dash.AntigravityModels) != 1 || dash.AntigravityModels[0].Window7dTokens != 125_000 {
		t.Fatalf("expected AntigravityModels restored with 125000 tokens, got %+v", dash.AntigravityModels)
	}
}

func TestStateStoreMidnightRolloverZerosDailyTotalsAndPreservesAntigravity(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*3600)
	}
	stateFile := filepath.Join(t.TempDir(), "state.json")

	clock := time.Date(2026, 12, 16, 23, 59, 50, 0, loc)
	store := NewStateStore(stateFile, loc)
	store.SetClock(func() time.Time { return clock })

	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return clock })
	state.SetCatalog(config.NewDefaultCatalog())

	state.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount:        1_000_000,
		CachedContentTokenCount: 200_000,
		CandidatesTokenCount:    100_000,
		TotalTokenCount:         1_100_000,
	}, true, 0, "")
	state.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 429, UsageMetadata{}, false, 5, "rate limited")
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount:     50_000,
		CandidatesTokenCount: 10_000,
		TotalTokenCount:      60_000,
	}, true, 0, "")

	before := state.DashboardView(clock)
	if before.TodaySpendUSD <= 0 || before.Total2xx != 1 || before.Total429 != 1 {
		t.Fatalf("precondition failed: TodaySpendUSD=%f Total2xx=%d Total429=%d", before.TodaySpendUSD, before.Total2xx, before.Total429)
	}

	lastDate := clock.Format("2006-01-02")
	clock = clock.Add(20 * time.Second) // 2026-12-17 00:00:10 Pacific
	store.CheckMidnightRollover(state, &lastDate)

	after := state.DashboardView(clock)
	if after.TodaySpendUSD != 0 {
		t.Errorf("TodaySpendUSD after rollover = %f; want 0", after.TodaySpendUSD)
	}
	if after.Total2xx != 0 || after.Total4xx != 0 || after.Total429 != 0 || after.Total5xx != 0 {
		t.Errorf("status totals after rollover = (%d,%d,%d,%d); want all 0", after.Total2xx, after.Total4xx, after.Total429, after.Total5xx)
	}
	if len(after.ProxyModels) != 1 {
		t.Fatalf("expected 1 proxy model entry, got %d", len(after.ProxyModels))
	}
	pm := after.ProxyModels[0]
	if pm.RPD != 0 || pm.TotalReqs != 0 || pm.TotalTokens != 0 || pm.SpendUSD != 0 || pm.SavedUSD != 0 {
		t.Errorf("proxy daily counters not zeroed after rollover: %+v", pm)
	}
	if len(after.AntigravityModels) != 1 || after.AntigravityModels[0].Window5hTokens != 60_000 {
		t.Errorf("expected Antigravity rolling 5h tokens preserved across Pacific midnight, got %+v", after.AntigravityModels)
	}

	// Reloading saved state on the new Pacific day must also show zero carried-over spend/totals.
	reloaded := NewGatewayState("paid", false, nil)
	reloaded.SetClock(func() time.Time { return clock })
	reloaded.SetCatalog(config.NewDefaultCatalog())
	store.Load(reloaded)
	rDash := reloaded.DashboardView(clock)
	if rDash.TodaySpendUSD != 0 || rDash.Total2xx != 0 || rDash.Total429 != 0 {
		t.Errorf("reloaded post-rollover state carried over yesterday totals: spend=%f 2xx=%d 429=%d", rDash.TodaySpendUSD, rDash.Total2xx, rDash.Total429)
	}
}

func TestRefreshModelWindowsSingleSlice(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)

	// Populate a single Samples slice spanning -11m (expired), -7m (10m only), -2m (5m + churn baseline), -30s (60s + 5m + 10m).
	m := &ModelStats{
		Name:     "test-model",
		LastSeen: now.Add(-30 * time.Second),
		Samples: []RequestSample{
			{Timestamp: now.Add(-11 * time.Minute), Tokens: 5000, SpendUSD: 1.00},
			{Timestamp: now.Add(-7 * time.Minute), Tokens: 2000, SpendUSD: 0.40},
			{Timestamp: now.Add(-2 * time.Minute), Tokens: 3000, SpendUSD: 0.30},
			{Timestamp: now.Add(-30 * time.Second), Tokens: 2000, SpendUSD: 0.20},
		},
	}
	state.ProxyModels["test-model"] = m

	state.RecalculateWindows(now)
	view := state.DashboardView(now)
	if len(view.ProxyModels) != 1 {
		t.Fatalf("expected 1 proxy model, got %d", len(view.ProxyModels))
	}
	mv := view.ProxyModels[0]

	// -11m pruned; 3 samples remain in 10m slice (-7m, -2m, -30s).
	if len(m.Samples) != 3 {
		t.Errorf("len(m.Samples) = %d; want 3", len(m.Samples))
	}
	// 60s window includes only -30s.
	if mv.RPM != 1 || mv.TPM != 2000 {
		t.Errorf("60s metrics = (RPM=%d, TPM=%d); want (1, 2000)", mv.RPM, mv.TPM)
	}
	if math.Abs(mv.CostPerHourUSD-12.0) > 1e-6 {
		t.Errorf("CostPerHourUSD = %f; want 12.0", mv.CostPerHourUSD)
	}
	// 10m spend = 0.40 + 0.30 + 0.20 = 0.90 (excludes -11m).
	if math.Abs(mv.Spend10mUSD-0.90) > 1e-6 {
		t.Errorf("Spend10mUSD = %f; want 0.90", mv.Spend10mUSD)
	}
	// Churn: recent1m=2000, prior3m=3000 -> priorAvg=1000/m -> +100%.
	if math.Abs(mv.ChurnPercent-100.0) > 1e-6 {
		t.Errorf("ChurnPercent = %f; want 100.0", mv.ChurnPercent)
	}
	// ModelView.History5m excludes -7m and -11m, keeping only -2m and -30s.
	if len(mv.History5m) != 2 {
		t.Errorf("len(mv.History5m) = %d; want 2", len(mv.History5m))
	}
}

func TestAntigravityCompletionsDoNotPolluteHTTPStatusCounters(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })
	state.SetCatalog(config.NewDefaultCatalog())

	// Record Antigravity completions with 200, 429, and 500 status codes.
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-4-carbon", 200, UsageMetadata{
		PromptTokenCount: 1000, CandidatesTokenCount: 200, TotalTokenCount: 1200,
	}, true, 0, "")
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-4-carbon", 429, UsageMetadata{}, false, 15*time.Second, "synthetic 429")
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-4-carbon", 500, UsageMetadata{}, false, 0, "synthetic 500")

	snap := state.Snapshot(now, config.AppVersion, 8080)
	if snap.TotalRequests != 0 {
		t.Errorf("TotalRequests = %d; want 0", snap.TotalRequests)
	}
	if snap.StatusCounts.Total2xx != 0 || snap.StatusCounts.Total4xx != 0 || snap.StatusCounts.Total429 != 0 || snap.StatusCounts.Total5xx != 0 {
		t.Errorf("Antigravity completions polluted HTTP StatusCounts: %+v", snap.StatusCounts)
	}

	dash := state.DashboardView(now)
	if dash.LastClientError != "" || !dash.Last429Time.IsZero() {
		t.Errorf("Antigravity completions polluted proxy error/429 state: err=%q last429=%v", dash.LastClientError, dash.Last429Time)
	}

	// Recording a single proxy 200 must yield TotalRequests == Total2xx == 1.
	state.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 200, UsageMetadata{
		PromptTokenCount: 100, CandidatesTokenCount: 50, TotalTokenCount: 150,
	}, true, 0, "")
	snapAfter := state.Snapshot(now, config.AppVersion, 8080)
	if snapAfter.TotalRequests != 1 || snapAfter.StatusCounts.Total2xx != 1 {
		t.Errorf("after 1 proxy 200: TotalRequests=%d Total2xx=%d; want 1, 1", snapAfter.TotalRequests, snapAfter.StatusCounts.Total2xx)
	}
}

func TestAntigravityQuotaAlertEvaluationAndPersistence(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	reset1 := now.Add(3 * time.Hour)
	resetWk := now.Add(72 * time.Hour)

	state := NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })
	state.SetAntigravityThresholds(config.AntigravityWarnThresholds{
		Gemini5hUsedPct: 90, // high warn -> crit shifts to 95
		Claude5hUsedPct: 70, // normal warn -> crit at 90
		WeeklyUsedPct:   85,
	})

	// 1) Claude 5h at 72% used (28% rem) -> warn; Gemini 5h at 92% used (8% rem) -> warn (since warn>=90).
	fired1 := state.SetAntigravityQuotasWithEvents(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: now,
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 8, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 40, ResetTime: resetWk},
			},
			{
				GroupName: "Claude and GPT models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 28, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 50, ResetTime: resetWk},
			},
		},
	})
	if len(fired1) != 2 {
		t.Fatalf("first poll fired %d alerts; want 2 (%+v)", len(fired1), fired1)
	}
	if fired1[0].Pool != "gemini" || fired1[0].Severity != "warn" || fired1[0].Threshold != 90 {
		t.Errorf("unexpected gemini alert: %+v", fired1[0])
	}
	if fired1[1].Pool != "claude" || fired1[1].Severity != "warn" || fired1[1].Threshold != 70 {
		t.Errorf("unexpected claude alert: %+v", fired1[1])
	}

	// StatusSnapshot and DashboardSnapshot expose active alerts.
	statusSnap := state.Snapshot(now, config.AppVersion, 8080)
	if len(statusSnap.AntigravityAlerts) != 2 {
		t.Errorf("StatusSnapshot.AntigravityAlerts len = %d; want 2", len(statusSnap.AntigravityAlerts))
	}

	// 2) Same window, still warn -> 0 new edge alerts.
	fired2 := state.SetAntigravityQuotasWithEvents(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: now.Add(15 * time.Second),
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 7, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 40, ResetTime: resetWk},
			},
			{
				GroupName: "Claude and GPT models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 25, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 50, ResetTime: resetWk},
			},
		},
	})
	if len(fired2) != 0 {
		t.Errorf("repeat poll in same window fired %d alerts; want 0 (%+v)", len(fired2), fired2)
	}

	// 3) Escalation: Claude 5h hits 92% used (8% rem) -> fires 1 crit escalation.
	fired3 := state.SetAntigravityQuotasWithEvents(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: now.Add(30 * time.Second),
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 7, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 40, ResetTime: resetWk},
			},
			{
				GroupName: "Claude and GPT models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 8, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 50, ResetTime: resetWk},
			},
		},
	})
	if len(fired3) != 1 || fired3[0].Pool != "claude" || fired3[0].Severity != "crit" {
		t.Fatalf("escalation fired = %+v; want single claude crit", fired3)
	}

	// 4) Persist to DiskState and reload into a fresh GatewayState: must not re-fire for same window.
	statePath := filepath.Join(t.TempDir(), "gemtop-state.json")
	store := NewStateStore(statePath, time.UTC)
	store.SetClock(func() time.Time { return now.Add(30 * time.Second) })
	if err := store.Save(state); err != nil {
		t.Fatalf("StateStore.Save: %v", err)
	}

	reloaded := NewGatewayState("paid", false, nil)
	reloaded.SetClock(func() time.Time { return now.Add(45 * time.Second) })
	reloaded.SetAntigravityThresholds(config.AntigravityWarnThresholds{
		Gemini5hUsedPct: 90,
		Claude5hUsedPct: 70,
		WeeklyUsedPct:   85,
	})
	store.Load(reloaded)

	firedReload := reloaded.SetAntigravityQuotasWithEvents(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: now.Add(45 * time.Second),
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Claude and GPT models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 8, ResetTime: reset1},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 50, ResetTime: resetWk},
			},
		},
	})
	if len(firedReload) != 0 {
		t.Errorf("reloaded state re-fired alerts in same window: %+v", firedReload)
	}

	// 5) After reset1 rolls over, same pool re-arms and fires again for the new window.
	afterReset := reset1.Add(time.Minute)
	reloaded.SetClock(func() time.Time { return afterReset })
	firedRollover := reloaded.SetAntigravityQuotasWithEvents(AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: afterReset,
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Claude and GPT models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 25, ResetTime: afterReset.Add(5 * time.Hour)},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 50, ResetTime: resetWk},
			},
		},
	})
	if len(firedRollover) != 1 || firedRollover[0].Pool != "claude" || firedRollover[0].Severity != "warn" {
		t.Errorf("post-rollover fired = %+v; want single claude warn", firedRollover)
	}
}

func TestEvaluateQuotaAlertsSkipsOmittedWindows(t *testing.T) {
	resetWk := time.Date(2027, 1, 8, 23, 40, 52, 0, time.UTC)
	snap := AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		Groups: []AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  AntigravityPoolLimit{RemainingPercent: 0, Omitted: true},
				Weekly:    AntigravityPoolLimit{RemainingPercent: 96, ResetTime: resetWk},
			},
		},
	}
	thr := config.AntigravityWarnThresholds{
		Gemini5hUsedPct: 80,
		Claude5hUsedPct: 80,
		WeeklyUsedPct:   80,
	}
	if alerts := EvaluateQuotaAlerts(snap, thr); len(alerts) != 0 {
		t.Fatalf("expected 0 alerts when 5h window is omitted, got %+v", alerts)
	}

	// Weekly alert still fires if weekly crosses threshold while 5h is omitted.
	snap.Groups[0].Weekly.RemainingPercent = 10 // 90% used -> CRIT
	alerts := EvaluateQuotaAlerts(snap, thr)
	if len(alerts) != 1 || alerts[0].Window != "7d" || alerts[0].Severity != "crit" {
		t.Fatalf("expected single 7d crit alert, got %+v", alerts)
	}
}

package stats

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSlidingWindowAndChurn(t *testing.T) {
	state := &GatewayState{
		Models: make(map[string]*ModelStats),
	}

	model := "gemini-3.8-flash"
	now := time.Now()

	// Simulate 10 requests over the last 30 seconds
	for i := 0; i < 10; i++ {
		usage := UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 15, TotalTokenCount: 25}
		state.RecordCompletion(model, 200, usage, true, 0, "")
	}

	state.RecalculateWindows(now)

	m := state.Models[model]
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

func TestAtomicDiskSaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	stateFile := filepath.Join(tmpDir, ".gemtop-state.json")
	loc := time.FixedZone("PST", -8*3600)

	state := &GatewayState{
		Models:   make(map[string]*ModelStats),
		Total2xx: 42,
		Total4xx: 2,
		Total429: 1,
		Total5xx: 0,
	}

	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name:        "gemini-3.8-flash",
		RPD:         120,
		TotalReqs:   500,
		TotalTokens: 100000,
	}

	if err := SaveDiskState(state, stateFile, loc); err != nil {
		t.Fatalf("SaveDiskState failed: %v", err)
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
		Models: make(map[string]*ModelStats),
	}
	LoadDiskState(loadedState, stateFile, loc)

	if loadedState.Total2xx != 42 {
		t.Errorf("expected Total2xx 42, got %d", loadedState.Total2xx)
	}
	m := loadedState.Models["gemini-3.8-flash"]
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
		Models: make(map[string]*ModelStats),
	}
	state.Models["gemini-3.8-flash"] = &ModelStats{
		Name: "gemini-3.8-flash",
		RPD:  150,
	}

	lastDate := "2026-10-08" // Old date
	CheckPacificMidnightRollover(state, &lastDate, loc, stateFile)

	state.RLock()
	if state.Models["gemini-3.8-flash"].RPD != 0 {
		t.Errorf("expected RPD reset to 0 after rollover, got %d", state.Models["gemini-3.8-flash"].RPD)
	}
	state.RUnlock()
}

func TestStorageDurabilityWithSync(t *testing.T) {
	tmpDir := t.TempDir()
	stateFilePath := filepath.Join(tmpDir, "state.json")
	loc := time.UTC

	gState := &GatewayState{
		Total2xx: 42,
		Models:   make(map[string]*ModelStats),
	}
	if err := SaveDiskState(gState, stateFilePath, loc); err != nil {
		t.Fatalf("SaveDiskState failed: %v", err)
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

	loaded := &GatewayState{Models: make(map[string]*ModelStats)}
	LoadDiskState(loaded, stateFile, loc)

	if len(loaded.Models) != 0 {
		t.Errorf("expected 0 models loaded from previous day's state, got %d (%v)", len(loaded.Models), loaded.Models)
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

	loaded := &GatewayState{Models: make(map[string]*ModelStats)}
	LoadDiskState(loaded, stateFile, loc)

	if _, exists := loaded.Models["gemini-2.0-flash"]; exists {
		t.Errorf("expected zero-RPD ghost model gemini-2.0-flash to be skipped")
	}
	m, ok := loaded.Models["gemini-4-neon"]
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
		Models:          make(map[string]*ModelStats),
		Total2xx:        10,
		Total4xx:        2,
		Total429:        1,
		Total5xx:        1,
		LastClientError: "bad key",
	}
	state.Models["gemini-4-neon"] = &ModelStats{
		Name:        "gemini-4-neon",
		RPD:         10,
		TotalReqs:   10,
		TotalTokens: 5000,
	}
	state.OnClear = func() {
		clearedCallbackFired = true
		_ = SaveDiskState(state, stateFile, loc)
	}

	state.Reset()

	if !clearedCallbackFired {
		t.Errorf("expected OnClear callback to be invoked on Reset")
	}
	if len(state.Models) != 0 {
		t.Errorf("expected 0 models after Reset, got %d", len(state.Models))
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
		Models:         make(map[string]*ModelStats),
		StartTime:      now.Add(-42 * time.Second),
		CurrentProfile: "paid",
	}

	// Empty snapshot should encode models as empty non-nil map.
	emptySnap := state.Snapshot(now, "0.8.6", 8080)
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

	snap := state.Snapshot(time.Now(), "0.8.6", 8081)
	if snap.Version != "0.8.6" || snap.Port != 8081 || snap.Profile != "paid" {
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

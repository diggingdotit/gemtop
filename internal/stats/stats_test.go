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

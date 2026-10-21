package main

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
		state.recordCompletion(model, 200, usage, true, 0, "")
	}

	state.recalculateWindows(now)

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
	stateFile = filepath.Join(tmpDir, ".gemtop-state.json")

	var err error
	pacificLoc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pacificLoc = time.FixedZone("PST", -8*3600)
	}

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

	saveDiskState(state)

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
	loadDiskState(loadedState)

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

func TestResolveStateFilePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("failed to get user home dir: %v", err)
	}

	tests := []struct {
		name         string
		cliStateFile string
		port         int
		expected     string
	}{
		{
			name:         "default port 8080 uses standard ~/.gemtop-state.json",
			cliStateFile: "",
			port:         8080,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "zero port uses standard ~/.gemtop-state.json",
			cliStateFile: "",
			port:         0,
			expected:     filepath.Join(home, ".gemtop-state.json"),
		},
		{
			name:         "non-default port 8081 auto-namespaces to ~/.gemtop-state-8081.json",
			cliStateFile: "",
			port:         8081,
			expected:     filepath.Join(home, ".gemtop-state-8081.json"),
		},
		{
			name:         "non-default port 9000 auto-namespaces to ~/.gemtop-state-9000.json",
			cliStateFile: "",
			port:         9000,
			expected:     filepath.Join(home, ".gemtop-state-9000.json"),
		},
		{
			name:         "explicit CLI state file overrides port namespacing",
			cliStateFile: "~/custom-project-state.json",
			port:         8081,
			expected:     filepath.Join(home, "custom-project-state.json"),
		},
		{
			name:         "explicit relative path is preserved",
			cliStateFile: "./local-state.json",
			port:         8082,
			expected:     "./local-state.json",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveStateFilePath(tt.cliStateFile, tt.port)
			if got != tt.expected {
				t.Errorf("resolveStateFilePath(%q, %d) = %q; want %q", tt.cliStateFile, tt.port, got, tt.expected)
			}
		})
	}
}

func TestStorageDurabilityWithSync(t *testing.T) {
	tmpDir := t.TempDir()
	configFile := filepath.Join(tmpDir, "config.json")
	stateFilePath := filepath.Join(tmpDir, "state.json")

	// Verify saveAppConfig writes and flushes cleanly
	testCfg := AppConfig{Port: 8888, TimeoutSeconds: 45}
	if err := saveAppConfig(testCfg, configFile); err != nil {
		t.Fatalf("saveAppConfig failed: %v", err)
	}

	data, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatalf("failed to read persisted config file: %v", err)
	}
	var loadedCfg AppConfig
	if err := json.Unmarshal(data, &loadedCfg); err != nil {
		t.Fatalf("failed to parse persisted config: %v", err)
	}
	if loadedCfg.Port != 8888 || loadedCfg.TimeoutSeconds != 45 {
		t.Errorf("loaded config %+v does not match written config", loadedCfg)
	}

	// Verify saveDiskState writes and flushes cleanly
	oldStateFile := stateFile
	stateFile = stateFilePath
	defer func() { stateFile = oldStateFile }()

	gState := &GatewayState{
		Total2xx: 42,
		Models:   make(map[string]*ModelStats),
	}
	saveDiskState(gState)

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

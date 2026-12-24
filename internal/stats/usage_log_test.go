package stats

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestUsageLoggerWriteAppendAndPermissions(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "usage.jsonl")

	logger, err := NewUsageLogger(logPath)
	if err != nil {
		t.Fatalf("NewUsageLogger failed: %v", err)
	}

	if err := logger.Write(UsageLogEntry{
		Source:              "proxy",
		Profile:             "paid",
		Model:               "gemini-4-neon",
		StatusCode:          200,
		PromptTokens:        100,
		OutputTokens:        40,
		ThoughtsTokens:      15,
		ToolUsePromptTokens: 10,
		CachedTokens:        50,
		TotalTokens:         140,
	}); err != nil {
		t.Fatalf("first Write failed: %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Closing twice must be idempotent.
	if err := logger.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	// Verify strict 0600 permissions.
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("Stat failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("usage log perm = %04o; want 0600", perm)
	}

	// Widen permissions artificially, reopen, and verify NewUsageLogger tightens back to 0600 and appends.
	if err := os.Chmod(logPath, 0644); err != nil {
		t.Fatalf("Chmod 0644 failed: %v", err)
	}
	logger2, err := NewUsageLogger(logPath)
	if err != nil {
		t.Fatalf("reopen NewUsageLogger failed: %v", err)
	}
	if err := logger2.Write(UsageLogEntry{
		Source:       "antigravity",
		Profile:      "free\x1b[31m",
		Model:        "gemini-4-carbon",
		StatusCode:   200,
		PromptTokens: 200,
		OutputTokens: 50,
		CachedTokens: 120,
		TotalTokens:  250,
	}); err != nil {
		t.Fatalf("second Write failed: %v", err)
	}
	if err := logger2.Close(); err != nil {
		t.Fatalf("second logger Close failed: %v", err)
	}

	info, err = os.Stat(logPath)
	if err != nil {
		t.Fatalf("Stat after reopen failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("reopened usage log perm = %04o; want 0600", perm)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 JSONL lines, got %d:\n%s", len(lines), string(raw))
	}

	var first, second UsageLogEntry
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("unmarshal line 1 failed: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("unmarshal line 2 failed: %v", err)
	}
	if first.Source != "proxy" || first.Model != "gemini-4-neon" || first.TotalTokens != 140 || first.ThoughtsTokens != 15 || first.ToolUsePromptTokens != 10 || first.Timestamp == "" {
		t.Errorf("unexpected first entry: %+v", first)
	}
	if second.Source != "antigravity" || second.Model != "gemini-4-carbon" || second.TotalTokens != 250 || strings.Contains(second.Profile, "\x1b") {
		t.Errorf("unexpected second entry: %+v", second)
	}
}

func TestUsageLoggerRejectsSymlinkAndDirectory(t *testing.T) {
	dir := t.TempDir()

	// 1. Directory target must be rejected.
	if _, err := NewUsageLogger(dir); err == nil {
		t.Errorf("expected NewUsageLogger to reject directory path")
	}

	// 2. Symlink target must be rejected.
	realFile := filepath.Join(dir, "real.jsonl")
	if err := os.WriteFile(realFile, nil, 0600); err != nil {
		t.Fatalf("write real file failed: %v", err)
	}
	linkPath := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(realFile, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := NewUsageLogger(linkPath); err == nil {
		t.Errorf("expected NewUsageLogger to reject symlink target")
	}

	// 3. FIFO target must be rejected immediately without blocking.
	fifoPath := filepath.Join(dir, "pipe.jsonl")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatalf("mkfifo failed: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		logger, err := NewUsageLogger(fifoPath)
		if logger != nil {
			_ = logger.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("expected NewUsageLogger to reject FIFO target")
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("NewUsageLogger blocked opening FIFO target")
	}
}

func TestUsageLoggerConcurrentGatewayState(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "concurrent.jsonl")
	logger, err := NewUsageLogger(logPath)
	if err != nil {
		t.Fatalf("NewUsageLogger failed: %v", err)
	}
	defer func() { _ = logger.Close() }()

	state := NewGatewayState("paid", false, nil, 4)
	state.OnUsageLog = func(entry UsageLogEntry) {
		if err := logger.Write(entry); err != nil {
			t.Errorf("Write failed: %v", err)
		}
	}

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			src := "proxy"
			if id%2 == 1 {
				src = "antigravity"
			}
			for i := 0; i < 10; i++ {
				state.RecordCompletionWithSource(src, "gemini-4-neon", 200, UsageMetadata{
					PromptTokenCount:     10,
					CandidatesTokenCount: 5,
					TotalTokenCount:      15,
				}, true, 0, "")
			}
		}(g)
	}
	wg.Wait()

	if err := logger.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 40 {
		t.Errorf("expected 40 JSONL lines, got %d", len(lines))
	}
}

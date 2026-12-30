package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"gemtop/internal/stats"
)

type recordedEvent struct {
	model string
	usage stats.UsageMetadata
}

func TestParseTranscriptLineAndAdditiveTokens(t *testing.T) {
	// 1. PLANNER_RESPONSE with additive input_tokens + cache_read_tokens + output_tokens.
	line := []byte(`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-hydrogen-medium","input_tokens":2455,"cache_read_tokens":11417,"output_tokens":518,"content":"ignored prompt text"}`)
	model, usage, emit, updated := parseTranscriptLine(line, "")
	if !emit {
		t.Fatalf("expected PLANNER_RESPONSE to emit")
	}
	if model != "gemini-4-hydrogen-medium" || updated != "gemini-4-hydrogen-medium" {
		t.Errorf("got model=%q updated=%q; want gemini-4-hydrogen-medium", model, updated)
	}
	if usage.PromptTokenCount != 13872 || usage.CachedContentTokenCount != 11417 || usage.CandidatesTokenCount != 518 || usage.TotalTokenCount != 14390 {
		t.Errorf("unexpected additive usage: %+v", usage)
	}

	// 2. PLANNER_RESPONSE with non-DONE status should be skipped.
	inProgress := []byte(`{"type":"PLANNER_RESPONSE","status":"RUNNING","model":"gemini-4-neon-medium","input_tokens":100,"output_tokens":10}`)
	if _, _, emit, _ := parseTranscriptLine(inProgress, ""); emit {
		t.Errorf("expected RUNNING PLANNER_RESPONSE not to emit")
	}

	// 3. CHECKPOINT attributes tokens to lastModel; skips if lastModel is empty.
	cp := []byte(`{"type":"CHECKPOINT","status":"DONE","input_tokens":500,"cache_read_tokens":1000,"output_tokens":200}`)
	if _, _, emit, _ := parseTranscriptLine(cp, ""); emit {
		t.Errorf("expected CHECKPOINT without lastModel not to emit")
	}
	cpModel, cpUsage, cpEmit, _ := parseTranscriptLine(cp, "gemini-4-carbon-medium")
	if !cpEmit || cpModel != "gemini-4-carbon-medium" {
		t.Fatalf("expected CHECKPOINT to emit for gemini-4-carbon-medium, got emit=%v model=%q", cpEmit, cpModel)
	}
	if cpUsage.PromptTokenCount != 1500 || cpUsage.CachedContentTokenCount != 1000 || cpUsage.CandidatesTokenCount != 200 || cpUsage.TotalTokenCount != 1700 {
		t.Errorf("unexpected CHECKPOINT usage: %+v", cpUsage)
	}

	// 4. USER_SETTINGS_CHANGE updates active model (including Claude and human-readable labels).
	sc := []byte(`{"type":"USER_SETTINGS_CHANGE","content":"The user changed setting Model Selection from Gemini 4 Hydrogen (Medium) to Gemini 4 Carbon (Medium)."}`)
	_, _, scEmit, scModel := parseTranscriptLine(sc, "")
	if scEmit {
		t.Errorf("expected USER_SETTINGS_CHANGE not to emit completion")
	}
	if scModel != "gemini-4-carbon-medium" {
		t.Errorf("USER_SETTINGS_CHANGE model = %q; want gemini-4-carbon-medium", scModel)
	}

	// 5. Claude model ID normalization.
	claudeLine := []byte(`{"type":"PLANNER_RESPONSE","status":"DONE","model":"Claude 4.5 Sonnet","input_tokens":100,"cache_read_tokens":50,"output_tokens":25}`)
	cModel, cUsage, cEmit, _ := parseTranscriptLine(claudeLine, "")
	if !cEmit || cModel != "claude-4.5-sonnet" || cUsage.TotalTokenCount != 175 {
		t.Errorf("unexpected Claude parse: emit=%v model=%q usage=%+v", cEmit, cModel, cUsage)
	}
}

func TestWatcherStartupSeekToEndAndIncrementalTail(t *testing.T) {
	tmpDir := t.TempDir()
	logDir := filepath.Join(tmpDir, ".gemini", "antigravity-cli", "brain", "conv-1", ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	transcriptPath := filepath.Join(logDir, "transcript.jsonl")

	// Pre-existing historical line written before watcher starts.
	historical := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-hydrogen-medium","input_tokens":999,"cache_read_tokens":0,"output_tokens":111}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(historical), 0600); err != nil {
		t.Fatalf("write historical failed: %v", err)
	}

	var mu sync.Mutex
	var events []recordedEvent
	pattern := filepath.Join(tmpDir, ".gemini", "antigravity*", "brain", "*", ".system_generated", "logs", "transcript.jsonl")

	w := NewWatcher(func(model string, usage stats.UsageMetadata) {
		mu.Lock()
		events = append(events, recordedEvent{model: model, usage: usage})
		mu.Unlock()
	}, WithPatterns(pattern))

	// First poll seeks to EOF on pre-existing files without emitting historical turns,
	// while seeding lastModel ("gemini-4-hydrogen-medium") so an immediate post-launch CHECKPOINT works.
	if n := w.PollOnce(); n != 0 {
		t.Fatalf("expected 0 events on initial seek-to-end poll, got %d", n)
	}

	// Append an immediate CHECKPOINT right after startup before any new PLANNER_RESPONSE.
	initF, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("open append initF failed: %v", err)
	}
	if _, err := initF.WriteString(`{"type":"CHECKPOINT","status":"DONE","input_tokens":50,"cache_read_tokens":50,"output_tokens":10}` + "\n"); err != nil {
		t.Fatalf("write post-startup checkpoint failed: %v", err)
	}
	_ = initF.Close()
	if n := w.PollOnce(); n != 1 {
		t.Fatalf("expected 1 event from seeded-model CHECKPOINT, got %d", n)
	}

	// Append a partial line (no trailing newline) -> must not emit yet.
	f, err := os.OpenFile(transcriptPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("open append failed: %v", err)
	}
	part1 := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-medium","input_tokens":200,`
	if _, err := f.WriteString(part1); err != nil {
		t.Fatalf("write part1 failed: %v", err)
	}
	if n := w.PollOnce(); n != 0 {
		t.Fatalf("expected 0 events for partial line, got %d", n)
	}

	// Complete the line + append a CHECKPOINT event.
	part2 := `"cache_read_tokens":300,"output_tokens":50}` + "\n" +
		`{"type":"CHECKPOINT","status":"DONE","input_tokens":100,"cache_read_tokens":400,"output_tokens":80}` + "\n"
	if _, err := f.WriteString(part2); err != nil {
		t.Fatalf("write part2 failed: %v", err)
	}
	_ = f.Close()

	if n := w.PollOnce(); n != 2 {
		t.Fatalf("expected 2 events (PLANNER_RESPONSE + CHECKPOINT), got %d", n)
	}

	// Newly created conversation discovered after startup must be read from offset 0.
	conv2Dir := filepath.Join(tmpDir, ".gemini", "antigravity", "brain", "conv-2", ".system_generated", "logs")
	if err := os.MkdirAll(conv2Dir, 0700); err != nil {
		t.Fatalf("mkdir conv2 failed: %v", err)
	}
	conv2Path := filepath.Join(conv2Dir, "transcript.jsonl")
	conv2Line := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-carbon-medium","input_tokens":400,"cache_read_tokens":0,"output_tokens":100}` + "\n"
	if err := os.WriteFile(conv2Path, []byte(conv2Line), 0600); err != nil {
		t.Fatalf("write conv2 failed: %v", err)
	}

	if n := w.PollOnce(); n != 1 {
		t.Fatalf("expected 1 event from newly created conversation, got %d", n)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 4 {
		t.Fatalf("expected 4 total events, got %d: %+v", len(events), events)
	}
	if events[0].model != "gemini-4-hydrogen-medium" || events[0].usage.PromptTokenCount != 100 || events[0].usage.TotalTokenCount != 110 {
		t.Errorf("unexpected event[0] (seeded CHECKPOINT): %+v", events[0])
	}
	if events[1].model != "gemini-4-neon-medium" || events[1].usage.PromptTokenCount != 500 || events[1].usage.TotalTokenCount != 550 {
		t.Errorf("unexpected event[1]: %+v", events[1])
	}
	if events[2].model != "gemini-4-neon-medium" || events[2].usage.PromptTokenCount != 500 || events[2].usage.TotalTokenCount != 580 {
		t.Errorf("unexpected event[2] (CHECKPOINT): %+v", events[2])
	}
	if events[3].model != "gemini-4-carbon-medium" || events[3].usage.TotalTokenCount != 500 {
		t.Errorf("unexpected event[3] (new conv): %+v", events[3])
	}
}

func TestWatcherOversizedLineAndTruncation(t *testing.T) {
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	if err := os.WriteFile(transcriptPath, nil, 0600); err != nil {
		t.Fatalf("create empty file failed: %v", err)
	}

	var count int
	w := NewWatcher(func(_ string, _ stats.UsageMetadata) {
		count++
	}, WithPatterns(transcriptPath))

	w.PollOnce() // initialize

	// Write an oversized > 256 KB line followed by a valid normal line.
	huge := `{"type":"GENERIC","content":"` + strings.Repeat("a", maxLineBytes+4096) + `"}` + "\n"
	valid := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon-medium","input_tokens":50,"cache_read_tokens":0,"output_tokens":10}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(huge+valid), 0600); err != nil {
		t.Fatalf("write huge+valid failed: %v", err)
	}

	if n := w.PollOnce(); n != 1 || count != 1 {
		t.Fatalf("expected oversized line skipped and valid line emitted (n=%d count=%d)", n, count)
	}

	// Truncate file to a smaller valid line and verify offset rewinds cleanly.
	if err := os.WriteFile(transcriptPath, []byte(valid), 0600); err != nil {
		t.Fatalf("truncate rewrite failed: %v", err)
	}
	if n := w.PollOnce(); n != 1 || count != 2 {
		t.Fatalf("expected truncated file to rewind and emit 1 event (n=%d count=%d)", n, count)
	}
}

func TestWatcherRunContextCancellationRace(t *testing.T) {
	tmpDir := t.TempDir()
	transcriptPath := filepath.Join(tmpDir, "transcript.jsonl")
	if err := os.WriteFile(transcriptPath, nil, 0600); err != nil {
		t.Fatalf("create file failed: %v", err)
	}

	var mu sync.Mutex
	var got int
	w := NewWatcher(func(_ string, _ stats.UsageMetadata) {
		mu.Lock()
		got++
		mu.Unlock()
	}, WithPatterns(transcriptPath), WithPollInterval(15*time.Millisecond))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()

	time.Sleep(35 * time.Millisecond)
	line := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-5-alpha","input_tokens":10,"cache_read_tokens":20,"output_tokens":5}` + "\n"
	if err := os.WriteFile(transcriptPath, []byte(line), 0600); err != nil {
		t.Fatalf("write line failed: %v", err)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		c := got
		mu.Unlock()
		if c >= 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("Watcher.Run did not exit after context cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if got < 1 {
		t.Errorf("expected at least 1 emitted event, got %d", got)
	}
}

func TestWatcherSkipsNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "fifo.jsonl")
	if err := syscall.Mkfifo(fifoPath, 0600); err != nil {
		t.Skipf("mkfifo unsupported in this environment: %v", err)
	}

	regularPath := filepath.Join(dir, "regular.jsonl")
	if err := os.WriteFile(regularPath, nil, 0600); err != nil {
		t.Fatalf("write regular file failed: %v", err)
	}

	var events []recordedEvent
	w := NewWatcher(func(model string, usage stats.UsageMetadata) {
		events = append(events, recordedEvent{model: model, usage: usage})
	}, WithPatterns(filepath.Join(dir, "*.jsonl")))

	// Initial poll must skip the FIFO without blocking and index only the regular file.
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.PollOnce()
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("PollOnce blocked on non-regular FIFO file")
	}

	// Post-startup symlinked .jsonl transcript (even relative inside the same dir)
	// must be ignored rather than read from offset 0.
	symlinkTarget := filepath.Join(dir, "hidden.log")
	symlinkLine := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-carbon","input_tokens":999,"output_tokens":1}` + "\n"
	if err := os.WriteFile(symlinkTarget, []byte(symlinkLine), 0600); err != nil {
		t.Fatalf("write symlink target failed: %v", err)
	}
	if err := os.Symlink("hidden.log", filepath.Join(dir, "symlink.jsonl")); err != nil {
		t.Fatalf("create symlink failed: %v", err)
	}

	line := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon","input_tokens":100,"cache_read_tokens":50,"output_tokens":25}` + "\n"
	if err := os.WriteFile(regularPath, []byte(line), 0600); err != nil {
		t.Fatalf("append regular file failed: %v", err)
	}

	if emitted := w.PollOnce(); emitted != 1 {
		t.Fatalf("expected 1 emitted event from regular file, got %d", emitted)
	}
	if len(events) != 1 || events[0].model != "gemini-4-neon" || events[0].usage.TotalTokenCount != 175 {
		t.Errorf("unexpected events: %+v", events)
	}
}

func TestWatcherDoesNotReplay65thPreexistingTranscriptOnResume(t *testing.T) {
	dir := t.TempDir()
	baseTime := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	historicalLine := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-carbon","input_tokens":500,"output_tokens":100}` + "\n"
	newLine := `{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon","input_tokens":40,"output_tokens":10}` + "\n"

	var oldestPath string
	for i := 0; i < maxWatchedFiles+1; i++ {
		p := filepath.Join(dir, "conv-"+string(rune('a'+i/26))+string(rune('a'+i%26))+".jsonl")
		if err := os.WriteFile(p, []byte(historicalLine+historicalLine), 0600); err != nil {
			t.Fatalf("write transcript %d: %v", i, err)
		}
		mt := baseTime.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatalf("chtimes %d: %v", i, err)
		}
		if i == 0 {
			oldestPath = p
		}
	}

	var events []recordedEvent
	w := NewWatcher(func(model string, usage stats.UsageMetadata) {
		events = append(events, recordedEvent{model: model, usage: usage})
	}, WithPatterns(filepath.Join(dir, "*.jsonl")))

	// Initial poll indexes all 65 pre-existing file offsets without emitting history.
	if emitted := w.PollOnce(); emitted != 0 {
		t.Fatalf("initial PollOnce emitted %d; want 0", emitted)
	}

	// Resume the 65th (oldest) conversation with 1 new turn and bump its modTime to newest.
	f, err := os.OpenFile(oldestPath, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("open oldest transcript: %v", err)
	}
	if _, err := f.WriteString(newLine); err != nil {
		_ = f.Close()
		t.Fatalf("append oldest transcript: %v", err)
	}
	_ = f.Close()
	newestTime := baseTime.Add(24 * time.Hour)
	if err := os.Chtimes(oldestPath, newestTime, newestTime); err != nil {
		t.Fatalf("chtimes oldest transcript: %v", err)
	}

	// Only the 1 newly appended line should be emitted — never the 2 historical lines.
	if emitted := w.PollOnce(); emitted != 1 {
		t.Fatalf("resumed 65th transcript emitted %d; want 1", emitted)
	}
	if len(events) != 1 || events[0].model != "gemini-4-neon" || events[0].usage.TotalTokenCount != 50 {
		t.Fatalf("unexpected emitted events: %+v", events)
	}
}

func TestParseTranscriptLineRejectsSpoofedModelSelection(t *testing.T) {
	// 1. Tool output or file read quoting docs with "Model Selection ... to ..." must NOT retarget lastModel.
	spoofed := []byte(`{"type":"TOOL_OUTPUT","content":"Docs excerpt: change Model Selection from Alpha to fake-spoofed-model."}`)
	_, _, emit, updated := parseTranscriptLine(spoofed, "gemini-4-neon")
	if emit || updated != "" {
		t.Errorf("spoofed TOOL_OUTPUT retargeted model: emit=%v updated=%q; want false, empty", emit, updated)
	}

	// 2. Legitimate embedded <USER_SETTINGS_CHANGE> tag still updates active model.
	embedded := []byte(`{"type":"SYSTEM_NOTICE","content":"<USER_SETTINGS_CHANGE>The user changed setting Model Selection from Gemini 4 Hydrogen (Medium) to Gemini 4 Carbon (High).</USER_SETTINGS_CHANGE>"}`)
	_, _, emit, updated = parseTranscriptLine(embedded, "gemini-4-neon")
	if emit || updated != "gemini-4-carbon-high" {
		t.Errorf("embedded USER_SETTINGS_CHANGE = (emit=%v, updated=%q); want (false, gemini-4-carbon-high)", emit, updated)
	}

	// 3. Invalid model identifiers (failing config.IsValidModelID) must be rejected.
	invalidDirect := []byte(`{"type":"USER_SETTINGS_CHANGE","model":"---invalid/id!@#"}`)
	_, _, _, updated = parseTranscriptLine(invalidDirect, "gemini-4-neon")
	if updated != "" {
		t.Errorf("invalid model ID accepted: updated=%q; want empty", updated)
	}
}

func TestParseTranscriptLineIgnoresLargeContent(t *testing.T) {
	largeBody := strings.Repeat("x", 128*1024)

	// 1. PLANNER_RESPONSE with large "content" (including embedded tag prose) parses tokens cleanly.
	planner := []byte(`{"type":"PLANNER_RESPONSE","status":"DONE","model":"gemini-4-neon","input_tokens":300,"cache_read_tokens":700,"output_tokens":150,"content":"` +
		largeBody + `<USER_SETTINGS_CHANGE>Model Selection to gemini-4-carbon</USER_SETTINGS_CHANGE>"}`)
	model, usage, emit, updated := parseTranscriptLine(planner, "")
	if !emit || model != "gemini-4-neon" || updated != "gemini-4-neon" {
		t.Fatalf("large PLANNER_RESPONSE = (emit=%v, model=%q, updated=%q); want (true, gemini-4-neon, gemini-4-neon)", emit, model, updated)
	}
	if usage.PromptTokenCount != 1000 || usage.CachedContentTokenCount != 700 || usage.CandidatesTokenCount != 150 || usage.TotalTokenCount != 1150 {
		t.Errorf("unexpected usage from large PLANNER_RESPONSE: %+v", usage)
	}

	// 2. CHECKPOINT with large "content" emits cleanly using lastModel.
	checkpoint := []byte(`{"type":"CHECKPOINT","status":"DONE","input_tokens":50,"cache_read_tokens":150,"output_tokens":25,"content":"` + largeBody + `"}`)
	cpModel, cpUsage, cpEmit, cpUpdated := parseTranscriptLine(checkpoint, "gemini-4-hydrogen")
	if !cpEmit || cpModel != "gemini-4-hydrogen" || cpUpdated != "" {
		t.Fatalf("large CHECKPOINT = (emit=%v, model=%q, updated=%q); want (true, gemini-4-hydrogen, empty)", cpEmit, cpModel, cpUpdated)
	}
	if cpUsage.TotalTokenCount != 225 {
		t.Errorf("unexpected CHECKPOINT TotalTokenCount = %d; want 225", cpUsage.TotalTokenCount)
	}

	// 3. HTML-escaped \u003cUSER_SETTINGS_CHANGE\u003e in a default event is still recognized.
	escaped := []byte(`{"type":"SYSTEM_NOTICE","content":"\u003cUSER_SETTINGS_CHANGE\u003eModel Selection from Alpha to Gemini 4 Carbon (Medium).\u003c/USER_SETTINGS_CHANGE\u003e"}`)
	_, _, escEmit, escUpdated := parseTranscriptLine(escaped, "gemini-4-neon")
	if escEmit || escUpdated != "gemini-4-carbon-medium" {
		t.Errorf("HTML-escaped USER_SETTINGS_CHANGE = (emit=%v, updated=%q); want (false, gemini-4-carbon-medium)", escEmit, escUpdated)
	}
}

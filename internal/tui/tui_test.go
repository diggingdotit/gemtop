package tui

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
)

func init() {
	config.InitProfiles()
}

func TestStatusBadgeFormatting(t *testing.T) {
	SetColorEnabled(false) // Strip ANSI
	defer SetColorEnabled(true)

	b1 := RenderStatusBadge(50)
	if !strings.Contains(b1, "[OK]") {
		t.Errorf("expected [OK], got %s", b1)
	}

	b2 := RenderStatusBadge(85)
	if !strings.Contains(b2, "[WARN]") {
		t.Errorf("expected [WARN], got %s", b2)
	}

	b3 := RenderStatusBadge(95)
	if !strings.Contains(b3, "[CRIT]") {
		t.Errorf("expected [CRIT], got %s", b3)
	}
}

func TestSparklineGeneration(t *testing.T) {
	samples := []stats.RequestSample{
		{Timestamp: time.Now().Add(-10 * time.Second), Tokens: 500},
		{Timestamp: time.Now().Add(-60 * time.Second), Tokens: 1000},
	}
	spark := RenderSparkline(samples, 10)
	if len([]rune(spark)) != 10 {
		t.Errorf("expected sparkline rune length 10, got %d", len([]rune(spark)))
	}
}

func TestBoxAlignmentAndWidths(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      time.Now().Add(-5 * time.Minute),
		SortBy:         "tokens",
	}

	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:          "gemini-3.8-flash",
		LastSeen:      time.Now(),
		TotalReqs:     42,
		TotalTokens:   125000,
		PromptTokens:  100000,
		OutputTokens:  25000,
		CachedTokens:  5000,
		RPM:           12,
		TPM:           85000,
		RPD:           150,
		ChurnPercent:  12.0,
		WindowHistory: []stats.RequestSample{{Timestamp: time.Now(), Tokens: 85000}},
		History5m:     []stats.RequestSample{{Timestamp: time.Now(), Tokens: 85000}},
	}

	screens := []struct {
		name string
		text string
	}{
		{"EmptyState", RenderEmptyState(state, 8080)},
		{"HelpOverlay", RenderHelpOverlay()},
		{"QuotaOverlay", RenderQuotaOverlay()},
		{"ActiveDashboard", RenderActiveDashboard(state, 8080)},
	}

	for _, sc := range screens {
		lines := strings.Split(sc.text, "\n")
		for lineIdx, line := range lines {
			trimmed := strings.TrimSpace(line)
			// Check any box line (starts with ╭, │, or ╰)
			if strings.HasPrefix(trimmed, "╭") || strings.HasPrefix(trimmed, "│") || strings.HasPrefix(trimmed, "╰") {
				w := VisibleWidth(trimmed)
				if w != 76 {
					t.Errorf("[%s:line %d] expected visible width 76, got %d: %q", sc.name, lineIdx+1, w, trimmed)
				}
			}
		}
	}
}

func TestVersionBanner(t *testing.T) {
	if config.AppVersion != "0.8.5" {
		t.Errorf("expected config.AppVersion '0.8.5', got: %s", config.AppVersion)
	}
	if config.AppVersionBanner != "v0.8.5-local" {
		t.Errorf("expected config.AppVersionBanner 'v0.8.5-local', got: %s", config.AppVersionBanner)
	}

	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      time.Now(),
	}

	empty := RenderEmptyState(state, 8080)
	if !strings.Contains(empty, config.AppVersionBanner) {
		t.Errorf("expected empty state to feature %s banner, got: %s", config.AppVersionBanner, empty)
	}

	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:     "gemini-3.8-flash",
		LastSeen: time.Now(),
	}
	active := RenderActiveDashboard(state, 8080)
	if !strings.Contains(active, config.AppVersionBanner) {
		t.Errorf("expected active dashboard to feature %s banner, got: %s", config.AppVersionBanner, active)
	}
}

func TestAntiGhostingFormatScreen(t *testing.T) {
	raw := "line1\nline2\nline3"
	formatted := FormatScreen(raw)

	if !strings.Contains(formatted, "line1\033[K\n") {
		t.Errorf("expected line1 to have clear-line escape \\033[K, got: %q", formatted)
	}
	if !strings.HasSuffix(formatted, "\033[J") {
		t.Errorf("expected screen output to end with clear-screen escape \\033[J, got: %q", formatted)
	}
}

func TestTerminalHeightResponsiveLayout(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
		StartTime:      time.Now().Add(-1 * time.Hour),
	}
	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:        "gemini-3.8-flash",
		TotalTokens: 500000,
		LastSeen:    time.Now(),
	}
	state.Models["gemini-3.1-pro-preview"] = &stats.ModelStats{
		Name:        "gemini-3.1-pro-preview",
		TotalTokens: 250000,
		LastSeen:    time.Now(),
	}
	state.Models["gemini-3.5-flash-lite"] = &stats.ModelStats{
		Name:        "gemini-3.5-flash-lite",
		TotalTokens: 100000,
		LastSeen:    time.Now(),
	}

	// 1. In standard 24-line mode (h = 24):
	dash24 := RenderActiveDashboard(state, 8080, 24)
	if !strings.Contains(dash24, "TOP 2 ACTIVE MODELS") {
		t.Errorf("expected TOP 2 ACTIVE MODELS for h=24, got: %s", dash24)
	}
	if strings.Contains(dash24, "TOP 3 ACTIVE MODELS") {
		t.Errorf("unexpected TOP 3 ACTIVE MODELS for h=24")
	}
	if !strings.Contains(dash24, " Health:") {
		t.Errorf("expected condensed Health line for h=24")
	}
	if strings.Contains(dash24, "GATEWAY HEALTH & DIAGNOSTICS") {
		t.Errorf("did not expect multi-line diagnostics header for h=24")
	}

	// Verify no blank line between Header bottom and Aggregate Totals top
	if strings.Contains(dash24, "╰────────────────────────────────────────────────────────────────────────────╯\n\n╭─ [Σ]") {
		t.Errorf("unexpected blank line between Header and Aggregate Totals boxes")
	}
	// Verify no blank line between Aggregate Totals bottom and Top Models header
	if strings.Contains(dash24, "╰────────────────────────────────────────────────────────────────────────────╯\n\n TOP 2") {
		t.Errorf("unexpected blank line between Aggregate Totals and Top Models header")
	}

	lines24 := strings.Split(dash24, "\n")
	if len(lines24) > 24 {
		t.Errorf("renderActiveDashboard for h=24 exceeded 24 lines: got %d lines", len(lines24))
	}

	// 2. In expanded mode (h = 30):
	dash30 := RenderActiveDashboard(state, 8080, 30)
	if !strings.Contains(dash30, "TOP 3 ACTIVE MODELS") {
		t.Errorf("expected TOP 3 ACTIVE MODELS for h=30, got: %s", dash30)
	}
	if !strings.Contains(dash30, "GATEWAY HEALTH & DIAGNOSTICS") {
		t.Errorf("expected full diagnostics section for h=30")
	}
}

func TestActiveDashboardLineBudget(t *testing.T) {
	// Test varying model counts under h=24 to ensure output strictly never exceeds 24 lines.
	for numModels := 0; numModels <= 8; numModels++ {
		state := &stats.GatewayState{
			Models:          make(map[string]*stats.ModelStats),
			CurrentProfile:  "free",
			StartTime:       time.Now().Add(-2 * time.Hour),
			Total2xx:        100,
			Total4xx:        2,
			Total429:        1,
			Total5xx:        0,
			LastClientError: "403 Forbidden (Invalid Key)",
			LastClientTime:  time.Now().Add(-45 * time.Second),
		}
		for i := 1; i <= numModels; i++ {
			name := "model-variant-" + strconv.Itoa(i)
			state.Models[name] = &stats.ModelStats{
				Name:        name,
				TotalTokens: i * 10000,
				RPM:         i * 2,
				TPM:         i * 5000,
				RPD:         i * 50,
				LastSeen:    time.Now(),
			}
		}

		out := RenderActiveDashboard(state, 8080, 24)
		lines := strings.Split(out, "\n")
		if len(lines) > 24 {
			t.Fatalf("with %d models, h=24 produced %d lines (must never exceed 24):\n%s", numModels, len(lines), out)
		}
	}
}

func TestPrintPlainLogConcurrentRace(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
	}

	modelName := "gemini-3.8-flash"
	var wg sync.WaitGroup
	stop := make(chan struct{})

	// 1. Writer goroutine: continuously records completions (updates RPD, tokens, history)
	wg.Add(1)
	go func() {
		defer wg.Done()
		usage := stats.UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 20, TotalTokenCount: 30}
		for {
			select {
			case <-stop:
				return
			default:
				state.RecordCompletion(modelName, 200, usage, true, 0, "")
			}
		}
	}()

	// 2. Writer goroutine: continuously recalculates sliding windows (updates RPM, TPM, churn)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				state.RecalculateWindows(time.Now())
			}
		}
	}()

	// 3. Reader goroutines: continuously invoke FprintPlainLog concurrently to a discard buffer
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			for {
				select {
				case <-stop:
					return
				default:
					buf.Reset()
					FprintPlainLog(&buf, state, modelName, 200)
				}
			}
		}()
	}

	// Run stress test under full concurrency
	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}

func TestClampScrollOffset(t *testing.T) {
	tests := []struct {
		name       string
		offset     int
		totalItems int
		pageSize   int
		want       int
	}{
		{name: "empty models", offset: 3, totalItems: 0, pageSize: 2, want: 0},
		{name: "fewer than page", offset: 1, totalItems: 1, pageSize: 2, want: 0},
		{name: "exact page fit", offset: 2, totalItems: 3, pageSize: 3, want: 0},
		{name: "negative offset", offset: -4, totalItems: 5, pageSize: 2, want: 0},
		{name: "in-range offset", offset: 2, totalItems: 5, pageSize: 2, want: 2},
		{name: "at max offset", offset: 3, totalItems: 5, pageSize: 2, want: 3},
		{name: "exceeds max offset", offset: 99, totalItems: 5, pageSize: 2, want: 3},
		{name: "non-positive page size", offset: 10, totalItems: 4, pageSize: 0, want: 3},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClampScrollOffset(tc.offset, tc.totalItems, tc.pageSize); got != tc.want {
				t.Errorf("ClampScrollOffset(%d, %d, %d) = %d; want %d", tc.offset, tc.totalItems, tc.pageSize, got, tc.want)
			}
		})
	}
}

func TestDashboardViewportScrolling(t *testing.T) {
	makeState := func(numModels, offset int) *stats.GatewayState {
		st := &stats.GatewayState{
			Models:         make(map[string]*stats.ModelStats),
			CurrentProfile: "paid",
			StartTime:      time.Now().Add(-10 * time.Minute),
			SortBy:         "tokens",
			ScrollOffset:   offset,
		}
		for i := 1; i <= numModels; i++ {
			name := "gemini-model-" + strconv.Itoa(i)
			st.Models[name] = &stats.ModelStats{
				Name:        name,
				TotalTokens: (numModels - i + 1) * 10000, // model-1 highest, model-N lowest
				RPM:         i,
				TPM:         i * 1000,
				RPD:         i * 10,
				LastSeen:    time.Now(),
			}
		}
		return st
	}

	// 1. Top of list (offset=0, h=24 -> 2 visible out of 5)
	dashTop := RenderActiveDashboard(makeState(5, 0), 8080, 24)
	if !strings.Contains(dashTop, "[1-2/5 ↓ j/k]") {
		t.Errorf("expected top scroll indicator [1-2/5 ↓ j/k], got:\n%s", dashTop)
	}
	if !strings.Contains(dashTop, "#1 gemini-model-1") || !strings.Contains(dashTop, "#2 gemini-model-2") {
		t.Errorf("expected models #1 and #2 at offset 0, got:\n%s", dashTop)
	}
	if len(strings.Split(dashTop, "\n")) > 24 {
		t.Errorf("offset 0 at h=24 exceeded 24 lines")
	}

	// 2. Middle of list (offset=1, h=24 -> #2 and #3)
	dashMid := RenderActiveDashboard(makeState(5, 1), 8080, 24)
	if !strings.Contains(dashMid, "[2-3/5 ↑/↓ j/k]") {
		t.Errorf("expected middle scroll indicator [2-3/5 ↑/↓ j/k], got:\n%s", dashMid)
	}
	if !strings.Contains(dashMid, "#2 gemini-model-2") || !strings.Contains(dashMid, "#3 gemini-model-3") {
		t.Errorf("expected models #2 and #3 at offset 1, got:\n%s", dashMid)
	}
	if strings.Contains(dashMid, "#1 gemini-model-1") {
		t.Errorf("did not expect #1 gemini-model-1 at offset 1")
	}
	if len(strings.Split(dashMid, "\n")) > 24 {
		t.Errorf("offset 1 at h=24 exceeded 24 lines")
	}

	// 3. Out-of-bounds offset clamps cleanly to bottom (#4 and #5)
	dashBottom := RenderActiveDashboard(makeState(5, 99), 8080, 24)
	if !strings.Contains(dashBottom, "[4-5/5 ↑ j/k]") {
		t.Errorf("expected bottom scroll indicator [4-5/5 ↑ j/k], got:\n%s", dashBottom)
	}
	if !strings.Contains(dashBottom, "#4 gemini-model-4") || !strings.Contains(dashBottom, "#5 gemini-model-5") {
		t.Errorf("expected models #4 and #5 when clamped to bottom, got:\n%s", dashBottom)
	}
	if len(strings.Split(dashBottom, "\n")) > 24 {
		t.Errorf("clamped bottom at h=24 exceeded 24 lines")
	}

	// 4. Negative offset clamps cleanly to top (#1 and #2)
	dashNeg := RenderActiveDashboard(makeState(5, -3), 8080, 24)
	if !strings.Contains(dashNeg, "#1 gemini-model-1") {
		t.Errorf("expected negative offset to clamp to #1, got:\n%s", dashNeg)
	}

	// 5. Expanded height h=30 (page size 3) scrolled to bottom (#3, #4, #5)
	dash30 := RenderActiveDashboard(makeState(5, 2), 8080, 30)
	if !strings.Contains(dash30, "[3-5/5 ↑ j/k]") {
		t.Errorf("expected [3-5/5 ↑ j/k] for h=30 at offset 2, got:\n%s", dash30)
	}
	if !strings.Contains(dash30, "#3 gemini-model-3") || !strings.Contains(dash30, "#5 gemini-model-5") {
		t.Errorf("expected #3..#5 for h=30 at offset 2, got:\n%s", dash30)
	}

	// 6. When all models fit, no scroll indicator is shown
	dashFit := RenderActiveDashboard(makeState(2, 0), 8080, 24)
	if strings.Contains(dashFit, "j/k]") {
		t.Errorf("did not expect scroll indicator when all models fit, got:\n%s", dashFit)
	}
}

func TestHandleKeypressesScrollingAndEscapeSequences(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
		SortBy:         "tokens",
	}
	for i := 1; i <= 5; i++ {
		name := "model-" + strconv.Itoa(i)
		state.Models[name] = &stats.ModelStats{Name: name}
	}

	runKeys := func(input []byte) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		trigger := make(chan struct{}, 16)
		HandleKeypressesFromReader(bytes.NewReader(input), state, cancel, trigger, func() int { return 2 })
		_ = ctx
	}

	// Scroll down twice via j and Down arrow (\x1b[B): 0 -> 1 -> 2
	runKeys([]byte("j\x1b[B"))
	if state.ScrollOffset != 2 {
		t.Fatalf("after j + Down, ScrollOffset = %d; want 2", state.ScrollOffset)
	}

	// Scroll down past max (5 models, pageSize 2 => max offset 3)
	runKeys([]byte("jjj"))
	if state.ScrollOffset != 3 {
		t.Fatalf("after clamping at max, ScrollOffset = %d; want 3", state.ScrollOffset)
	}

	// Scroll up via Up arrow (\x1b[A) and k: 3 -> 2 -> 1
	runKeys([]byte("\x1b[Ak"))
	if state.ScrollOffset != 1 {
		t.Fatalf("after Up + k, ScrollOffset = %d; want 1", state.ScrollOffset)
	}

	// Right arrow (\x1b[C), Ctrl+Right (\x1b[1;5C), and PageUp (\x1b[5~) must be consumed cleanly and NOT trigger 'c' Clear!
	runKeys([]byte("\x1b[C\x1b[1;5C\x1b[5~"))
	if len(state.Models) != 5 {
		t.Fatalf("non-vertical CSI escape sequences accidentally cleared models: len=%d", len(state.Models))
	}

	// SS3 application cursor mode (\x1bOB Down, \x1bOA Up): 1 -> 2 -> 1
	runKeys([]byte("\x1bOB"))
	if state.ScrollOffset != 2 {
		t.Fatalf("after SS3 Down (\\x1bOB), ScrollOffset = %d; want 2", state.ScrollOffset)
	}
	runKeys([]byte("\x1bOA"))
	if state.ScrollOffset != 1 {
		t.Fatalf("after SS3 Up (\\x1bOA), ScrollOffset = %d; want 1", state.ScrollOffset)
	}

	// Open help overlay ('h'), verify scroll keys do not move offset while overlay is open, then bare Esc closes it.
	runKeys([]byte("h"))
	if !state.ShowHelp {
		t.Fatalf("expected ShowHelp=true after pressing 'h'")
	}
	runKeys([]byte("j"))
	if state.ScrollOffset != 1 {
		t.Fatalf("expected ScrollOffset unchanged while Help overlay is open, got %d", state.ScrollOffset)
	}
	runKeys([]byte{27}) // Bare Esc
	if state.ShowHelp {
		t.Fatalf("expected bare Esc to close Help overlay")
	}

	// Toggle sort ('s') resets scroll offset to 0.
	runKeys([]byte("s"))
	if state.SortBy != "requests" || state.ScrollOffset != 0 {
		t.Fatalf("expected SortBy=requests and ScrollOffset=0 after 's', got sort=%q offset=%d", state.SortBy, state.ScrollOffset)
	}

	// Resizing larger (pageSize 2 -> 3) when scrolled to max offset (3) must move to 1 on the very first Up keypress.
	state.ScrollOffset = 3
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		HandleKeypressesFromReader(bytes.NewReader([]byte("k")), state, cancel, nil, func() int { return 3 })
		_ = ctx
	}
	if state.ScrollOffset != 1 {
		t.Fatalf("after resizing pageSize 2->3 and pressing k once from offset 3, ScrollOffset = %d; want 1", state.ScrollOffset)
	}

	// Ctrl+L (0x0c) triggers an immediate render without mutating state.
	trigger := make(chan struct{}, 1)
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		HandleKeypressesFromReader(bytes.NewReader([]byte{12}), state, cancel, trigger, func() int { return 3 })
		_ = ctx
	}
	select {
	case <-trigger:
		// Success: Ctrl+L signaled immediate redraw.
	default:
		t.Fatalf("expected Ctrl+L to trigger screen redraw")
	}
}

func TestDashboardConcurrentRenderAndScrollRace(t *testing.T) {
	state := stats.NewGatewayState("paid", "tokens", false, nil, 4)
	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Writer: continuously record completions across 6 models and occasionally reset.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				name := "gemini-4-m" + strconv.Itoa(i%6)
				state.RecordCompletion(name, 200, stats.UsageMetadata{
					PromptTokenCount:     10,
					CandidatesTokenCount: 15,
					TotalTokenCount:      25,
				}, true, 0, "")
				if i%40 == 0 {
					state.Reset()
				}
			}
		}
	}()

	// Scroller: continuously send j/k/arrows/sort keys.
	wg.Add(1)
	go func() {
		defer wg.Done()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		keys := []byte("jj\x1b[B\x1b[Ak\x1b[Cs")
		for {
			select {
			case <-stop:
				return
			default:
				HandleKeypressesFromReader(bytes.NewReader(keys), state, cancel, nil, func() int { return 2 })
				_ = ctx
			}
		}
	}()

	// Renderer: continuously render dashboard at both 24-line and 30-line heights.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				h := 24
				if i%2 == 1 {
					h = 30
				}
				out := RenderActiveDashboard(state, 8080, h)
				if h == 24 && len(strings.Split(out, "\n")) > 24 {
					t.Errorf("concurrent h=24 render exceeded 24 lines")
					return
				}
			}
		}
	}()

	time.Sleep(100 * time.Millisecond)
	close(stop)
	wg.Wait()
}

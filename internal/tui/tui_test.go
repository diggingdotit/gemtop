package tui

import (
	"bytes"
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
	if config.AppVersion != "0.8.2" {
		t.Errorf("expected config.AppVersion '0.8.2', got: %s", config.AppVersion)
	}
	if config.AppVersionBanner != "v0.8.2-local" {
		t.Errorf("expected config.AppVersionBanner 'v0.8.2-local', got: %s", config.AppVersionBanner)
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

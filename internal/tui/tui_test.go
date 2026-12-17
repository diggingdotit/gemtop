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
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	samples := []stats.RequestSample{
		{Timestamp: now.Add(-10 * time.Second), Tokens: 500},
		{Timestamp: now.Add(-60 * time.Second), Tokens: 1000},
	}
	spark := RenderSparklineAt(samples, 10, now)
	runes := []rune(spark)
	if len(runes) != 10 {
		t.Errorf("expected sparkline rune length 10, got %d", len(runes))
	}
	// Bucket 9 covers [now-30s, now] (500 tokens); bucket 7 covers [now-90s, now-60s] (1000 tokens -> max '█').
	if runes[9] == ' ' || runes[7] != '█' {
		t.Errorf("unexpected deterministic sparkline buckets: %q", spark)
	}
}

func TestBoxAlignmentAndWidths(t *testing.T) {
	now := time.Now()
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      now.Add(-5 * time.Minute),
	}

	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:          "gemini-3.8-flash",
		LastSeen:      now,
		TotalReqs:     42,
		TotalTokens:   125000,
		PromptTokens:  100000,
		OutputTokens:  25000,
		CachedTokens:  5000,
		RPM:           12,
		TPM:           85000,
		RPD:           150,
		ChurnPercent:  12.0,
		WindowHistory: []stats.RequestSample{{Timestamp: now, Tokens: 85000}},
		History5m:     []stats.RequestSample{{Timestamp: now, Tokens: 85000}},
	}
	snap := state.DashboardView(now)
	view := NewViewState("tokens").Snapshot()

	screens := []struct {
		name string
		text string
	}{
		{"EmptyState", RenderEmptyState(snap, 8080)},
		{"HelpOverlay", RenderHelpOverlay()},
		{"QuotaOverlay", RenderQuotaOverlay()},
		{"ActiveDashboard", RenderActiveDashboard(snap, view, 8080, 24, now)},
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
	if config.AppVersion != "0.11.0" {
		t.Errorf("expected config.AppVersion '0.11.0', got: %s", config.AppVersion)
	}
	if config.AppVersionBanner != "v0.11.0-local" {
		t.Errorf("expected config.AppVersionBanner 'v0.11.0-local', got: %s", config.AppVersionBanner)
	}

	now := time.Now()
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      now,
	}

	empty := RenderEmptyState(state.DashboardView(now), 8080)
	if !strings.Contains(empty, config.AppVersionBanner) {
		t.Errorf("expected empty state to feature %s banner, got: %s", config.AppVersionBanner, empty)
	}

	state.Models["gemini-3.8-flash"] = &stats.ModelStats{
		Name:     "gemini-3.8-flash",
		LastSeen: now,
	}
	active := RenderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), 8080, 24, now)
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

	now := time.Now()
	snap := state.DashboardView(now)
	view := NewViewState("tokens").Snapshot()

	// 1. In standard 24-line mode (h = 24):
	dash24 := RenderActiveDashboard(snap, view, 8080, 24, now)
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
	dash30 := RenderActiveDashboard(snap, view, 8080, 30, now)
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

		now := time.Now()
		out := RenderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), 8080, 24, now)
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

func TestDashboardHeaderTelemetrySources(t *testing.T) {
	now := time.Now()
	state := stats.NewGatewayState("paid", false, nil, 4)
	state.SetSources([]string{"Proxy", "Antigravity"})

	empty := RenderEmptyState(state.DashboardView(now), 8080)
	if !strings.Contains(empty, "Sources: Proxy + Antigravity") {
		t.Errorf("expected Sources: Proxy + Antigravity in empty state:\n%s", empty)
	}
	if lines := strings.Split(empty, "\n"); len(lines) > 24 {
		t.Errorf("empty state with sources exceeded 24 lines: %d", len(lines))
	}

	state.RecordCompletion("gemini-4-carbon-medium", 200, stats.UsageMetadata{
		PromptTokenCount: 500, CachedContentTokenCount: 250, CandidatesTokenCount: 100, TotalTokenCount: 600,
	}, true, 0, "")

	dash := RenderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), 8080, 24, now)
	if !strings.Contains(dash, "[1] AI Studio") || !strings.Contains(dash, "[2] Antigravity") {
		t.Errorf("expected two-track tab bar in active dashboard:\n%s", dash)
	}
	if lines := strings.Split(dash, "\n"); len(lines) > 24 {
		t.Errorf("active dashboard with sources exceeded 24 lines: %d", len(lines))
	}
}

func Test80x24GeometryAndDeprecationWarnings(t *testing.T) {
	assertMaxGeometry := func(t *testing.T, label, screen string, maxLines, maxCols int) {
		t.Helper()
		lines := strings.Split(screen, "\n")
		if maxLines > 0 && len(lines) > maxLines {
			t.Errorf("[%s] line count = %d; want <= %d\n%s", label, len(lines), maxLines, screen)
		}
		for idx, line := range lines {
			w := VisibleWidth(line)
			if w > maxCols {
				t.Errorf("[%s:line %d] visible width = %d; want <= %d: %q", label, idx+1, w, maxCols, StripAnsi(line))
			}
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "╭") || strings.HasPrefix(trimmed, "│") || strings.HasPrefix(trimmed, "╰") {
				if bw := VisibleWidth(trimmed); bw != 76 {
					t.Errorf("[%s:line %d] box border width = %d; want 76: %q", label, idx+1, bw, StripAnsi(trimmed))
				}
			}
		}
	}

	now := time.Now()
	view := NewViewState("tokens").Snapshot()

	// 1. Empty state without deprecation.
	cleanEmpty := stats.NewGatewayState("paid", false, nil, 4)
	outCleanEmpty := RenderEmptyState(cleanEmpty.DashboardView(now), 8080)
	assertMaxGeometry(t, "EmptyState(clean)", outCleanEmpty, 24, 76)

	// 2. Empty state with single deprecated model + replacement hint.
	depEmpty := stats.NewGatewayState("paid", true, []string{"gemini-4-argon"}, 4)
	outDepEmpty := RenderEmptyState(depEmpty.DashboardView(now), 8080)
	assertMaxGeometry(t, "EmptyState(gemini-4-argon)", outDepEmpty, 24, 76)
	if !strings.Contains(outDepEmpty, "gemini-4-argon ➔ gemini-4-carbon") {
		t.Errorf("expected replacement hint 'gemini-4-argon ➔ gemini-4-carbon' in empty state:\n%s", outDepEmpty)
	}
	if strings.Contains(outDepEmpty, "< v4") {
		t.Errorf("unexpected hardcoded '< v4' wording in empty state:\n%s", outDepEmpty)
	}

	// 3. Empty state with many deprecated models and oversized profile name.
	manyDep := stats.NewGatewayState(
		"enterprise-super-long-custom-profile-identifier-that-exceeds-72-columns-easily",
		true,
		[]string{"gemini-1.0-pro", "gemini-1.5-flash", "gemini-2.0-flash", "gemini-3.0-flash", "gemini-3.5-flash", "gemini-3.8-flash", "gemini-4-argon", "gemini-pro"},
		4,
	)
	outManyEmpty := RenderEmptyState(manyDep.DashboardView(now), 8080)
	assertMaxGeometry(t, "EmptyState(manyDep+longProfile)", outManyEmpty, 24, 76)

	// 4. Active dashboard at h=24 and h=30 with live deprecated traffic, Gemini 5+, long model ID, and LastClientError.
	activeState := stats.NewGatewayState("paid", false, nil, 4)
	activeState.RecordCompletion("gemini-4-argon", 200, stats.UsageMetadata{
		PromptTokenCount: 100, CandidatesTokenCount: 50, TotalTokenCount: 150,
	}, true, 0, "")
	activeState.RecordCompletion("gemini-5.2-pro-thinking", 200, stats.UsageMetadata{
		PromptTokenCount: 80, CandidatesTokenCount: 20, ThoughtsTokenCount: 200, TotalTokenCount: 300,
	}, true, 0, "")
	longModel := "gemini-5-" + strings.Repeat("x", 110)
	activeState.RecordCompletion(longModel, 404, stats.UsageMetadata{}, false, 0, "404 Not Found (model not found)")

	activeSnap := activeState.DashboardView(now)
	dash24 := RenderActiveDashboard(activeSnap, view, 8080, 24, now)
	assertMaxGeometry(t, "ActiveDashboard(h=24,deprecated+long)", dash24, 24, 76)
	plain24 := StripAnsi(dash24)
	if !strings.Contains(plain24, "[DEPRECATED]") {
		t.Errorf("expected [DEPRECATED] badge on active deprecated model row in h=24:\n%s", plain24)
	}
	if !strings.Contains(plain24, "Deprec") {
		t.Errorf("expected compact Health line deprecation indicator in h=24:\n%s", plain24)
	}
	if !strings.Contains(plain24, "[q] Quit") {
		t.Errorf("expected footer keybindings intact on row <=24 in h=24:\n%s", plain24)
	}

	dash30 := RenderActiveDashboard(activeSnap, view, 8080, 30, now)
	assertMaxGeometry(t, "ActiveDashboard(h=30,deprecated+long)", dash30, 0, 76)
	plain30 := StripAnsi(dash30)
	if !strings.Contains(plain30, "Model Warning:") || !strings.Contains(plain30, "gemini-4-argon") {
		t.Errorf("expected expanded Model Warning with gemini-4-argon in h=30:\n%s", plain30)
	}
	if strings.Contains(plain30, "< v4") {
		t.Errorf("unexpected '< v4' assumption in h=30 diagnostics:\n%s", plain30)
	}
}

func TestHelpAndQuotaOverlaysGenerationAgnostic(t *testing.T) {
	help := RenderHelpOverlay()
	if !strings.Contains(help, "404 Model Not Found") {
		t.Errorf("expected '404 Model Not Found' in RenderHelpOverlay, got:\n%s", help)
	}
	if strings.Contains(help, "Model Not Met") {
		t.Errorf("unexpected typo 'Model Not Met' in RenderHelpOverlay")
	}

	quota := RenderQuotaOverlay()
	if strings.Contains(quota, "Gemini 4 Hydrogen") {
		t.Errorf("unexpected hardcoded '(Gemini 4 Hydrogen)' in RenderQuotaOverlay:\n%s", quota)
	}
}

func TestVisibleWidthAndTruncateVisibleConsistency(t *testing.T) {
	samples := []string{
		"👋 Ready for traffic!",
		"🛑 THROTTLED status",
		"モデル-gemini-5-日本語-テスト",
		"\033[1;33m[DEPRECATED]\033[0m gemini-4-argon",
		"combining e\u0301 mark test",
		strings.Repeat("wide-title-", 15),
	}
	for _, s := range samples {
		for maxW := 0; maxW <= 25; maxW++ {
			trunc := TruncateVisible(s, maxW)
			gotW := VisibleWidth(trunc)
			if gotW > maxW {
				t.Errorf("TruncateVisible(%q, %d) produced visible width %d (> %d): %q", s, maxW, gotW, maxW, trunc)
			}
			if strings.Contains(s, "\033[") && len(trunc) > 0 && !strings.HasSuffix(trunc, "\033[0m") {
				t.Errorf("expected truncated ANSI string %q to end with SGR reset \\033[0m", trunc)
			}
		}
	}

	// Oversized box top, split box row, and unbordered split row must strictly equal 76 columns.
	longLeft := "Profile: [ " + strings.Repeat("very-long-profile-", 6) + " ]"
	longRight := "Active Models: 12   Uptime: 99h 59m"
	if w := VisibleWidth(MakeBoxTop(strings.Repeat("HEADER-", 20))); w != 76 {
		t.Errorf("MakeBoxTop(oversized) width = %d; want 76", w)
	}
	if w := VisibleWidth(MakeBoxRowSplit(longLeft, longRight)); w != 76 {
		t.Errorf("MakeBoxRowSplit(oversized) width = %d; want 76", w)
	}
	if w := VisibleWidth(FormatRowSplit(" #1 "+strings.Repeat("gemini-5-custom-", 8), "[ 99% of traffic ]  Seen: 1s", 76)); w != 76 {
		t.Errorf("FormatRowSplit(oversized, 76) width = %d; want 76", w)
	}
}

func TestCachingHitRateDenominator(t *testing.T) {
	cases := []struct {
		prompt int
		cached int
		want   string
	}{
		{prompt: 100, cached: 100, want: "(100% hit rate)"},
		{prompt: 100, cached: 25, want: "(25% hit rate)"},
		{prompt: 100, cached: 200, want: "(100% hit rate)"}, // clamped <= 100
		{prompt: 0, cached: 0, want: "(0% hit rate)"},
	}
	for _, tc := range cases {
		var buf strings.Builder
		RenderAggregateTotalsSection(&buf, 1, 100, 1, 150, tc.prompt, 50, tc.cached, "▬  0%", "          ")
		out := buf.String()
		if !strings.Contains(out, tc.want) {
			t.Errorf("for prompt=%d cached=%d, expected %q in:\n%s", tc.prompt, tc.cached, tc.want, out)
		}
	}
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
	now := time.Now()
	renderAt := func(numModels, offset, h int) string {
		st := &stats.GatewayState{
			Models:         make(map[string]*stats.ModelStats),
			CurrentProfile: "paid",
			StartTime:      now.Add(-10 * time.Minute),
		}
		for i := 1; i <= numModels; i++ {
			name := "gemini-model-" + strconv.Itoa(i)
			st.Models[name] = &stats.ModelStats{
				Name:        name,
				TotalTokens: (numModels - i + 1) * 10000, // model-1 highest, model-N lowest
				RPM:         i,
				TPM:         i * 1000,
				RPD:         i * 10,
				LastSeen:    now,
			}
		}
		vs := NewViewState("tokens")
		vs.SetScrollOffset(offset)
		return RenderActiveDashboard(st.DashboardView(now), vs.Snapshot(), 8080, h, now)
	}

	// 1. Top of list (offset=0, h=24 -> 2 visible out of 5)
	dashTop := renderAt(5, 0, 24)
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
	dashMid := renderAt(5, 1, 24)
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
	dashBottom := renderAt(5, 99, 24)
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
	dashNeg := renderAt(5, -3, 24)
	if !strings.Contains(dashNeg, "#1 gemini-model-1") {
		t.Errorf("expected negative offset to clamp to #1, got:\n%s", dashNeg)
	}

	// 5. Expanded height h=30 (page size 3) scrolled to bottom (#3, #4, #5)
	dash30 := renderAt(5, 2, 30)
	if !strings.Contains(dash30, "[3-5/5 ↑ j/k]") {
		t.Errorf("expected [3-5/5 ↑ j/k] for h=30 at offset 2, got:\n%s", dash30)
	}
	if !strings.Contains(dash30, "#3 gemini-model-3") || !strings.Contains(dash30, "#5 gemini-model-5") {
		t.Errorf("expected #3..#5 for h=30 at offset 2, got:\n%s", dash30)
	}

	// 6. When all models fit, no scroll indicator is shown
	dashFit := renderAt(2, 0, 24)
	if strings.Contains(dashFit, "j/k]") {
		t.Errorf("did not expect scroll indicator when all models fit, got:\n%s", dashFit)
	}
}

func TestHandleKeypressesScrollingAndEscapeSequences(t *testing.T) {
	state := &stats.GatewayState{
		Models:         make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
	}
	view := NewViewState("tokens")
	for i := 1; i <= 5; i++ {
		name := "model-" + strconv.Itoa(i)
		state.Models[name] = &stats.ModelStats{Name: name}
	}

	runKeys := func(input []byte) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		trigger := make(chan struct{}, 16)
		HandleKeypressesFromReader(bytes.NewReader(input), state, view, cancel, trigger, func() int { return 2 })
		_ = ctx
	}

	// Scroll down twice via j and Down arrow (\x1b[B): 0 -> 1 -> 2
	runKeys([]byte("j\x1b[B"))
	if got := view.Snapshot().ScrollOffset; got != 2 {
		t.Fatalf("after j + Down, ScrollOffset = %d; want 2", got)
	}

	// Scroll down past max (5 models, pageSize 2 => max offset 3)
	runKeys([]byte("jjj"))
	if got := view.Snapshot().ScrollOffset; got != 3 {
		t.Fatalf("after clamping at max, ScrollOffset = %d; want 3", got)
	}

	// Scroll up via Up arrow (\x1b[A) and k: 3 -> 2 -> 1
	runKeys([]byte("\x1b[Ak"))
	if got := view.Snapshot().ScrollOffset; got != 1 {
		t.Fatalf("after Up + k, ScrollOffset = %d; want 1", got)
	}

	// Right arrow (\x1b[C), Ctrl+Right (\x1b[1;5C), and PageUp (\x1b[5~) must be consumed cleanly and NOT trigger 'c' Clear!
	runKeys([]byte("\x1b[C\x1b[1;5C\x1b[5~"))
	if state.ModelCount() != 5 {
		t.Fatalf("non-vertical CSI escape sequences accidentally cleared models: len=%d", state.ModelCount())
	}

	// SS3 application cursor mode (\x1bOB Down, \x1bOA Up): 1 -> 2 -> 1
	runKeys([]byte("\x1bOB"))
	if got := view.Snapshot().ScrollOffset; got != 2 {
		t.Fatalf("after SS3 Down (\\x1bOB), ScrollOffset = %d; want 2", got)
	}
	runKeys([]byte("\x1bOA"))
	if got := view.Snapshot().ScrollOffset; got != 1 {
		t.Fatalf("after SS3 Up (\\x1bOA), ScrollOffset = %d; want 1", got)
	}

	// Open help overlay ('h'), verify scroll keys do not move offset while overlay is open, then bare Esc closes it.
	runKeys([]byte("h"))
	if view.Snapshot().ActiveModal != ModalHelp {
		t.Fatalf("expected ActiveModal=ModalHelp after pressing 'h'")
	}
	runKeys([]byte("j"))
	if got := view.Snapshot().ScrollOffset; got != 1 {
		t.Fatalf("expected ScrollOffset unchanged while Help overlay is open, got %d", got)
	}
	runKeys([]byte{27}) // Bare Esc
	if view.Snapshot().ActiveModal != ModalNone {
		t.Fatalf("expected bare Esc to close Help overlay")
	}

	// Toggle sort ('s') resets scroll offset to 0.
	runKeys([]byte("s"))
	if vs := view.Snapshot(); vs.SortBy != "requests" || vs.ScrollOffset != 0 {
		t.Fatalf("expected SortBy=requests and ScrollOffset=0 after 's', got sort=%q offset=%d", vs.SortBy, vs.ScrollOffset)
	}

	// Resizing larger (pageSize 2 -> 3) when scrolled to max offset (3) must move to 1 on the very first Up keypress.
	view.SetScrollOffset(3)
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		HandleKeypressesFromReader(bytes.NewReader([]byte("k")), state, view, cancel, nil, func() int { return 3 })
		_ = ctx
	}
	if got := view.Snapshot().ScrollOffset; got != 1 {
		t.Fatalf("after resizing pageSize 2->3 and pressing k once from offset 3, ScrollOffset = %d; want 1", got)
	}

	// Ctrl+L (0x0c) triggers an immediate render without mutating state.
	trigger := make(chan struct{}, 1)
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		HandleKeypressesFromReader(bytes.NewReader([]byte{12}), state, view, cancel, trigger, func() int { return 3 })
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
	state := stats.NewGatewayState("paid", false, nil, 4)
	view := NewViewState("tokens")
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
				HandleKeypressesFromReader(bytes.NewReader(keys), state, view, cancel, nil, func() int { return 2 })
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
				now := time.Now()
				out := RenderActiveDashboard(state.DashboardView(now), view.Snapshot(), 8080, h, now)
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

func TestRenderSparklineNonPositiveBuckets(t *testing.T) {
	samples := []stats.RequestSample{{Timestamp: time.Now(), Tokens: 500}}
	if got := RenderSparkline(samples, 0); got != "" {
		t.Errorf("RenderSparkline(samples, 0) = %q; want empty string", got)
	}
	if got := RenderSparkline(samples, -5); got != "" {
		t.Errorf("RenderSparkline(samples, -5) = %q; want empty string", got)
	}
}

func TestRenderConfiguredTargetHost(t *testing.T) {
	now := time.Now()
	state := stats.NewGatewayState("paid", false, nil, 4)
	state.SetTargetHost("proxy.internal:8443")
	view := NewViewState("tokens").Snapshot()

	empty := RenderEmptyState(state.DashboardView(now), 8080)
	if !strings.Contains(empty, "http://localhost:8080 ➔ proxy.internal:8443") {
		t.Errorf("expected custom TargetHost in empty state, got:\n%s", empty)
	}
	for i, line := range strings.Split(empty, "\n") {
		if vw := VisibleWidth(line); vw > 76 {
			t.Errorf("empty state line %d exceeds 76 cols (width=%d): %q", i+1, vw, line)
		}
	}

	state.RecordCompletion("gemini-4-neon", 200, stats.UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 5, TotalTokenCount: 15}, true, 0, "")
	active := RenderActiveDashboard(state.DashboardView(now), view, 8080, 24, now)
	if !strings.Contains(active, "http://localhost:8080 ➔ proxy.internal:8443") {
		t.Errorf("expected custom TargetHost in active dashboard, got:\n%s", active)
	}
	if lines := strings.Split(active, "\n"); len(lines) > 24 {
		t.Errorf("compact active dashboard exceeded 24 lines: %d", len(lines))
	}

	// Control characters in TargetHost must be sanitized.
	state.SetTargetHost("evil\x1b[31m.example.com")
	sanitized := RenderActiveDashboard(state.DashboardView(now), view, 8080, 24, now)
	if strings.Contains(sanitized, "\x1b[31m.example.com") {
		t.Errorf("expected ANSI sequence in TargetHost to be sanitized")
	}
}

func TestSplitAIStudioAndAntigravityPanels(t *testing.T) {
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)

	assertGeometry := func(t *testing.T, label, screen string, maxLines int) {
		t.Helper()
		lines := strings.Split(screen, "\n")
		if maxLines > 0 && len(lines) > maxLines {
			t.Errorf("[%s] exceeded %d lines: got %d\n%s", label, maxLines, len(lines), screen)
		}
		for i, line := range lines {
			if vw := VisibleWidth(line); vw > 76 {
				t.Errorf("[%s:line %d] exceeded 76 cols (width=%d): %q", label, i+1, vw, StripAnsi(line))
			}
		}
	}

	// 1. Antigravity-only: TrackAuto focuses Track 2 (Antigravity) and shows "no current activity" for Track 1.
	agyOnly := stats.NewGatewayState("paid", false, nil, 4)
	agyOnly.SetClock(func() time.Time { return now })
	agyOnly.SetSources([]string{"Proxy", "Antigravity"})
	agyOnly.RecordCompletionWithSource("antigravity", "gemini-4-carbon-medium", 200, stats.UsageMetadata{
		PromptTokenCount: 2000, CachedContentTokenCount: 1500, CandidatesTokenCount: 500, TotalTokenCount: 2500,
	}, true, 0, "")

	outAgyOnly := RenderActiveDashboard(agyOnly.DashboardView(now), NewViewState("tokens").Snapshot(), 8080, 24, now)
	assertGeometry(t, "AntigravityOnly(h=24)", outAgyOnly, 24)
	if !strings.Contains(outAgyOnly, "[1] AI Studio (no current activity)") || !strings.Contains(outAgyOnly, "[Σ] ANTIGRAVITY USAGE") || !strings.Contains(outAgyOnly, "5h Window:") || !strings.Contains(outAgyOnly, "7d Weekly:") {
		t.Errorf("expected Antigravity track with idle AI Studio one-liner, got:\n%s", outAgyOnly)
	}
	if strings.Contains(outAgyOnly, "    RPM  ") {
		t.Errorf("did not expect AI Studio RPM bar in Antigravity track:\n%s", outAgyOnly)
	}

	// 1b. Manually switching to Track 1 while AI Studio is idle shows crisp one-liner.
	vIdleProxy := NewViewState("tokens")
	vIdleProxy.SetTrack(TrackAIStudio)
	outIdleProxy := RenderActiveDashboard(agyOnly.DashboardView(now), vIdleProxy.Snapshot(), 8080, 24, now)
	assertGeometry(t, "IdleAIStudioTrack(h=24)", outIdleProxy, 24)
	if !strings.Contains(outIdleProxy, "No current AI Studio API activity") {
		t.Errorf("expected idle AI Studio message, got:\n%s", outIdleProxy)
	}

	// 2. Both Proxy (AI Studio) and Antigravity active: verify ZERO combined totals cross-contamination.
	both := stats.NewGatewayState("paid", false, nil, 4)
	both.SetClock(func() time.Time { return now })
	both.SetSources([]string{"Proxy", "Antigravity"})
	both.RecordCompletionWithSource("proxy", "gemini-4-neon", 200, stats.UsageMetadata{
		PromptTokenCount: 500, CandidatesTokenCount: 100, TotalTokenCount: 600,
	}, true, 0, "")
	both.RecordCompletionWithSource("antigravity", "gemini-4-carbon-medium", 200, stats.UsageMetadata{
		PromptTokenCount: 2000, CachedContentTokenCount: 1600, CandidatesTokenCount: 400, TotalTokenCount: 2400,
	}, true, 0, "")

	snapBoth := both.DashboardView(now)
	view := NewViewState("tokens")

	// 2a. Track 1 (AI Studio): shows ONLY 600 proxy tokens (NOT combined 3000!), plus live Antigravity badge in header.
	track1 := RenderActiveDashboard(snapBoth, view.Snapshot(), 8080, 24, now)
	assertGeometry(t, "Track1AIStudio(h=24)", track1, 24)
	if !strings.Contains(track1, "[Σ] AI STUDIO API TOTALS") || !strings.Contains(track1, "Today: 1 reqs · 600 tokens") {
		t.Errorf("expected isolated AI Studio totals (1 req / 600 tokens), got:\n%s", track1)
	}
	if !strings.Contains(track1, "[2] Antigravity (5h:2k 7d:2k)") {
		t.Errorf("expected live Antigravity 5h/7d tab badge in header, got:\n%s", track1)
	}

	// 2b. Press Tab -> Track 2 (Antigravity): shows ONLY 2k Antigravity 5h/7d tokens, plus live AI Studio badge in header.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	HandleKeypressesFromReader(bytes.NewReader([]byte{9}), both, view, cancel, nil, func() int { return 2 })
	_ = ctx
	if view.Snapshot().Track != TrackAntigravity {
		t.Fatalf("expected Tab to toggle TrackAuto(AIStudio) -> TrackAntigravity, got %v", view.Snapshot().Track)
	}
	track2 := RenderActiveDashboard(snapBoth, view.Snapshot(), 8080, 24, now)
	assertGeometry(t, "Track2Antigravity(h=24)", track2, 24)
	if !strings.Contains(track2, "[Σ] ANTIGRAVITY USAGE") || !strings.Contains(track2, "gemini-4-carbon-medium") || !strings.Contains(track2, "[1] AI Studio (1 RPM") {
		t.Errorf("expected Antigravity track + live AI Studio badge, got:\n%s", track2)
	}

	// 2c. Press '1' -> Track 1, press '2' -> Track 2.
	HandleKeypressesFromReader(bytes.NewReader([]byte("1")), both, view, cancel, nil, func() int { return 2 })
	if view.Snapshot().Track != TrackAIStudio {
		t.Fatalf("expected '1' to select TrackAIStudio, got %v", view.Snapshot().Track)
	}
	HandleKeypressesFromReader(bytes.NewReader([]byte("2")), both, view, cancel, nil, func() int { return 2 })
	if view.Snapshot().Track != TrackAntigravity {
		t.Fatalf("expected '2' to select TrackAntigravity, got %v", view.Snapshot().Track)
	}

	// 3. Quota explainer overlay fits <= 24 lines, 76 cols, and documents separate quotas + 5h/weekly + BYOK.
	quota := RenderQuotaOverlay()
	assertGeometry(t, "QuotaOverlayExplainer", quota, 24)
	for _, needle := range []string{"AI STUDIO API", "NO weekly quota", "5-hour rolling refill", "BYOK", "/usage"} {
		if !strings.Contains(quota, needle) {
			t.Errorf("expected %q in RenderQuotaOverlay, got:\n%s", needle, quota)
		}
	}
}

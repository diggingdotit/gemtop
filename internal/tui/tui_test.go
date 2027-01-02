package tui

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
)

func testCatalog() *config.Catalog {
	return config.NewDefaultCatalog()
}

func renderActiveDashboard(snap stats.DashboardSnapshot, view ViewSnapshot, catalog QuotaCatalog, termHeight int, now time.Time) string {
	return NewRenderer(true).RenderActiveDashboard(snap, view, catalog, 8080, termHeight, now)
}

func handleKeypressesWithPageSize(r *bytes.Reader, state *stats.GatewayState, view *ViewState, catalog QuotaCatalog, cancel context.CancelFunc, triggerRender chan struct{}, pageSize int) {
	handleKeypresses(r, state, view, catalog, cancel, triggerRender, func(vs ViewSnapshot) (int, int) {
		now := time.Now()
		total, _ := ResolveSectionScrollBounds(state.DashboardView(now), vs, MinTermRows, now)
		return total, max(1, pageSize)
	})
}

func TestStatusBadgeFormatting(t *testing.T) {
	mono := NewRenderer(false) // Strip ANSI

	b1 := mono.RenderStatusBadge(50)
	if b1 != "[OK]" {
		t.Errorf("expected [OK], got %q", b1)
	}

	b2 := mono.RenderStatusBadge(85)
	if b2 != "[WARN]" {
		t.Errorf("expected [WARN], got %q", b2)
	}

	b3 := mono.RenderStatusBadge(95)
	if b3 != "[CRIT]" {
		t.Errorf("expected [CRIT], got %q", b3)
	}
}

func TestConfigWarningAndSpend10mAlertRendering(t *testing.T) {
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	cat := testCatalog()

	// 1. Empty state with ConfigWarning fits within 24 lines and 76 visible cols.
	emptySnap := stats.DashboardSnapshot{
		Profile:       "paid",
		TargetHost:    "generativelanguage.googleapis.com",
		ConfigWarning: "invalid JSON in ~/.gemtop.json: unexpected end of JSON input",
	}
	emptyOut := RenderEmptyState(emptySnap, cat, 8080)
	if !strings.Contains(emptyOut, "Config error (using defaults):") {
		t.Fatalf("expected config warning in EmptyState:\n%s", emptyOut)
	}
	emptyLines := strings.Split(emptyOut, "\n")
	if len(emptyLines) > MinTermRows {
		t.Fatalf("EmptyState with ConfigWarning has %d lines; want <= %d", len(emptyLines), MinTermRows)
	}
	for i, line := range emptyLines {
		if w := VisibleWidth(line); w > BoxOuterWidth {
			t.Fatalf("EmptyState line %d width = %d > %d: %q", i+1, w, BoxOuterWidth, line)
		}
	}

	// 2. Active dashboard highlights 10m Spend with [WARN] when >= Spend10mWarnUSD (paid only).
	activeSnap := stats.DashboardSnapshot{
		Profile:              "paid",
		TargetHost:           "generativelanguage.googleapis.com",
		StartTime:            now.Add(-5 * time.Minute),
		Total2xx:             4,
		TodaySpendUSD:        9.50,
		Spend10mUSD:          8.50,
		Spend10mWarnUSD:      8.00,
		Spend10mWarnExceeded: true,
		ProxyModels: []stats.ModelView{{
			Name:        "gemini-4-neon",
			RPM:         2,
			TPM:         10000,
			RPD:         4,
			SpendUSD:    9.50,
			Spend10mUSD: 8.50,
		}},
	}
	view := NewViewState(config.SortByTokens).Snapshot()
	mono := NewRenderer(false)
	outMono := mono.RenderActiveDashboard(activeSnap, view, cat, 8080, 34, now)
	if !strings.Contains(outMono, "$8.50 [WARN]") {
		t.Fatalf("expected '$8.50 [WARN]' in mono active dashboard:\n%s", outMono)
	}
	if !strings.Contains(outMono, "exceeded threshold $8.00") {
		t.Fatalf("expected expanded 10m spend threshold alert on 34-row terminal:\n%s", outMono)
	}

	// Free profile must not show 10m Spend [WARN].
	freeSnap := activeSnap
	freeSnap.Profile = "free"
	freeSnap.Spend10mWarnExceeded = false
	outFree := mono.RenderActiveDashboard(freeSnap, view, cat, 8080, 34, now)
	if strings.Contains(outFree, "[WARN]") {
		t.Fatalf("did not expect 10m Spend [WARN] on free profile:\n%s", outFree)
	}

	// ConfigWarning must appear on compact 24-row active dashboard too.
	warnSnap := activeSnap
	warnSnap.ConfigWarning = "invalid JSON in ~/.gemtop.json"
	outWarn24 := mono.RenderActiveDashboard(warnSnap, view, cat, 8080, 24, now)
	if !strings.Contains(outWarn24, "Config:") {
		t.Fatalf("expected Config warning in 24-row active dashboard:\n%s", outWarn24)
	}
}

func TestHelpAndQuotaOverlaysIncludeAIStudioWebUIWithin24x76(t *testing.T) {
	overlays := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "HelpOverlay",
			text: RenderHelpOverlay(),
			want: []string{"AI STUDIO WEB:", "aistudio.google.com"},
		},
		{
			name: "QuotaOverlay",
			text: RenderQuotaOverlay(),
			want: []string{"AI STUDIO WEB UI", "aistudio.google.com", "Also Tracked Live by gemtop"},
		},
	}

	for _, ov := range overlays {
		for _, sub := range ov.want {
			if !strings.Contains(ov.text, sub) {
				t.Errorf("%s missing %q:\n%s", ov.name, sub, ov.text)
			}
		}
		lines := strings.Split(ov.text, "\n")
		if len(lines) > MinTermRows {
			t.Errorf("%s has %d lines; want <= %d", ov.name, len(lines), MinTermRows)
		}
		for i, line := range lines {
			if w := VisibleWidth(line); w != BoxOuterWidth {
				t.Errorf("%s line %d visible width = %d; want %d (%q)", ov.name, i+1, w, BoxOuterWidth, line)
			}
		}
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
		ProxyModels:    make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      now.Add(-5 * time.Minute),
	}

	state.ProxyModels["gemini-3.8-flash"] = &stats.ModelStats{
		Name:         "gemini-3.8-flash",
		LastSeen:     now,
		TotalReqs:    42,
		TotalTokens:  125000,
		PromptTokens: 100000,
		OutputTokens: 25000,
		CachedTokens: 5000,
		RPM:          12,
		TPM:          85000,
		RPD:          150,
		ChurnPercent: 12.0,
		Samples:      []stats.RequestSample{{Timestamp: now, Tokens: 85000}},
	}
	snap := state.DashboardView(now)
	view := NewViewState("tokens").Snapshot()

	screens := []struct {
		name string
		text string
	}{
		{"EmptyState", RenderEmptyState(snap, testCatalog(), 8080)},
		{"HelpOverlay", RenderHelpOverlay()},
		{"QuotaOverlay", RenderQuotaOverlay()},
		{"ActiveDashboard", renderActiveDashboard(snap, view, testCatalog(), 24, now)},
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
	if config.AppVersion != "1.20270102.1" {
		t.Errorf("expected config.AppVersion '1.20270102.1', got: %s", config.AppVersion)
	}
	if config.AppVersionBanner != "v1.20270102.1-local" {
		t.Errorf("expected config.AppVersionBanner 'v1.20270102.1-local', got: %s", config.AppVersionBanner)
	}

	now := time.Now()
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
		CurrentProfile: "free",
		StartTime:      now,
	}

	empty := RenderEmptyState(state.DashboardView(now), testCatalog(), 8080)
	if !strings.Contains(empty, config.AppVersionBanner) {
		t.Errorf("expected empty state to feature %s banner, got: %s", config.AppVersionBanner, empty)
	}

	state.ProxyModels["gemini-3.8-flash"] = &stats.ModelStats{
		Name:     "gemini-3.8-flash",
		LastSeen: now,
	}
	active := renderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 24, now)
	if !strings.Contains(active, "gemtop v"+config.AppVersion) {
		t.Errorf("expected active dashboard to feature gemtop v%s header, got: %s", config.AppVersion, active)
	}
}

func TestRenderEmptyStateEnvVarGuidance(t *testing.T) {
	now := time.Now()
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
		StartTime:      now,
	}

	empty := RenderEmptyState(state.DashboardView(now), testCatalog(), 8080)
	if !strings.Contains(empty, `export GOOGLE_GEMINI_BASE_URL="http://localhost:8080"`) {
		t.Errorf("expected empty state to instruct GOOGLE_GEMINI_BASE_URL, got:\n%s", empty)
	}
	if strings.Contains(empty, "GEMINI_API_ENDPOINT") {
		t.Errorf("expected empty state not to reference legacy GEMINI_API_ENDPOINT, got:\n%s", empty)
	}

	lines := strings.Split(empty, "\n")
	if len(lines) > 24 {
		t.Errorf("expected empty state <= 24 rows, got %d", len(lines))
	}
	for i, line := range lines {
		if w := VisibleWidth(line); w > BoxOuterWidth {
			t.Errorf("empty state line %d exceeds %d cols (%d): %q", i+1, BoxOuterWidth, w, line)
		}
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
		ProxyModels:    make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
		StartTime:      time.Now().Add(-1 * time.Hour),
	}
	state.ProxyModels["gemini-3.8-flash"] = &stats.ModelStats{
		Name:        "gemini-3.8-flash",
		TotalTokens: 500000,
		LastSeen:    time.Now(),
	}
	state.ProxyModels["gemini-3.1-pro-preview"] = &stats.ModelStats{
		Name:        "gemini-3.1-pro-preview",
		TotalTokens: 250000,
		LastSeen:    time.Now(),
	}
	state.ProxyModels["gemini-3.5-flash-lite"] = &stats.ModelStats{
		Name:        "gemini-3.5-flash-lite",
		TotalTokens: 100000,
		LastSeen:    time.Now(),
	}

	now := time.Now()
	snap := state.DashboardView(now)
	view := NewViewState("tokens").Snapshot()

	// 1. In standard 24-line compact mode (h = 24): all 3 models fit without scrolling.
	dash24 := renderActiveDashboard(snap, view, testCatalog(), 24, now)
	if !strings.Contains(dash24, "AI STUDIO API (PT ") {
		t.Errorf("expected AI STUDIO API header for h=24, got: %s", dash24)
	}
	if !strings.Contains(dash24, "gemini-3.8-flash") || !strings.Contains(dash24, "gemini-3.1-pro") || !strings.Contains(dash24, "gemini-3.5-flash") {
		t.Errorf("expected all 3 models visible on compact h=24, got: %s", dash24)
	}
	if !strings.Contains(dash24, " Health:") {
		t.Errorf("expected condensed Health line for h=24")
	}
	if strings.Contains(dash24, " Burn ") {
		t.Errorf("did not expect standard-tier burn subline for compact h=24")
	}

	lines24 := strings.Split(dash24, "\n")
	if len(lines24) > 24 {
		t.Errorf("renderActiveDashboard for h=24 exceeded 24 lines: got %d lines", len(lines24))
	}

	// 2. In standard mode (h = 30): adds burn sparkline, runway, cache%, and thk% subline.
	dash30 := renderActiveDashboard(snap, view, testCatalog(), 30, now)
	if !strings.Contains(dash30, " Burn ") || !strings.Contains(dash30, "Runway:") || !strings.Contains(dash30, "Cache ") || !strings.Contains(dash30, "Thk ") {
		t.Errorf("expected standard-tier burn/runway subline for h=30, got: %s", dash30)
	}
	if len(strings.Split(dash30, "\n")) > 30 {
		t.Errorf("renderActiveDashboard for h=30 exceeded 30 lines")
	}

	// 3. In detailed mode (h = 38): adds bottleneck capacity bar and 4-way token split.
	dash38 := renderActiveDashboard(snap, view, testCatalog(), 38, now)
	if !strings.Contains(dash38, "↳ ") || !strings.Contains(dash38, "Unc:") || !strings.Contains(dash38, "Cache:") || !strings.Contains(dash38, "Thk:") {
		t.Errorf("expected detailed-tier bottleneck capacity bar and 4-way split for h=38, got: %s", dash38)
	}
	if len(strings.Split(dash38, "\n")) > 38 {
		t.Errorf("renderActiveDashboard for h=38 exceeded 38 lines")
	}
}

func TestActiveDashboardLineBudget(t *testing.T) {
	// Test varying model counts under h=24 to ensure output strictly never exceeds 24 lines.
	for numModels := 0; numModels <= 8; numModels++ {
		state := &stats.GatewayState{
			ProxyModels:     make(map[string]*stats.ModelStats),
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
			state.ProxyModels[name] = &stats.ModelStats{
				Name:        name,
				TotalTokens: i * 10000,
				RPM:         i * 2,
				TPM:         i * 5000,
				RPD:         i * 50,
				LastSeen:    time.Now(),
			}
		}

		now := time.Now()
		out := renderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 24, now)
		lines := strings.Split(out, "\n")
		if len(lines) > 24 {
			t.Fatalf("with %d models, h=24 produced %d lines (must never exceed 24):\n%s", numModels, len(lines), out)
		}
	}
}

func TestPrintPlainLogConcurrentRace(_ *testing.T) {
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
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

	// 3. Reader goroutines: continuously invoke PlainLogger.LogForSource concurrently to a discard buffer
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			logger := NewPlainLogger(&buf)
			for {
				select {
				case <-stop:
					return
				default:
					buf.Reset()
					logger.LogForSource(state, testCatalog(), config.SourceProxy, modelName, 200)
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
	state := stats.NewGatewayState("paid", false, nil)
	state.SetSources([]string{"Proxy", "Antigravity"})

	empty := RenderEmptyState(state.DashboardView(now), testCatalog(), 8080)
	if !strings.Contains(empty, "Sources: Proxy + Antigravity") {
		t.Errorf("expected Sources: Proxy + Antigravity in empty state:\n%s", empty)
	}
	if lines := strings.Split(empty, "\n"); len(lines) > 24 {
		t.Errorf("empty state with sources exceeded 24 lines: %d", len(lines))
	}

	state.RecordCompletion("gemini-4-carbon-medium", 200, stats.UsageMetadata{
		PromptTokenCount: 500, CachedContentTokenCount: 250, CandidatesTokenCount: 100, TotalTokenCount: 600,
	}, true, 0, "")

	dash := renderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 24, now)
	if !strings.Contains(dash, "AI STUDIO API") || !strings.Contains(dash, "ANTIGRAVITY") {
		t.Errorf("expected both AI Studio and Antigravity sections on single screen:\n%s", dash)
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
	cleanEmpty := stats.NewGatewayState("paid", false, nil)
	outCleanEmpty := RenderEmptyState(cleanEmpty.DashboardView(now), testCatalog(), 8080)
	assertMaxGeometry(t, "EmptyState(clean)", outCleanEmpty, 24, 76)

	// 2. Empty state with single deprecated model + replacement hint.
	depEmpty := stats.NewGatewayState("paid", true, []string{"gemini-4-argon"})
	outDepEmpty := RenderEmptyState(depEmpty.DashboardView(now), testCatalog(), 8080)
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
	)
	outManyEmpty := RenderEmptyState(manyDep.DashboardView(now), testCatalog(), 8080)
	assertMaxGeometry(t, "EmptyState(manyDep+longProfile)", outManyEmpty, 24, 76)

	// 4. Active dashboard at h=24 and h=30 with live deprecated traffic, Gemini 5+, long model ID, and LastClientError.
	activeState := stats.NewGatewayState("paid", false, nil)
	activeState.RecordCompletion("gemini-4-argon", 200, stats.UsageMetadata{
		PromptTokenCount: 100, CandidatesTokenCount: 50, TotalTokenCount: 150,
	}, true, 0, "")
	activeState.RecordCompletion("gemini-5.2-pro-thinking", 200, stats.UsageMetadata{
		PromptTokenCount: 80, CandidatesTokenCount: 20, ThoughtsTokenCount: 200, TotalTokenCount: 300,
	}, true, 0, "")
	longModel := "gemini-5-" + strings.Repeat("x", 110)
	activeState.RecordCompletion(longModel, 404, stats.UsageMetadata{}, false, 0, "404 Not Found (model not found)")

	activeSnap := activeState.DashboardView(now)
	dash24 := renderActiveDashboard(activeSnap, view, testCatalog(), 24, now)
	assertMaxGeometry(t, "ActiveDashboard(h=24,deprecated+long)", dash24, 24, 76)
	plain24 := StripAnsi(dash24)
	if !strings.Contains(plain24, "[DEP]") {
		t.Errorf("expected [DEP] badge on active deprecated model row in h=24:\n%s", plain24)
	}
	if !strings.Contains(plain24, "Deprec") {
		t.Errorf("expected compact Health line deprecation indicator in h=24:\n%s", plain24)
	}
	if !strings.Contains(plain24, "[q] Quit") {
		t.Errorf("expected footer keybindings intact on row <=24 in h=24:\n%s", plain24)
	}

	dash38 := renderActiveDashboard(activeSnap, view, testCatalog(), 38, now)
	assertMaxGeometry(t, "ActiveDashboard(h=38,deprecated+long)", dash38, 38, 76)
	plain38 := StripAnsi(dash38)
	if !strings.Contains(plain38, "Deprecated models:") || !strings.Contains(plain38, "gemini-4-argon") {
		t.Errorf("expected expanded deprecation warning with gemini-4-argon in h=38:\n%s", plain38)
	}
	if strings.Contains(plain38, "< v4") {
		t.Errorf("unexpected '< v4' assumption in h=38 diagnostics:\n%s", plain38)
	}
}

func TestHelpAndQuotaOverlaysGenerationAgnostic(t *testing.T) {
	help := RenderHelpOverlay()
	if !strings.Contains(help, "4xx: Client error (400/403/404)") {
		t.Errorf("expected '4xx: Client error (400/403/404)' in RenderHelpOverlay, got:\n%s", help)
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
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	cases := []struct {
		prompt int
		cached int
		want   string
	}{
		{prompt: 100, cached: 100, want: "Cache 100%"},
		{prompt: 100, cached: 25, want: "Cache 25%"},
		{prompt: 100, cached: 200, want: "Cache 100%"}, // clamped <= 100
		{prompt: 0, cached: 0, want: "Cache 0%"},
	}
	for _, tc := range cases {
		var buf strings.Builder
		ordered := []modelOrder{{
			m: stats.ModelView{
				Name:         "gemini-4-carbon",
				RPM:          1,
				TPM:          150,
				RPD:          1,
				PromptTokens: tc.prompt,
				OutputTokens: 50,
				CachedTokens: tc.cached,
				LastSeen:     now,
			},
			score: 150,
		}}
		snap := stats.DashboardSnapshot{Profile: "paid"}
		budget := computeLayoutBudget(30, DensityAuto, 1, 0, 0, false)
		NewRenderer(true).renderAIStudioSection(&buf, snap, ordered, testCatalog(), "paid", 8080, budget, 0, true, false, now)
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
			ProxyModels:    make(map[string]*stats.ModelStats),
			CurrentProfile: "paid",
			StartTime:      now.Add(-10 * time.Minute),
		}
		for i := 1; i <= numModels; i++ {
			name := "gemini-model-" + strconv.Itoa(i)
			st.ProxyModels[name] = &stats.ModelStats{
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
		return renderActiveDashboard(st.DashboardView(now), vs.Snapshot(), testCatalog(), h, now)
	}

	// 1. Top of list (offset=0, h=24 with 20 models -> dynamic page size ~15 out of 20)
	pageSize24 := max(1, computeLayoutBudget(24, DensityAuto, 20, 0, 0, false).proxyRows)
	dashTop := renderAt(20, 0, 24)
	wantTopTag := fmt.Sprintf("[1-%d/20 ↓]", pageSize24)
	if !strings.Contains(dashTop, wantTopTag) {
		t.Errorf("expected top scroll indicator %s, got:\n%s", wantTopTag, dashTop)
	}
	if !strings.Contains(dashTop, "gemini-model-1 ") {
		t.Errorf("expected gemini-model-1 at offset 0, got:\n%s", dashTop)
	}
	if len(strings.Split(dashTop, "\n")) > 24 {
		t.Errorf("offset 0 at h=24 exceeded 24 lines")
	}

	// 2. Middle of list (offset=2, h=24 -> skips model-1 & model-2)
	dashMid := renderAt(20, 2, 24)
	wantMidTag := fmt.Sprintf("[3-%d/20 ↑/↓]", 2+pageSize24)
	if !strings.Contains(dashMid, wantMidTag) {
		t.Errorf("expected middle scroll indicator %s, got:\n%s", wantMidTag, dashMid)
	}
	if strings.Contains(dashMid, "gemini-model-1 ") {
		t.Errorf("did not expect gemini-model-1 at offset 2")
	}
	if len(strings.Split(dashMid, "\n")) > 24 {
		t.Errorf("offset 2 at h=24 exceeded 24 lines")
	}

	// 3. Out-of-bounds offset clamps cleanly to bottom
	dashBottom := renderAt(20, 99, 24)
	wantBottomTag := fmt.Sprintf("[%d-20/20 ↑]", 20-pageSize24+1)
	if !strings.Contains(dashBottom, wantBottomTag) {
		t.Errorf("expected bottom scroll indicator %s, got:\n%s", wantBottomTag, dashBottom)
	}
	if !strings.Contains(dashBottom, "gemini-model-20") {
		t.Errorf("expected gemini-model-20 when clamped to bottom, got:\n%s", dashBottom)
	}
	if len(strings.Split(dashBottom, "\n")) > 24 {
		t.Errorf("clamped bottom at h=24 exceeded 24 lines")
	}

	// 4. Negative offset clamps cleanly to top
	dashNeg := renderAt(20, -3, 24)
	if !strings.Contains(dashNeg, "gemini-model-1 ") {
		t.Errorf("expected negative offset to clamp to gemini-model-1, got:\n%s", dashNeg)
	}

	// 5. When all models fit dynamically (5 models on h=24), no scroll indicator is shown
	dashFit := renderAt(5, 0, 24)
	if strings.Contains(dashFit, "/5 ") {
		t.Errorf("did not expect scroll indicator when all 5 models fit on h=24, got:\n%s", dashFit)
	}
}

func TestHandleKeypressesScrollingAndEscapeSequences(t *testing.T) {
	state := &stats.GatewayState{
		ProxyModels:    make(map[string]*stats.ModelStats),
		CurrentProfile: "paid",
	}
	view := NewViewState("tokens")
	for i := 1; i <= 5; i++ {
		name := "model-" + strconv.Itoa(i)
		state.ProxyModels[name] = &stats.ModelStats{Name: name}
	}

	runKeys := func(input []byte) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		trigger := make(chan struct{}, 16)
		handleKeypressesWithPageSize(bytes.NewReader(input), state, view, testCatalog(), cancel, trigger, 2)
		_ = ctx
	}

	// Scroll down twice via j and Down arrow (\x1b[B): 0 -> 1 -> 2
	runKeys([]byte("j\x1b[B"))
	if got := view.Snapshot().AIStudioScroll; got != 2 {
		t.Fatalf("after j + Down, AIStudioScroll = %d; want 2", got)
	}

	// Scroll down past max (5 models, pageSize 2 => max offset 3)
	runKeys([]byte("jjj"))
	if got := view.Snapshot().AIStudioScroll; got != 3 {
		t.Fatalf("after clamping at max, AIStudioScroll = %d; want 3", got)
	}

	// Scroll up via Up arrow (\x1b[A) and k: 3 -> 2 -> 1
	runKeys([]byte("\x1b[Ak"))
	if got := view.Snapshot().AIStudioScroll; got != 1 {
		t.Fatalf("after Up + k, AIStudioScroll = %d; want 1", got)
	}

	// Right arrow (\x1b[C), Ctrl+Right (\x1b[1;5C), and PageUp (\x1b[5~) must be consumed cleanly and NOT trigger 'c' Clear!
	runKeys([]byte("\x1b[C\x1b[1;5C\x1b[5~"))
	if state.ModelCount() != 5 {
		t.Fatalf("non-vertical CSI escape sequences accidentally cleared models: len=%d", state.ModelCount())
	}

	// SS3 application cursor mode (\x1bOB Down, \x1bOA Up): 1 -> 2 -> 1
	runKeys([]byte("\x1bOB"))
	if got := view.Snapshot().AIStudioScroll; got != 2 {
		t.Fatalf("after SS3 Down (\\x1bOB), AIStudioScroll = %d; want 2", got)
	}
	runKeys([]byte("\x1bOA"))
	if got := view.Snapshot().AIStudioScroll; got != 1 {
		t.Fatalf("after SS3 Up (\\x1bOA), AIStudioScroll = %d; want 1", got)
	}

	// Open help overlay ('h'), verify scroll keys do not move offset while overlay is open, then bare Esc closes it.
	runKeys([]byte("h"))
	if view.Snapshot().ActiveModal != ModalHelp {
		t.Fatalf("expected ActiveModal=ModalHelp after pressing 'h'")
	}
	runKeys([]byte("j"))
	if got := view.Snapshot().AIStudioScroll; got != 1 {
		t.Fatalf("expected AIStudioScroll unchanged while Help overlay is open, got %d", got)
	}
	runKeys([]byte{27}) // Bare Esc
	if view.Snapshot().ActiveModal != ModalNone {
		t.Fatalf("expected bare Esc to close Help overlay")
	}

	// Toggle sort ('s') resets scroll offset to 0 and cycles tokens -> requests -> cost -> tokens.
	runKeys([]byte("s"))
	if vs := view.Snapshot(); vs.SortBy != "requests" || vs.AIStudioScroll != 0 {
		t.Fatalf("expected SortBy=requests and AIStudioScroll=0 after 's', got sort=%q offset=%d", vs.SortBy, vs.AIStudioScroll)
	}
	runKeys([]byte("s"))
	if vs := view.Snapshot(); vs.SortBy != "cost" || vs.AIStudioScroll != 0 {
		t.Fatalf("expected SortBy=cost after second 's', got sort=%q", vs.SortBy)
	}
	runKeys([]byte("s"))
	if vs := view.Snapshot(); vs.SortBy != "tokens" || vs.AIStudioScroll != 0 {
		t.Fatalf("expected SortBy=tokens after third 's', got sort=%q", vs.SortBy)
	}

	// Resizing larger (pageSize 2 -> 3) when scrolled to max offset (3) must move to 1 on the very first Up keypress.
	view.SetScrollOffset(3)
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		handleKeypressesWithPageSize(bytes.NewReader([]byte("k")), state, view, testCatalog(), cancel, nil, 3)
		_ = ctx
	}
	if got := view.Snapshot().AIStudioScroll; got != 1 {
		t.Fatalf("after resizing pageSize 2->3 and pressing k once from offset 3, AIStudioScroll = %d; want 1", got)
	}

	// Ctrl+L (0x0c) triggers an immediate render without mutating state.
	trigger := make(chan struct{}, 1)
	{
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		handleKeypressesWithPageSize(bytes.NewReader([]byte{12}), state, view, testCatalog(), cancel, trigger, 3)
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
	state := stats.NewGatewayState("paid", false, nil)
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
				handleKeypressesWithPageSize(bytes.NewReader(keys), state, view, testCatalog(), cancel, nil, 2)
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
				out := renderActiveDashboard(state.DashboardView(now), view.Snapshot(), testCatalog(), h, now)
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
	now := time.Now()
	samples := []stats.RequestSample{{Timestamp: now, Tokens: 500}}
	if got := RenderSparklineAt(samples, 0, now); got != "" {
		t.Errorf("RenderSparklineAt(samples, 0) = %q; want empty string", got)
	}
	if got := RenderSparklineAt(samples, -5, now); got != "" {
		t.Errorf("RenderSparklineAt(samples, -5) = %q; want empty string", got)
	}
}

func TestRenderConfiguredTargetHost(t *testing.T) {
	now := time.Now()
	state := stats.NewGatewayState("paid", false, nil)
	state.SetTargetHost("proxy.internal:8443")
	view := NewViewState("tokens").Snapshot()

	empty := RenderEmptyState(state.DashboardView(now), testCatalog(), 8080)
	if !strings.Contains(empty, "http://localhost:8080 ➔ proxy.internal:8443") {
		t.Errorf("expected custom TargetHost in empty state, got:\n%s", empty)
	}
	for i, line := range strings.Split(empty, "\n") {
		if vw := VisibleWidth(line); vw > 76 {
			t.Errorf("empty state line %d exceeds 76 cols (width=%d): %q", i+1, vw, line)
		}
	}

	state.RecordCompletion("gemini-4-neon", 200, stats.UsageMetadata{PromptTokenCount: 10, CandidatesTokenCount: 5, TotalTokenCount: 15}, true, 0, "")
	active := renderActiveDashboard(state.DashboardView(now), view, testCatalog(), 24, now)
	if !strings.Contains(active, ":8080 ➔ proxy.internal:8443") {
		t.Errorf("expected custom TargetHost in active dashboard, got:\n%s", active)
	}
	if lines := strings.Split(active, "\n"); len(lines) > 24 {
		t.Errorf("compact active dashboard exceeded 24 lines: %d", len(lines))
	}

	// Control characters in TargetHost must be sanitized.
	state.SetTargetHost("evil\x1b[31m.example.com")
	sanitized := renderActiveDashboard(state.DashboardView(now), view, testCatalog(), 24, now)
	if strings.Contains(sanitized, "\x1b[31m.example.com") {
		t.Errorf("expected ANSI sequence in TargetHost to be sanitized")
	}
}

func assertGeometry(t *testing.T, label, screen string, maxLines int) {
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

func TestSingleScreenAdaptiveDashboard(t *testing.T) {
	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)

	// 1. Antigravity-only: idle AI Studio collapses to 1 line, and Antigravity dynamically displays >3 models on 24 lines.
	agyOnly := stats.NewGatewayState("paid", false, nil)
	agyOnly.SetClock(func() time.Time { return now })
	agyOnly.SetSources([]string{"Proxy", "Antigravity"})
	for i := 1; i <= 6; i++ {
		agyOnly.RecordCompletionWithSource("antigravity", fmt.Sprintf("gemini-4-model-%d", i), 200, stats.UsageMetadata{
			PromptTokenCount: 2000 * i, CachedContentTokenCount: 1500 * i, CandidatesTokenCount: 500 * i, TotalTokenCount: 2500 * i,
		}, true, 0, "")
	}

	outAgyOnly := renderActiveDashboard(agyOnly.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "AntigravityOnly(h=24)", outAgyOnly, 24)
	if !strings.Contains(outAgyOnly, "AI STUDIO API · no current activity") || !strings.Contains(outAgyOnly, "ANTIGRAVITY (transcripts)") {
		t.Errorf("expected single-screen idle AI Studio + active Antigravity, got:\n%s", outAgyOnly)
	}
	for i := 1; i <= 6; i++ {
		if !strings.Contains(outAgyOnly, fmt.Sprintf("gemini-4-model-%d", i)) {
			t.Errorf("expected all 6 Antigravity models to fit dynamically on h=24, missing model %d:\n%s", i, outAgyOnly)
		}
	}

	// 2. Both AI Studio API and Antigravity active simultaneously on ONE screen with zero combined totals.
	both := stats.NewGatewayState("paid", false, nil)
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

	// 2a. Compact (h=24): both sections visible on one screen, isolated metrics.
	out24 := renderActiveDashboard(snapBoth, view.Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "BothActive(h=24)", out24, 24)
	for _, want := range []string{"AI STUDIO API (PT 7h00m)", "$0.00 today ($0.18/hr)", "gemini-4-neon", "ANTIGRAVITY (transcripts)", "5h burn:", "gemini-4-carbon-medium"} {
		if !strings.Contains(out24, want) {
			t.Errorf("expected %q on unified h=24 screen, got:\n%s", want, out24)
		}
	}

	// 2b. Standard (h=30): adds 5m burn sparkline, runway, cache%, thk% while keeping <= 30 lines.
	out30 := renderActiveDashboard(snapBoth, view.Snapshot(), testCatalog(), 30, now)
	assertGeometry(t, "BothActive(h=30)", out30, 30)
	if !strings.Contains(out30, " Burn ") || !strings.Contains(out30, "Runway:") || !strings.Contains(out30, "Cache ") {
		t.Errorf("expected standard-tier burn/runway subline at h=30, got:\n%s", out30)
	}

	// 2c. Tall / Detailed (h=38): adds AI Studio bottleneck capacity bar and 4-way split while keeping <= 38 lines.
	out38 := renderActiveDashboard(snapBoth, view.Snapshot(), testCatalog(), 38, now)
	assertGeometry(t, "BothActive(h=38)", out38, 38)
	if !strings.Contains(out38, "↳ ") || !strings.Contains(out38, "Unc:") || !strings.Contains(out38, "Thk:") {
		t.Errorf("expected detailed-tier bottleneck capacity bar and 4-way split at h=38, got:\n%s", out38)
	}

	// 3. Keybindings & forced density overrides at h=30.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = ctx
	handleKeypressesWithPageSize(bytes.NewReader([]byte("v")), both, view, testCatalog(), cancel, nil, 4)
	if view.Snapshot().Density != DensityCompact {
		t.Fatalf("expected 'v' to cycle Auto -> Compact, got %v", view.Snapshot().Density)
	}
	out30Compact := renderActiveDashboard(snapBoth, view.Snapshot(), testCatalog(), 30, now)
	assertGeometry(t, "BothActive(h=30,Compact)", out30Compact, 30)
	if strings.Contains(out30Compact, " Burn ") {
		t.Errorf("expected forced Compact mode at h=30 to omit Burn subline:\n%s", out30Compact)
	}

	handleKeypressesWithPageSize(bytes.NewReader([]byte("v")), both, view, testCatalog(), cancel, nil, 4)
	if view.Snapshot().Density != DensityDetailed {
		t.Fatalf("expected second 'v' to cycle Compact -> Detailed, got %v", view.Snapshot().Density)
	}
	out30Detailed := renderActiveDashboard(snapBoth, view.Snapshot(), testCatalog(), 30, now)
	assertGeometry(t, "BothActive(h=30,Detailed)", out30Detailed, 30)
	if !strings.Contains(out30Detailed, "↳ ") || !strings.Contains(out30Detailed, "Unc:") {
		t.Errorf("expected forced Detailed mode at h=30 to show bottleneck bar + 4-way split:\n%s", out30Detailed)
	}

	handleKeypressesWithPageSize(bytes.NewReader([]byte("v")), both, view, testCatalog(), cancel, nil, 4)
	if view.Snapshot().Density != DensityAuto {
		t.Fatalf("expected third 'v' to cycle Detailed -> Auto, got %v", view.Snapshot().Density)
	}

	// 4. Dual-section overflow: [Tab] moves ▸ focus marker and [j] scrolls Antigravity independently.
	overflow := stats.NewGatewayState("paid", false, nil)
	overflow.SetClock(func() time.Time { return now })
	for i := 1; i <= 10; i++ {
		overflow.RecordCompletionWithSource("proxy", fmt.Sprintf("proxy-m-%02d", i), 200, stats.UsageMetadata{
			PromptTokenCount: 100 * (11 - i), TotalTokenCount: 100 * (11 - i),
		}, true, 0, "")
		overflow.RecordCompletionWithSource("antigravity", fmt.Sprintf("agy-m-%02d", i), 200, stats.UsageMetadata{
			PromptTokenCount: 200 * (11 - i), TotalTokenCount: 200 * (11 - i),
		}, true, 0, "")
	}
	snapOverflow := overflow.DashboardView(now)
	ovView := NewViewState("tokens")

	ovProxyFocus := renderActiveDashboard(snapOverflow, ovView.Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "DualOverflow(AIStudioFocus,h=24)", ovProxyFocus, 24)
	if !strings.Contains(ovProxyFocus, "▸AI STUDIO API") || strings.Contains(ovProxyFocus, "▸ANTIGRAVITY") {
		t.Errorf("expected focus marker on AI STUDIO API initially:\n%s", ovProxyFocus)
	}

	handleKeypressesWithPageSize(bytes.NewReader([]byte{9}), overflow, ovView, testCatalog(), cancel, nil, 2)
	handleKeypressesWithPageSize(bytes.NewReader([]byte("j")), overflow, ovView, testCatalog(), cancel, nil, 2)
	if ovSnap := ovView.Snapshot(); ovSnap.FocusSection != SectionAntigravity || ovSnap.AntigravityScroll != 1 || ovSnap.AIStudioScroll != 0 {
		t.Fatalf("expected Tab+j to scroll Antigravity independently (focus=%v agy=%d proxy=%d)",
			ovSnap.FocusSection, ovSnap.AntigravityScroll, ovSnap.AIStudioScroll)
	}
	ovAgyFocus := renderActiveDashboard(snapOverflow, ovView.Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "DualOverflow(AgyFocus,h=24)", ovAgyFocus, 24)
	if !strings.Contains(ovAgyFocus, "▸ANTIGRAVITY") || strings.Contains(ovAgyFocus, "▸AI STUDIO API") {
		t.Errorf("expected focus marker to move to ANTIGRAVITY after Tab:\n%s", ovAgyFocus)
	}
	if strings.Contains(ovAgyFocus, "agy-m-01 ") {
		t.Errorf("expected agy-m-01 to scroll out of view after 'j':\n%s", ovAgyFocus)
	}

	// 5. Expanded 429 health diagnostics in Detailed (h=38) mode, plus inaccessible 403/404 exclusion.
	throttledState := stats.NewGatewayState("paid", false, nil)
	throttledState.SetClock(func() time.Time { return now })
	throttledState.RecordCompletionWithSource("proxy", "gemini-secret-403", 403, stats.UsageMetadata{}, false, 0, "403 Forbidden")
	throttledState.RecordCompletionWithSource("proxy", "gemini-retired-404", 404, stats.UsageMetadata{}, false, 0, "404 Not Found")
	throttledState.RecordCompletionWithSource("proxy", "gemini-4-neon", 429, stats.UsageMetadata{}, false, 30*time.Second, "429 RESOURCE_EXHAUSTED")
	out429 := renderActiveDashboard(throttledState.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 38, now)
	assertGeometry(t, "Throttled429(h=38)", out429, 38)
	if !strings.Contains(out429, "429 Throttle:") || !strings.Contains(out429, config.URLCloudQuotas) {
		t.Errorf("expected expanded 429 quota URL alert at h=38:\n%s", out429)
	}
	if strings.Contains(out429, "gemini-secret-403") || strings.Contains(out429, "gemini-retired-404") {
		t.Errorf("expected 403/404 models to be excluded from TUI table:\n%s", out429)
	}

	// 5b. 429 with limit: 0 (no access on current tier) must NOT trigger THROTTLED or add the model.
	zeroQuotaState := stats.NewGatewayState("free", false, nil)
	zeroQuotaState.SetClock(func() time.Time { return now })
	zeroQuotaState.RecordCompletionWithSource("proxy", "gemini-tier-locked", 429, stats.UsageMetadata{}, false, 0, "429 No Access (limit: 0 on current tier)")
	outZeroQuota := renderActiveDashboard(zeroQuotaState.DashboardView(now), NewViewState("tokens").Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "ZeroQuota429(h=24)", outZeroQuota, 24)
	if strings.Contains(outZeroQuota, "THROTTLED") || !strings.Contains(outZeroQuota, "NOMINAL") {
		t.Errorf("expected NOMINAL (not THROTTLED) on 429 limit: 0:\n%s", outZeroQuota)
	}
	if strings.Contains(outZeroQuota, "gemini-tier-locked") {
		t.Errorf("expected 429 limit: 0 model to be excluded from active view:\n%s", outZeroQuota)
	}
	if !strings.Contains(outZeroQuota, "429 No Access (limit: 0") {
		t.Errorf("expected 429 No Access diagnostic in Health line:\n%s", outZeroQuota)
	}

	// 6. Quota explainer overlay fits <= 24 lines, 76 cols, and documents separate quotas + agy /usage + BYOK.
	quota := RenderQuotaOverlay()
	assertGeometry(t, "QuotaOverlayExplainer", quota, 24)
	for _, needle := range []string{"AI STUDIO API", "NO weekly quota", "Gemini pool", "BYOK", "agy usage --output-format json", "antigravity_usage_poll_seconds"} {
		if !strings.Contains(quota, needle) {
			t.Errorf("expected %q in RenderQuotaOverlay, got:\n%s", needle, quota)
		}
	}
}

func TestRenderAntigravityOfficialPoolsAndCostBurnDashboard(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	state := stats.NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })
	state.SetSources([]string{"Proxy", "Antigravity"})

	// Proxy completions: expensive Carbon reasoning traffic vs lighter Hydrogen cached traffic.
	state.RecordCompletionWithSource("proxy", "gemini-4-carbon", 200, stats.UsageMetadata{
		PromptTokenCount:        100000,
		CachedContentTokenCount: 0,
		CandidatesTokenCount:    20000,
		ThoughtsTokenCount:      10000,
		TotalTokenCount:         120000,
	}, true, 0, "")
	state.RecordCompletionWithSource("proxy", "gemini-4-hydrogen", 200, stats.UsageMetadata{
		PromptTokenCount:        200000,
		CachedContentTokenCount: 180000,
		CandidatesTokenCount:    5000,
		TotalTokenCount:         205000,
	}, true, 0, "")
	state.RecordCompletionWithSource("antigravity", "gemini-4-carbon-medium", 200, stats.UsageMetadata{
		PromptTokenCount:        50000,
		CachedContentTokenCount: 40000,
		CandidatesTokenCount:    10000,
		TotalTokenCount:         60000,
	}, true, 0, "")

	// 1. Unavailable agy /usage renders explicit fallback reason cleanly in compact and standard modes.
	state.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
		Available: false,
		Source:    "agy /usage",
		Reason:    "agy CLI not found",
		UpdatedAt: now,
	})
	outFallback := renderActiveDashboard(state.DashboardView(now), NewViewState("cost").Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "AgyFallbackCompact(h=24)", outFallback, 24)
	if !strings.Contains(outFallback, "agy /usage: unavailable (local transcript burn only") {
		t.Errorf("expected explicit agy /usage fallback notice, got:\n%s", outFallback)
	}
	if !strings.Contains(outFallback, "10m Spend:") {
		t.Errorf("expected 10m Spend telemetry in health strip, got:\n%s", outFallback)
	}
	// Verify cost sort placed higher-spend gemini-4-carbon before cheaper gemini-4-hydrogen.
	if strings.Index(outFallback, "gemini-4-carbon ") > strings.Index(outFallback, "gemini-4-hydrogen ") {
		t.Errorf("expected cost sort to place gemini-4-carbon before gemini-4-hydrogen:\n%s", outFallback)
	}

	// 2. Official agy /usage quota pools + Retry-After live header countdown inside 24 lines.
	state.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: now,
		Groups: []stats.AntigravityQuotaGroup{
			{
				GroupName: "Gemini models",
				FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 60, ResetTime: now.Add(3*time.Hour + 12*time.Minute)},
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 78, ResetTime: now.Add(6*24*time.Hour + 4*time.Hour)},
			},
			{
				GroupName: "Claude and GPT models",
				FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 92, ResetTime: now.Add(4*time.Hour + 50*time.Minute)},
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 99, ResetTime: now.Add(6*24*time.Hour + 11*time.Hour)},
			},
		},
	})
	state.RecordCompletionWithSource("proxy", "gemini-4-carbon", 429, stats.UsageMetadata{}, false, 25*time.Second, "429 RESOURCE_EXHAUSTED")

	outOfficial24 := renderActiveDashboard(state.DashboardView(now), NewViewState("cost").Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "AgyOfficial24(h=24)", outOfficial24, 24)
	for _, needle := range []string{"THROTTLED (25s)", "ANTIGRAVITY (agy /usage)", "Gemini pool", "60%", "3h12m", "78%", "6d04h", "Claude pool", "92%", "4h50m", "99%", "6d11h"} {
		if !strings.Contains(outOfficial24, needle) {
			t.Errorf("expected %q in official agy /usage h=24 dashboard:\n%s", needle, outOfficial24)
		}
	}
	geminiIdx := strings.Index(outOfficial24, "Gemini pool")
	claudeIdx := strings.Index(outOfficial24, "Claude pool")
	if geminiIdx < 0 || claudeIdx < 0 || claudeIdx <= geminiIdx {
		t.Errorf("expected Claude pool row directly beneath Gemini pool row:\n%s", outOfficial24)
	}

	outOfficial38 := renderActiveDashboard(state.DashboardView(now), NewViewState("cost").Snapshot(), testCatalog(), 38, now)
	assertGeometry(t, "AgyOfficial38(h=38)", outOfficial38, 38)
	for _, needle := range []string{"Saved $", "Cache Saved:", "Unc:", "Cache:", "Thk:"} {
		if !strings.Contains(outOfficial38, needle) {
			t.Errorf("expected %q in detailed h=38 dashboard:\n%s", needle, outOfficial38)
		}
	}
}

func TestHandleKeypressesScrollsWithSplitSectionsAndDensity(t *testing.T) {
	now := time.Now()
	state := stats.NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })
	for i := 1; i <= 10; i++ {
		state.RecordCompletionWithSource("proxy", fmt.Sprintf("proxy-m-%02d", i), 200, stats.UsageMetadata{
			PromptTokenCount: 100 * i, TotalTokenCount: 100 * i,
		}, true, 0, "")
	}
	for i := 1; i <= 6; i++ {
		state.RecordCompletionWithSource("antigravity", fmt.Sprintf("agy-m-%02d", i), 200, stats.UsageMetadata{
			PromptTokenCount: 200 * i, TotalTokenCount: 200 * i,
		}, true, 0, "")
	}

	view := NewViewState("tokens")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = ctx

	// At h=24 with 8 proxy + 4 antigravity models, proxy overflows (< 8 visible rows).
	// Previously ActiveModelsPageSize(24)=14 blocked scrolling completely (maxOffset=0).
	HandleKeypressesFromReaderWithHeight(bytes.NewReader([]byte("j")), state, view, testCatalog(), cancel, nil, func() int { return 24 })
	if got := view.Snapshot().AIStudioScroll; got != 1 {
		t.Fatalf("AIStudioScroll after 'j' at h=24 = %d; want 1", got)
	}

	// Switch to Antigravity via Tab and scroll down; must clamp to agy section bounds without leaking proxy count.
	HandleKeypressesFromReaderWithHeight(bytes.NewReader([]byte{9, 'j', 'j', 'j', 'j', 'j'}), state, view, testCatalog(), cancel, nil, func() int { return 24 })
	vs := view.Snapshot()
	if vs.FocusSection != SectionAntigravity {
		t.Fatalf("FocusSection = %v; want SectionAntigravity", vs.FocusSection)
	}
	agyTotal, agyPage := ResolveSectionScrollBounds(state.DashboardView(now), vs, 24, now)
	wantMax := max(0, agyTotal-agyPage)
	if vs.AntigravityScroll != wantMax {
		t.Fatalf("AntigravityScroll = %d; want clamped max %d (total=%d page=%d)", vs.AntigravityScroll, wantMax, agyTotal, agyPage)
	}
}

func TestHelpAndQuotaOverlayLineCountAndWidth(t *testing.T) {
	for name, out := range map[string]string{
		"Help":  RenderHelpOverlay(),
		"Quota": RenderQuotaOverlay(),
	} {
		if strings.HasSuffix(out, "\n") {
			t.Errorf("%s overlay must not end with trailing newline (would scroll 80x24 terminal)", name)
		}
		assertGeometry(t, name+"Overlay", out, 24)
	}
}

func TestRenderActiveDashboardPreservesStatusBadgeOnHighUtilization(t *testing.T) {
	now := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	cat := testCatalog()
	state := stats.NewGatewayState("free", false, nil)
	state.SetClock(func() time.Time { return now })

	// Drive extreme utilization (>1000% RPM and large RPD) to ensure the trailing [CRIT] badge is never clipped.
	for i := 0; i < 200; i++ {
		state.RecordCompletionWithSource("proxy", "gemini-4-neon", 200, stats.UsageMetadata{
			PromptTokenCount: 5000, CandidatesTokenCount: 1000, TotalTokenCount: 6000,
		}, true, 0, "")
	}

	out := renderActiveDashboard(state.DashboardView(now), NewViewState("tokens").Snapshot(), cat, 24, now)
	assertGeometry(t, "HighUtilizationBadge(h=24)", out, 24)

	foundRow := false
	for _, line := range strings.Split(out, "\n") {
		plain := StripAnsi(line)
		if strings.Contains(plain, "gemini-4-neon") {
			foundRow = true
			if !strings.Contains(plain, "[CRIT]") {
				t.Errorf("expected [CRIT] WCAG badge preserved on high-utilization row, got: %q", plain)
			}
			if vw := VisibleWidth(line); vw > 76 {
				t.Errorf("high-utilization row exceeded 76 cols (width=%d): %q", vw, plain)
			}
		}
	}
	if !foundRow {
		t.Fatalf("did not find gemini-4-neon row in dashboard:\n%s", out)
	}
}

func TestPlainLoggerSourceSeparation(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 30, 0, 0, time.UTC)
	state := stats.NewGatewayState("paid", false, nil)
	state.SetClock(func() time.Time { return now })

	// Record 1 proxy completion and 3 antigravity completions on the same model.
	state.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 200, stats.UsageMetadata{
		PromptTokenCount: 100, CandidatesTokenCount: 50, TotalTokenCount: 150,
	}, true, 0, "")
	for range 3 {
		state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-4-neon", 200, stats.UsageMetadata{
			PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 200, TotalTokenCount: 1200,
		}, true, 0, "")
	}

	var proxyBuf bytes.Buffer
	NewPlainLogger(&proxyBuf).LogForSource(state, testCatalog(), config.SourceProxy, "gemini-4-neon", 200)
	proxyLine := proxyBuf.String()
	if !strings.Contains(proxyLine, "1/1000 RPM") || !strings.Contains(proxyLine, "RPD: 1/") {
		t.Errorf("expected proxy plain line to reflect proxy-only 1 RPM / 1 RPD, got: %q", proxyLine)
	}
	if strings.Contains(proxyLine, "[antigravity]") {
		t.Errorf("unexpected [antigravity] tag in proxy plain line: %q", proxyLine)
	}

	var agyBuf bytes.Buffer
	NewPlainLogger(&agyBuf).LogForSource(state, testCatalog(), config.SourceAntigravity, "gemini-4-neon", 200)
	agyLine := strings.TrimRight(agyBuf.String(), "\n")
	if !strings.Contains(agyLine, "[antigravity]") || !strings.Contains(agyLine, "sub pool") || !strings.Contains(agyLine, "5h 3t") {
		t.Errorf("expected antigravity plain line with [antigravity], 5h 3t, sub pool, got: %q", agyLine)
	}
	if strings.Contains(agyLine, "RPM") || strings.Contains(agyLine, "HTTP 200") {
		t.Errorf("expected antigravity plain line not to emit AI Studio RPM/HTTP fields, got: %q", agyLine)
	}
	if w := VisibleWidth(agyLine); w > 80 {
		t.Errorf("expected antigravity plain line <= 80 cols, got %d: %q", w, agyLine)
	}
}

func TestPlainLoggerStatusParity(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cat := testCatalog()
	// Use free profile on gemini-3.8-flash (RPD limit is finite) to test RPD WARN/CRIT parity.
	limits := cat.LimitsForModel("free", "gemini-3.8-flash")
	if limits.RPD <= 0 {
		t.Fatalf("expected finite free-tier RPD for gemini-3.8-flash, got %+v", limits)
	}

	t.Run("non_2xx_overrides_ok", func(t *testing.T) {
		state := stats.NewGatewayState("free", false, nil)
		state.SetClock(func() time.Time { return now })
		state.RecordCompletionWithSource(config.SourceProxy, "gemini-3.8-flash", 429, stats.UsageMetadata{}, false, 0, "throttled")

		var buf429 bytes.Buffer
		NewPlainLogger(&buf429).LogForSource(state, cat, config.SourceProxy, "gemini-3.8-flash", 429)
		if !strings.Contains(buf429.String(), "Status: THROTTLED. (HTTP 429)") {
			t.Errorf("expected THROTTLED for HTTP 429, got: %q", buf429.String())
		}

		var buf403 bytes.Buffer
		NewPlainLogger(&buf403).LogForSource(state, cat, config.SourceProxy, "gemini-3.8-flash", 403)
		if !strings.Contains(buf403.String(), "Status: ERROR. (HTTP 403)") {
			t.Errorf("expected ERROR for HTTP 403, got: %q", buf403.String())
		}

		var buf500 bytes.Buffer
		NewPlainLogger(&buf500).LogForSource(state, cat, config.SourceProxy, "gemini-3.8-flash", 500)
		if !strings.Contains(buf500.String(), "Status: ERROR. (HTTP 500)") {
			t.Errorf("expected ERROR for HTTP 500, got: %q", buf500.String())
		}
	})

	t.Run("rpd_warn_and_crit", func(t *testing.T) {
		state := stats.NewGatewayState("free", false, nil)
		state.SetClock(func() time.Time { return now })
		warnRPD := (limits.RPD * 80) / 100
		if warnRPD == 0 {
			warnRPD = 1
		}
		state.ProxyModels["gemini-3.8-flash"] = &stats.ModelStats{RPD: warnRPD}

		var warnBuf bytes.Buffer
		NewPlainLogger(&warnBuf).LogForSource(state, cat, config.SourceProxy, "gemini-3.8-flash", 200)
		if !strings.Contains(warnBuf.String(), "Status: WARN. (HTTP 200)") {
			t.Errorf("expected WARN at 80%% RPD (%d/%d), got: %q", warnRPD, limits.RPD, warnBuf.String())
		}

		critRPD := (limits.RPD * 95) / 100
		if critRPD <= warnRPD {
			critRPD = limits.RPD
		}
		state.ProxyModels["gemini-3.8-flash"].RPD = critRPD

		var critBuf bytes.Buffer
		NewPlainLogger(&critBuf).LogForSource(state, cat, config.SourceProxy, "gemini-3.8-flash", 200)
		if !strings.Contains(critBuf.String(), "Status: CRIT ! NEAR LIMIT. (HTTP 200)") {
			t.Errorf("expected CRIT ! NEAR LIMIT at 95%% RPD (%d/%d), got: %q", critRPD, limits.RPD, critBuf.String())
		}
	})
}

func TestSortAntigravityViewsGroupsNonGeminiAfterGemini(t *testing.T) {
	// Synthetic IDs: the rule is "Gemini family first, any other provider grouped after",
	// independent of today's real model catalog.
	models := []stats.ModelView{
		{Name: "gemini-test-b", Window5hTokens: 900, Window5hTurns: 1},
		{Name: "vendor-x-large", Window5hTokens: 5000, Window5hTurns: 9},
		{Name: "gemini-test-c", Window5hTokens: 100, Window5hTurns: 5},
		{Name: "other-y-small", Window5hTokens: 700, Window5hTurns: 2},
		{Name: "gemini-test-a", Window5hTokens: 400, Window5hTurns: 3},
	}
	names := func(o []modelOrder) []string {
		out := make([]string, len(o))
		for i := range o {
			out[i] = o[i].m.Name
		}
		return out
	}
	cases := []struct {
		sortBy string
		want   []string
	}{
		{config.SortByTokens, []string{"gemini-test-b", "gemini-test-a", "gemini-test-c", "vendor-x-large", "other-y-small"}},
		{config.SortByRequests, []string{"gemini-test-c", "gemini-test-a", "gemini-test-b", "vendor-x-large", "other-y-small"}},
	}
	for _, tc := range cases {
		got := names(sortAntigravityViews(models, tc.sortBy))
		if strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("sortBy=%s order = %v; want %v", tc.sortBy, got, tc.want)
		}
	}
}

func TestRenderAntigravityClaudePoolDynamicVisibilityAndBudget(t *testing.T) {
	now := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)

	makeState := func(groups []stats.AntigravityQuotaGroup) *stats.GatewayState {
		st := stats.NewGatewayState("paid", true, nil)
		st.SetClock(func() time.Time { return now })
		st.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
			Available: true,
			Source:    "agy /usage",
			UpdatedAt: now,
			Groups:    groups,
		})
		for i := range 16 {
			id := fmt.Sprintf("gemini-model-%02d", i+1)
			st.RecordCompletionWithSource(config.SourceAntigravity, id, 200, stats.UsageMetadata{
				PromptTokenCount: 1000, CachedContentTokenCount: 800, CandidatesTokenCount: 200, TotalTokenCount: 1200,
			}, true, 0, "")
		}
		return st
	}

	// 1. Gemini-only (Free/trial plan): Claude pool row is hidden and 1 extra row is available for models.
	geminiOnly := makeState([]stats.AntigravityQuotaGroup{
		{
			GroupName: "Gemini Models",
			FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 98, ResetTime: now.Add(4*time.Hour + 58*time.Minute)},
			Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 99, ResetTime: now.Add(44 * time.Hour)},
		},
	})
	view := NewViewState("cost")
	view.SetFocusSection(SectionAntigravity)

	_, pageGeminiOnly := ResolveSectionScrollBounds(geminiOnly.DashboardView(now), view.Snapshot(), 24, now)
	outGeminiOnly := renderActiveDashboard(geminiOnly.DashboardView(now), view.Snapshot(), testCatalog(), 24, now)
	assertGeometry(t, "AgyGeminiOnly24", outGeminiOnly, 24)
	if strings.Contains(outGeminiOnly, "Claude pool") {
		t.Errorf("expected Claude pool row hidden when absent from agy usage:\n%s", outGeminiOnly)
	}

	// 2. Both pools (even when Claude appears first in JSON) + omitted reset_time at 100% + --no-color ASCII bars.
	bothPools := makeState([]stats.AntigravityQuotaGroup{
		{
			GroupName: "Claude and GPT models",
			FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 100},
			Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 50, ResetTime: now.Add(6 * 24 * time.Hour)},
		},
		{
			GroupName: "Gemini Models",
			FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 98, ResetTime: now.Add(4*time.Hour + 58*time.Minute)},
			Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 99, ResetTime: now.Add(44 * time.Hour)},
		},
	})

	_, pageBoth := ResolveSectionScrollBounds(bothPools.DashboardView(now), view.Snapshot(), 24, now)
	if pageBoth != pageGeminiOnly-1 {
		t.Errorf("expected Claude pool row to reduce agy page size by 1 (geminiOnly=%d, both=%d)", pageGeminiOnly, pageBoth)
	}

	outBothNoColor := NewRenderer(false).RenderActiveDashboard(bothPools.DashboardView(now), view.Snapshot(), testCatalog(), 8080, 24, now)
	assertGeometry(t, "AgyBothPoolsNoColor24", outBothNoColor, 24)
	if strings.Contains(outBothNoColor, "\x1b[") {
		t.Errorf("expected no ANSI escapes with color disabled:\n%s", outBothNoColor)
	}
	for _, needle := range []string{"Gemini pool", "Claude pool", "100% (--)", "50% (6d00h)", "[████████]", "[████░░░░]"} {
		if !strings.Contains(outBothNoColor, needle) {
			t.Errorf("expected %q in no-color dual-pool dashboard:\n%s", needle, outBothNoColor)
		}
	}
	if strings.Index(outBothNoColor, "Claude pool") <= strings.Index(outBothNoColor, "Gemini pool") {
		t.Errorf("expected Gemini pool ordered above Claude pool regardless of input slice order:\n%s", outBothNoColor)
	}
}

func TestResolveSectionScrollBoundsMatchesRenderWithConfigAndSpendWarnings(t *testing.T) {
	now := time.Now()
	cat := testCatalog()

	makeAgyOverflowState := func(configWarning string, spend10mWarn float64, withProxySpend bool) *stats.GatewayState {
		s := stats.NewGatewayState("paid", false, nil)
		s.SetCatalog(cat)
		s.SetSources([]string{"Proxy", "Antigravity"})
		if configWarning != "" {
			s.SetConfigWarning(configWarning)
		}
		if spend10mWarn > 0 {
			s.SetSpend10mWarnUSD(spend10mWarn)
		}
		if withProxySpend {
			s.RecordCompletionWithSource(config.SourceProxy, "gemini-4-neon", 200, stats.UsageMetadata{
				PromptTokenCount:     1_000_000,
				CandidatesTokenCount: 200_000,
				TotalTokenCount:      1_200_000,
			}, true, 0, "")
		}
		for i := 0; i < 30; i++ {
			s.RecordCompletionWithSource(config.SourceAntigravity, fmt.Sprintf("gemini-synth-%02d", i), 200, stats.UsageMetadata{
				PromptTokenCount:     1000,
				CandidatesTokenCount: 200,
				TotalTokenCount:      1200,
			}, true, 0, "")
		}
		return s
	}

	view := NewViewState(config.SortByTokens)
	view.SetFocusSection(SectionAntigravity)

	// Baseline without health alerts at 34 rows (tierDetailed).
	baseSnap := makeAgyOverflowState("", 0, false).DashboardView(now)
	_, basePage := ResolveSectionScrollBounds(baseSnap, view.Snapshot(), 34, now)

	// 1. Active ConfigWarning triggers expandHealth (+1 health line => -1 agy row).
	cfgWarnSnap := makeAgyOverflowState("invalid custom profiles JSON", 0, false).DashboardView(now)
	_, cfgWarnPage := ResolveSectionScrollBounds(cfgWarnSnap, view.Snapshot(), 34, now)
	if cfgWarnPage != basePage-1 {
		t.Errorf("ConfigWarning scroll pageSize = %d; want %d (basePage-1)", cfgWarnPage, basePage-1)
	}

	// 2. Active 10m spend warning triggers expandHealth (+1 health line => -1 agy row).
	spendBaseSnap := makeAgyOverflowState("", 0, true).DashboardView(now)
	_, spendBasePage := ResolveSectionScrollBounds(spendBaseSnap, view.Snapshot(), 34, now)
	spendWarnSnap := makeAgyOverflowState("", 0.01, true).DashboardView(now)
	_, spendWarnPage := ResolveSectionScrollBounds(spendWarnSnap, view.Snapshot(), 34, now)
	if spendWarnPage != spendBasePage-1 {
		t.Errorf("Spend10mWarn scroll pageSize = %d; want %d (spendBasePage-1)", spendWarnPage, spendBasePage-1)
	}
}

func TestAntigravityHonest5hAnd7dColumns(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cat := testCatalog()
	r := NewRenderer(false)
	view := NewViewState(config.SortByTokens).Snapshot()

	// Mixed state: older heavy model (4 days ago, 300k 7d, 0 5h) + active model (10m ago, 30k 5h, 90k 7d).
	state := stats.NewGatewayState("paid", false, nil)
	state.SetCatalog(cat)
	state.SetSources([]string{"Proxy", "Antigravity"})

	state.SetClock(func() time.Time { return t0.Add(-4 * 24 * time.Hour) })
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-older-model", 200, stats.UsageMetadata{
		PromptTokenCount:        250_000,
		CachedContentTokenCount: 200_000,
		CandidatesTokenCount:    50_000,
		TotalTokenCount:         300_000,
	}, true, 0, "")
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-active-model", 200, stats.UsageMetadata{
		PromptTokenCount:        50_000,
		CachedContentTokenCount: 40_000,
		CandidatesTokenCount:    10_000,
		TotalTokenCount:         60_000,
	}, true, 0, "")

	state.SetClock(func() time.Time { return t0.Add(-10 * time.Minute) })
	state.RecordCompletionWithSource(config.SourceAntigravity, "gemini-active-model", 200, stats.UsageMetadata{
		PromptTokenCount:        25_000,
		CachedContentTokenCount: 20_000,
		CandidatesTokenCount:    5_000,
		TotalTokenCount:         30_000,
	}, true, 0, "")

	snap := state.DashboardView(t0)
	out := r.RenderActiveDashboard(snap, view, cat, 80, 24, t0)
	assertGeometry(t, "antigravity_mixed_5h_7d", out, 24)

	if !strings.Contains(out, "5h BURN 5h TOK 7d TOK UNCACHED CACHED OUT/THK CACHE") {
		t.Errorf("expected explicit 7d TOK column header, got:\n%s", out)
	}
	activeIdx := strings.Index(out, "gemini-active-model")
	olderIdx := strings.Index(out, "gemini-older-model")
	if activeIdx < 0 || olderIdx < 0 || activeIdx > olderIdx {
		t.Errorf("expected gemini-active-model (idx=%d) sorted above gemini-older-model (idx=%d):\n%s", activeIdx, olderIdx, out)
	}

	// Find the older model row and verify 5h BURN = 0/m, 5h TOK = 0, 7d TOK = 300k.
	var olderRow string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "gemini-older-model") {
			olderRow = line
			break
		}
	}
	if !strings.Contains(olderRow, "0/m") || !strings.Contains(olderRow, " 0 ") || !strings.Contains(olderRow, "300k") {
		t.Errorf("expected older row to show 0/m, 0 (5h TOK), 300k (7d TOK), got: %q", olderRow)
	}

	// Idle-only Antigravity state (>5h ago) must render 5h burn: 0/m (0t) in section header.
	idleState := stats.NewGatewayState("paid", false, nil)
	idleState.SetCatalog(cat)
	idleState.SetSources([]string{"Proxy", "Antigravity"})
	idleState.SetClock(func() time.Time { return t0.Add(-4 * 24 * time.Hour) })
	idleState.RecordCompletionWithSource(config.SourceAntigravity, "gemini-older-model", 200, stats.UsageMetadata{
		PromptTokenCount: 250_000, CandidatesTokenCount: 50_000, TotalTokenCount: 300_000,
	}, true, 0, "")

	idleOut := r.RenderActiveDashboard(idleState.DashboardView(t0), view, cat, 80, 24, t0)
	assertGeometry(t, "antigravity_idle_7d_only", idleOut, 24)
	if !strings.Contains(idleOut, "5h burn: 0/m (0t)") {
		t.Errorf("expected idle >5h Antigravity header to show '5h burn: 0/m (0t)', got:\n%s", idleOut)
	}
}

func TestAntigravityThresholdAlertRenderingAndGeometry(t *testing.T) {
	cat := config.NewDefaultCatalog()
	t0 := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	state := stats.NewGatewayState("paid", false, nil)
	state.SetCatalog(cat)
	state.SetClock(func() time.Time { return t0 })
	state.SetSources([]string{"Proxy", "Antigravity"})
	state.SetAntigravityThresholds(config.AntigravityWarnThresholds{
		Gemini5hUsedPct: 80,
		Claude5hUsedPct: 70,
		WeeklyUsedPct:   85,
	})
	state.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: t0,
		Groups: []stats.AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 18, ResetTime: t0.Add(2 * time.Hour)}, // 82% used -> WARN
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 50, ResetTime: t0.Add(48 * time.Hour)},
			},
			{
				GroupName: "Claude and GPT models",
				FiveHour:  stats.AntigravityPoolLimit{RemainingPercent: 5, ResetTime: t0.Add(90 * time.Minute)}, // 95% used -> CRIT
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 40, ResetTime: t0.Add(48 * time.Hour)},
			},
		},
	})

	view := ViewSnapshot{SortBy: config.SortByTokens, Density: DensityCompact}

	// Color enabled: ANSI codes + WCAG markers + banner + strict 76-col / 24-line geometry.
	colorOut := NewRenderer(true).RenderActiveDashboard(state.DashboardView(t0), view, cat, 8080, 24, t0)
	assertGeometry(t, "agy_alerts_color", colorOut, 24)
	if !strings.Contains(colorOut, "18%!") || !strings.Contains(colorOut, "5%×") {
		t.Errorf("expected inline WCAG markers '18%%!' and '5%%×' in color output:\n%s", colorOut)
	}
	if !strings.Contains(colorOut, "[CRIT]") {
		t.Errorf("expected '[CRIT]' banner in color output:\n%s", colorOut)
	}

	// Monochrome (--no-color): zero ANSI escapes, markers and [CRIT] preserved.
	monoOut := NewRenderer(false).RenderActiveDashboard(state.DashboardView(t0), view, cat, 8080, 24, t0)
	assertGeometry(t, "agy_alerts_mono", monoOut, 24)
	if strings.Contains(monoOut, "\033[") {
		t.Errorf("expected zero ANSI escapes in monochrome output")
	}
	if !strings.Contains(monoOut, "18%!") || !strings.Contains(monoOut, "5%×") || !strings.Contains(monoOut, "[CRIT]") {
		t.Errorf("expected markers and [CRIT] in monochrome output:\n%s", monoOut)
	}
}

func TestRenderAntigravityFreeTierWeeklyOnly(t *testing.T) {
	t0 := time.Date(2027, 1, 1, 23, 40, 0, 0, time.UTC)
	cat := testCatalog()
	state := stats.NewGatewayState("free", false, nil)
	state.SetCatalog(cat)
	state.SetSources([]string{"Proxy", "Antigravity"})
	state.SetAntigravityQuotas(stats.AntigravityQuotaSnapshot{
		Available: true,
		Source:    "agy /usage",
		UpdatedAt: t0,
		Groups: []stats.AntigravityQuotaGroup{
			{
				GroupName: "Gemini Models",
				FiveHour:  stats.AntigravityPoolLimit{Omitted: true},
				Weekly:    stats.AntigravityPoolLimit{RemainingPercent: 96, ResetTime: t0.Add(6*24*time.Hour + 23*time.Hour)},
			},
		},
	})

	view := ViewSnapshot{SortBy: config.SortByTokens, Density: DensityCompact}
	out := NewRenderer(false).RenderActiveDashboard(state.DashboardView(t0), view, cat, 8080, 24, t0)
	assertGeometry(t, "agy_free_weekly_only", out, 24)
	if !strings.Contains(out, "5h -- (weekly-only)") {
		t.Errorf("expected '5h -- (weekly-only)' in Free-tier dashboard:\n%s", out)
	}
	if !strings.Contains(out, "96% (6d23h)") {
		t.Errorf("expected '96%% (6d23h)' in Free-tier dashboard:\n%s", out)
	}
	if strings.Contains(out, "[CRIT]") || strings.Contains(out, "0%×") {
		t.Errorf("expected no false 5h [CRIT] alert in Free-tier dashboard:\n%s", out)
	}
}

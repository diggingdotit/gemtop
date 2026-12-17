// Package tui implements the ANSI terminal user interface, ASCII box drawing,
// responsive line budgets, WCAG-accessible indicators, and interactive keypress navigation.
package tui

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

var (
	colorMu      sync.RWMutex
	colorEnabled = true
	plainLogMu   sync.Mutex
)

// SetColorEnabled enables or disables ANSI color codes.
func SetColorEnabled(enabled bool) {
	colorMu.Lock()
	colorEnabled = enabled
	colorMu.Unlock()
}

// ColorEnabled reports whether ANSI color codes are currently enabled.
func ColorEnabled() bool {
	colorMu.RLock()
	defer colorMu.RUnlock()
	return colorEnabled
}

// ansi returns ANSI escape sequences unless color is disabled.
func ansi(code string) string {
	if !ColorEnabled() {
		return ""
	}
	return code
}

// FormatCount formats large numbers into compact k/M representations.
func FormatCount(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}

// FormatCountExact formats numbers with standard comma thousand separators.
func FormatCountExact(n int) string {
	if n < 0 {
		return "-" + FormatCountExact(-n)
	}
	if n < 1000 {
		return strconv.Itoa(n)
	}
	s := strconv.Itoa(n)
	var b strings.Builder
	b.Grow(len(s) + (len(s)-1)/3)
	first := len(s) % 3
	if first == 0 {
		first = 3
	}
	b.WriteString(s[:first])
	for i := first; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// FormatRPD renders daily request counts or "Inf" if unlimited.
func FormatRPD(rpd int) string {
	if rpd == 0 {
		return "Inf"
	}
	return FormatCountExact(rpd)
}

// RenderBar draws a visual capacity progress bar.
func RenderBar(current, limit, width int) string {
	if width <= 0 {
		width = 25
	}
	if limit <= 0 {
		fill := 8
		if fill > width {
			fill = width
		}
		return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
	}
	ratio := float64(current) / float64(limit)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	fill := int(math.Round(ratio * float64(width)))
	if fill > width {
		fill = width
	}
	return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
}

// RenderStatusBadge provides WCAG 2.1 accessible double-encoded status indicators.
func RenderStatusBadge(percent int) string {
	if percent >= 90 {
		return ansi("\033[1;31m") + "[CRIT]" + ansi("\033[0m")
	}
	if percent >= 80 {
		return ansi("\033[1;33m") + "[WARN]" + ansi("\033[0m")
	}
	return ansi("\033[32m") + "[OK]" + ansi("\033[0m")
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// StripAnsi removes ANSI escape sequences from string s.
func StripAnsi(s string) string {
	return ansiRegex.ReplaceAllString(s, "")
}

// runeWidth returns the monospace terminal column width of a single non-ANSI rune.
func runeWidth(r rune) int {
	if r < 32 || r == 0x7F || (r >= 0x80 && r <= 0x9F) {
		return 0
	}
	if r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF || (r >= 0x0300 && r <= 0x036F) {
		return 0
	}
	if (r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x26FF && r != 0x26A0 && r != 0x2600) ||
		(r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0x303E) ||
		(r >= 0x3040 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) {
		return 2
	}
	return 1
}

// VisibleWidth calculates the visual monospace column width of a string,
// accounting for ANSI escapes, emojis, wide runes, and zero-width characters.
func VisibleWidth(s string) int {
	clean := StripAnsi(s)
	w := 0
	for _, r := range clean {
		w += runeWidth(r)
	}
	return w
}

// PadRight pads s on the right with spaces to achieve targetWidth visible columns.
func PadRight(s string, targetWidth int) string {
	vw := VisibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-vw)
}

// PadLeft pads s on the left with spaces to achieve targetWidth visible columns.
func PadLeft(s string, targetWidth int) string {
	vw := VisibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return strings.Repeat(" ", targetWidth-vw) + s
}

// TruncateVisible truncates string s to a maximum visible width using runeWidth,
// preserving ANSI sequences and resetting active SGR formatting on truncation.
func TruncateVisible(s string, maxVisible int) string {
	if maxVisible <= 0 {
		return ""
	}
	if VisibleWidth(s) <= maxVisible {
		return s
	}
	var out strings.Builder
	currW := 0
	inEsc := false
	sawAnsi := false
	for _, r := range s {
		if r == 0x1b {
			inEsc = true
			sawAnsi = true
			out.WriteRune(r)
			continue
		}
		if inEsc {
			out.WriteRune(r)
			if r != '[' && r >= 0x40 && r <= 0x7E {
				inEsc = false
			}
			continue
		}
		rw := runeWidth(r)
		if currW+rw > maxVisible {
			break
		}
		out.WriteRune(r)
		currW += rw
	}
	if sawAnsi {
		out.WriteString("\033[0m")
	}
	return out.String()
}

// BoxInnerWidth defines the fixed column width inside gemtop box borders.
const BoxInnerWidth = 72 // 1 ("│") + 1 (" ") + 72 + 1 (" ") + 1 ("│") = 76 columns total.

// MakeBoxTop formats the top rounded border of a 76-column box with a title.
func MakeBoxTop(title string) string {
	const maxTitleWidth = 70 // 76 - VisibleWidth("╭─ ") - VisibleWidth(" ─╮")
	if VisibleWidth(title) > maxTitleWidth {
		title = TruncateVisible(title, maxTitleWidth)
	}
	prefix := "╭─ " + title + " "
	pWidth := VisibleWidth(prefix)
	dashes := 75 - pWidth // 76 - 1 ('╮')
	if dashes < 1 {
		dashes = 1
	}
	return prefix + strings.Repeat("─", dashes) + "╮"
}

// MakeBoxBottom formats the bottom rounded border of a 76-column box.
func MakeBoxBottom() string {
	return "╰" + strings.Repeat("─", 74) + "╯"
}

// MakeBoxRow formats a single 76-column box row with left-aligned content.
func MakeBoxRow(content string) string {
	vw := VisibleWidth(content)
	if vw > BoxInnerWidth {
		content = TruncateVisible(content, BoxInnerWidth)
		vw = VisibleWidth(content)
	}
	return "│ " + content + strings.Repeat(" ", BoxInnerWidth-vw) + " │"
}

// MakeBoxRowSplit formats a single 76-column box row with left and right aligned content.
func MakeBoxRowSplit(left, right string) string {
	return "│ " + FormatRowSplit(left, right, BoxInnerWidth) + " │"
}

// FormatRowSplit formats an unbordered row with left and right content bounded and padded to totalWidth.
func FormatRowSplit(left, right string, totalWidth int) string {
	if totalWidth <= 0 {
		return left + " " + right
	}
	leftW := VisibleWidth(left)
	rightW := VisibleWidth(right)
	if leftW+1+rightW > totalWidth {
		maxRight := totalWidth - 2
		if maxRight < 0 {
			return TruncateVisible(left+" "+right, totalWidth)
		}
		if rightW > maxRight {
			right = TruncateVisible(right, maxRight)
			rightW = VisibleWidth(right)
		}
		maxLeft := totalWidth - 1 - rightW
		if maxLeft < 0 {
			maxLeft = 0
		}
		if leftW > maxLeft {
			left = TruncateVisible(left, maxLeft)
			leftW = VisibleWidth(left)
		}
	}
	space := totalWidth - leftW - rightW
	if space < 1 {
		space = 1
	}
	return left + strings.Repeat(" ", space) + right
}

// FormatScreen ensures every single line clears to the right (\033[K)
// and clears remaining lines to the bottom of the screen (\033[J).
func FormatScreen(raw string) string {
	lines := strings.Split(raw, "\n")
	var b strings.Builder
	for i, line := range lines {
		b.WriteString(line)
		b.WriteString("\033[K") // Clear to end of line
		if i < len(lines)-1 {
			b.WriteRune('\n')
		}
	}
	b.WriteString("\033[J") // Clear from cursor to bottom of screen
	return b.String()
}

// RenderSparkline generates a Unicode sparkline depicting 5-minute activity trends as of time.Now().
func RenderSparkline(samples []stats.RequestSample, totalBuckets int) string {
	return RenderSparklineAt(samples, totalBuckets, time.Now())
}

// RenderSparklineAt generates a Unicode sparkline depicting 5-minute activity trends as of now.
func RenderSparklineAt(samples []stats.RequestSample, totalBuckets int, now time.Time) string {
	if totalBuckets <= 0 {
		return ""
	}
	runes := []rune{' ', ' ', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	buckets := make([]int, totalBuckets)
	bucketDuration := (5 * time.Minute) / time.Duration(totalBuckets)

	for _, s := range samples {
		age := now.Sub(s.Timestamp)
		if age >= 0 && age < 5*time.Minute {
			bIdx := totalBuckets - 1 - int(age/bucketDuration)
			if bIdx >= 0 && bIdx < totalBuckets {
				buckets[bIdx] += s.Tokens
			}
		}
	}

	maxTokens := 0
	for _, v := range buckets {
		if v > maxTokens {
			maxTokens = v
		}
	}

	var sb strings.Builder
	for _, v := range buckets {
		if maxTokens == 0 || v == 0 {
			sb.WriteRune(' ')
			continue
		}
		idx := int(float64(v) / float64(maxTokens) * float64(len(runes)-1))
		if idx >= len(runes) {
			idx = len(runes) - 1
		}
		sb.WriteRune(runes[idx])
	}
	return sb.String()
}

func writeLine(b *strings.Builder, s string) {
	b.WriteString(s)
	b.WriteByte('\n')
}

func formatDeprecatedModelsSummary(models []string) string {
	if len(models) == 0 {
		return "legacy/deprecated model"
	}
	parts := make([]string, 0, len(models))
	for _, raw := range models {
		clean := terminal.SanitizeTerminalString(raw)
		if clean == "" {
			continue
		}
		if _, rep := config.ModelDeprecationInfo(clean); rep != "" && len(models) <= 2 {
			parts = append(parts, clean+" ➔ "+rep)
		} else {
			parts = append(parts, clean)
		}
	}
	if len(parts) == 0 {
		return "legacy/deprecated model"
	}
	return strings.Join(parts, ", ")
}

const defaultTargetHost = "generativelanguage.googleapis.com"

func formatTargetHost(raw string) string {
	clean := strings.TrimSpace(terminal.SanitizeTerminalString(raw))
	if clean == "" {
		return defaultTargetHost
	}
	return clean
}

// RenderEmptyState formats the initial empty state layout when no traffic has been received,
// fitting strictly within an 80x24 terminal budget (<= 24 lines, <= 76 columns).
func RenderEmptyState(snap stats.DashboardSnapshot, port int) string {
	pName := terminal.SanitizeTerminalString(snap.Profile)
	targetHost := formatTargetHost(snap.TargetHost)
	hasDeprecated := snap.HasDeprecatedModels
	depModels := snap.DeprecatedModels
	sourcesLabel := formatSourcesLabel(snap.Sources)

	var buf strings.Builder

	writeLine(&buf, MakeBoxTop("gemtop ────────────────────────────────── [ "+config.AppVersionBanner+" ]"))
	if sourcesLabel != "" {
		writeLine(&buf, MakeBoxRowSplit(fmt.Sprintf("Proxy:   http://localhost:%d", port), "Sources: "+sourcesLabel))
	} else {
		writeLine(&buf, MakeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ %s", port, targetHost)))
	}
	writeLine(&buf, MakeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), "Status: ● READY & LISTENING"))
	writeLine(&buf, MakeBoxBottom())
	writeLine(&buf, " 👋 Ready for traffic! No requests received yet.")

	if hasDeprecated {
		summary := formatDeprecatedModelsSummary(depModels)
		writeLine(&buf, TruncateVisible(" ⚠️  Deprecated/legacy models configured: "+summary, 76))
		writeLine(&buf, "    Update config or overrides to use active Gemini models.")
	} else {
		buf.WriteByte('\n')
	}
	buf.WriteByte('\n')

	writeLine(&buf, " How to connect your environment:")
	writeLine(&buf, " ───────────────────────────────────────────────────────────────────────────")
	writeLine(&buf, " • Environment Setup (Terminal):")
	writeLine(&buf, "   export GEMINI_API_KEY=\"your-gemini-api-key\"")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   export GEMINI_API_ENDPOINT=\"http://localhost:%d\"", port), 76))
	buf.WriteByte('\n')
	writeLine(&buf, " • Quick Test (in another terminal):")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   curl \"http://localhost:%d/v1beta/models?key=$GEMINI_API_KEY\"", port), 76))
	writeLine(&buf, "   # or: curl -H \"x-goog-api-key: $GEMINI_API_KEY\" \\")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("     http://localhost:%d/v1beta/models", port), 76))
	buf.WriteByte('\n')
	writeLine(&buf, " • In IDEs / Coding Assistants (VS Code, Cursor, JetBrains):")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   Point Gemini Base URL / Endpoint to: http://localhost:%d", port), 76))
	writeLine(&buf, " ───────────────────────────────────────────────────────────────────────────")
	footer := fmt.Sprintf(" [q] Quit   [h] Help   [p] Profile: %s   [l] Quotas", pName)
	buf.WriteString(TruncateVisible(footer, 76))

	return buf.String()
}

// RenderHelpOverlay displays keybindings and metric definitions.
func RenderHelpOverlay() string {
	var b strings.Builder
	writeLine(&b, MakeBoxTop("HELP & METRIC DEFINITIONS"))
	writeLine(&b, MakeBoxRow("RPM: Requests Per Minute (Total API calls in rolling 60s window)"))
	writeLine(&b, MakeBoxRow("TPM: Tokens Per Minute   (Input + Output tokens in rolling 60s window)"))
	writeLine(&b, MakeBoxRow("RPD: Requests Per Day    (Daily requests, resets midnight Pacific Time)"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("DIAGNOSTICS:"))
	writeLine(&b, MakeBoxRow("4xx: Client errors (400 Bad Request, 403 Forbidden, 404 Model Not Found)"))
	writeLine(&b, MakeBoxRow("429: Provider Throttled (Rate limit ceiling reached)"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("KEYBINDINGS:"))
	writeLine(&b, MakeBoxRow("[Space]  Pause/Resume screen refresh (background counters keep running)"))
	writeLine(&b, MakeBoxRow("[c]      Clear current session counters"))
	writeLine(&b, MakeBoxRow("[p]      Cycle active quota profile (Paid ➔ Free ➔ Custom)"))
	writeLine(&b, MakeBoxRow("[s]      Toggle sorting metric (Tokens vs Requests)"))
	writeLine(&b, MakeBoxRow("[↑/↓]    Scroll active models (or [j]/[k])"))
	writeLine(&b, MakeBoxRow("[1/2]    Switch quota track: [1] AI Studio API  |  [2] Antigravity"))
	writeLine(&b, MakeBoxRow("[Tab]    Toggle between AI Studio API and Antigravity tracks"))
	writeLine(&b, MakeBoxRow("[l]      View AI Studio vs. Antigravity Quotas & Billing Explainer"))
	writeLine(&b, MakeBoxRow("[Ctrl+L] Force immediate screen redraw"))
	writeLine(&b, MakeBoxRow("[q]      Clean shutdown"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("Press [Esc] or [h/?] to close this help screen."))
	writeLine(&b, MakeBoxBottom())
	return b.String()
}

// RenderQuotaOverlay displays the AI Studio vs. Antigravity quota explainer and official portal links.
func RenderQuotaOverlay() string {
	var b strings.Builder
	writeLine(&b, MakeBoxTop("QUOTAS & BILLING: AI STUDIO API vs. ANTIGRAVITY"))
	writeLine(&b, MakeBoxRow("AI STUDIO API (Track [1] — Per-Project RPM/TPM/RPD; NO weekly quota):"))
	writeLine(&b, MakeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD  |  Paid: 1000 RPM / 4M TPM / Inf"))
	writeLine(&b, MakeBoxRow("• Resets 00:00 Pacific (Paid also has rolling 10-min spend limit)"))
	writeLine(&b, MakeBoxRow("• AI Studio Keys:  "+config.URLAIStudioPortal))
	writeLine(&b, MakeBoxRow("• Cloud Quotas:    "+config.URLCloudQuotas))
	writeLine(&b, MakeBoxRow("• Pricing/Limits:  "+config.URLGeminiPricing))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("ANTIGRAVITY (Track [2] — Separate Account Quota; NO AI Studio RPM/TPM):"))
	writeLine(&b, MakeBoxRow("• Personal Pro/Ultra: 5-hour rolling refill + weekly usage ceiling"))
	writeLine(&b, MakeBoxRow("• Personal Free/Plus: weekly refresh  |  Workspace: Team / PAYG credits"))
	writeLine(&b, MakeBoxRow("• Official remaining %: /usage (CLI) or Settings > Models & Usage (App)"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("SHARED QUOTA EXCEPTION (BYOK):"))
	writeLine(&b, MakeBoxRow("• Personal Gemini API key (BYOK) in Antigravity shares AI Studio RPM/TPM"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("Press [Esc] or [l] to close this quota screen."))
	writeLine(&b, MakeBoxBottom())
	return b.String()
}

// modelOrder pairs an immutable model view record with its sorting score.
type modelOrder struct {
	m     stats.ModelView
	score int
}

// formatSourcesLabel returns a sanitized, human-readable source list (e.g. "Proxy + Antigravity")
// when multiple telemetry sources are active, or "" when only the default Proxy source is active.
func formatSourcesLabel(sources []string) string {
	if len(sources) <= 1 {
		return ""
	}
	clean := make([]string, 0, len(sources))
	for _, s := range sources {
		if trimmed := strings.TrimSpace(terminal.SanitizeTerminalString(s)); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	if len(clean) <= 1 {
		return ""
	}
	return strings.Join(clean, " + ")
}

// RenderDashboardHeader formats the top proxy status header box.
func RenderDashboardHeader(buf *strings.Builder, pName string, activeModelsCount int, uptimeStr string, statusLabel string, port int, targetHost string, sources ...string) {
	writeLine(buf, MakeBoxTop("gemtop ────────────────────────────────── [ "+config.AppVersionBanner+" ]"))
	writeLine(buf, MakeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ %s", port, formatTargetHost(targetHost))))
	writeLine(buf, MakeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), fmt.Sprintf("Active Models: %-2d   Uptime: %s", activeModelsCount, uptimeStr)))
	rightMeta := "Host Filter: ACTIVE (Dual-Stack)"
	if srcLabel := formatSourcesLabel(sources); srcLabel != "" {
		rightMeta = "Sources: " + srcLabel
	}
	writeLine(buf, MakeBoxRowSplit("Status:  "+statusLabel, rightMeta))
	writeLine(buf, MakeBoxBottom())
}

// formatTrackTabRow builds the cross-track status bar inside the header box so both
// Track [1] (AI Studio API) and Track [2] (Antigravity) stay visible at a glance,
// showing "no current activity" for any idle track.
func formatTrackTabRow(active TrackMode, proxyModels, agyModels []stats.ModelView, pName string, throttled bool) (string, string) {
	var left, right string
	if len(proxyModels) == 0 {
		left = "[1] AI Studio (no current activity)"
	} else {
		rpm, worstPct := 0, 0
		for _, m := range proxyModels {
			rpm += m.RPM
			lim := config.GetLimitsForModel(pName, m.Name)
			if lim.RPM > 0 {
				if p := int(float64(m.RPM) / float64(lim.RPM) * 100); p > worstPct {
					worstPct = p
				}
			}
			if lim.TPM > 0 {
				if p := int(float64(m.TPM) / float64(lim.TPM) * 100); p > worstPct {
					worstPct = p
				}
			}
		}
		if throttled {
			left = fmt.Sprintf("[1] AI Studio (%d RPM · %s)", rpm, ansi("\033[1;31m")+"[429]"+ansi("\033[0m"))
		} else {
			left = fmt.Sprintf("[1] AI Studio (%d RPM · %s)", rpm, RenderStatusBadge(worstPct))
		}
	}

	if len(agyModels) == 0 {
		right = "[2] Antigravity (no current activity)"
	} else {
		tok5h, tok7d := 0, 0
		for _, m := range agyModels {
			tok5h += m.Window5hTokens
			tok7d += m.Window7dTokens
		}
		right = fmt.Sprintf("[2] Antigravity (5h:%s 7d:%s)", FormatCount(tok5h), FormatCount(tok7d))
	}

	if active == TrackAIStudio {
		left = "▸ " + left
	} else {
		right = "▸ " + right
	}
	return left, right
}

// RenderTrackHeader formats the top 5-line status header box with the live two-track tab bar.
func RenderTrackHeader(buf *strings.Builder, active TrackMode, pName, uptimeStr, statusLabel string, port int, targetHost string, proxyModels, agyModels []stats.ModelView, throttled bool) {
	writeLine(buf, MakeBoxTop("gemtop ────────────────────────────────── [ "+config.AppVersionBanner+" ]"))
	tabLeft, tabRight := formatTrackTabRow(active, proxyModels, agyModels, pName, throttled)
	writeLine(buf, MakeBoxRowSplit(tabLeft, tabRight))
	if active == TrackAIStudio {
		writeLine(buf, MakeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ %s", port, formatTargetHost(targetHost))))
		writeLine(buf, MakeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]   Status: %s", pName, statusLabel), fmt.Sprintf("Models: %-2d  Up: %s", len(proxyModels), uptimeStr)))
	} else {
		writeLine(buf, MakeBoxRow("Source:  Passive Read-Only Watcher (~/.gemini/antigravity*/.../transcript)"))
		writeLine(buf, MakeBoxRowSplit("Plan:    Separate Quota (5h+7d Pro/Ultra · 7d Free · Team)", fmt.Sprintf("Up: %s", uptimeStr)))
	}
	writeLine(buf, MakeBoxBottom())
}

// RenderAggregateTotalsSection formats the AI Studio API aggregate metrics and context caching efficiency box.
func RenderAggregateTotalsSection(buf *strings.Builder, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens int, churnStr string, spark string) {
	sumInOut := totPromptTokens + totOutputTokens
	inPct := 0
	outPct := 0
	if sumInOut > 0 {
		inPct = int(float64(totPromptTokens) / float64(sumInOut) * 100)
		outPct = 100 - inPct
	}
	inBar := RenderBar(totPromptTokens, sumInOut, 16)
	outBar := RenderBar(totOutputTokens, sumInOut, 5)

	// In Gemini API UsageMetadata, promptTokenCount already includes cachedContentTokenCount.
	cachingHitRate := 0
	if totPromptTokens > 0 && totCachedTokens > 0 {
		cachingHitRate = min(100, max(0, int(float64(totCachedTokens)/float64(totPromptTokens)*100)))
	}

	writeLine(buf, MakeBoxTop("[Σ] AI STUDIO API TOTALS (Proxy Only · 00:00 Pacific RPD)"))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("Throughput:  %-3d RPM       TPM: %-7s tokens/min", totRPM, FormatCount(totTPM)),
		fmt.Sprintf("Churn: %s", churnStr),
	))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("Activity:    %s (5m trend)", spark),
		fmt.Sprintf("Today: %s reqs · %s tokens", FormatCountExact(totTodayReqs), FormatCount(totTodayTokens)),
	))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("Token Split: In: %s (%d%%) %s", FormatCount(totPromptTokens), inPct, inBar),
		fmt.Sprintf("Out: %s (%d%%) %s", FormatCount(totOutputTokens), outPct, outBar),
	))
	writeLine(buf, MakeBoxRow(
		fmt.Sprintf("Efficiency:  %s tokens reused via Context Caching (%d%% hit rate)", FormatCount(totCachedTokens), cachingHitRate),
	))
	writeLine(buf, MakeBoxBottom())
}

// renderAntigravityTotalsBox formats the dedicated Antigravity [Σ] box using 5h and 7d rolling windows.
func renderAntigravityTotalsBox(buf *strings.Builder, models []stats.ModelView, spark string) {
	turns5h, tok5h, prompt5h, out5h, cached5h := 0, 0, 0, 0, 0
	turns7d, tok7d := 0, 0
	for _, m := range models {
		turns5h += m.Window5hTurns
		tok5h += m.Window5hTokens
		prompt5h += m.Window5hPrompt
		out5h += m.Window5hOutput
		cached5h += m.Window5hCached
		turns7d += m.Window7dTurns
		tok7d += m.Window7dTokens
	}
	// If 5h window is empty (e.g. only older 7d history exists), fall back to 7d for token split bar.
	dispPrompt, dispOut, dispCached := prompt5h, out5h, cached5h
	if dispPrompt+dispOut == 0 {
		for _, m := range models {
			dispPrompt += m.Window7dPrompt
			dispOut += m.Window7dOutput
			dispCached += m.Window7dCached
		}
	}
	sumInOut := dispPrompt + dispOut
	inPct, outPct := 0, 0
	if sumInOut > 0 {
		inPct = int(float64(dispPrompt) / float64(sumInOut) * 100)
		outPct = 100 - inPct
	}
	inBar := RenderBar(dispPrompt, sumInOut, 16)
	outBar := RenderBar(dispOut, sumInOut, 5)
	cachePct := 0
	if dispPrompt > 0 && dispCached > 0 {
		cachePct = min(100, max(0, int(float64(dispCached)/float64(dispPrompt)*100)))
	}

	writeLine(buf, MakeBoxTop("[Σ] ANTIGRAVITY USAGE (Observed · Separate Plan Quota)"))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("5h Window:   %-4d turns · %-7s tokens", turns5h, FormatCount(tok5h)),
		"(Pro/Ultra 5h refill)",
	))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("7d Weekly:   %-4d turns · %-7s tokens", turns7d, FormatCount(tok7d)),
		"(Weekly ceiling · /usage)",
	))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("Activity:    %s (5m trend)", spark),
		fmt.Sprintf("Cache: %d%% hit (%s tok)", cachePct, FormatCount(dispCached)),
	))
	writeLine(buf, MakeBoxRowSplit(
		fmt.Sprintf("Token Split: In: %s (%d%%) %s", FormatCount(dispPrompt), inPct, inBar),
		fmt.Sprintf("Out: %s (%d%%) %s", FormatCount(dispOut), outPct, outBar),
	))
	writeLine(buf, MakeBoxBottom())
}

// ActiveModelsPageSize returns the number of active model blocks shown per viewport for terminal height h.
func ActiveModelsPageSize(h int) int {
	if h < 28 {
		return 2
	}
	return 3
}

// ClampScrollOffset bounds a model viewport scroll offset to [0, max(0, totalItems-pageSize)].
func ClampScrollOffset(offset, totalItems, pageSize int) int {
	if pageSize < 1 {
		pageSize = 1
	}
	maxOffset := totalItems - pageSize
	if maxOffset < 0 {
		maxOffset = 0
	}
	if offset < 0 {
		return 0
	}
	if offset > maxOffset {
		return maxOffset
	}
	return offset
}

// RenderTopModelsSection formats the active AI Studio API models metrics ranking within the current scroll viewport.
func RenderTopModelsSection(buf *strings.Builder, ordered []modelOrder, pName string, topLimit, h, scrollOffset int, now time.Time) {
	renderTopModelsSectionWithHeader(buf, ordered, pName, topLimit, h, scrollOffset, now, fmt.Sprintf(" TOP %d ACTIVE MODELS (Active Today)", topLimit), true)
}

func renderTopModelsSectionWithHeader(buf *strings.Builder, ordered []modelOrder, pName string, topLimit, h, scrollOffset int, now time.Time, leftHeader string, showScrollFooter bool) {
	offset := ClampScrollOffset(scrollOffset, len(ordered), topLimit)
	end := offset + topLimit
	if end > len(ordered) {
		end = len(ordered)
	}

	if len(ordered) > topLimit {
		navHint := "↑/↓"
		if offset == 0 {
			navHint = "↓"
		} else if end >= len(ordered) {
			navHint = "↑"
		}
		rightIndicator := fmt.Sprintf("[%d-%d/%d %s j/k]", offset+1, end, len(ordered), navHint)
		writeLine(buf, FormatRowSplit(leftHeader, rightIndicator, 76))
	} else {
		writeLine(buf, leftHeader)
	}
	writeLine(buf, " ───────────────────────────────────────────────────────────────────────────")

	totalTrafficScore := 0
	for _, o := range ordered {
		totalTrafficScore += o.score
	}

	for i := offset; i < end; i++ {
		m := ordered[i].m
		limits := config.GetLimitsForModel(pName, m.Name)

		trafficShare := 0
		if totalTrafficScore > 0 {
			trafficShare = int(float64(ordered[i].score) / float64(totalTrafficScore) * 100)
		}

		seenAgo := now.Sub(m.LastSeen)
		if seenAgo < 0 {
			seenAgo = 0
		}
		seenStr := fmt.Sprintf("%ds", int(seenAgo.Seconds()))
		if seenAgo.Minutes() >= 1 {
			seenStr = fmt.Sprintf("%dm", int(seenAgo.Minutes()))
		}

		rpmPct := 0
		if limits.RPM > 0 {
			rpmPct = int(float64(m.RPM) / float64(limits.RPM) * 100)
		}
		rpmLeft := limits.RPM - m.RPM
		if rpmLeft < 0 {
			rpmLeft = 0
		}
		rpmBadge := RenderStatusBadge(rpmPct)

		tpmPct := 0
		if limits.TPM > 0 {
			tpmPct = int(float64(m.TPM) / float64(limits.TPM) * 100)
		}
		tpmBadge := RenderStatusBadge(tpmPct)
		modelChurn := fmt.Sprintf("▲ +%.0f%%", m.ChurnPercent)
		if m.ChurnPercent < 0 {
			modelChurn = fmt.Sprintf("▼ %.0f%%", m.ChurnPercent)
		} else if m.ChurnPercent == 0 {
			modelChurn = "▬  0%"
		}

		rpdPct := 0
		if limits.RPD > 0 {
			rpdPct = int(float64(m.RPD) / float64(limits.RPD) * 100)
		}
		rpdBadge := RenderStatusBadge(rpdPct)
		rpdLeftStr := ""
		if limits.RPD > 0 {
			left := limits.RPD - m.RPD
			if left < 0 {
				left = 0
			}
			rpdLeftStr = fmt.Sprintf("(%s left)", FormatCountExact(left))
		}

		barWidth := 20
		displayName := terminal.SanitizeTerminalString(m.Name)
		mTitle := fmt.Sprintf(" #%d %s", i+1, displayName)
		if config.IsModelDeprecated(m.Name) {
			mTitle += " " + ansi("\033[1;33m") + "[DEPRECATED]" + ansi("\033[0m")
		}
		mMeta := fmt.Sprintf("[ %2d%% of traffic ]  Seen: %s", trafficShare, seenStr)
		writeLine(buf, FormatRowSplit(mTitle, mMeta, 76))

		rpmRatio := PadLeft(strconv.Itoa(m.RPM), 6) + " / " + PadRight(strconv.Itoa(limits.RPM), 6)
		rpmLine := fmt.Sprintf("    RPM  %s  %s  %s  %s  Left: %d",
			RenderBar(m.RPM, limits.RPM, barWidth),
			rpmRatio,
			PadLeft(fmt.Sprintf("%d%%", rpmPct), 4),
			PadRight(rpmBadge, 8),
			rpmLeft,
		)
		writeLine(buf, TruncateVisible(rpmLine, 76))

		tpmRatio := PadLeft(FormatCount(m.TPM), 6) + " / " + PadRight(FormatCount(limits.TPM), 6)
		tpmLine := fmt.Sprintf("    TPM  %s  %s  %s  %s  %s",
			RenderBar(m.TPM, limits.TPM, barWidth),
			tpmRatio,
			PadLeft(fmt.Sprintf("%d%%", tpmPct), 4),
			PadRight(tpmBadge, 8),
			modelChurn,
		)
		writeLine(buf, TruncateVisible(tpmLine, 76))

		rpdRatio := PadLeft(FormatCountExact(m.RPD), 6) + " / " + PadRight(FormatRPD(limits.RPD), 6)
		rpdLine := fmt.Sprintf("    RPD  %s  %s  %s  %s  %s",
			RenderBar(m.RPD, limits.RPD, barWidth),
			rpdRatio,
			PadLeft(fmt.Sprintf("%d%%", rpdPct), 4),
			PadRight(rpdBadge, 8),
			rpdLeftStr,
		)
		writeLine(buf, TruncateVisible(rpdLine, 76))
		if h >= 28 {
			buf.WriteByte('\n')
		}
	}

	if showScrollFooter && len(ordered) > topLimit {
		var remLine string
		if end < len(ordered) {
			remCount := len(ordered) - end
			remNames := make([]string, 0, remCount)
			for i := end; i < len(ordered); i++ {
				remNames = append(remNames, terminal.SanitizeTerminalString(ordered[i].m.Name))
			}
			remLine = fmt.Sprintf("  + %d more below (%s) ➔ [j/↓ to scroll]", remCount, strings.Join(remNames, ", "))
		} else if offset > 0 {
			remLine = fmt.Sprintf("  ↑ %d higher-ranked model(s) above ➔ [k/↑ to scroll up]", offset)
		}
		if remLine != "" {
			writeLine(buf, TruncateVisible(remLine, 76))
		}
	}
}

func sortModelViews(models []stats.ModelView, sortBy string) []modelOrder {
	ordered := make([]modelOrder, 0, len(models))
	for _, m := range models {
		score := m.TotalTokens
		if sortBy == "requests" {
			score = m.TotalReqs
		}
		ordered = append(ordered, modelOrder{m: m, score: score})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		return ordered[i].m.Name < ordered[j].m.Name
	})
	return ordered
}

// renderAntigravityModelsSection formats observed Antigravity 5h/7d usage without applying
// AI Studio RPM/TPM/RPD limit bars (since Antigravity uses its own plan quota unless BYOK).
func renderAntigravityModelsSection(buf *strings.Builder, ordered []modelOrder, topLimit, scrollOffset int, now time.Time) {
	offset := ClampScrollOffset(scrollOffset, len(ordered), topLimit)
	end := offset + topLimit
	if end > len(ordered) {
		end = len(ordered)
	}

	leftHeader := " ANTIGRAVITY MODELS (Observed 5h / 7d Work — [l] Billing & BYOK)"
	if len(ordered) > topLimit {
		navHint := "↑/↓"
		if offset == 0 {
			navHint = "↓"
		} else if end >= len(ordered) {
			navHint = "↑"
		}
		rightIndicator := fmt.Sprintf("[%d-%d/%d %s j/k]", offset+1, end, len(ordered), navHint)
		writeLine(buf, FormatRowSplit(leftHeader, rightIndicator, 76))
	} else {
		writeLine(buf, TruncateVisible(leftHeader, 76))
	}
	writeLine(buf, " ───────────────────────────────────────────────────────────────────────────")

	totalScore := 0
	for _, o := range ordered {
		totalScore += o.score
	}

	for i := offset; i < end; i++ {
		m := ordered[i].m
		share := 0
		if totalScore > 0 {
			share = int(float64(ordered[i].score) / float64(totalScore) * 100)
		}
		seenAgo := now.Sub(m.LastSeen)
		if seenAgo < 0 {
			seenAgo = 0
		}
		seenStr := fmt.Sprintf("%ds", int(seenAgo.Seconds()))
		if seenAgo.Hours() >= 24 {
			seenStr = fmt.Sprintf("%dd", int(seenAgo.Hours()/24))
		} else if seenAgo.Hours() >= 1 {
			seenStr = fmt.Sprintf("%dh", int(seenAgo.Hours()))
		} else if seenAgo.Minutes() >= 1 {
			seenStr = fmt.Sprintf("%dm", int(seenAgo.Minutes()))
		}

		cachePct := 0
		if m.Window5hPrompt > 0 && m.Window5hCached > 0 {
			cachePct = min(100, int(float64(m.Window5hCached)/float64(m.Window5hPrompt)*100))
		} else if m.Window7dPrompt > 0 && m.Window7dCached > 0 {
			cachePct = min(100, int(float64(m.Window7dCached)/float64(m.Window7dPrompt)*100))
		}

		displayName := terminal.SanitizeTerminalString(m.Name)
		mTitle := fmt.Sprintf(" #%d %s", i+1, displayName)
		if config.IsModelDeprecated(m.Name) {
			mTitle += " " + ansi("\033[1;33m") + "[DEPRECATED]" + ansi("\033[0m")
		}
		mMeta := fmt.Sprintf("[ %2d%% share ]  Seen: %s", share, seenStr)
		writeLine(buf, FormatRowSplit(mTitle, mMeta, 76))

		detail := fmt.Sprintf("    5h: %d turns · %s tok (%d%% cached)  │  7d: %d turns · %s tok",
			m.Window5hTurns,
			FormatCount(m.Window5hTokens),
			cachePct,
			m.Window7dTurns,
			FormatCount(m.Window7dTokens),
		)
		writeLine(buf, TruncateVisible(detail, 76))
	}
}

// RenderGatewayHealthSection formats the gateway status breakdown and diagnostics footer.
func RenderGatewayHealthSection(buf *strings.Builder, snap stats.DashboardSnapshot, h int, now time.Time) {
	cleanErr := terminal.SanitizeTerminalString(snap.LastClientError)

	if h < 28 {
		lastIssueStr := "None"
		if cleanErr != "" {
			ago := now.Sub(snap.LastClientTime)
			if ago < 0 {
				ago = 0
			}
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm ago", int(ago.Minutes()))
			}
			lastIssueStr = fmt.Sprintf("%s (%s)", cleanErr, agoStr)
		}
		var healthLine string
		if snap.HasDeprecatedModels {
			depSummary := formatDeprecatedModelsSummary(snap.DeprecatedModels)
			if cleanErr == "" {
				healthLine = fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ ⚠️ Deprecated: %s",
					snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, depSummary)
			} else {
				healthLine = fmt.Sprintf(" Health: %dx 2xx│%dx 4xx│%dx 429│%dx 5xx │ ⚠️ Deprec: %s │ %s",
					snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, depSummary, lastIssueStr)
			}
		} else {
			healthLine = fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ Last Issue: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, lastIssueStr)
		}
		writeLine(buf, TruncateVisible(healthLine, 76))
		buf.WriteString(" [q] Quit  [1/2/Tab] Track  [Space] Pause  [h/?] Help  [p] Profile  [l] Info")
	} else {
		writeLine(buf, " ───────────────────────────────────────────────────────────────────────────")
		writeLine(buf, " GATEWAY HEALTH & DIAGNOSTICS")
		writeLine(buf, TruncateVisible(fmt.Sprintf(" Status Breakdown: %dx 2xx OK │ %dx 4xx Client Error │ %dx 429 Throttle │ %dx 5xx",
			snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx), 76))

		if cleanErr != "" {
			ago := now.Sub(snap.LastClientTime)
			if ago < 0 {
				ago = 0
			}
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm %ds ago", int(ago.Minutes()), int(ago.Seconds())%60)
			}
			writeLine(buf, TruncateVisible(fmt.Sprintf(" Last Issue:       %s · %s", cleanErr, agoStr), 76))
		} else {
			writeLine(buf, " Last Issue:       None (100% nominal)")
		}

		if snap.Total429 > 0 && !snap.Last429Time.IsZero() && now.Sub(snap.Last429Time) < 5*time.Minute {
			writeLine(buf, TruncateVisible(" Quota Portal:     "+config.URLCloudQuotas, 76))
		}

		if snap.HasDeprecatedModels {
			depSummary := formatDeprecatedModelsSummary(snap.DeprecatedModels)
			writeLine(buf, TruncateVisible(" Model Warning:    ⚠️ Deprecated/legacy models: "+depSummary, 76))
		}
		buf.WriteString("\n [q] Quit  [1/2/Tab] Track  [Space] Pause  [h/?] Help  [p] Profile  [l] Info")
	}
}

func sortAntigravityViews(models []stats.ModelView, sortBy string) []modelOrder {
	ordered := make([]modelOrder, 0, len(models))
	for _, m := range models {
		score := m.Window7dTokens
		if sortBy == "requests" {
			score = m.Window7dTurns
		}
		ordered = append(ordered, modelOrder{m: m, score: score})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		return ordered[i].m.Name < ordered[j].m.Name
	})
	return ordered
}

// RenderActiveDashboard formats the focused quota track ([1] AI Studio API or [2] Antigravity)
// from immutable snapshots at now with zero combined cross-track aggregation.
func RenderActiveDashboard(snap stats.DashboardSnapshot, view ViewSnapshot, port int, termHeight int, now time.Time) string {
	h := termHeight
	if h <= 0 {
		h = 24
	}
	if now.IsZero() {
		now = time.Now()
	}

	var buf strings.Builder
	pName := terminal.SanitizeTerminalString(snap.Profile)
	uptime := time.Duration(0)
	if !snap.StartTime.IsZero() && now.After(snap.StartTime) {
		uptime = now.Sub(snap.StartTime)
	}
	uptimeStr := fmt.Sprintf("%02dh %02dm", int(uptime.Hours()), int(uptime.Minutes())%60)

	throttled := snap.Total429 > 0 && !snap.Last429Time.IsZero() && now.Sub(snap.Last429Time) < 5*time.Minute
	statusLabel := ansi("\033[32m") + "● NOMINAL" + ansi("\033[0m")
	if view.IsPaused {
		statusLabel = ansi("\033[33m") + "⏸ PAUSED" + ansi("\033[0m")
	} else if throttled {
		statusLabel = ansi("\033[1;31m") + "🛑 THROTTLED" + ansi("\033[0m")
	}

	proxyModels := snap.ProxyModels
	agyModels := snap.AntigravityModels
	if len(proxyModels) == 0 && len(agyModels) == 0 && len(snap.Models) > 0 {
		proxyModels = snap.Models
	}

	activeTrack := ResolveTrack(view.Track, len(proxyModels) > 0, len(agyModels) > 0)
	RenderTrackHeader(&buf, activeTrack, pName, uptimeStr, statusLabel, port, snap.TargetHost, proxyModels, agyModels, throttled)

	if activeTrack == TrackAIStudio {
		if len(proxyModels) == 0 {
			writeLine(&buf, MakeBoxTop("[Σ] AI STUDIO API TOTALS (Proxy Only · 00:00 Pacific RPD)"))
			writeLine(&buf, MakeBoxRow(fmt.Sprintf("No current AI Studio API activity — listening on http://localhost:%d", port)))
			writeLine(&buf, MakeBoxRow("Point GEMINI_API_ENDPOINT to this proxy to track RPM / TPM / RPD limits."))
			writeLine(&buf, MakeBoxBottom())
			RenderGatewayHealthSection(&buf, snap, h, now)
		} else {
			totRPM, totTPM, totTodayReqs, totTodayTokens := 0, 0, 0, 0
			totPromptTokens, totOutputTokens, totCachedTokens := 0, 0, 0
			var proxy5mSamples []stats.RequestSample
			churnSum := 0.0
			for _, m := range proxyModels {
				totRPM += m.RPM
				totTPM += m.TPM
				totTodayReqs += m.RPD
				totTodayTokens += m.TotalTokens
				totPromptTokens += m.PromptTokens
				totOutputTokens += m.OutputTokens
				totCachedTokens += m.CachedTokens
				proxy5mSamples = append(proxy5mSamples, m.History5m...)
				churnSum += m.ChurnPercent
			}
			aggChurn := churnSum / float64(len(proxyModels))
			churnStr := fmt.Sprintf("▲ +%.0f%%", aggChurn)
			if aggChurn < 0 {
				churnStr = fmt.Sprintf("▼ %.0f%%", aggChurn)
			} else if aggChurn == 0 {
				churnStr = "▬  0%"
			}
			spark := RenderSparklineAt(proxy5mSamples, 10, now)
			RenderAggregateTotalsSection(&buf, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens, churnStr, spark)

			proxyOrdered := sortModelViews(proxyModels, view.SortBy)
			topLimit := ActiveModelsPageSize(h)
			RenderTopModelsSection(&buf, proxyOrdered, pName, topLimit, h, view.ScrollOffset, now)
			RenderGatewayHealthSection(&buf, snap, h, now)
		}
	} else {
		if len(agyModels) == 0 {
			writeLine(&buf, MakeBoxTop("[Σ] ANTIGRAVITY USAGE (Observed · Separate Plan Quota)"))
			writeLine(&buf, MakeBoxRow("No current Antigravity activity — passively watching local transcripts."))
			writeLine(&buf, MakeBoxRow("Official remaining %: run /usage (CLI) or Settings > Models & Usage (App)"))
			writeLine(&buf, MakeBoxBottom())
			buf.WriteString(" [q] Quit  [1/2/Tab] Track  [Space] Pause  [h/?] Help  [s] Sort  [l] Info")
		} else {
			var agy5mSamples []stats.RequestSample
			for _, m := range agyModels {
				agy5mSamples = append(agy5mSamples, m.History5m...)
			}
			spark := RenderSparklineAt(agy5mSamples, 10, now)
			renderAntigravityTotalsBox(&buf, agyModels, spark)

			agyOrdered := sortAntigravityViews(agyModels, view.SortBy)
			agyLimit := 4
			if h >= 28 {
				agyLimit = 6
			}
			renderAntigravityModelsSection(&buf, agyOrdered, agyLimit, view.ScrollOffset, now)
			writeLine(&buf, TruncateVisible(" Official remaining %: run /usage (CLI) or Settings > Models & Usage (App)", 76))
			buf.WriteString(" [q] Quit  [1/2/Tab] Track  [Space] Pause  [h/?] Help  [s] Sort  [l] Info")
		}
	}

	res := buf.String()
	if h < 28 {
		lines := strings.Split(res, "\n")
		if len(lines) > 24 {
			res = strings.Join(lines[:24], "\n")
		}
	}
	return res
}

// PrintPlainLog logs timestamped metrics to os.Stdout formatted for screen reader accessibility.
func PrintPlainLog(state *stats.GatewayState, modelName string, statusCode int) {
	FprintPlainLog(os.Stdout, state, modelName, statusCode)
}

// FprintPlainLog logs timestamped metrics to writer w formatted for screen reader accessibility.
func FprintPlainLog(w io.Writer, state *stats.GatewayState, modelName string, statusCode int) {
	rpm, tpm, rpd, profName, _ := state.ModelMetrics(modelName)

	limits := config.GetLimitsForModel(profName, modelName)
	nowStr := time.Now().Format("15:04:05")

	rpmPct := 0
	if limits.RPM > 0 {
		rpmPct = int(float64(rpm) / float64(limits.RPM) * 100)
	}
	tpmPct := 0
	if limits.TPM > 0 {
		tpmPct = int(float64(tpm) / float64(limits.TPM) * 100)
	}

	status := "OK"
	if rpmPct >= 90 || tpmPct >= 90 {
		status = "CRIT ! NEAR LIMIT"
	} else if rpmPct >= 80 || tpmPct >= 80 {
		status = "WARN"
	}

	depSuffix := ""
	if config.IsModelDeprecated(modelName) {
		depSuffix = " [DEPRECATED]"
	}

	safeName := terminal.SanitizeTerminalString(modelName)
	plainLogMu.Lock()
	_, _ = fmt.Fprintf(w, "[%s] %s: %d/%d RPM (%d%%), %s/%s TPM (%d%%), RPD: %d/%s. Status: %s. (HTTP %d)%s\n",
		nowStr,
		safeName,
		rpm, limits.RPM, rpmPct,
		FormatCount(tpm), FormatCount(limits.TPM), tpmPct,
		rpd, FormatRPD(limits.RPD),
		status,
		statusCode,
		depSuffix,
	)
	plainLogMu.Unlock()
}

// HandleKeypresses processes interactive user keypresses from os.Stdin in cbreak mode.
func HandleKeypresses(state *stats.GatewayState, view *ViewState, cancel context.CancelFunc, triggerRender chan struct{}) {
	HandleKeypressesFromReader(os.Stdin, state, view, cancel, triggerRender, func() int {
		_, h := terminal.GetTerminalSize()
		return ActiveModelsPageSize(h)
	})
}

// HandleKeypressesFromReader processes interactive keypresses and ANSI arrow escape sequences from r.
func HandleKeypressesFromReader(r io.Reader, state *stats.GatewayState, view *ViewState, cancel context.CancelFunc, triggerRender chan struct{}, pageSizeFn func() int) {
	defer terminal.RecoverWithTerminalRestore("keypress handler", func() {
		cancel()
	})
	if pageSizeFn == nil {
		pageSizeFn = func() int { return 2 }
	}
	if view == nil {
		view = NewViewState("tokens")
	}

	scrollBy := func(delta int) {
		view.ScrollBy(delta, state.ModelCount(), pageSizeFn())
	}

	notifyRender := func() {
		if triggerRender == nil {
			return
		}
		select {
		case triggerRender <- struct{}{}:
		default:
		}
	}

	buf := make([]byte, 32)
	for {
		n, err := r.Read(buf)
		if n > len(buf) {
			n = len(buf)
		}
		if n > 0 {
			data := buf[:n]
			for len(data) > 0 {
				b := data[0]
				if b == 27 { // Escape or ANSI escape sequence.
					if len(data) >= 2 && data[1] == '[' {
						// CSI sequence: scan until final byte (0x40..0x7E) so no trailing bytes leak as literal keys.
						end := 2
						for end < len(data) && (data[end] < 0x40 || data[end] > 0x7E) {
							end++
						}
						if end < len(data) {
							if end == 2 {
								switch data[2] {
								case 'A': // Up arrow (\x1b[A).
									scrollBy(-1)
								case 'B': // Down arrow (\x1b[B).
									scrollBy(1)
								}
							}
							data = data[end+1:]
						} else {
							data = nil
						}
						notifyRender()
						continue
					}
					if len(data) >= 3 && data[1] == 'O' {
						// SS3 application cursor mode (\x1bOA / \x1bOB).
						switch data[2] {
						case 'A':
							scrollBy(-1)
						case 'B':
							scrollBy(1)
						}
						data = data[3:]
						notifyRender()
						continue
					}
					// Bare Escape closes open overlays.
					view.CloseModal()
					data = data[1:]
					notifyRender()
					continue
				}

				data = data[1:]
				switch b {
				case 'q', 'Q', 3: // Ctrl+C.
					cancel()
					return
				case '1':
					view.SetTrack(TrackAIStudio)
				case '2':
					view.SetTrack(TrackAntigravity)
				case 9: // Tab: toggle between Track 1 (AI Studio API) and Track 2 (Antigravity).
					view.ToggleTrack(state.HasProxyActivity(), state.HasAntigravityActivity())
				case 12: // Ctrl+L: force immediate screen redraw.
					// Handled by notifyRender() below.
				case ' ':
					view.TogglePause()
				case 'j', 'J':
					scrollBy(1)
				case 'k', 'K':
					scrollBy(-1)
				case 'h', 'H', '?':
					view.ToggleHelp()
				case 'l', 'L':
					view.ToggleQuotas()
				case 'c', 'C':
					state.Reset()
					view.ResetScroll()
				case 's', 'S':
					view.ToggleSort()
				case 'p', 'P':
					state.CycleProfile(config.GetSortedProfileNames())
				}
				notifyRender()
			}
		}
		if err != nil {
			return
		}
	}
}

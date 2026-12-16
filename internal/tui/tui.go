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

// RenderSparkline generates a 10-bucket Unicode sparkline depicting 5-minute activity trends.
func RenderSparkline(samples []stats.RequestSample, totalBuckets int) string {
	if totalBuckets <= 0 {
		return ""
	}
	runes := []rune{' ', ' ', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	buckets := make([]int, totalBuckets)
	now := time.Now()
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
func RenderEmptyState(state *stats.GatewayState, port int) string {
	state.RLock()
	pName := terminal.SanitizeTerminalString(state.CurrentProfile)
	targetHost := formatTargetHost(state.TargetHost)
	hasDeprecated := state.HasDeprecatedModels
	var depModels []string
	if len(state.DeprecatedModels) > 0 {
		depModels = append([]string(nil), state.DeprecatedModels...)
	}
	sourcesLabel := formatSourcesLabel(state.Sources)
	state.RUnlock()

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
	writeLine(&b, MakeBoxRow("[l]      View Google Gemini Quota Portals & Limit discovery links"))
	writeLine(&b, MakeBoxRow("[Ctrl+L] Force immediate screen redraw"))
	writeLine(&b, MakeBoxRow("[q]      Clean shutdown"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("Press [Esc] or [h/?] to close this help screen."))
	writeLine(&b, MakeBoxBottom())
	return b.String()
}

// RenderQuotaOverlay displays direct navigation links to Google AI Studio and Google Cloud Quota portals.
func RenderQuotaOverlay() string {
	var b strings.Builder
	writeLine(&b, MakeBoxTop("GOOGLE GEMINI QUOTA PORTALS & LIMITS"))
	writeLine(&b, MakeBoxRow("Google does not expose real-time rate limits via Developer API keys."))
	writeLine(&b, MakeBoxRow("Find your exact allocated tier, limits, and request increases at:"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("1. Google AI Studio (API Keys & Tier / Billing Setup):"))
	writeLine(&b, MakeBoxRow("   "+config.URLAIStudioPortal))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("2. Google Cloud Console (Request Quota Increase):"))
	writeLine(&b, MakeBoxRow("   "+config.URLCloudQuotas))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("3. Official Gemini API Pricing & Rate Limits Overview:"))
	writeLine(&b, MakeBoxRow("   "+config.URLGeminiPricing))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("TIER SUMMARY:"))
	writeLine(&b, MakeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD (Standard free tier), May train"))
	writeLine(&b, MakeBoxRow("• Paid: 1000 RPM / 4M TPM / Inf RPD (Pay-as-you-go), Data is private"))
	writeLine(&b, MakeBoxRow("• Custom: Configurable via ~/.gemtop.json or GCP Quota Increase requests"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("Press [Esc] or [l] to close this quota screen."))
	writeLine(&b, MakeBoxBottom())
	return b.String()
}

// modelOrder pairs a model statistics record with its sorting score.
type modelOrder struct {
	m     *stats.ModelStats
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

// RenderAggregateTotalsSection formats the aggregate metrics and context caching efficiency box.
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
		cachingHitRate = int(float64(totCachedTokens) / float64(totPromptTokens) * 100)
		if cachingHitRate < 0 {
			cachingHitRate = 0
		} else if cachingHitRate > 100 {
			cachingHitRate = 100
		}
	}

	writeLine(buf, MakeBoxTop("[Σ] AGGREGATE TOTALS (All Models)"))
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

// RenderTopModelsSection formats the active models metrics ranking within the current scroll viewport.
func RenderTopModelsSection(buf *strings.Builder, ordered []modelOrder, pName string, topLimit, h int, scrollOffset ...int) {
	rawOffset := 0
	if len(scrollOffset) > 0 {
		rawOffset = scrollOffset[0]
	}
	offset := ClampScrollOffset(rawOffset, len(ordered), topLimit)
	end := offset + topLimit
	if end > len(ordered) {
		end = len(ordered)
	}

	leftHeader := fmt.Sprintf(" TOP %d ACTIVE MODELS (Active Today)", topLimit)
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

		seenAgo := time.Since(m.LastSeen)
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

	if len(ordered) > topLimit {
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

// RenderGatewayHealthSection formats the gateway status breakdown and diagnostics footer.
func RenderGatewayHealthSection(buf *strings.Builder, state *stats.GatewayState, h int) {
	cleanErr := terminal.SanitizeTerminalString(state.LastClientError)

	if h < 28 {
		lastIssueStr := "None"
		if cleanErr != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm ago", int(ago.Minutes()))
			}
			lastIssueStr = fmt.Sprintf("%s (%s)", cleanErr, agoStr)
		}
		var healthLine string
		if state.HasDeprecatedModels {
			depSummary := formatDeprecatedModelsSummary(state.DeprecatedModels)
			if cleanErr == "" {
				healthLine = fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ ⚠️ Deprecated: %s",
					state.Total2xx, state.Total4xx, state.Total429, state.Total5xx, depSummary)
			} else {
				healthLine = fmt.Sprintf(" Health: %dx 2xx│%dx 4xx│%dx 429│%dx 5xx │ ⚠️ Deprec: %s │ %s",
					state.Total2xx, state.Total4xx, state.Total429, state.Total5xx, depSummary, lastIssueStr)
			}
		} else {
			healthLine = fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ Last Issue: %s",
				state.Total2xx, state.Total4xx, state.Total429, state.Total5xx, lastIssueStr)
		}
		writeLine(buf, TruncateVisible(healthLine, 76))
		buf.WriteString(" [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	} else {
		writeLine(buf, " ───────────────────────────────────────────────────────────────────────────")
		writeLine(buf, " GATEWAY HEALTH & DIAGNOSTICS")
		writeLine(buf, TruncateVisible(fmt.Sprintf(" Status Breakdown: %dx 2xx OK │ %dx 4xx Client Error │ %dx 429 Throttle │ %dx 5xx",
			state.Total2xx, state.Total4xx, state.Total429, state.Total5xx), 76))

		if cleanErr != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm %ds ago", int(ago.Minutes()), int(ago.Seconds())%60)
			}
			writeLine(buf, TruncateVisible(fmt.Sprintf(" Last Issue:       %s · %s", cleanErr, agoStr), 76))
		} else {
			writeLine(buf, " Last Issue:       None (100% nominal)")
		}

		if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
			writeLine(buf, TruncateVisible(" Quota Portal:     "+config.URLCloudQuotas, 76))
		}

		if state.HasDeprecatedModels {
			depSummary := formatDeprecatedModelsSummary(state.DeprecatedModels)
			writeLine(buf, TruncateVisible(" Model Warning:    ⚠️ Deprecated/legacy models: "+depSummary, 76))
		}
		buf.WriteString("\n [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	}
}

// RenderActiveDashboard formats the main operational telemetry dashboard.
func RenderActiveDashboard(state *stats.GatewayState, port int, termHeight ...int) string {
	state.RLock()
	defer state.RUnlock()

	h := 24
	if len(termHeight) > 0 && termHeight[0] > 0 {
		h = termHeight[0]
	}

	var buf strings.Builder
	pName := terminal.SanitizeTerminalString(state.CurrentProfile)
	activeModelsCount := len(state.Models)
	uptime := time.Since(state.StartTime)
	uptimeStr := fmt.Sprintf("%02dh %02dm", int(uptime.Hours()), int(uptime.Minutes())%60)

	statusLabel := ansi("\033[32m") + "● NOMINAL" + ansi("\033[0m")
	if state.IsPaused {
		statusLabel = ansi("\033[33m") + "⏸ PAUSED" + ansi("\033[0m")
	} else if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
		statusLabel = ansi("\033[1;31m") + "🛑 THROTTLED" + ansi("\033[0m")
	}

	RenderDashboardHeader(&buf, pName, activeModelsCount, uptimeStr, statusLabel, port, state.TargetHost, state.Sources...)

	totRPM, totTPM, totTodayReqs, totTodayTokens := 0, 0, 0, 0
	totPromptTokens, totOutputTokens, totCachedTokens := 0, 0, 0
	var all5mSamples []stats.RequestSample
	var ordered []modelOrder

	for _, m := range state.Models {
		totRPM += m.RPM
		totTPM += m.TPM
		totTodayReqs += m.RPD
		totTodayTokens += m.TotalTokens
		totPromptTokens += m.PromptTokens
		totOutputTokens += m.OutputTokens
		totCachedTokens += m.CachedTokens
		all5mSamples = append(all5mSamples, m.History5m...)

		score := m.TotalTokens
		if state.SortBy == "requests" {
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

	aggChurn := 0.0
	if len(state.Models) > 0 {
		churnSum := 0.0
		for _, m := range state.Models {
			churnSum += m.ChurnPercent
		}
		aggChurn = churnSum / float64(len(state.Models))
	}
	churnStr := fmt.Sprintf("▲ +%.0f%%", aggChurn)
	if aggChurn < 0 {
		churnStr = fmt.Sprintf("▼ %.0f%%", aggChurn)
	} else if aggChurn == 0 {
		churnStr = "▬  0%"
	}

	spark := RenderSparkline(all5mSamples, 10)
	RenderAggregateTotalsSection(&buf, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens, churnStr, spark)

	topLimit := ActiveModelsPageSize(h)

	RenderTopModelsSection(&buf, ordered, pName, topLimit, h, state.ScrollOffset)
	RenderGatewayHealthSection(&buf, state, h)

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
	normModel := config.NormalizeModelID(modelName)
	state.RLock()
	profName := state.CurrentProfile
	rpm := 0
	tpm := 0
	rpd := 0
	if m := state.Models[normModel]; m != nil {
		rpm = m.RPM
		tpm = m.TPM
		rpd = m.RPD
	} else if m := state.Models[modelName]; m != nil {
		rpm = m.RPM
		tpm = m.TPM
		rpd = m.RPD
	}
	state.RUnlock()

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
func HandleKeypresses(state *stats.GatewayState, cancel context.CancelFunc, triggerRender chan struct{}) {
	HandleKeypressesFromReader(os.Stdin, state, cancel, triggerRender, func() int {
		_, h := terminal.GetTerminalSize()
		return ActiveModelsPageSize(h)
	})
}

// HandleKeypressesFromReader processes interactive keypresses and ANSI arrow escape sequences from r.
func HandleKeypressesFromReader(r io.Reader, state *stats.GatewayState, cancel context.CancelFunc, triggerRender chan struct{}, pageSizeFn func() int) {
	defer terminal.RecoverWithTerminalRestore("keypress handler", func() {
		cancel()
	})
	if pageSizeFn == nil {
		pageSizeFn = func() int { return 2 }
	}

	scrollBy := func(delta int) {
		pageSize := pageSizeFn()
		state.Lock()
		if !state.ShowHelp && !state.ShowQuotas {
			cur := ClampScrollOffset(state.ScrollOffset, len(state.Models), pageSize)
			state.ScrollOffset = ClampScrollOffset(cur+delta, len(state.Models), pageSize)
		}
		state.Unlock()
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
					state.Lock()
					state.ShowHelp = false
					state.ShowQuotas = false
					state.Unlock()
					data = data[1:]
					notifyRender()
					continue
				}

				data = data[1:]
				switch b {
				case 'q', 'Q', 3: // Ctrl+C.
					cancel()
					return
				case 12: // Ctrl+L: force immediate screen redraw.
					// Handled by notifyRender() below.
				case ' ':
					state.Lock()
					state.IsPaused = !state.IsPaused
					state.Unlock()
				case 'j', 'J':
					scrollBy(1)
				case 'k', 'K':
					scrollBy(-1)
				case 'h', 'H', '?':
					state.Lock()
					state.ShowHelp = !state.ShowHelp
					state.ShowQuotas = false
					state.Unlock()
				case 'l', 'L':
					state.Lock()
					state.ShowQuotas = !state.ShowQuotas
					state.ShowHelp = false
					state.Unlock()
				case 'c', 'C':
					state.Reset()
				case 's', 'S':
					state.Lock()
					if state.SortBy == "tokens" {
						state.SortBy = "requests"
					} else {
						state.SortBy = "tokens"
					}
					state.ScrollOffset = 0
					state.Unlock()
				case 'p', 'P':
					state.Lock()
					pKeys := config.GetSortedProfileNames()
					if len(pKeys) > 0 {
						idx := 0
						for idxCur, k := range pKeys {
							if k == state.CurrentProfile {
								idx = (idxCur + 1) % len(pKeys)
								break
							}
						}
						state.CurrentProfile = pKeys[idx]
					}
					state.Unlock()
				}
				notifyRender()
			}
		}
		if err != nil {
			return
		}
	}
}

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
		return "[" + strings.Repeat("█", fill) + strings.Repeat("─", width-fill) + "]"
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
	return "[" + strings.Repeat("█", fill) + strings.Repeat("─", width-fill) + "]"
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
			sb.WriteRune('·')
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
	writeLine(&b, MakeBoxRow("AGY: Antigravity 5h/wk   (Optional antigravity_week_start in ~/.gemtop.json)"))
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
	writeLine(&b, MakeBoxRow("[v]      Cycle view density (Auto ➔ Compact ➔ Detailed)"))
	writeLine(&b, MakeBoxRow("[↑/↓]    Scroll focused model table (or [j]/[k])"))
	writeLine(&b, MakeBoxRow("[Tab]    Switch scroll focus between AI Studio & Antigravity tables"))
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
	writeLine(&b, MakeBoxRow("AI STUDIO API (Per-Project RPM/TPM/RPD; NO weekly quota):"))
	writeLine(&b, MakeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD  |  Paid: 1000 RPM / 4M TPM / Inf"))
	writeLine(&b, MakeBoxRow("• Resets 00:00 Pacific (Paid also has rolling 10-min spend limit)"))
	writeLine(&b, MakeBoxRow("• AI Studio Keys:  "+config.URLAIStudioPortal))
	writeLine(&b, MakeBoxRow("• Cloud Quotas:    "+config.URLCloudQuotas))
	writeLine(&b, MakeBoxRow("• Pricing/Limits:  "+config.URLGeminiPricing))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("ANTIGRAVITY (Separate Account Quota; NO AI Studio RPM/TPM):"))
	writeLine(&b, MakeBoxRow("• Personal Pro/Ultra: 5-hour rolling refill + weekly usage ceiling"))
	writeLine(&b, MakeBoxRow("• Personal Free/Plus: weekly refresh  |  Workspace: Team / PAYG credits"))
	writeLine(&b, MakeBoxRow("• Official remaining %: /usage (CLI) or Settings > Models & Usage (App)"))
	writeLine(&b, MakeBoxRow("• Weekly anchor: set \"antigravity_week_start\" in ~/.gemtop.json"))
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

// layoutTier represents the resolved visual verbosity tier for a single render frame.
type layoutTier int

const (
	tierCompact layoutTier = iota
	tierStandard
	tierDetailed
)

// layoutBudget holds the dynamically computed row allocation for a single-screen frame.
type layoutBudget struct {
	tier          layoutTier
	proxyRows     int
	agyRows       int
	proxyLineCost int
	expandHealth  bool
}

func resolveLayoutTier(h int, density DensityMode) layoutTier {
	switch density {
	case DensityCompact:
		return tierCompact
	case DensityDetailed:
		if h < 22 {
			return tierCompact
		}
		return tierDetailed
	default:
		if h >= 34 {
			return tierDetailed
		}
		if h >= 25 {
			return tierStandard
		}
		return tierCompact
	}
}

// computeLayoutBudget dynamically allocates vertical terminal lines across AI Studio API
// and Antigravity sections without hardcoding a fixed Top-N limit.
func computeLayoutBudget(h int, density DensityMode, proxyCount, agyCount int, hasHealthAlert bool) layoutBudget {
	if h <= 0 {
		h = 24
	}
	tier := resolveLayoutTier(h, density)

	calc := func(t layoutTier) (layoutBudget, int) {
		b := layoutBudget{
			tier:          t,
			proxyLineCost: 1,
		}
		if t == tierDetailed {
			b.proxyLineCost = 2
			b.expandHealth = hasHealthAlert
		}

		// Fixed chrome:
		// 2 (header + divider) + 1 (section divider) + 1 (health divider) + healthLines + 1 (footer)
		healthLines := 1
		if b.expandHealth {
			healthLines = 2
		}
		fixed := 2 + 1 + 1 + healthLines + 1

		// AI Studio section fixed lines
		if proxyCount == 0 {
			fixed += 1 // 1-line idle banner
		} else {
			fixed += 2 // section header + table header
			if t >= tierStandard {
				fixed += 1 // 5m trend / token split subline
			}
		}

		// Antigravity section fixed lines
		if agyCount == 0 {
			fixed += 1 // 1-line idle banner
		} else {
			fixed += 2 // section header + table header
			if t >= tierStandard {
				fixed += 1 // 5m trend / official % subline
			}
		}

		rem := h - fixed
		return b, rem
	}

	b, rem := calc(tier)
	// Downgrade verbosity gracefully if the terminal is too short to show models.
	minNeeded := 0
	if proxyCount > 0 {
		minNeeded += b.proxyLineCost
	}
	if agyCount > 0 {
		minNeeded += 1
	}
	for rem < minNeeded && tier > tierCompact {
		tier--
		b, rem = calc(tier)
		minNeeded = 0
		if proxyCount > 0 {
			minNeeded += b.proxyLineCost
		}
		if agyCount > 0 {
			minNeeded += 1
		}
	}
	if rem < 0 {
		rem = 0
	}

	switch {
	case proxyCount > 0 && agyCount == 0:
		b.proxyRows = min(proxyCount, max(1, rem/b.proxyLineCost))
	case proxyCount == 0 && agyCount > 0:
		b.agyRows = min(agyCount, max(1, rem))
	case proxyCount > 0 && agyCount > 0:
		proxyNeed := proxyCount * b.proxyLineCost
		agyNeed := agyCount
		if proxyNeed+agyNeed <= rem {
			b.proxyRows = proxyCount
			b.agyRows = agyCount
		} else {
			// Proportional split with a minimum guarantee of up to 2 models per active section.
			proxyShareLines := int(math.Round(float64(rem) * float64(proxyNeed) / float64(proxyNeed+agyNeed)))
			minProxyLines := min(proxyCount, 2) * b.proxyLineCost
			minAgyLines := min(agyCount, 2)
			if rem >= minProxyLines+minAgyLines {
				if proxyShareLines < minProxyLines {
					proxyShareLines = minProxyLines
				}
				if rem-proxyShareLines < minAgyLines {
					proxyShareLines = rem - minAgyLines
				}
			}
			b.proxyRows = min(proxyCount, max(1, proxyShareLines/b.proxyLineCost))
			usedProxyLines := b.proxyRows * b.proxyLineCost
			b.agyRows = min(agyCount, max(1, rem-usedProxyLines))

			// Give any leftover slack lines to the section that still has unshown models.
			leftover := rem - (b.proxyRows*b.proxyLineCost + b.agyRows)
			for leftover >= b.proxyLineCost && b.proxyRows < proxyCount {
				b.proxyRows++
				leftover -= b.proxyLineCost
			}
			for leftover >= 1 && b.agyRows < agyCount {
				b.agyRows++
				leftover--
			}
		}
	}

	return b
}

// ActiveModelsPageSize returns the default per-section model viewport size for terminal height h.
func ActiveModelsPageSize(h int) int {
	b := computeLayoutBudget(h, DensityAuto, 20, 0, false)
	if b.proxyRows < 1 {
		return 1
	}
	return b.proxyRows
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

const sectionDivider = " ───────────────────────────────────────────────────────────────────────────"

func formatModelCell(rawName string, width int) string {
	clean := terminal.SanitizeTerminalString(rawName)
	if config.IsModelDeprecated(rawName) {
		suffix := " " + ansi("\033[1;33m") + "[DEP]" + ansi("\033[0m")
		maxName := width - 6 // " [DEP]" is 6 visible chars
		if maxName < 4 {
			maxName = 4
		}
		if VisibleWidth(clean) > maxName {
			clean = TruncateVisible(clean, maxName-1) + "…"
		}
		return PadRight(clean+suffix, width)
	}
	if VisibleWidth(clean) > width {
		clean = TruncateVisible(clean, width-1) + "…"
	}
	return PadRight(clean, width)
}

func formatScrollIndicator(offset, end, total int) string {
	if total <= end-offset {
		return ""
	}
	nav := "↑/↓"
	if offset == 0 {
		nav = "↓"
	} else if end >= total {
		nav = "↑"
	}
	return fmt.Sprintf("[%d-%d/%d %s]", offset+1, end, total, nav)
}

func formatAgeShort(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d.Hours() >= 24 {
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	if d.Hours() >= 1 {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	if d.Minutes() >= 1 {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

func renderCompactHeader(buf *strings.Builder, pName, uptimeStr, statusLabel string, port int, targetHost string, density DensityMode) {
	host := formatTargetHost(targetHost)
	endpoint := fmt.Sprintf("localhost:%d", port)
	if host != defaultTargetHost {
		endpoint = fmt.Sprintf(":%d ➔ %s", port, host)
	}
	left := fmt.Sprintf(" gemtop v%s │ %s │ [%s]", config.AppVersion, endpoint, pName)
	if density != DensityAuto {
		left += fmt.Sprintf(" │ %s", density.String())
	}
	right := fmt.Sprintf("%s │ Up %s", statusLabel, uptimeStr)
	writeLine(buf, FormatRowSplit(left, right, 76))
	writeLine(buf, sectionDivider)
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

var pacificLoc = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PST", -8*3600)
	}
	return loc
}()

func nextPacificMidnight(now time.Time) time.Time {
	nowPT := now.In(pacificLoc)
	return time.Date(nowPT.Year(), nowPT.Month(), nowPT.Day()+1, 0, 0, 0, 0, pacificLoc).UTC()
}

// renderAIStudioSection renders the AI Studio API quota track on the unified single screen.
func renderAIStudioSection(buf *strings.Builder, ordered []modelOrder, pName string, port int, budget layoutBudget, scrollOffset int, focused bool, showFocusMarker bool, now time.Time) {
	if len(ordered) == 0 {
		writeLine(buf, TruncateVisible(fmt.Sprintf(" AI STUDIO API · no current activity (proxy http://localhost:%d · [%s])", port, pName), 76))
		return
	}

	totRPM, totTPM, totRPD := 0, 0, 0
	totPrompt, totOutput, totCached := 0, 0, 0
	peakRPM, peakTPM := 0, 0
	var samples []stats.RequestSample
	for _, o := range ordered {
		m := o.m
		totRPM += m.RPM
		totTPM += m.TPM
		totRPD += m.RPD
		if m.PeakRPM > peakRPM {
			peakRPM = m.PeakRPM
		}
		if m.PeakTPM > peakTPM {
			peakTPM = m.PeakTPM
		}
		totPrompt += m.PromptTokens
		totOutput += m.OutputTokens
		totCached += m.CachedTokens
		samples = append(samples, m.History5m...)
	}
	cachePct := 0
	if totPrompt > 0 && totCached > 0 {
		cachePct = min(100, max(0, int(float64(totCached)/float64(totPrompt)*100)))
	}

	offset := ClampScrollOffset(scrollOffset, len(ordered), budget.proxyRows)
	end := min(len(ordered), offset+budget.proxyRows)
	scrollTag := formatScrollIndicator(offset, end, len(ordered))

	prefix := " "
	if showFocusMarker && focused {
		prefix = "▸"
	}
	ptReset := formatResetCountdown(nextPacificMidnight(now), now)
	leftHead := fmt.Sprintf("%sAI STUDIO API (RPD resets %s)", prefix, ptReset)
	rightHead := fmt.Sprintf("%d RPM · %s TPM · %s RPD · %d%% cache", totRPM, FormatCount(totTPM), FormatCount(totRPD), cachePct)
	if budget.tier == tierCompact {
		leftHead = fmt.Sprintf("%sAI STUDIO API (PT %s)", prefix, strings.ReplaceAll(ptReset, " ", ""))
		if scrollTag != "" {
			rightHead = fmt.Sprintf("%d RPM · %s TPM · %s", totRPM, FormatCount(totTPM), scrollTag)
		}
	}
	writeLine(buf, FormatRowSplit(leftHead, rightHead, 76))

	if budget.tier >= tierStandard {
		spark := RenderSparklineAt(samples, 10, now)
		subLeft := fmt.Sprintf(" Activity %s (5m) │ Peak: %d RPM / %s TPM", spark, peakRPM, FormatCount(peakTPM))
		subRight := scrollTag
		if subRight == "" {
			if len(ordered) == 1 {
				subRight = "1 model"
			} else {
				subRight = fmt.Sprintf("%d models", len(ordered))
			}
		}
		writeLine(buf, FormatRowSplit(subLeft, subRight, 76))
	}

	writeLine(buf, " MODEL                    RPM            TPM            RPD         STATUS")

	for i := offset; i < end; i++ {
		m := ordered[i].m
		lim := config.GetLimitsForModel(pName, m.Name)

		rpmPct := 0
		if lim.RPM > 0 {
			rpmPct = int(float64(m.RPM) / float64(lim.RPM) * 100)
		}
		tpmPct := 0
		if lim.TPM > 0 {
			tpmPct = int(float64(m.TPM) / float64(lim.TPM) * 100)
		}
		rpdPct := 0
		if lim.RPD > 0 {
			rpdPct = int(float64(m.RPD) / float64(lim.RPD) * 100)
		}
		worstPct := max(rpmPct, max(tpmPct, rpdPct))

		modelCell := formatModelCell(m.Name, 24)
		rpmStr := PadRight(fmt.Sprintf("%d/%d", m.RPM, lim.RPM), 9) + " " + PadLeft(fmt.Sprintf("%d%%", rpmPct), 3)
		tpmStr := PadRight(fmt.Sprintf("%s/%s", FormatCount(m.TPM), FormatCount(lim.TPM)), 9) + " " + PadLeft(fmt.Sprintf("%d%%", tpmPct), 3)
		rpdStr := PadRight(fmt.Sprintf("%s/%s", FormatCount(m.RPD), FormatRPD(lim.RPD)), 11)
		badge := RenderStatusBadge(worstPct)

		row := fmt.Sprintf(" %s %s  %s  %s %s", modelCell, rpmStr, tpmStr, rpdStr, badge)
		writeLine(buf, TruncateVisible(row, 76))

		if budget.proxyLineCost >= 2 {
			// Show the bottleneck meter bar (highest % of RPM / TPM / RPD).
			bLabel, bCur, bLim, bPct := "RPM", m.RPM, lim.RPM, rpmPct
			if tpmPct >= bPct && lim.TPM > 0 {
				bLabel, bCur, bLim, bPct = "TPM", m.TPM, lim.TPM, tpmPct
			}
			if rpdPct >= bPct && lim.RPD > 0 {
				bLabel, bCur, bLim, bPct = "RPD", m.RPD, lim.RPD, rpdPct
			}
			rpmLeft := max(0, lim.RPM-m.RPM)
			barLine := fmt.Sprintf("   ↳ %s %s %3d%%  │  RPM left: %d  │  In: %s Out: %s",
				bLabel, RenderBar(bCur, bLim, 16), bPct, rpmLeft, FormatCount(m.PromptTokens), FormatCount(m.OutputTokens))
			writeLine(buf, TruncateVisible(barLine, 76))
		}
	}
}

func formatResetCountdown(nextReset, now time.Time) string {
	d := nextReset.Sub(now)
	if d < 0 {
		d = 0
	}
	days := int(d / (24 * time.Hour))
	hours := int((d % (24 * time.Hour)) / time.Hour)
	if days > 0 {
		return fmt.Sprintf("%dd %dh", days, hours)
	}
	mins := int((d % time.Hour) / time.Minute)
	return fmt.Sprintf("%dh %dm", hours, mins)
}

// renderAntigravitySection renders the observed Antigravity 5h/7d usage track on the unified single screen.
func renderAntigravitySection(buf *strings.Builder, snap stats.DashboardSnapshot, ordered []modelOrder, budget layoutBudget, scrollOffset int, focused bool, showFocusMarker bool, now time.Time) {
	if len(ordered) == 0 {
		writeLine(buf, " ANTIGRAVITY · no current activity (passive local transcript watcher)")
		return
	}

	turns5h, tok5h, prompt5h, cached5h := 0, 0, 0, 0
	turns7d, tok7d, prompt7d, cached7d := 0, 0, 0, 0
	for _, o := range ordered {
		m := o.m
		turns5h += m.Window5hTurns
		tok5h += m.Window5hTokens
		prompt5h += m.Window5hPrompt
		cached5h += m.Window5hCached
		turns7d += m.Window7dTurns
		tok7d += m.Window7dTokens
		prompt7d += m.Window7dPrompt
		cached7d += m.Window7dCached
	}
	dispPrompt, dispCached := prompt5h, cached5h
	if dispPrompt == 0 {
		dispPrompt, dispCached = prompt7d, cached7d
	}
	cachePct := 0
	if dispPrompt > 0 && dispCached > 0 {
		cachePct = min(100, max(0, int(float64(dispCached)/float64(dispPrompt)*100)))
	}

	offset := ClampScrollOffset(scrollOffset, len(ordered), budget.agyRows)
	end := min(len(ordered), offset+budget.agyRows)
	scrollTag := formatScrollIndicator(offset, end, len(ordered))

	prefix := " "
	if showFocusMarker && focused {
		prefix = "▸"
	}
	weekLabel := "7d"
	if snap.AntigravityAnchored {
		weekLabel = "wk"
	}
	leftHead := prefix + "ANTIGRAVITY (Separate Quota)"
	rightHead := fmt.Sprintf("5h: %dt %s │ %s: %dt %s │ %d%% cache", turns5h, FormatCount(tok5h), weekLabel, turns7d, FormatCount(tok7d), cachePct)
	if scrollTag != "" && budget.tier == tierCompact {
		rightHead = fmt.Sprintf("5h:%s %s:%s %s", FormatCount(tok5h), weekLabel, FormatCount(tok7d), scrollTag)
	}
	writeLine(buf, FormatRowSplit(leftHead, rightHead, 76))

	if budget.tier >= tierStandard {
		sharePct := 0
		if tok7d > 0 && tok5h > 0 {
			sharePct = min(100, max(0, int(float64(tok5h)/float64(tok7d)*100)))
		}
		bar := RenderBar(tok5h, max(1, tok7d), 10)
		var parts []string
		parts = append(parts, fmt.Sprintf(" 5h/wk %s %3d%%", bar, sharePct))
		if !snap.Antigravity5hRolloff.IsZero() && snap.Antigravity5hRolloff.After(now) {
			parts = append(parts, "5h rolloff "+formatResetCountdown(snap.Antigravity5hRolloff, now))
		}
		if snap.AntigravityAnchored && !snap.AntigravityNextReset.IsZero() {
			parts = append(parts, "Wk resets "+formatResetCountdown(snap.AntigravityNextReset, now))
		} else {
			parts = append(parts, "7d rolling (/usage)")
		}
		subLeft := strings.Join(parts, " │ ")
		subRight := scrollTag
		writeLine(buf, FormatRowSplit(subLeft, subRight, 76))
	}

	writeLine(buf, " MODEL                    5h TURNS   5h TOK   7d TURNS   7d TOK  CACHE")

	for i := offset; i < end; i++ {
		m := ordered[i].m
		mCache := 0
		if m.Window5hPrompt > 0 && m.Window5hCached > 0 {
			mCache = min(100, int(float64(m.Window5hCached)/float64(m.Window5hPrompt)*100))
		} else if m.Window7dPrompt > 0 && m.Window7dCached > 0 {
			mCache = min(100, int(float64(m.Window7dCached)/float64(m.Window7dPrompt)*100))
		}

		modelCell := formatModelCell(m.Name, 24)
		row := fmt.Sprintf(" %s %8d  %7s   %8d  %7s   %3d%%",
			modelCell,
			m.Window5hTurns,
			FormatCount(m.Window5hTokens),
			m.Window7dTurns,
			FormatCount(m.Window7dTokens),
			mCache,
		)
		writeLine(buf, TruncateVisible(row, 76))
	}
}

// renderHealthAndFooter renders the exception-driven health strip and 1-line keybinding footer.
func renderHealthAndFooter(buf *strings.Builder, snap stats.DashboardSnapshot, expandHealth bool, now time.Time) {
	writeLine(buf, sectionDivider)
	cleanErr := terminal.SanitizeTerminalString(snap.LastClientError)

	lastIssueStr := "None"
	if cleanErr != "" {
		lastIssueStr = fmt.Sprintf("%s (%s ago)", cleanErr, formatAgeShort(now.Sub(snap.LastClientTime)))
	}

	if expandHealth {
		writeLine(buf, TruncateVisible(fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ %d 5xx",
			snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx), 76))
		if snap.Total429 > 0 && !snap.Last429Time.IsZero() && now.Sub(snap.Last429Time) < 5*time.Minute {
			writeLine(buf, TruncateVisible(" 🛑 429 Quotas: "+config.URLCloudQuotas, 76))
		} else if snap.HasDeprecatedModels {
			writeLine(buf, TruncateVisible(" ! Deprecated models: "+formatDeprecatedModelsSummary(snap.DeprecatedModels), 76))
		} else {
			writeLine(buf, TruncateVisible(" ! Last Error: "+lastIssueStr, 76))
		}
	} else {
		var healthLine string
		if snap.HasDeprecatedModels {
			depSummary := formatDeprecatedModelsSummary(snap.DeprecatedModels)
			if cleanErr == "" {
				healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ %d 5xx │ ⚠️ Deprecated: %s",
					snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, depSummary)
			} else {
				healthLine = fmt.Sprintf(" Health: %d 2xx│%d 4xx│%d 429│%d 5xx │ ⚠️ Deprec: %s │ %s",
					snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, depSummary, lastIssueStr)
			}
		} else {
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ %d 5xx │ Last: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, snap.Total5xx, lastIssueStr)
		}
		writeLine(buf, TruncateVisible(healthLine, 76))
	}

	buf.WriteString(" [q] Quit [Space] Pause [p] Profile [s] Sort [v] View [l] Quotas [h] Help")
}

// RenderActiveDashboard formats the unified single-screen dashboard displaying both
// AI Studio API limits and Antigravity 5h/7d usage independently, adapting visible model
// counts and verbosity dynamically to termHeight.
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

	proxyOrdered := sortModelViews(proxyModels, view.SortBy)
	agyOrdered := sortAntigravityViews(agyModels, view.SortBy)

	hasHealthAlert := throttled || snap.HasDeprecatedModels || strings.TrimSpace(snap.LastClientError) != ""
	budget := computeLayoutBudget(h, view.Density, len(proxyOrdered), len(agyOrdered), hasHealthAlert)

	proxyOverflows := len(proxyOrdered) > budget.proxyRows
	agyOverflows := len(agyOrdered) > budget.agyRows
	showFocusMarker := proxyOverflows && agyOverflows

	renderCompactHeader(&buf, pName, uptimeStr, statusLabel, port, snap.TargetHost, view.Density)
	renderAIStudioSection(&buf, proxyOrdered, pName, port, budget, view.AIStudioScroll, view.FocusSection == SectionAIStudio, showFocusMarker, now)
	writeLine(&buf, sectionDivider)
	renderAntigravitySection(&buf, snap, agyOrdered, budget, view.AntigravityScroll, view.FocusSection == SectionAntigravity, showFocusMarker, now)
	renderHealthAndFooter(&buf, snap, budget.expandHealth, now)

	res := buf.String()
	lines := strings.Split(res, "\n")
	if len(lines) > h {
		res = strings.Join(lines[:h], "\n")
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
				case 9: // Tab: switch keyboard scroll focus between AI Studio and Antigravity tables.
					view.ToggleScrollSection()
				case 'v', 'V': // Cycle density mode (Auto -> Compact -> Detailed).
					view.CycleDensity()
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

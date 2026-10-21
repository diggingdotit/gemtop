package main

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Section 6 & 7: ANSI Terminal Formatting & Layout

// ansi returns ANSI escape sequences unless color is disabled.
func ansi(code string) string {
	if !colorEnabled {
		return ""
	}
	return code
}

// formatCount formats large numbers into compact k/M representations.
func formatCount(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}

// formatCountExact formats numbers with standard comma thousand separators.
func formatCountExact(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	s := strconv.Itoa(n)
	var res []string
	for len(s) > 3 {
		res = append([]string{s[len(s)-3:]}, res...)
		s = s[:len(s)-3]
	}
	if len(s) > 0 {
		res = append([]string{s}, res...)
	}
	return strings.Join(res, ",")
}

// formatRPD renders daily request counts or "Inf" if unlimited.
func formatRPD(rpd int) string {
	if rpd == 0 {
		return "Inf"
	}
	return formatCountExact(rpd)
}

// renderBar draws a visual capacity progress bar.
func renderBar(current, limit, width int) string {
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

// renderStatusBadge provides WCAG 2.1 accessible double-encoded status indicators.
func renderStatusBadge(percent int) string {
	if percent >= 90 {
		return ansi("\033[1;31m") + "[CRIT]" + ansi("\033[0m")
	}
	if percent >= 80 {
		return ansi("\033[1;33m") + "[WARN]" + ansi("\033[0m")
	}
	return ansi("\033[32m") + "[OK]" + ansi("\033[0m")
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripAnsi(s string) string {
	return ansiRegex.ReplaceAllString(s, "")
}

func visibleWidth(s string) int {
	clean := stripAnsi(s)
	w := 0
	for _, r := range clean {
		if r == 0x200B || r == 0xFEFF || (r >= 0x0300 && r <= 0x036F) {
			continue
		}
		if (r >= 0x1F300 && r <= 0x1F9FF) || (r >= 0x2600 && r <= 0x26FF && r != 0x26A0 && r != 0x2600) {
			w += 2
		} else {
			w += 1
		}
	}
	return w
}

func padRight(s string, targetWidth int) string {
	vw := visibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-vw)
}

func padLeft(s string, targetWidth int) string {
	vw := visibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return strings.Repeat(" ", targetWidth-vw) + s
}

func truncateVisible(s string, maxVisible int) string {
	if visibleWidth(s) <= maxVisible {
		return s
	}
	var out strings.Builder
	currW := 0
	inEsc := false
	for _, r := range s {
		if r == 0x1b {
			inEsc = true
			out.WriteRune(r)
			continue
		}
		if inEsc {
			out.WriteRune(r)
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
			}
			continue
		}
		if currW+1 > maxVisible {
			break
		}
		out.WriteRune(r)
		currW++
	}
	return out.String()
}

// sanitizeTerminalString strips non-printable ASCII, C0/C1 control characters (including ESC / ANSI, CSI, OSC),
// Unicode bidirectional override runes, and line breaks to prevent terminal injection and visual spoofing.
func sanitizeTerminalString(s string) string {
	var b strings.Builder
	for _, r := range s {
		// Block C0 controls (0-31), DEL (127), C1 8-bit controls (128-159: CSI, OSC, etc.), and invalid UTF-8 / replacement runes
		if r < 32 || r == 127 || (r >= 0x80 && r <= 0x9F) || r == '\uFFFD' {
			b.WriteRune('?')
			continue
		}
		// Block Unicode Bidirectional Control runes (Trojan Source attacks / RTL spoofing)
		if unicode.Is(unicode.Bidi_Control, r) {
			b.WriteRune('?')
			continue
		}
		// Block line and paragraph separators
		if r == 0x2028 || r == 0x2029 {
			b.WriteRune('?')
			continue
		}
		// Only allow printable characters
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
	}
	return b.String()
}

const BoxInnerWidth = 72 // 1 ("│") + 1 (" ") + 72 + 1 (" ") + 1 ("│") = 76 columns total.

func makeBoxTop(title string) string {
	prefix := "╭─ " + title + " "
	pWidth := visibleWidth(prefix)
	dashes := 75 - pWidth // 76 - 1 ('╮')
	if dashes < 1 {
		dashes = 1
	}
	return prefix + strings.Repeat("─", dashes) + "╮"
}

func makeBoxBottom() string {
	return "╰" + strings.Repeat("─", 74) + "╯"
}

func makeBoxRow(content string) string {
	vw := visibleWidth(content)
	if vw > BoxInnerWidth {
		content = truncateVisible(content, BoxInnerWidth)
		vw = visibleWidth(content)
	}
	return "│ " + content + strings.Repeat(" ", BoxInnerWidth-vw) + " │"
}

func makeBoxRowSplit(left, right string) string {
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	space := BoxInnerWidth - leftW - rightW
	if space < 1 {
		space = 1
	}
	return "│ " + left + strings.Repeat(" ", space) + right + " │"
}

func formatRowSplit(left, right string, totalWidth int) string {
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	space := totalWidth - leftW - rightW
	if space < 1 {
		space = 1
	}
	return left + strings.Repeat(" ", space) + right
}

// formatScreen ensures every single line clears to the right (\033[K)
// and clears remaining lines to the bottom of the screen (\033[J).
func formatScreen(raw string) string {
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

// renderSparkline generates a 10-bucket Unicode sparkline depicting 5-minute activity trends.
func renderSparkline(samples []RequestSample, totalBuckets int) string {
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

// writeLine appends string s and a newline byte to the builder without heap allocations.
func writeLine(b *strings.Builder, s string) {
	b.WriteString(s)
	b.WriteByte('\n')
}

// renderEmptyState formats the initial empty state layout when no traffic has been received.
func renderEmptyState(state *GatewayState, port int) string {
	var buf strings.Builder
	pName := state.CurrentProfile
	profilesLock.RLock()
	profDesc := profiles[pName].Description
	if profDesc == "" {
		profDesc = pName
	}
	profilesLock.RUnlock()

	writeLine(&buf, makeBoxTop("gemtop ────────────────────────────────── [ "+appVersionBanner+" ]"))
	writeLine(&buf, makeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ generativelanguage.googleapis.com", port)))
	writeLine(&buf, makeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), "Status: ● READY & LISTENING"))
	writeLine(&buf, makeBoxBottom())
	buf.WriteByte('\n')

	buf.WriteString(" 👋 Ready for traffic! No requests received yet.\n\n")

	if state.HasDeprecatedModels {
		baseline := state.BaselineMajorVersion
		if baseline == 0 {
			baseline = 3
		}
		offending := ""
		if len(state.DeprecatedModels) > 0 {
			offending = fmt.Sprintf(" (%s)", strings.Join(state.DeprecatedModels, ", "))
		}
		buf.WriteString(fmt.Sprintf(" ⚠️  Notice: Your ~/.gemtop.json contains legacy models (version < v%d%s).\n     Run without ~/.gemtop.json to inherit the embedded v%s defaults.\n\n", baseline, offending, appVersion))
	}
	buf.WriteString(" How to connect your environment:\n")
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
	buf.WriteString(" • Environment Setup (Terminal):\n")
	buf.WriteString("   export GEMINI_API_KEY=\"your-gemini-api-key\"\n")
	buf.WriteString(fmt.Sprintf("   export GEMINI_API_ENDPOINT=\"http://localhost:%d\"\n\n", port))
	buf.WriteString(" • Quick Test (in another terminal):\n")
	buf.WriteString(fmt.Sprintf("   curl \"http://localhost:%d/v1beta/models?key=$GEMINI_API_KEY\"\n", port))
	buf.WriteString(fmt.Sprintf("   # or: curl -H \"x-goog-api-key: $GEMINI_API_KEY\" http://localhost:%d/v1beta/models\n\n", port))
	buf.WriteString(" • In IDEs / Coding Assistants (VS Code, Cursor, JetBrains):\n")
	buf.WriteString(fmt.Sprintf("   Point Gemini Base URL / Endpoint to: http://localhost:%d\n\n", port))
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
	buf.WriteString(fmt.Sprintf(" [q] Quit   [h] Help   [p] Change Profile (Current: %s)   [l] Quotas\n", profDesc))

	return buf.String()
}

// renderHelpOverlay displays keybindings and metric definitions.
func renderHelpOverlay() string {
	var b strings.Builder
	writeLine(&b, makeBoxTop("HELP & METRIC DEFINITIONS"))
	writeLine(&b, makeBoxRow("RPM: Requests Per Minute (Total API calls in rolling 60s window)"))
	writeLine(&b, makeBoxRow("TPM: Tokens Per Minute   (Input + Output tokens in rolling 60s window)"))
	writeLine(&b, makeBoxRow("RPD: Requests Per Day    (Daily requests, resets midnight Pacific Time)"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("DIAGNOSTICS:"))
	writeLine(&b, makeBoxRow("4xx: Client errors (400 Bad Request, 403 Invalid Key, 404 Model Not Met)"))
	writeLine(&b, makeBoxRow("429: Provider Throttled (Rate limit ceiling reached)"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("KEYBINDINGS:"))
	writeLine(&b, makeBoxRow("[Space] Pause/Resume screen refresh (background counters keep running)"))
	writeLine(&b, makeBoxRow("[c]     Clear current session counters"))
	writeLine(&b, makeBoxRow("[p]     Cycle active quota profile (Paid ➔ Free ➔ Custom)"))
	writeLine(&b, makeBoxRow("[s]     Toggle sorting metric (Tokens vs Requests)"))
	writeLine(&b, makeBoxRow("[l]     View Google Gemini Quota Portals & Limit discovery links"))
	writeLine(&b, makeBoxRow("[q]     Clean shutdown"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("Press [Esc] or [h] to close this help screen."))
	writeLine(&b, makeBoxBottom())
	return b.String()
}

// renderQuotaOverlay displays direct navigation links to Google AI Studio and Google Cloud Quota portals.
func renderQuotaOverlay() string {
	var b strings.Builder
	writeLine(&b, makeBoxTop("GOOGLE GEMINI QUOTA PORTALS & LIMITS"))
	writeLine(&b, makeBoxRow("Google does not expose real-time rate limits via Developer API keys."))
	writeLine(&b, makeBoxRow("Find your exact allocated tier, limits, and request increases at:"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("1. Google AI Studio (API Keys & Tier / Billing Setup):"))
	writeLine(&b, makeBoxRow("   https://aistudio.google.com/app/apikey"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("2. Google Cloud Console (Request Quota Increase):"))
	writeLine(&b, makeBoxRow("   https://console.cloud.google.com/iam-admin/quotas"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("3. Official Gemini API Pricing & Rate Limits Overview:"))
	writeLine(&b, makeBoxRow("   https://ai.google.dev/pricing"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("TIER SUMMARY:"))
	writeLine(&b, makeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD (Gemini 3.8/3.5 Flash), Prompts may train models"))
	writeLine(&b, makeBoxRow("• Paid: 1000 RPM / 4M TPM / Inf RPD (Pay-as-you-go), Data is private"))
	writeLine(&b, makeBoxRow("• Custom: Configurable via ~/.gemtop.json or GCP Quota Increase requests"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("Press [Esc] or [l] to close this quota screen."))
	writeLine(&b, makeBoxBottom())
	return b.String()
}

// modelOrder pairs a model statistics record with its sorting score.
type modelOrder struct {
	m     *ModelStats
	score int
}

// renderDashboardHeader formats the top proxy status header box.
func renderDashboardHeader(buf *strings.Builder, pName string, activeModelsCount int, uptimeStr string, statusLabel string, port int) {
	writeLine(buf, makeBoxTop("gemtop ────────────────────────────────── [ "+appVersionBanner+" ]"))
	writeLine(buf, makeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ generativelanguage.googleapis.com", port)))
	writeLine(buf, makeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), fmt.Sprintf("Active Models: %-2d   Uptime: %s", activeModelsCount, uptimeStr)))
	writeLine(buf, makeBoxRowSplit("Status:  "+statusLabel, "Host Filter: ACTIVE (Dual-Stack)"))
	writeLine(buf, makeBoxBottom())
}

// renderAggregateTotalsSection formats the aggregate metrics and context caching efficiency box.
func renderAggregateTotalsSection(buf *strings.Builder, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens int, churnStr string, spark string) {
	sumInOut := totPromptTokens + totOutputTokens
	inPct := 0
	outPct := 0
	if sumInOut > 0 {
		inPct = int(float64(totPromptTokens) / float64(sumInOut) * 100)
		outPct = 100 - inPct
	}
	inBar := renderBar(totPromptTokens, sumInOut, 16)
	outBar := renderBar(totOutputTokens, sumInOut, 5)

	cachingHitRate := 0
	if totPromptTokens+totCachedTokens > 0 {
		cachingHitRate = int(float64(totCachedTokens) / float64(totPromptTokens+totCachedTokens) * 100)
	}

	writeLine(buf, makeBoxTop("[Σ] AGGREGATE TOTALS (All Models)"))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Throughput:  %-3d RPM       TPM: %-7s tokens/min", totRPM, formatCount(totTPM)),
		fmt.Sprintf("Churn: %s", churnStr),
	))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Activity:    %s (5m trend)", spark),
		fmt.Sprintf("Today: %s reqs · %s tokens", formatCountExact(totTodayReqs), formatCount(totTodayTokens)),
	))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Token Split: In: %s (%d%%) %s", formatCount(totPromptTokens), inPct, inBar),
		fmt.Sprintf("Out: %s (%d%%) %s", formatCount(totOutputTokens), outPct, outBar),
	))
	writeLine(buf, makeBoxRow(
		fmt.Sprintf("Efficiency:  %s tokens reused via Context Caching (%d%% hit rate)", formatCount(totCachedTokens), cachingHitRate),
	))
	writeLine(buf, makeBoxBottom())
}

// renderTopModelsSection formats the top active models metrics ranking.
func renderTopModelsSection(buf *strings.Builder, ordered []modelOrder, pName string, topLimit, h int) {
	buf.WriteString(fmt.Sprintf(" TOP %d ACTIVE MODELS (Last 15m)\n", topLimit))
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")

	topCount := topLimit
	if len(ordered) < topCount {
		topCount = len(ordered)
	}

	totalTrafficScore := 0
	for _, o := range ordered {
		totalTrafficScore += o.score
	}

	for i := 0; i < topCount; i++ {
		m := ordered[i].m
		limits := getLimitsForModel(pName, m.Name)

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
		rpmBadge := renderStatusBadge(rpmPct)

		tpmPct := 0
		if limits.TPM > 0 {
			tpmPct = int(float64(m.TPM) / float64(limits.TPM) * 100)
		}
		tpmBadge := renderStatusBadge(tpmPct)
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
		rpdBadge := renderStatusBadge(rpdPct)
		rpdLeftStr := ""
		if limits.RPD > 0 {
			left := limits.RPD - m.RPD
			if left < 0 {
				left = 0
			}
			rpdLeftStr = fmt.Sprintf("(%s left)", formatCountExact(left))
		}

		barWidth := 20
		mTitle := fmt.Sprintf(" #%d %s", i+1, m.Name)
		mMeta := fmt.Sprintf("[ %2d%% of traffic ]  Seen: %s", trafficShare, seenStr)
		writeLine(buf, formatRowSplit(mTitle, mMeta, 76))

		rpmRatio := padLeft(strconv.Itoa(m.RPM), 6) + " / " + padRight(strconv.Itoa(limits.RPM), 6)
		buf.WriteString(fmt.Sprintf("    RPM  %s  %s  %s  %s  Left: %d\n",
			renderBar(m.RPM, limits.RPM, barWidth),
			rpmRatio,
			padLeft(fmt.Sprintf("%d%%", rpmPct), 4),
			padRight(rpmBadge, 8),
			rpmLeft,
		))

		tpmRatio := padLeft(formatCount(m.TPM), 6) + " / " + padRight(formatCount(limits.TPM), 6)
		buf.WriteString(fmt.Sprintf("    TPM  %s  %s  %s  %s  %s\n",
			renderBar(m.TPM, limits.TPM, barWidth),
			tpmRatio,
			padLeft(fmt.Sprintf("%d%%", tpmPct), 4),
			padRight(tpmBadge, 8),
			modelChurn,
		))

		rpdLimitStr := "Inf"
		if limits.RPD > 0 {
			rpdLimitStr = formatCountExact(limits.RPD)
		}
		rpdRatio := padLeft(formatCountExact(m.RPD), 6) + " / " + padRight(rpdLimitStr, 6)
		if h < 28 {
			buf.WriteString(fmt.Sprintf("    RPD  %s  %s  %s  %s  %s\n",
				renderBar(m.RPD, limits.RPD, barWidth),
				rpdRatio,
				padLeft(fmt.Sprintf("%d%%", rpdPct), 4),
				padRight(rpdBadge, 8),
				rpdLeftStr,
			))
		} else {
			buf.WriteString(fmt.Sprintf("    RPD  %s  %s  %s  %s  %s\n\n",
				renderBar(m.RPD, limits.RPD, barWidth),
				rpdRatio,
				padLeft(fmt.Sprintf("%d%%", rpdPct), 4),
				padRight(rpdBadge, 8),
				rpdLeftStr,
			))
		}
	}

	if len(ordered) > topCount {
		remCount := len(ordered) - topCount
		var remNames []string
		for i := topCount; i < len(ordered); i++ {
			remNames = append(remNames, ordered[i].m.Name)
		}
		remLine := fmt.Sprintf("  + %d other inactive/minor model (%s) ➔ [<1%% of traffic]", remCount, strings.Join(remNames, ", "))
		if visibleWidth(remLine) > 76 {
			remLine = truncateVisible(remLine, 76)
		}
		writeLine(buf, remLine)
	}
}

// renderGatewayHealthSection formats the gateway status breakdown and diagnostics footer.
func renderGatewayHealthSection(buf *strings.Builder, state *GatewayState, h int) {
	if h < 28 {
		lastIssueStr := "None"
		if state.LastClientError != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm ago", int(ago.Minutes()))
			}
			lastIssueStr = fmt.Sprintf("%s (%s)", state.LastClientError, agoStr)
		}
		healthLine := fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ Last Issue: %s",
			state.Total2xx, state.Total4xx, state.Total429, state.Total5xx, lastIssueStr)
		if visibleWidth(healthLine) > 76 {
			healthLine = truncateVisible(healthLine, 76)
		}
		writeLine(buf, healthLine)
		writeLine(buf, " [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	} else {
		buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
		buf.WriteString(" GATEWAY HEALTH & DIAGNOSTICS\n")
		buf.WriteString(fmt.Sprintf(" Status Breakdown: %dx 2xx OK │ %dx 4xx Client Error │ %dx 429 Throttle │ %dx 5xx\n",
			state.Total2xx, state.Total4xx, state.Total429, state.Total5xx))

		if state.LastClientError != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm %ds ago", int(ago.Minutes()), int(ago.Seconds())%60)
			}
			buf.WriteString(fmt.Sprintf(" Last Issue:       %s · %s\n", state.LastClientError, agoStr))
		} else {
			buf.WriteString(" Last Issue:       None (100% nominal)\n")
		}

		if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
			buf.WriteString(" Quota Portal:     https://console.cloud.google.com/iam-admin/quotas\n")
		}

		if state.HasDeprecatedModels {
			baseline := state.BaselineMajorVersion
			if baseline == 0 {
				baseline = 3
			}
			offending := ""
			if len(state.DeprecatedModels) > 0 {
				offending = fmt.Sprintf(" (%s)", strings.Join(state.DeprecatedModels, ", "))
			}
			buf.WriteString(fmt.Sprintf(" Drift Warning:   ⚠️ ~/.gemtop.json contains legacy models < v%d%s\n", baseline, offending))
		}
		buf.WriteString("\n [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	}
}

// renderActiveDashboard formats the main operational telemetry dashboard.
func renderActiveDashboard(state *GatewayState, port int, termHeight ...int) string {
	state.RLock()
	defer state.RUnlock()

	h := 24
	if len(termHeight) > 0 && termHeight[0] > 0 {
		h = termHeight[0]
	}

	var buf strings.Builder
	pName := state.CurrentProfile
	activeModelsCount := len(state.Models)
	uptime := time.Since(state.StartTime)
	uptimeStr := fmt.Sprintf("%02dh %02dm", int(uptime.Hours()), int(uptime.Minutes())%60)

	statusLabel := ansi("\033[32m") + "● NOMINAL" + ansi("\033[0m")
	if state.IsPaused {
		statusLabel = ansi("\033[33m") + "⏸ PAUSED" + ansi("\033[0m")
	} else if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
		statusLabel = ansi("\033[1;31m") + "🛑 THROTTLED" + ansi("\033[0m")
	}

	renderDashboardHeader(&buf, pName, activeModelsCount, uptimeStr, statusLabel, port)

	totRPM, totTPM, totTodayReqs, totTodayTokens := 0, 0, 0, 0
	totPromptTokens, totOutputTokens, totCachedTokens := 0, 0, 0
	var all5mSamples []RequestSample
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
		return ordered[i].score > ordered[j].score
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

	spark := renderSparkline(all5mSamples, 10)
	renderAggregateTotalsSection(&buf, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens, churnStr, spark)

	topLimit := 3
	if h < 28 {
		topLimit = 2
	}

	renderTopModelsSection(&buf, ordered, pName, topLimit, h)
	renderGatewayHealthSection(&buf, state, h)

	res := buf.String()
	if h < 28 {
		lines := strings.Split(res, "\n")
		if len(lines) > 24 {
			res = strings.Join(lines[:24], "\n")
		}
	}
	return res
}

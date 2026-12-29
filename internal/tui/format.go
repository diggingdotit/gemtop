package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

const (
	defaultTargetHost = "generativelanguage.googleapis.com"
	sectionDivider    = " ───────────────────────────────────────────────────────────────────────────"
)

var pacificLoc = func() *time.Location {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return time.FixedZone("PST", -8*3600)
	}
	return loc
}()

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

// FormatUSD formats a USD currency value into compact, tabular-safe text (e.g. "$4.82", "$180.0").
func FormatUSD(usd float64) string {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return "$0.00"
	}
	if usd >= 1000 {
		return fmt.Sprintf("$%.0f", usd)
	}
	if usd >= 100 {
		return fmt.Sprintf("$%.1f", usd)
	}
	return fmt.Sprintf("$%.2f", usd)
}

// RenderPoolBar draws a remaining-headroom progress bar using shaded empty cells.
func RenderPoolBar(remainingPct, width int) string {
	if width <= 0 {
		width = 8
	}
	remainingPct = min(100, max(0, remainingPct))
	fill := min(width, int(math.Round(float64(remainingPct)/100.0*float64(width))))
	return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
}

// RenderBar draws a visual capacity progress bar.
func RenderBar(current, limit, width int) string {
	if width <= 0 {
		width = 25
	}
	if limit <= 0 {
		fill := min(8, width)
		return "[" + strings.Repeat("█", fill) + strings.Repeat("─", width-fill) + "]"
	}
	ratio := min(1.0, max(0.0, float64(current)/float64(limit)))
	fill := min(width, int(math.Round(ratio*float64(width))))
	return "[" + strings.Repeat("█", fill) + strings.Repeat("─", width-fill) + "]"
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
		maxTokens = max(maxTokens, v)
	}

	var sb strings.Builder
	for _, v := range buckets {
		if maxTokens == 0 || v == 0 {
			sb.WriteRune('·')
			continue
		}
		idx := min(len(runes)-1, int(float64(v)/float64(maxTokens)*float64(len(runes)-1)))
		sb.WriteRune(runes[idx])
	}
	return sb.String()
}

func formatDeprecatedModelsSummary(models []string, catalog QuotaCatalog) string {
	if len(models) == 0 {
		return "legacy/deprecated model"
	}
	cat := resolveCatalog(catalog)
	parts := make([]string, 0, len(models))
	for _, raw := range models {
		clean := terminal.SanitizeTerminalString(raw)
		if clean == "" {
			continue
		}
		if _, rep := cat.ModelDeprecationInfo(clean); rep != "" && len(models) <= 2 {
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

func formatTargetHost(raw string) string {
	clean := strings.TrimSpace(terminal.SanitizeTerminalString(raw))
	if clean == "" {
		return defaultTargetHost
	}
	return clean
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

func nextPacificMidnight(now time.Time) time.Time {
	nowPT := now.In(pacificLoc)
	return time.Date(nowPT.Year(), nowPT.Month(), nowPT.Day()+1, 0, 0, 0, 0, pacificLoc).UTC()
}

func formatBurnPerMin(tpm int, churn float64) string {
	txt := FormatCount(tpm) + "/m"
	if churn >= 20.0 && tpm > 0 {
		txt += "!"
	}
	return txt
}

func computeRetryRemaining(snap stats.DashboardSnapshot, now time.Time) int {
	if snap.Last429RetryIn <= 0 || snap.Last429Time.IsZero() {
		return 0
	}
	elapsed := max(time.Duration(0), now.Sub(snap.Last429Time))
	rem := snap.Last429RetryIn - elapsed
	if rem <= 0 {
		return 0
	}
	return int(math.Ceil(rem.Seconds()))
}

func formatResetCountdown(nextReset, now time.Time) string {
	if nextReset.IsZero() {
		return "--"
	}
	d := max(time.Duration(0), nextReset.Sub(now))
	days := int(d / (24 * time.Hour))
	hours := int((d % (24 * time.Hour)) / time.Hour)
	if days > 0 {
		return fmt.Sprintf("%dd%02dh", days, hours)
	}
	mins := int((d % time.Hour) / time.Minute)
	return fmt.Sprintf("%dh%02dm", hours, mins)
}

func selectVisibleQuotaGroups(groups []stats.AntigravityQuotaGroup) []stats.AntigravityQuotaGroup {
	if len(groups) == 0 {
		return nil
	}
	var gemini, claude, other []stats.AntigravityQuotaGroup
	for _, g := range groups {
		lower := strings.ToLower(strings.TrimSpace(g.GroupName))
		switch {
		case strings.Contains(lower, "gemini"):
			gemini = append(gemini, g)
		case strings.Contains(lower, "claude"):
			claude = append(claude, g)
		default:
			other = append(other, g)
		}
	}
	out := make([]stats.AntigravityQuotaGroup, 0, len(groups))
	out = append(out, gemini...)
	out = append(out, claude...)
	out = append(out, other...)
	return out
}

func formatPoolGroupName(raw string) string {
	clean := strings.TrimSpace(terminal.SanitizeTerminalString(raw))
	lower := strings.ToLower(clean)
	switch {
	case strings.Contains(lower, "gemini"):
		return "Gemini pool"
	case strings.Contains(lower, "claude"):
		return "Claude pool"
	case clean == "":
		return "Gemini pool"
	default:
		if VisibleWidth(clean) > 15 {
			return TruncateVisible(clean, 14) + "…"
		}
		return clean
	}
}

func formatAgyUnavailableLine(q stats.AntigravityQuotaSnapshot) string {
	reason := strings.TrimSpace(terminal.SanitizeTerminalString(q.Reason))
	if reason == "" || strings.EqualFold(reason, "agy /usage unavailable") {
		return " agy /usage: unavailable (local transcript burn only)"
	}
	return fmt.Sprintf(" agy /usage: unavailable (local transcript burn only — %s)", reason)
}

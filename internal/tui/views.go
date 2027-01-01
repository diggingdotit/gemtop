package tui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

func (r *Renderer) formatModelCell(rawName string, width int, catalog QuotaCatalog) string {
	clean := terminal.SanitizeTerminalString(rawName)
	if resolveCatalog(catalog).IsModelDeprecated(rawName) {
		suffix := " " + r.ansi("\033[1;33m") + "[DEP]" + r.ansi("\033[0m")
		maxName := max(4, width-6) // " [DEP]" is 6 visible chars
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

// RenderEmptyState formats the initial empty state layout when no traffic has been received,
// fitting strictly within an 80x24 terminal budget (<= 24 lines, <= 76 columns).
func RenderEmptyState(snap stats.DashboardSnapshot, catalog QuotaCatalog, port int) string {
	cat := resolveCatalog(catalog)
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

	cfgWarn := terminal.SanitizeTerminalString(snap.ConfigWarning)
	switch {
	case cfgWarn != "" && hasDeprecated:
		summary := formatDeprecatedModelsSummary(depModels, cat)
		writeLine(&buf, TruncateVisible(" ⚠️  Config error (using defaults): "+cfgWarn, BoxOuterWidth))
		writeLine(&buf, TruncateVisible(" ⚠️  Deprecated/legacy models: "+summary, BoxOuterWidth))
	case cfgWarn != "":
		writeLine(&buf, TruncateVisible(" ⚠️  Config error (using defaults): "+cfgWarn, BoxOuterWidth))
		writeLine(&buf, "    Fix ~/.gemtop.json or run gemtop --init-config for a fresh template.")
	case hasDeprecated:
		summary := formatDeprecatedModelsSummary(depModels, cat)
		writeLine(&buf, TruncateVisible(" ⚠️  Deprecated/legacy models configured: "+summary, BoxOuterWidth))
		writeLine(&buf, "    Update config or overrides to use active Gemini models.")
	default:
		buf.WriteByte('\n')
	}
	buf.WriteByte('\n')

	writeLine(&buf, " How to connect your environment:")
	writeLine(&buf, sectionDivider)
	writeLine(&buf, " • Environment Setup (Terminal):")
	writeLine(&buf, "   export GEMINI_API_KEY=\"your-gemini-api-key\"")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   export GOOGLE_GEMINI_BASE_URL=\"http://localhost:%d\"", port), BoxOuterWidth))
	buf.WriteByte('\n')
	writeLine(&buf, " • Quick Test (in another terminal):")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   curl \"http://localhost:%d/v1beta/models?key=$GEMINI_API_KEY\"", port), BoxOuterWidth))
	writeLine(&buf, "   # or: curl -H \"x-goog-api-key: $GEMINI_API_KEY\" \\")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("     http://localhost:%d/v1beta/models", port), BoxOuterWidth))
	buf.WriteByte('\n')
	writeLine(&buf, " • In IDEs / Coding Assistants (VS Code, Cursor, JetBrains):")
	writeLine(&buf, TruncateVisible(fmt.Sprintf("   Point Gemini Base URL / Endpoint to: http://localhost:%d", port), BoxOuterWidth))
	writeLine(&buf, sectionDivider)
	footer := fmt.Sprintf(" [q] Quit   [h] Help   [p] Profile: %s   [l] Quotas", pName)
	buf.WriteString(TruncateVisible(footer, BoxOuterWidth))

	return buf.String()
}

// RenderHelpOverlay displays keybindings and metric definitions within 76x24.
func RenderHelpOverlay() string {
	var b strings.Builder
	writeLine(&b, MakeBoxTop("HELP & METRIC DEFINITIONS"))
	writeLine(&b, MakeBoxRow("RPM/TPM/RPD: API calls/min, tokens/min (incl cache), daily reqs (PT)"))
	writeLine(&b, MakeBoxRow("$/HR & 10m Spend: Live burn velocity & rolling 10-min billing guard"))
	writeLine(&b, MakeBoxRow("RUNWAY: Est. time/reqs left before hitting RPM, TPM, or RPD limit"))
	writeLine(&b, MakeBoxRow("4-Way Split: Unc (uncached), Cache (95% USD off), Out, Thk (reason)"))
	writeLine(&b, MakeBoxRow("AGY (/usage): Official 5h & weekly remaining % pools + local burn rate"))
	writeLine(&b, MakeBoxRow("AI STUDIO WEB: Browser login (aistudio.google.com) has its own daily cap"))
	writeLine(&b, MakeBoxRow("DIAGNOSTICS:"))
	writeLine(&b, MakeBoxRow("4xx: Client error (400/403/404) | 429: Throttled (+ Retry-After)"))
	writeLine(&b, MakeBoxRow("HOT+X%: 1-minute token burn surge above prior 3-minute baseline"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("KEYBINDINGS:"))
	writeLine(&b, MakeBoxRow("[Space]  Pause/Resume screen refresh (background counters keep running)"))
	writeLine(&b, MakeBoxRow("[c]      Clear current session counters"))
	writeLine(&b, MakeBoxRow("[p]      Cycle active quota profile (Paid ➔ Free ➔ Custom)"))
	writeLine(&b, MakeBoxRow("[s]      Cycle sorting metric (Tokens ➔ Requests ➔ Cost)"))
	writeLine(&b, MakeBoxRow("[v]      Cycle view density (Auto ➔ Compact ➔ Detailed)"))
	writeLine(&b, MakeBoxRow("[↑/↓]    Scroll focused model table (or [j]/[k])"))
	writeLine(&b, MakeBoxRow("[Tab]    Switch scroll focus between AI Studio & Antigravity tables"))
	writeLine(&b, MakeBoxRow("[l]      View AI Studio (Web/API) vs. Antigravity Quotas & Cost Math"))
	writeLine(&b, MakeBoxRow("[Ctrl+L] Force immediate screen redraw"))
	writeLine(&b, MakeBoxRow("[q]      Clean shutdown"))
	writeLine(&b, MakeBoxRow("Press [Esc] or [h/?] to close this help screen."))
	b.WriteString(MakeBoxBottom())
	return b.String()
}

// RenderQuotaOverlay displays the AI Studio vs. Antigravity quota explainer and cost math.
func RenderQuotaOverlay() string {
	var b strings.Builder
	writeLine(&b, MakeBoxTop("QUOTAS & COST MATH: AI STUDIO API vs. ANTIGRAVITY"))
	writeLine(&b, MakeBoxRow("AI STUDIO API (Per-Project RPM/TPM/RPD; NO weekly quota):"))
	writeLine(&b, MakeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD  |  Paid: 1000 RPM / 4M TPM / Inf"))
	writeLine(&b, MakeBoxRow("• Cached Prompt: 95% USD discount, STILL counts 1:1 toward TPM limit"))
	writeLine(&b, MakeBoxRow("• Thinking (Thk): Billed at Output rate; Resets 00:00 Pacific Time"))
	writeLine(&b, MakeBoxRow("• AI Studio Keys:  "+config.URLAIStudioPortal))
	writeLine(&b, MakeBoxRow("• Cloud Quotas:    "+config.URLCloudQuotas))
	writeLine(&b, MakeBoxRow("• Pricing/Limits:  "+config.URLGeminiPricing))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("ANTIGRAVITY (Separate Account Quota — Also Tracked Live by gemtop):"))
	writeLine(&b, MakeBoxRow("• Official Pools: Polls `agy usage --output-format json` (15s default)"))
	writeLine(&b, MakeBoxRow("• Config / Flag:  \"antigravity_usage_poll_seconds\" or -U (min 5s, 0=off)"))
	writeLine(&b, MakeBoxRow("• Model Pools:    Gemini pool + Claude pool (5h & Wk % + resets)"))
	writeLine(&b, MakeBoxRow("• Local Fallback: Passive transcript tailing tracks live tok/m & cache"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("AI STUDIO WEB UI (Browser Login; Independent of API Key & Antigravity):"))
	writeLine(&b, MakeBoxRow("• Separate daily web allowance (aistudio.google.com; not proxied here)"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("SHARED QUOTA EXCEPTION (BYOK):"))
	writeLine(&b, MakeBoxRow("• Personal Gemini API key (BYOK) in Antigravity shares AI Studio RPM/TPM"))
	writeLine(&b, MakeBoxRow(""))
	writeLine(&b, MakeBoxRow("Press [Esc] or [l] to close this quota screen."))
	b.WriteString(MakeBoxBottom())
	return b.String()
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
	writeLine(buf, FormatRowSplit(left, right, BoxOuterWidth))
	writeLine(buf, sectionDivider)
}

func (r *Renderer) renderAIStudioSection(buf *strings.Builder, snap stats.DashboardSnapshot, ordered []modelOrder, catalog QuotaCatalog, pName string, port int, budget layoutBudget, scrollOffset int, focused bool, showFocusMarker bool, now time.Time) {
	if len(ordered) == 0 {
		writeLine(buf, TruncateVisible(fmt.Sprintf(" AI STUDIO API · no current activity (proxy http://localhost:%d · [%s])", port, pName), BoxOuterWidth))
		return
	}

	totTPM := 0
	totPrompt, totOutput, totThoughts, totCached := 0, 0, 0, 0
	peakChurn := 0.0
	fastestRunway := "SAFE"
	fastestMin := math.Inf(1)
	var samples []stats.RequestSample

	for _, o := range ordered {
		m := o.m
		lim := catalog.LimitsForModel(pName, m.Name)
		totTPM += m.TPM
		totPrompt += m.PromptTokens
		totOutput += m.OutputTokens
		totThoughts += m.ThoughtsTokens
		totCached += m.CachedTokens
		if m.ChurnPercent > peakChurn && m.TPM > 0 {
			peakChurn = m.ChurnPercent
		}
		rwText, rwMin, dim := stats.ComputeModelRunway(m, lim)
		if dim != "" && rwMin < fastestMin {
			fastestMin = rwMin
			fastestRunway = rwText
		}
		samples = append(samples, m.History5m...)
	}

	cachePct := 0
	if totPrompt > 0 && totCached > 0 {
		cachePct = min(100, max(0, int(float64(totCached)/float64(totPrompt)*100)))
	}
	thkPct := 0
	if totOutput > 0 && totThoughts > 0 {
		thkPct = min(100, max(0, int(float64(totThoughts)/float64(totOutput)*100)))
	}

	offset := ClampScrollOffset(scrollOffset, len(ordered), budget.proxyRows)
	end := min(len(ordered), offset+budget.proxyRows)
	scrollTag := formatScrollIndicator(offset, end, len(ordered))

	prefix := " "
	if showFocusMarker && focused {
		prefix = "▸"
	}
	ptReset := strings.ReplaceAll(formatResetCountdown(nextPacificMidnight(now), now), " ", "")
	leftHead := fmt.Sprintf("%sAI STUDIO API (PT %s)", prefix, ptReset)
	rightHead := fmt.Sprintf("%s today (%s/hr) │ Saved %s",
		FormatUSD(snap.TodaySpendUSD), FormatUSD(snap.CostPerHourUSD), FormatUSD(snap.CacheSavedUSD))
	if strings.EqualFold(strings.TrimSpace(pName), "free") {
		rightHead = fmt.Sprintf("$0.00 today (free) │ Saved %s", FormatUSD(snap.CacheSavedUSD))
	}
	if budget.tier == tierCompact && scrollTag != "" {
		rightHead = fmt.Sprintf("%s (%s/hr) %s", FormatUSD(snap.TodaySpendUSD), FormatUSD(snap.CostPerHourUSD), scrollTag)
	}
	writeLine(buf, FormatRowSplit(leftHead, rightHead, BoxOuterWidth))

	if budget.tier >= tierStandard {
		spark := RenderSparklineAt(samples, 6, now)
		hotTag := ""
		if peakChurn >= 20.0 && totTPM > 0 {
			hotTag = fmt.Sprintf(" HOT+%.0f%%", peakChurn)
		}
		subLeft := fmt.Sprintf(" Burn %s/m%s %s │ Runway: %s │ Cache %d%% │ Thk %d%%",
			FormatCount(totTPM), hotTag, spark, fastestRunway, cachePct, thkPct)
		subRight := scrollTag
		if subRight == "" {
			if len(ordered) == 1 {
				subRight = "1 model"
			} else {
				subRight = fmt.Sprintf("%d models", len(ordered))
			}
		}
		writeLine(buf, FormatRowSplit(subLeft, subRight, BoxOuterWidth))
	}

	writeLine(buf, " MODEL                    RPM% TPM% RPD         $/HR RUNWAY   BURN    STATUS")

	for i := offset; i < end; i++ {
		m := ordered[i].m
		lim := catalog.LimitsForModel(pName, m.Name)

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

		runwayText, _, _ := stats.ComputeModelRunway(m, lim)
		modelCell := r.formatModelCell(m.Name, 24, catalog)
		rpmStr := fmt.Sprintf("%d%%", rpmPct)
		if rpmPct > 999 {
			rpmStr = "999+"
		}
		tpmStr := fmt.Sprintf("%d%%", tpmPct)
		if tpmPct > 999 {
			tpmStr = "999+"
		}
		rpdLimStr := FormatRPD(lim.RPD)
		if lim.RPD >= 1000 {
			rpdLimStr = FormatCount(lim.RPD)
		}
		rpmCell := PadLeft(TruncateVisible(rpmStr, 4), 4)
		tpmCell := PadLeft(TruncateVisible(tpmStr, 4), 4)
		rpdCell := PadRight(TruncateVisible(fmt.Sprintf("%s/%s", FormatCount(m.RPD), rpdLimStr), 9), 9)
		hrCell := PadLeft(TruncateVisible(FormatUSD(m.CostPerHourUSD), 6), 6)
		rwCell := PadRight(TruncateVisible(runwayText, 8), 8)
		burnCell := PadLeft(TruncateVisible(formatBurnPerMin(m.TPM, m.ChurnPercent), 7), 7)
		badge := r.RenderStatusBadge(worstPct)

		row := fmt.Sprintf(" %s %s %s %s %s %s %s %s",
			modelCell, rpmCell, tpmCell, rpdCell, hrCell, rwCell, burnCell, badge)
		writeLine(buf, TruncateVisible(row, BoxOuterWidth))

		if budget.proxyLineCost >= 2 {
			bLabel, bCur, bLim, bPct := "TPM", m.TPM, lim.TPM, tpmPct
			if rpmPct > bPct && lim.RPM > 0 {
				bLabel, bCur, bLim, bPct = "RPM", m.RPM, lim.RPM, rpmPct
			}
			if rpdPct > bPct && lim.RPD > 0 {
				bLabel, bCur, bLim, bPct = "RPD", m.RPD, lim.RPD, rpdPct
			}
			uncachedPrompt := max(0, m.PromptTokens-m.CachedTokens)
			visibleOut := max(0, m.OutputTokens-m.ThoughtsTokens)
			barLine := fmt.Sprintf("   ↳ %s %s %3d%% │ Unc:%s Cache:%s(95%%) Out:%s Thk:%s",
				bLabel, RenderBar(bCur, bLim, 10), bPct,
				FormatCount(uncachedPrompt), FormatCount(m.CachedTokens),
				FormatCount(visibleOut), FormatCount(m.ThoughtsTokens))
			writeLine(buf, TruncateVisible(barLine, BoxOuterWidth))
		}
	}
}

func (r *Renderer) renderAntigravitySection(buf *strings.Builder, snap stats.DashboardSnapshot, ordered []modelOrder, catalog QuotaCatalog, budget layoutBudget, scrollOffset int, focused bool, showFocusMarker bool, now time.Time) {
	visibleGroups := selectVisibleQuotaGroups(snap.AntigravityQuotas.Groups)
	hasQuotas := snap.AntigravityQuotas.Available && len(visibleGroups) > 0
	if len(ordered) == 0 && !hasQuotas {
		msg := " ANTIGRAVITY · no current activity (agy /usage + local transcript watcher)"
		if snap.AntigravityQuotas.Reason != "" {
			msg = fmt.Sprintf(" ANTIGRAVITY · no activity (%s)", terminal.SanitizeTerminalString(snap.AntigravityQuotas.Reason))
		}
		writeLine(buf, TruncateVisible(msg, BoxOuterWidth))
		return
	}

	turns5h, tok5h, prompt5h, cached5h, liveTPM := 0, 0, 0, 0, 0
	for _, o := range ordered {
		m := o.m
		turns5h += m.Window5hTurns
		tok5h += m.Window5hTokens
		prompt5h += m.Window5hPrompt
		cached5h += m.Window5hCached
		if m.Window5hTokens > 0 || m.Window5hTurns > 0 {
			liveTPM += m.TPM
		}
	}
	avgBurn := liveTPM
	if avgBurn == 0 && tok5h > 0 {
		avgBurn = max(1, tok5h/300) // 5h = 300 minutes
	}
	cachePct := 0
	if prompt5h > 0 && cached5h > 0 {
		cachePct = min(100, max(0, int(float64(cached5h)/float64(prompt5h)*100)))
	}

	offset := ClampScrollOffset(scrollOffset, len(ordered), budget.agyRows)
	end := min(len(ordered), offset+budget.agyRows)
	scrollTag := formatScrollIndicator(offset, end, len(ordered))

	prefix := " "
	if showFocusMarker && focused {
		prefix = "▸"
	}
	leftHead := prefix + "ANTIGRAVITY (agy /usage)"
	if !hasQuotas {
		leftHead = prefix + "ANTIGRAVITY (transcripts)"
	}
	rightHead := fmt.Sprintf("5h burn: %s/m (%dt) │ Cache: %d%%", FormatCount(avgBurn), turns5h, cachePct)
	if scrollTag != "" {
		rightHead = fmt.Sprintf("5h:%s/m (%dt) %s", FormatCount(avgBurn), turns5h, scrollTag)
	}
	writeLine(buf, FormatRowSplit(leftHead, rightHead, BoxOuterWidth))

	if hasQuotas {
		limit := min(2, len(visibleGroups))
		for i := range limit {
			g := visibleGroups[i]
			pool := stats.ClassifyQuotaPool(g.GroupName)
			nameCell := PadRight(formatPoolGroupName(g.GroupName), 15)
			fivePart := PadRight("-- (weekly-only)", 21)
			if !g.FiveHour.Omitted {
				fiveReset := PadRight("("+formatResetCountdown(g.FiveHour.ResetTime, now)+")", 7)
				fiveCell := r.renderQuotaPoolCell(pool, "5h", g.FiveHour.RemainingPercent, snap.AntigravityAlerts)
				fivePart = fmt.Sprintf("%s %s", fiveCell, fiveReset)
			}
			wkPart := "--"
			if !g.Weekly.Omitted {
				wkReset := formatResetCountdown(g.Weekly.ResetTime, now)
				wkCell := r.renderQuotaPoolCell(pool, "7d", g.Weekly.RemainingPercent, snap.AntigravityAlerts)
				wkPart = fmt.Sprintf("%s (%s)", wkCell, wkReset)
			}
			line := fmt.Sprintf(" %s 5h %s │ Wk %s",
				nameCell, fivePart, wkPart)
			writeLine(buf, TruncateVisible(line, BoxOuterWidth))
		}
	} else {
		writeLine(buf, TruncateVisible(formatAgyUnavailableLine(snap.AntigravityQuotas), BoxOuterWidth))
	}

	if len(ordered) == 0 {
		return
	}

	writeLine(buf, " MODEL                  5h BURN 5h TOK 7d TOK UNCACHED CACHED OUT/THK CACHE")

	for i := offset; i < end; i++ {
		m := ordered[i].m
		mTok5h := m.Window5hTokens
		mBurn := 0
		if mTok5h > 0 || m.Window5hTurns > 0 {
			mBurn = m.TPM
			if mBurn == 0 && mTok5h > 0 {
				mBurn = max(1, mTok5h/300)
			}
		}
		mTok7d := m.Window7dTokens
		mPrompt := m.Window7dPrompt
		mCached := m.Window7dCached
		mOut := m.Window7dOutput
		if mTok7d == 0 && mTok5h > 0 {
			mTok7d = mTok5h
			mPrompt = m.Window5hPrompt
			mCached = m.Window5hCached
			mOut = m.Window5hOutput
		}
		mUncached := max(0, mPrompt-mCached)
		mCache := 0
		if mPrompt > 0 && mCached > 0 {
			mCache = min(100, int(float64(mCached)/float64(mPrompt)*100))
		}

		modelCell := r.formatModelCell(m.Name, 22, catalog)
		row := fmt.Sprintf(" %s %7s %6s %6s %8s %6s %7s %4d%%",
			modelCell,
			FormatCount(mBurn)+"/m",
			FormatCount(mTok5h),
			FormatCount(mTok7d),
			FormatCount(mUncached),
			FormatCount(mCached),
			FormatCount(mOut),
			mCache,
		)
		writeLine(buf, TruncateVisible(row, BoxOuterWidth))
	}
}

func (r *Renderer) renderHealthAndFooter(buf *strings.Builder, snap stats.DashboardSnapshot, catalog QuotaCatalog, frame frameLayout) {
	writeLine(buf, sectionDivider)
	now := frame.now
	cleanErr := terminal.SanitizeTerminalString(snap.LastClientError)
	cfgWarn := terminal.SanitizeTerminalString(snap.ConfigWarning)
	retrySec := snap.RetryRemainingSec
	spend10mWarn := frame.spend10mWarn
	spend10m := FormatUSD(snap.Spend10mUSD)
	if spend10mWarn {
		spend10m = r.ansi("\033[1;33m") + spend10m + " [WARN]" + r.ansi("\033[0m")
	}
	savedUSD := FormatUSD(snap.CacheSavedUSD)
	agyAlertBanner := r.formatAntigravityAlertBanner(snap.AntigravityAlerts, now)

	if frame.budget.expandHealth {
		writeLine(buf, TruncateVisible(fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ 10m Spend: %s │ Cache Saved: %s",
			snap.Total2xx, snap.Total4xx, snap.Total429, spend10m, savedUSD), BoxOuterWidth))
		if frame.throttled {
			retryStr := ""
			if retrySec > 0 {
				retryStr = fmt.Sprintf("(%ds) ", retrySec)
			}
			writeLine(buf, TruncateVisible(" 🛑 429 Throttle: "+retryStr+"│ "+config.URLCloudQuotas, BoxOuterWidth))
		} else if cfgWarn != "" {
			writeLine(buf, TruncateVisible(" ⚠️ Config (using defaults): "+cfgWarn, BoxOuterWidth))
		} else if agyAlertBanner != "" {
			writeLine(buf, TruncateVisible(" "+agyAlertBanner, BoxOuterWidth))
		} else if spend10mWarn {
			writeLine(buf, TruncateVisible(fmt.Sprintf(" ⚠️ 10m Spend %s exceeded threshold %s", FormatUSD(snap.Spend10mUSD), FormatUSD(snap.Spend10mWarnUSD)), BoxOuterWidth))
		} else if snap.HasDeprecatedModels {
			writeLine(buf, TruncateVisible(" ⚠️ Deprecated models: "+formatDeprecatedModelsSummary(snap.DeprecatedModels, catalog), BoxOuterWidth))
		} else if cleanErr != "" {
			writeLine(buf, TruncateVisible(fmt.Sprintf(" ! Last Error: %s (%s ago)", cleanErr, formatAgeShort(now.Sub(snap.LastClientTime))), BoxOuterWidth))
		} else {
			writeLine(buf, TruncateVisible(fmt.Sprintf(" Today Spend: %s │ Rate: %s/hr", FormatUSD(snap.TodaySpendUSD), FormatUSD(snap.CostPerHourUSD)), BoxOuterWidth))
		}
	} else {
		var healthLine string
		switch {
		case frame.throttled && retrySec > 0:
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 (Retry %ds) │ 10m Spend: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, retrySec, spend10m)
		case cfgWarn != "":
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ 10m: %s │ ⚠️ Config: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, spend10m, cfgWarn)
		case agyAlertBanner != "":
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, agyAlertBanner)
		case snap.HasDeprecatedModels:
			depSummary := formatDeprecatedModelsSummary(snap.DeprecatedModels, catalog)
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ ⚠️ Deprec: %s │ 10m: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, depSummary, spend10m)
		case cleanErr != "":
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ 10m: %s │ ! %s (%s)",
				snap.Total2xx, snap.Total4xx, snap.Total429, spend10m, cleanErr, formatAgeShort(now.Sub(snap.LastClientTime)))
		default:
			healthLine = fmt.Sprintf(" Health: %d 2xx │ %d 4xx │ %d 429 │ 10m Spend: %s │ Cache Saved: %s",
				snap.Total2xx, snap.Total4xx, snap.Total429, spend10m, savedUSD)
		}
		writeLine(buf, TruncateVisible(healthLine, BoxOuterWidth))
	}

	buf.WriteString(" [q] Quit [Space] Pause [p] Profile [s] Sort [v] View [l] Quotas [h] Help")
}

// RenderActiveDashboard formats the unified single-screen dashboard displaying both
// AI Studio cost/runway limits and Antigravity `agy /usage` pools + local burn,
// adapting visible model counts and verbosity dynamically to termHeight.
func (r *Renderer) RenderActiveDashboard(snap stats.DashboardSnapshot, view ViewSnapshot, catalog QuotaCatalog, port int, termHeight int, now time.Time) string {
	cat := resolveCatalog(catalog)
	frame := resolveFrameLayout(snap, view, termHeight, now)
	h := frame.height
	now = frame.now

	var buf strings.Builder
	pName := terminal.SanitizeTerminalString(snap.Profile)
	uptime := time.Duration(0)
	if !snap.StartTime.IsZero() && now.After(snap.StartTime) {
		uptime = now.Sub(snap.StartTime)
	}
	uptimeStr := fmt.Sprintf("%02dh%02dm", int(uptime.Hours()), int(uptime.Minutes())%60)

	retrySec := snap.RetryRemainingSec
	statusLabel := r.ansi("\033[32m") + "● NOMINAL" + r.ansi("\033[0m")
	if view.IsPaused {
		statusLabel = r.ansi("\033[33m") + "⏸ PAUSED" + r.ansi("\033[0m")
	} else if frame.throttled {
		if retrySec > 0 {
			statusLabel = r.ansi("\033[1;31m") + fmt.Sprintf("🛑 THROTTLED (%ds)", retrySec) + r.ansi("\033[0m")
		} else {
			statusLabel = r.ansi("\033[1;31m") + "🛑 THROTTLED" + r.ansi("\033[0m")
		}
	}

	proxyOrdered := sortModelViews(frame.proxyModels, view.SortBy)
	agyOrdered := sortAntigravityViews(frame.agyModels, view.SortBy)
	budget := frame.budget

	proxyOverflows := len(proxyOrdered) > budget.proxyRows
	agyOverflows := len(agyOrdered) > budget.agyRows
	showFocusMarker := proxyOverflows && agyOverflows

	renderCompactHeader(&buf, pName, uptimeStr, statusLabel, port, snap.TargetHost, view.Density)
	r.renderAIStudioSection(&buf, snap, proxyOrdered, cat, pName, port, budget, view.AIStudioScroll, view.FocusSection == SectionAIStudio, showFocusMarker, now)
	writeLine(&buf, sectionDivider)
	r.renderAntigravitySection(&buf, snap, agyOrdered, cat, budget, view.AntigravityScroll, view.FocusSection == SectionAntigravity, showFocusMarker, now)
	r.renderHealthAndFooter(&buf, snap, cat, frame)

	res := buf.String()
	lines := strings.Split(res, "\n")
	if len(lines) > h {
		res = strings.Join(lines[:h], "\n")
	}
	return res
}

func alertSeverityFor(pool, window string, alerts []stats.AntigravityAlert) string {
	best := ""
	for _, a := range alerts {
		if a.Pool == pool && a.Window == window {
			if a.Severity == "crit" {
				return "crit"
			}
			if a.Severity == "warn" {
				best = "warn"
			}
		}
	}
	return best
}

func (r *Renderer) renderQuotaPoolCell(pool, window string, remPct int, alerts []stats.AntigravityAlert) string {
	rem := min(100, max(0, remPct))
	sev := alertSeverityFor(pool, window, alerts)
	color := "\033[32m"
	marker := ""
	switch sev {
	case "crit":
		color = "\033[1;31m"
		marker = "×"
	case "warn":
		color = "\033[1;33m"
		marker = "!"
	}
	return r.ansi(color) + fmt.Sprintf("%s %3d%%%s", RenderPoolBar(rem, 8), rem, marker) + r.ansi("\033[0m")
}

func (r *Renderer) formatAntigravityAlertBanner(alerts []stats.AntigravityAlert, now time.Time) string {
	if len(alerts) == 0 {
		return ""
	}
	best := alerts[0]
	for _, a := range alerts[1:] {
		if a.Severity == "crit" && best.Severity != "crit" {
			best = a
			continue
		}
		if a.Severity == best.Severity && a.UsedPercent > best.UsedPercent {
			best = a
		}
	}
	poolName := formatPoolGroupName(best.GroupName)
	resetStr := formatResetCountdown(best.ResetTime, now)
	if best.Severity == "crit" {
		return r.ansi("\033[1;31m") + "[CRIT]" + r.ansi("\033[0m") +
			fmt.Sprintf(" %s %s at %d%% used (%s)", poolName, best.Window, best.UsedPercent, resetStr)
	}
	return r.ansi("\033[1;33m") + "[WARN]" + r.ansi("\033[0m") +
		fmt.Sprintf(" %s %s at %d%% used (%s)", poolName, best.Window, best.UsedPercent, resetStr)
}

package tui

import (
	"math"
	"sort"
	"strings"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
)

// modelOrder pairs an immutable model view record with its sorting score.
type modelOrder struct {
	m      stats.ModelView
	score  float64
	rank   int
	active bool
}

// antigravityPoolRank groups Antigravity models to mirror the quota pool rows:
// 0 = Gemini (the core family), 1 = every other provider. Matching on the
// Gemini family keeps the rule future-proof: new third-party models group
// after Gemini automatically, without maintaining a vendor list.
func antigravityPoolRank(name string) int {
	if strings.Contains(strings.ToLower(name), "gemini") {
		return 0
	}
	return 1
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
func computeLayoutBudget(h int, density DensityMode, proxyCount, agyCount, agyPoolLines int, hasHealthAlert bool) layoutBudget {
	if h <= 0 {
		h = MinTermRows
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
			fixed++ // 1-line idle banner
		} else {
			fixed += 2 // section header + table header
			if t >= tierStandard {
				fixed++ // burn sparkline / runway / cache / thk subline
			}
		}

		// Antigravity section fixed lines
		if agyCount == 0 && agyPoolLines == 0 {
			fixed++ // 1-line idle banner
		} else {
			fixed += 1 + agyPoolLines // section header + official pool bars (or unavailable notice)
			if agyCount > 0 {
				fixed++ // burn table header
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
		minNeeded++
	}
	for rem < minNeeded && tier > tierCompact {
		tier--
		b, rem = calc(tier)
		minNeeded = 0
		if proxyCount > 0 {
			minNeeded += b.proxyLineCost
		}
		if agyCount > 0 {
			minNeeded++
		}
	}
	rem = max(0, rem)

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
				proxyShareLines = max(minProxyLines, min(rem-minAgyLines, proxyShareLines))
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
	b := computeLayoutBudget(h, DensityAuto, 20, 0, 0, false)
	return max(1, b.proxyRows)
}

// frameLayout holds the single-source-of-truth layout inputs and computed row budget
// shared by RenderActiveDashboard and ResolveSectionScrollBounds.
type frameLayout struct {
	height       int
	now          time.Time
	proxyModels  []stats.ModelView
	agyModels    []stats.ModelView
	throttled    bool
	spend10mWarn bool
	budget       layoutBudget
}

func resolveFrameLayout(snap stats.DashboardSnapshot, view ViewSnapshot, termHeight int, now time.Time) frameLayout {
	h := termHeight
	if h <= 0 {
		h = MinTermRows
	}
	if now.IsZero() {
		now = time.Now()
	}

	proxyModels := snap.ProxyModels
	agyModels := snap.AntigravityModels

	visibleGroups := selectVisibleQuotaGroups(snap.AntigravityQuotas.Groups)
	agyPoolLines := 0
	if snap.AntigravityQuotas.Available && len(visibleGroups) > 0 {
		agyPoolLines = min(2, len(visibleGroups))
	} else if len(agyModels) > 0 {
		agyPoolLines = 1
	}

	throttled := snap.Total429 > 0 && !snap.Last429Time.IsZero() && now.Sub(snap.Last429Time) < 5*time.Minute
	spend10mWarn := snap.Spend10mWarnUSD > 0 && !strings.EqualFold(strings.TrimSpace(snap.Profile), "free") && snap.Spend10mUSD >= snap.Spend10mWarnUSD
	hasHealthAlert := throttled || snap.HasDeprecatedModels || strings.TrimSpace(snap.LastClientError) != "" || strings.TrimSpace(snap.ConfigWarning) != "" || spend10mWarn
	budget := computeLayoutBudget(h, view.Density, len(proxyModels), len(agyModels), agyPoolLines, hasHealthAlert)

	return frameLayout{
		height:       h,
		now:          now,
		proxyModels:  proxyModels,
		agyModels:    agyModels,
		throttled:    throttled,
		spend10mWarn: spend10mWarn,
		budget:       budget,
	}
}

// ResolveSectionScrollBounds returns the focused section's exact item count and visible page size
// for the given dashboard snapshot, view state, and terminal height.
func ResolveSectionScrollBounds(snap stats.DashboardSnapshot, view ViewSnapshot, termHeight int, now time.Time) (totalItems, pageSize int) {
	frame := resolveFrameLayout(snap, view, termHeight, now)
	if view.FocusSection == SectionAntigravity {
		return len(frame.agyModels), max(1, frame.budget.agyRows)
	}
	return len(frame.proxyModels), max(1, frame.budget.proxyRows)
}

// ClampScrollOffset bounds a model viewport scroll offset to [0, max(0, totalItems-pageSize)].
func ClampScrollOffset(offset, totalItems, pageSize int) int {
	pageSize = max(1, pageSize)
	maxOffset := max(0, totalItems-pageSize)
	return min(maxOffset, max(0, offset))
}

func sortModelViews(models []stats.ModelView, sortBy string) []modelOrder {
	ordered := make([]modelOrder, 0, len(models))
	for _, m := range models {
		score := float64(m.TotalTokens)
		switch sortBy {
		case config.SortByRequests:
			score = float64(m.TotalReqs)
		case config.SortByCost:
			score = m.SpendUSD
		}
		ordered = append(ordered, modelOrder{m: m, score: score})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		if ordered[i].m.TotalTokens != ordered[j].m.TotalTokens {
			return ordered[i].m.TotalTokens > ordered[j].m.TotalTokens
		}
		return ordered[i].m.Name < ordered[j].m.Name
	})
	return ordered
}

func sortAntigravityViews(models []stats.ModelView, sortBy string) []modelOrder {
	ordered := make([]modelOrder, 0, len(models))
	for _, m := range models {
		isActive := m.Window5hTokens > 0 || m.Window5hTurns > 0
		toks := m.Window5hTokens
		turns := m.Window5hTurns
		if !isActive {
			toks = m.Window7dTokens
			turns = m.Window7dTurns
		}
		score := float64(toks)
		switch sortBy {
		case config.SortByRequests:
			score = float64(turns)
		case config.SortByCost:
			score = m.SpendUSD
		}
		ordered = append(ordered, modelOrder{
			m:      m,
			score:  score,
			rank:   antigravityPoolRank(m.Name),
			active: isActive,
		})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].rank != ordered[j].rank {
			return ordered[i].rank < ordered[j].rank
		}
		if ordered[i].active != ordered[j].active {
			return ordered[i].active
		}
		if ordered[i].score != ordered[j].score {
			return ordered[i].score > ordered[j].score
		}
		if ordered[i].m.Window7dTokens != ordered[j].m.Window7dTokens {
			return ordered[i].m.Window7dTokens > ordered[j].m.Window7dTokens
		}
		return ordered[i].m.Name < ordered[j].m.Name
	})
	return ordered
}

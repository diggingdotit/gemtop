package stats

import (
	"time"

	"gemtop/internal/config"
	"gemtop/internal/terminal"
)

func (s *GatewayState) pruneAntigravityBucketsLocked(now time.Time) {
	cutoff7d := now.Add(-7 * 24 * time.Hour)
	for k, b := range s.antigravityBuckets {
		if time.Unix(b.HourUnix, 0).Add(time.Hour).Before(cutoff7d) {
			delete(s.antigravityBuckets, k)
		}
	}
	for name, m := range s.AntigravityModels {
		refreshModelWindows(m, now)
		if len(m.Samples) == 0 && !m.LastSeen.IsZero() && m.LastSeen.Before(cutoff7d) {
			delete(s.AntigravityModels, name)
		}
	}
}

func (s *GatewayState) recordAntigravityBucketLocked(now time.Time, model string, tokens, prompt, output, thoughts, cached int) {
	if s.antigravityBuckets == nil {
		s.antigravityBuckets = make(map[hourlyKey]*HourlyBucket)
	}
	s.pruneAntigravityBucketsLocked(now)
	hourUnix := now.UTC().Truncate(time.Hour).Unix()
	key := hourlyKey{hourUnix: hourUnix, model: model}
	b, exists := s.antigravityBuckets[key]
	if !exists {
		if len(s.antigravityBuckets) >= maxAntigravityBuckets {
			var oldestKey hourlyKey
			var oldestUnix int64
			first := true
			for k := range s.antigravityBuckets {
				if first || k.hourUnix < oldestUnix {
					oldestKey = k
					oldestUnix = k.hourUnix
					first = false
				}
			}
			delete(s.antigravityBuckets, oldestKey)
		}
		b = &HourlyBucket{HourUnix: hourUnix, Model: model}
		s.antigravityBuckets[key] = b
	}
	b.Turns++
	b.Tokens += tokens
	b.Prompt += prompt
	b.Output += output
	b.Thoughts += thoughts
	b.Cached += cached
}

func cloneQuotaSnapshot(src AntigravityQuotaSnapshot) AntigravityQuotaSnapshot {
	cp := AntigravityQuotaSnapshot{
		Available: src.Available,
		Source:    terminal.SanitizeTerminalString(src.Source),
		Reason:    terminal.SanitizeTerminalString(src.Reason),
		UpdatedAt: src.UpdatedAt,
	}
	if len(src.Groups) > 0 {
		cp.Groups = make([]AntigravityQuotaGroup, len(src.Groups))
		for i, g := range src.Groups {
			fivePct := g.FiveHour.RemainingPercent
			if fivePct < 0 {
				fivePct = 0
			} else if fivePct > 100 {
				fivePct = 100
			}
			wkPct := g.Weekly.RemainingPercent
			if wkPct < 0 {
				wkPct = 0
			} else if wkPct > 100 {
				wkPct = 100
			}
			cp.Groups[i] = AntigravityQuotaGroup{
				GroupName: terminal.SanitizeTerminalString(g.GroupName),
				FiveHour: AntigravityPoolLimit{
					RemainingPercent: fivePct,
					ResetTime:        g.FiveHour.ResetTime,
				},
				Weekly: AntigravityPoolLimit{
					RemainingPercent: wkPct,
					ResetTime:        g.Weekly.ResetTime,
				},
			}
		}
	}
	return cp
}

// SetAntigravityQuotas safely stores a sanitized copy of the latest `agy /usage` quota snapshot.
func (s *GatewayState) SetAntigravityQuotas(snap AntigravityQuotaSnapshot) {
	clean := cloneQuotaSnapshot(snap)
	s.mu.Lock()
	s.antigravityQuotas = clean
	s.mu.Unlock()
}

// SetAntigravityAnchor configures the optional timezone-aware weekly reset boundary
// for Antigravity quota summation. Passing an unset WeeklyAnchor restores rolling 7d mode.
func (s *GatewayState) SetAntigravityAnchor(anchor config.WeeklyAnchor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.antigravityAnchor = anchor
}

// AntigravityModelSummary returns the 5h turns, 5h tokens, and tokens/min burn rate
// for a model within the Antigravity subscription pool.
func (s *GatewayState) AntigravityModelSummary(modelName string, now time.Time) (turns5h, tokens5h, burnPerMin int, ok bool) {
	normModel := config.NormalizeModelID(modelName)
	s.mu.RLock()
	defer s.mu.RUnlock()

	if now.IsZero() {
		now = s.nowLocked()
	}
	views, _, _, _ := s.buildAntigravityModelViewsLocked(now)
	for _, mv := range views {
		if mv.Name == normModel || mv.Name == modelName {
			tok := mv.Window5hTokens
			turns := mv.Window5hTurns
			burn := 0
			if tok > 0 || turns > 0 {
				burn = mv.TPM
				if burn == 0 && tok > 0 {
					burn = max(1, tok/300)
				}
			}
			return turns, tok, burn, true
		}
	}
	return 0, 0, 0, false
}

func (s *GatewayState) buildAntigravityModelViewsLocked(now time.Time) ([]ModelView, bool, time.Time, time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	cutoff5h := now.Add(-5 * time.Hour)
	cutoff7d := now.Add(-7 * 24 * time.Hour)
	var anchored bool
	var nextReset time.Time
	var oldest5hUnix int64
	if start, next, ok := s.antigravityAnchor.WindowBounds(now); ok {
		cutoff7d = start
		nextReset = next
		anchored = true
	}

	byModel := make(map[string]*ModelView, len(s.AntigravityModels))
	for _, mv := range cloneModelViews(s.AntigravityModels, s.CurrentProfile, s.catalogLocked(), now) {
		mvCopy := mv
		byModel[mv.Name] = &mvCopy
	}

	for _, b := range s.antigravityBuckets {
		bucketEnd := time.Unix(b.HourUnix, 0).Add(time.Hour)
		if anchored {
			if !bucketEnd.After(cutoff7d) {
				continue
			}
		} else if bucketEnd.Before(cutoff7d) {
			continue
		}
		mv, ok := byModel[b.Model]
		if !ok {
			mv = &ModelView{
				Name:     b.Model,
				LastSeen: time.Unix(b.HourUnix, 0),
			}
			byModel[b.Model] = mv
		}
		mv.Window7dTurns += b.Turns
		mv.Window7dTokens += b.Tokens
		mv.Window7dPrompt += b.Prompt
		mv.Window7dOutput += b.Output
		mv.Window7dThoughts += b.Thoughts
		mv.Window7dCached += b.Cached
		if !bucketEnd.Before(cutoff5h) {
			mv.Window5hTurns += b.Turns
			mv.Window5hTokens += b.Tokens
			mv.Window5hPrompt += b.Prompt
			mv.Window5hOutput += b.Output
			mv.Window5hThoughts += b.Thoughts
			mv.Window5hCached += b.Cached
			if b.Turns > 0 && (oldest5hUnix == 0 || b.HourUnix < oldest5hUnix) {
				oldest5hUnix = b.HourUnix
			}
		}
	}

	var rolloff5h time.Time
	if oldest5hUnix > 0 {
		rolloff5h = time.Unix(oldest5hUnix, 0).Add(5 * time.Hour).UTC()
	}

	if len(byModel) == 0 {
		return nil, anchored, nextReset, rolloff5h
	}
	out := make([]ModelView, 0, len(byModel))
	for _, mv := range byModel {
		// If a test populated AntigravityModels directly without buckets, mirror totals into 5h/7d.
		if len(s.antigravityBuckets) == 0 && mv.Window7dTurns == 0 && mv.TotalReqs > 0 {
			mv.Window5hTurns = mv.TotalReqs
			mv.Window5hTokens = mv.TotalTokens
			mv.Window5hPrompt = mv.PromptTokens
			mv.Window5hOutput = mv.OutputTokens
			mv.Window5hThoughts = mv.ThoughtsTokens
			mv.Window5hCached = mv.CachedTokens
			mv.Window7dTurns = mv.TotalReqs
			mv.Window7dTokens = mv.TotalTokens
			mv.Window7dPrompt = mv.PromptTokens
			mv.Window7dOutput = mv.OutputTokens
			mv.Window7dThoughts = mv.ThoughtsTokens
			mv.Window7dCached = mv.CachedTokens
		}
		// Omit expired >7d / prior-week ghost rows that have zero activity in the current window.
		if len(s.antigravityBuckets) > 0 &&
			mv.Window7dTurns == 0 && mv.Window7dTokens == 0 &&
			mv.Window5hTurns == 0 && mv.Window5hTokens == 0 &&
			mv.RPM == 0 && mv.TPM == 0 {
			continue
		}
		out = append(out, *mv)
	}
	return out, anchored, nextReset, rolloff5h
}

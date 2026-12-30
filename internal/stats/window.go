package stats

import (
	"math"
	"strconv"
	"strings"
	"time"

	"gemtop/internal/config"
)

func recordModelSampleLocked(models map[string]*ModelStats, cleanModel string, now time.Time, hasUsage bool, prompt, output, thoughts, toolUsePrompt, cached, tokensAdded int, spendUSD, savedUSD float64) {
	m, exists := models[cleanModel]
	if !exists {
		// Bounded model map cardinality prevents memory exhaustion.
		if len(models) >= maxTrackedModels {
			var oldestName string
			var oldestTime time.Time
			for name, existingModel := range models {
				if oldestName == "" || existingModel.LastSeen.Before(oldestTime) {
					oldestName = name
					oldestTime = existingModel.LastSeen
				}
			}
			delete(models, oldestName)
		}

		m = &ModelStats{
			Name:    cleanModel,
			Samples: make([]RequestSample, 0),
		}
		models[cleanModel] = m
	}

	m.LastSeen = now
	m.TotalReqs++
	m.RPD++

	uncachedPrompt := max(0, prompt-cached)
	if hasUsage {
		m.TotalTokens += tokensAdded
		m.PromptTokens += prompt
		m.OutputTokens += output
		m.ThoughtsTokens += thoughts
		m.ToolUsePromptTokens += toolUsePrompt
		m.CachedTokens += cached
		m.SpendUSD += spendUSD
		m.SavedUSD += savedUSD
	}

	sample := RequestSample{
		Timestamp:      now,
		Tokens:         tokensAdded,
		UncachedPrompt: uncachedPrompt,
		CachedTokens:   cached,
		OutputTokens:   output,
		ThoughtsTokens: thoughts,
		SpendUSD:       spendUSD,
		SavedUSD:       savedUSD,
	}
	m.Samples = append(m.Samples, sample)

	// Refresh live 60-second RPM/TPM/$/hr, 5m churn, and 10m spend immediately so OnCompletionWithSource (-plain mode) never logs stale 0s.
	refreshModelWindows(m, now)
}

func refreshModelWindows(m *ModelStats, now time.Time) {
	cutoff60s := now.Add(-60 * time.Second)
	cutoff10m := now.Add(-10 * time.Minute)
	// 3-minute baseline window [now-4m, now-1m] compared against the most recent 1m for churn %.
	cutoffPrior3m := now.Add(-4 * time.Minute)

	valid10m := m.Samples[:0]
	rpm := 0
	tpm := 0
	recent1mTokens := 0
	prior3mTokens := 0
	var spend1m float64
	var spend10m float64

	for _, samp := range m.Samples {
		if !samp.Timestamp.After(cutoff10m) {
			continue
		}
		valid10m = append(valid10m, samp)
		spend10m += samp.SpendUSD

		if samp.Timestamp.After(cutoff60s) {
			rpm++
			tpm += samp.Tokens
			spend1m += samp.SpendUSD
			recent1mTokens += samp.Tokens
		} else if samp.Timestamp.After(cutoffPrior3m) {
			prior3mTokens += samp.Tokens
		}
	}

	m.Samples = valid10m
	m.RPM = rpm
	m.TPM = tpm
	m.CostPerHourUSD = spend1m * 60.0
	m.Spend10mUSD = spend10m
	if rpm > m.PeakRPM {
		m.PeakRPM = rpm
	}
	if tpm > m.PeakTPM {
		m.PeakTPM = tpm
	}

	priorAvgPerMin := float64(prior3mTokens) / 3.0
	if priorAvgPerMin > 0 {
		m.ChurnPercent = ((float64(recent1mTokens) - priorAvgPerMin) / priorAvgPerMin) * 100.0
	} else if recent1mTokens > 0 {
		m.ChurnPercent = 100.0
	} else {
		m.ChurnPercent = 0.0
	}
}

func recalculateModelMap(models map[string]*ModelStats, now time.Time) {
	for _, m := range models {
		refreshModelWindows(m, now)
	}
}

func cloneModelViews(src map[string]*ModelStats, activeProfile string, cat PricingAndDeprecationCatalog, now time.Time) []ModelView {
	if len(src) == 0 {
		return nil
	}
	if cat == nil {
		cat = config.NewDefaultCatalog()
	}
	cutoff5m := now.Add(-5 * time.Minute)
	isFree := strings.EqualFold(strings.TrimSpace(activeProfile), "free")
	out := make([]ModelView, 0, len(src))
	for _, m := range src {
		var histCopy []RequestSample
		for _, samp := range m.Samples {
			if samp.Timestamp.After(cutoff5m) {
				histCopy = append(histCopy, samp)
			}
		}
		spendUSD := m.SpendUSD
		savedUSD := m.SavedUSD
		spend10m := m.Spend10mUSD
		costPerHr := m.CostPerHourUSD
		if isFree {
			spendUSD = 0
			spend10m = 0
			costPerHr = 0
			uncached := max(0, m.PromptTokens-m.CachedTokens)
			_, savedUSD = cat.EstimateTokenCostUSD("free", m.Name, uncached, m.CachedTokens, m.OutputTokens)
		} else if spendUSD == 0 && m.TotalTokens > 0 {
			// Restored same-day DiskState or synthetic test structs may lack cached spend fields.
			uncached := max(0, m.PromptTokens-m.CachedTokens)
			if m.PromptTokens == 0 && m.OutputTokens == 0 {
				uncached = m.TotalTokens
			}
			spendUSD, savedUSD = cat.EstimateTokenCostUSD(activeProfile, m.Name, uncached, m.CachedTokens, m.OutputTokens)
		}
		out = append(out, ModelView{
			Name:                m.Name,
			LastSeen:            m.LastSeen,
			TotalReqs:           m.TotalReqs,
			TotalTokens:         m.TotalTokens,
			PromptTokens:        m.PromptTokens,
			OutputTokens:        m.OutputTokens,
			ThoughtsTokens:      m.ThoughtsTokens,
			ToolUsePromptTokens: m.ToolUsePromptTokens,
			CachedTokens:        m.CachedTokens,
			SpendUSD:            spendUSD,
			SavedUSD:            savedUSD,
			Spend10mUSD:         spend10m,
			CostPerHourUSD:      costPerHr,
			RPM:                 m.RPM,
			TPM:                 m.TPM,
			PeakRPM:             m.PeakRPM,
			PeakTPM:             m.PeakTPM,
			RPD:                 m.RPD,
			ChurnPercent:        m.ChurnPercent,
			History5m:           histCopy,
		})
	}
	return out
}

// ComputeModelRunway estimates time or requests remaining before hitting RPM, TPM, or RPD saturation
// at the current rolling velocity. Returns a short status label ("SAFE", "19m TPM", "5req RPD", etc.),
// numeric estimated minutes (<=0 when already saturated or -1 when SAFE), and bottleneck dimension.
func ComputeModelRunway(mv ModelView, lim config.ModelLimits) (text string, minutes float64, bottleneck string) {
	if lim.TPM > 0 && mv.TPM >= lim.TPM {
		return "0m TPM", 0, "TPM"
	}
	if lim.RPM > 0 && mv.RPM >= lim.RPM {
		return "0m RPM", 0, "RPM"
	}
	if lim.RPD > 0 && mv.RPD >= lim.RPD {
		return "0req RPD", 0, "RPD"
	}

	bestMin := math.Inf(1)
	bestText := "SAFE"
	bestDim := ""

	if lim.RPD > 0 {
		remReq := max(0, lim.RPD-mv.RPD)
		if mv.RPM > 0 {
			rpdMin := float64(remReq) / float64(mv.RPM)
			if rpdMin < 60.0 && rpdMin < bestMin {
				bestMin = rpdMin
				bestDim = "RPD"
				mInt := max(1, int(math.Ceil(rpdMin)))
				bestText = formatRunwayMins(mInt, "RPD")
			}
		} else if remReq <= 25 {
			bestMin = float64(remReq)
			bestDim = "RPD"
			bestText = formatRunwayReqs(remReq)
		}
	}

	churnFactor := 1.0
	if mv.ChurnPercent > 0 {
		churnFactor += mv.ChurnPercent / 100.0
	}

	if lim.TPM > 0 && mv.TPM > 0 {
		tpmRatio := float64(mv.TPM) / float64(lim.TPM)
		if tpmRatio >= 0.25 {
			mins := ((1.0 - tpmRatio) / tpmRatio) * 20.0 / churnFactor
			if mins < 60.0 && mins < bestMin {
				bestMin = mins
				bestDim = "TPM"
				mInt := max(1, int(math.Round(mins)))
				bestText = formatRunwayMins(mInt, "TPM")
			}
		}
	}

	if lim.RPM > 0 && mv.RPM > 0 {
		rpmRatio := float64(mv.RPM) / float64(lim.RPM)
		if rpmRatio >= 0.25 {
			mins := ((1.0 - rpmRatio) / rpmRatio) * 20.0 / churnFactor
			if mins < 60.0 && mins < bestMin {
				bestMin = mins
				bestDim = "RPM"
				mInt := max(1, int(math.Round(mins)))
				bestText = formatRunwayMins(mInt, "RPM")
			}
		}
	}

	if bestDim == "" {
		return "SAFE", -1, ""
	}
	return bestText, bestMin, bestDim
}

func formatRunwayMins(mins int, dim string) string {
	return strconv.Itoa(mins) + "m " + dim
}

func formatRunwayReqs(reqs int) string {
	return strconv.Itoa(reqs) + "req RPD"
}

package config

import (
	"math"
	"strings"
)

func clonePricingMap(src map[string]ModelPricing) map[string]ModelPricing {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]ModelPricing, len(src))
	for k, v := range src {
		norm := NormalizeModelID(k)
		if norm == "" {
			continue
		}
		if v.InputPer1M < 0 {
			v.InputPer1M = 0
		}
		if v.CachedInputPer1M < 0 {
			v.CachedInputPer1M = 0
		}
		if v.OutputPer1M < 0 {
			v.OutputPer1M = 0
		}
		dst[norm] = v
	}
	return dst
}

// GetPricingForModel resolves USD per-1M token pricing for a model using exact match,
// longest <key>-* prefix match, deprecated replacement fallback, or Neon baseline rates.
func GetPricingForModel(modelName string) ModelPricing {
	normModel := NormalizeModelID(modelName)

	profilesLock.RLock()
	defer profilesLock.RUnlock()

	if p, ok := lookupModelOrPrefix(pricingCatalog, normModel); ok {
		return p
	}
	if p, ok := lookupModelOrPrefix(embeddedDefaultPricing, normModel); ok {
		return p
	}
	if info, dep := LookupDeprecatedModel(normModel); dep && info.Replacement != "" {
		repNorm := NormalizeModelID(info.Replacement)
		if p, ok := lookupModelOrPrefix(pricingCatalog, repNorm); ok {
			return p
		}
		if p, ok := lookupModelOrPrefix(embeddedDefaultPricing, repNorm); ok {
			return p
		}
	}
	if p, ok := lookupModelOrPrefix(embeddedDefaultPricing, "gemini-4-neon"); ok {
		return p
	}
	return ModelPricing{InputPer1M: 3.00, CachedInputPer1M: 0.15, OutputPer1M: 15.00}
}

// EstimateTokenCostUSD computes USD spend and savings for a single token payload.
// On the free profile, spendUSD is $0.00 and savedUSD reflects the full API list value saved.
// On paid/custom profiles, savedUSD tracks prompt-cache savings relative to uncached input pricing.
func EstimateTokenCostUSD(profileName, modelName string, uncachedPrompt, cachedPrompt, outputIncludingThoughts int) (spendUSD, savedUSD float64) {
	if uncachedPrompt < 0 {
		uncachedPrompt = 0
	}
	if cachedPrompt < 0 {
		cachedPrompt = 0
	}
	if outputIncludingThoughts < 0 {
		outputIncludingThoughts = 0
	}
	rate := GetPricingForModel(modelName)
	uncachedUSD := (float64(uncachedPrompt) / 1_000_000.0) * rate.InputPer1M
	cachedUSD := (float64(cachedPrompt) / 1_000_000.0) * rate.CachedInputPer1M
	outputUSD := (float64(outputIncludingThoughts) / 1_000_000.0) * rate.OutputPer1M
	fullUncachedListUSD := (float64(uncachedPrompt+cachedPrompt) / 1_000_000.0) * rate.InputPer1M

	if strings.EqualFold(strings.TrimSpace(profileName), "free") {
		return 0, fullUncachedListUSD + outputUSD
	}
	cacheSaved := math.Max(0, ((float64(cachedPrompt)/1_000_000.0)*rate.InputPer1M)-cachedUSD)
	return uncachedUSD + cachedUSD + outputUSD, cacheSaved
}

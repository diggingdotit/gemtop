package config

import (
	"sort"
	"strconv"
	"strings"
)

// DeprecatedModelInfo describes an explicitly deprecated or retired model identifier
// and its recommended active replacement (when applicable).
type DeprecatedModelInfo struct {
	Replacement     string
	Reason          string
	MatchPrefix     bool
	ExcludePrefixes []string
}

// KnownDeprecatedModels maps explicitly retired or deprecated model IDs (including same-major
// models, auto-routed legacy endpoints, and unversioned codename aliases) to their recommended
// active replacements.
var KnownDeprecatedModels = map[string]DeprecatedModelInfo{
	"gemini-4-argon": {
		Replacement: "gemini-4-carbon",
		Reason:      "deprecated Gemini 4 model (auto-routes to gemini-4-carbon)",
		MatchPrefix: true,
	},
	"gemini-3.7-flash": {
		Replacement: "gemini-3.8-flash",
		Reason:      "retired Gemini 3.7 Flash alias (auto-routes to gemini-3.8-flash)",
		MatchPrefix: true,
	},
	"gemini-3.5-flash": {
		Replacement:     "gemini-3.6-flash",
		Reason:          "retired Gemini 3.5 Flash alias (auto-routes to gemini-3.6-flash)",
		MatchPrefix:     true,
		ExcludePrefixes: []string{"gemini-3.5-flash-lite"},
	},
	"gemini-3.1-flash-lite": {
		Replacement:     "gemini-3.5-flash-lite",
		Reason:          "deprecated Gemini 3.1 Flash-Lite model",
		MatchPrefix:     true,
		ExcludePrefixes: []string{"gemini-3.1-flash-lite-image"},
	},
	"gemini-3.1-flash-lite-preview": {
		Replacement: "gemini-3.5-flash-lite",
		Reason:      "retired Gemini 3.1 Flash-Lite preview model",
		MatchPrefix: true,
	},
	"gemini-3-pro-preview": {
		Replacement: "gemini-3.1-pro-preview",
		Reason:      "retired Gemini 3.0 Pro preview model",
		MatchPrefix: true,
	},
	"gemini-2.5-pro": {
		Replacement:     "gemini-3.8-flash",
		Reason:          "deprecated Gemini 2.5 Pro model (auto-routes to gemini-3.8-flash)",
		MatchPrefix:     true,
		ExcludePrefixes: []string{"gemini-2.5-pro-preview-tts"},
	},
	"gemini-2.5-computer-use-preview": {
		Replacement: "gemini-3.8-flash",
		Reason:      "retired Gemini 2.5 Computer Use preview model",
		MatchPrefix: true,
	},
	"gemini-2.5-flash": {
		Replacement: "gemini-3.5-flash-lite",
		Reason:      "deprecated Gemini 2.5 Flash model (auto-routes to gemini-3.5-flash-lite)",
		MatchPrefix: true,
		ExcludePrefixes: []string{
			"gemini-2.5-flash-lite",
			"gemini-2.5-flash-image",
			"gemini-2.5-flash-native-audio",
			"gemini-2.5-flash-preview-tts",
		},
	},
	"gemini-2.5-flash-lite-preview": {
		Replacement: "gemini-3.5-flash-lite",
		Reason:      "retired Gemini 2.5 Flash-Lite preview model",
		MatchPrefix: true,
	},
	"gemini-2.0-flash": {
		Replacement:     "gemini-3.6-flash",
		Reason:          "retired Gemini 2.0 Flash model",
		MatchPrefix:     true,
		ExcludePrefixes: []string{"gemini-2.0-flash-lite"},
	},
	"gemini-2.0-flash-lite": {
		Replacement: "gemini-3.5-flash-lite",
		Reason:      "retired Gemini 2.0 Flash-Lite model",
		MatchPrefix: true,
	},
	"gemini-pro":         {Replacement: "gemini-4-carbon", Reason: "retired Gemini 1.0 Pro alias", MatchPrefix: false},
	"gemini-pro-vision":  {Replacement: "gemini-4-neon", Reason: "retired Gemini 1.0 Pro Vision alias", MatchPrefix: true},
	"gemini-ultra":       {Replacement: "gemini-4-carbon", Reason: "retired Gemini 1.0 Ultra alias", MatchPrefix: false},
	"text-embedding-004": {Replacement: "gemini-embedding-001", Reason: "deprecated text embedding model", MatchPrefix: true},
	"embedding-001":      {Replacement: "gemini-embedding-001", Reason: "retired legacy embedding model", MatchPrefix: false},
	"aqa":                {Replacement: "gemini-4-hydrogen", Reason: "retired AQA model", MatchPrefix: false},
	"chat-bison":         {Replacement: "gemini-4-hydrogen", Reason: "retired PaLM 2 chat model", MatchPrefix: true},
	"text-bison":         {Replacement: "gemini-4-hydrogen", Reason: "retired PaLM 2 text model", MatchPrefix: true},
	"codechat-bison":     {Replacement: "gemini-4-carbon", Reason: "retired Codey chat model", MatchPrefix: true},
	"code-bison":         {Replacement: "gemini-4-carbon", Reason: "retired Codey completion model", MatchPrefix: true},
}

// knownActiveSubminorPrefixes lists official active preview and specialized multimodal models
// whose minor number sits below their major generation's GA floor (e.g., 3.0/3.1 vs 3.5).
// They are exempted only when their major version is >= the baseline's minMajor so they
// automatically age out once the entire major generation is retired.
var knownActiveSubminorPrefixes = []string{
	"gemini-3.1-pro-preview",
	"gemini-3-flash-preview",
	"gemini-3.1-flash-image",
	"gemini-3.1-flash-lite-image",
	"gemini-3-pro-image",
	"gemini-3.1-flash-live-preview",
}

func matchesModelFamilyPrefix(norm, prefix string) bool {
	return norm == prefix || strings.HasPrefix(norm, prefix+"-") || strings.HasPrefix(norm, prefix+"_")
}

type deprecationBaseline struct {
	activeExact     map[string]bool
	minMajor        int
	minMinor        int
	hasBaseline     bool
	minMinorByMajor map[int]int
}

func buildDeprecationBaseline(activeDefaults map[string]Profile) deprecationBaseline {
	b := deprecationBaseline{
		activeExact:     make(map[string]bool),
		minMinorByMajor: make(map[int]int),
	}
	for _, prof := range activeDefaults {
		for mName := range prof.Models {
			mNorm := NormalizeModelID(mName)
			if mNorm == "" {
				continue
			}
			b.activeExact[mNorm] = true
			maj, minor, ok := ParseGeminiVersion(mNorm)
			if !ok {
				continue
			}
			if !b.hasBaseline || maj < b.minMajor || (maj == b.minMajor && minor < b.minMinor) {
				b.minMajor = maj
				b.minMinor = minor
				b.hasBaseline = true
			}
			if curMin, exists := b.minMinorByMajor[maj]; !exists || minor < curMin {
				b.minMinorByMajor[maj] = minor
			}
		}
	}
	return b
}

// ParseGeminiVersion extracts the (major, minor) generation numbers from a Gemini model ID
// (e.g., (4, 0, true) for "gemini-4-neon", (3, 8, true) for "gemini-3.8-flash",
// (5, 2, true) for "gemini-5.2-pro"). It returns ok=false for non-numeric codenames
// (e.g., "gemini-pro") or other model families (e.g., "text-embedding-004").
func ParseGeminiVersion(modelName string) (major, minor int, ok bool) {
	norm := NormalizeModelID(modelName)
	m := geminiVersionRegex.FindStringSubmatch(norm)
	if len(m) < 2 {
		return 0, 0, false
	}
	maj, err := strconv.Atoi(m[1])
	if err != nil || maj <= 0 {
		return 0, 0, false
	}
	minorVal := 0
	if len(m) >= 3 && m[2] != "" {
		parsedMin, errMin := strconv.Atoi(m[2])
		if errMin != nil || parsedMin < 0 {
			return 0, 0, false
		}
		minorVal = parsedMin
	}
	return maj, minorVal, true
}

// ExtractGeminiMajorVersion extracts the major generation number from a model identifier
// (e.g., returns 4 for "gemini-4-neon", 3 for "gemini-3.8-flash", or 0 if unparseable).
func ExtractGeminiMajorVersion(modelName string) int {
	major, _, ok := ParseGeminiVersion(modelName)
	if !ok {
		return 0
	}
	return major
}

// LookupDeprecatedModel checks whether modelName matches KnownDeprecatedModels (exact or snapshot prefix).
func LookupDeprecatedModel(modelName string) (DeprecatedModelInfo, bool) {
	norm := NormalizeModelID(modelName)
	if norm == "" || norm == ModelIDSystemOrMeta {
		return DeprecatedModelInfo{}, false
	}
	if info, ok := KnownDeprecatedModels[norm]; ok {
		return info, true
	}
	var bestKey string
	var bestInfo DeprecatedModelInfo
	for key, info := range KnownDeprecatedModels {
		if !info.MatchPrefix {
			continue
		}
		if strings.HasPrefix(norm, key+"-") || strings.HasPrefix(norm, key+"_") {
			excluded := false
			for _, ex := range info.ExcludePrefixes {
				if matchesModelFamilyPrefix(norm, ex) {
					excluded = true
					break
				}
			}
			if excluded {
				continue
			}
			if len(key) > len(bestKey) || (len(key) == len(bestKey) && key < bestKey) {
				bestKey = key
				bestInfo = info
			}
		}
	}
	if bestKey != "" {
		return bestInfo, true
	}
	return DeprecatedModelInfo{}, false
}

func evaluateDeprecationWithBaseline(modelName string, b deprecationBaseline) (deprecated bool, replacement string) {
	norm := NormalizeModelID(modelName)
	if norm == "" || norm == ModelIDSystemOrMeta {
		return false, ""
	}
	if info, ok := LookupDeprecatedModel(norm); ok {
		return true, info.Replacement
	}
	if b.activeExact[norm] {
		return false, ""
	}
	maj, minor, ok := ParseGeminiVersion(norm)
	if !ok || !b.hasBaseline {
		return false, ""
	}
	if maj < b.minMajor || (maj == b.minMajor && minor < b.minMinor) {
		return true, ""
	}
	if reqMin, exists := b.minMinorByMajor[maj]; exists && minor < reqMin {
		for _, activePref := range knownActiveSubminorPrefixes {
			if matchesModelFamilyPrefix(norm, activePref) {
				return false, ""
			}
		}
		return true, ""
	}
	return false, ""
}

// EvaluateModelDeprecation evaluates whether modelName is deprecated or legacy relative to
// the provided active default profiles and KnownDeprecatedModels. It supports multi-generation
// active defaults, intra-major minor rollovers, future major versions (e.g., Gemini 5+), and
// unversioned/codename models.
func EvaluateModelDeprecation(modelName string, activeDefaults map[string]Profile) (deprecated bool, replacement string) {
	return evaluateDeprecationWithBaseline(modelName, buildDeprecationBaseline(activeDefaults))
}

// ModelDeprecationInfo reports whether modelName is deprecated or legacy against the catalog's
// embedded active baseline and returns any recommended replacement model ID.
func (c *Catalog) ModelDeprecationInfo(modelName string) (deprecated bool, replacement string) {
	c.mu.RLock()
	baseline := c.embeddedDepBaseline
	c.mu.RUnlock()
	return evaluateDeprecationWithBaseline(modelName, baseline)
}

// IsModelDeprecated reports whether modelName is deprecated or legacy against the catalog's
// embedded active baseline.
func (c *Catalog) IsModelDeprecated(modelName string) bool {
	dep, _ := c.ModelDeprecationInfo(modelName)
	return dep
}

func computeMaxMajor(profs map[string]Profile) int {
	maxMaj := 0
	for _, prof := range profs {
		for mName := range prof.Models {
			if v := ExtractGeminiMajorVersion(mName); v > maxMaj {
				maxMaj = v
			}
		}
	}
	return maxMaj
}

func (c *Catalog) recomputeDriftLocked(profs map[string]Profile) {
	c.driftBaselineMajor = computeMaxMajor(c.embeddedDefaultProfiles)
	seen := make(map[string]bool)
	var offending []string
	for _, prof := range profs {
		for mName := range prof.Models {
			norm := NormalizeModelID(mName)
			if norm == "" || seen[norm] {
				continue
			}
			if dep, _ := evaluateDeprecationWithBaseline(norm, c.embeddedDepBaseline); dep {
				seen[norm] = true
				offending = append(offending, norm)
			}
		}
	}
	sort.Strings(offending)
	c.driftDetected = len(offending) > 0
	c.driftLegacyModels = offending
}

// DriftStatus returns thread-safe, deterministically sorted model drift/deprecation findings.
func (c *Catalog) DriftStatus() (detected bool, legacyModels []string, baselineMajor int) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var cp []string
	if len(c.driftLegacyModels) > 0 {
		cp = append([]string(nil), c.driftLegacyModels...)
	}
	return c.driftDetected, cp, c.driftBaselineMajor
}

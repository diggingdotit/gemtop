package config

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	docProseDepRegex   = regexp.MustCompile("(?i)`([a-z0-9][a-z0-9.\\-_]*)`\\s+(?:is\\s+deprecated|has\\s+been\\s+deprecated|is\\s+retired|was\\s+retired)")
	docBulletModelRe   = regexp.MustCompile("^([ \\t]*)[*\\-]\\s+`([a-zA-Z0-9][a-zA-Z0-9.\\-_]*)`\\s*$")
	docCodeSpanRe      = regexp.MustCompile("`([a-zA-Z0-9][a-zA-Z0-9.\\-_]*)`")
	docHTMLTableRe     = regexp.MustCompile(`(?is)<table\b[^>]*>(.*?)</table>`)
	docHTMLRowRe       = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	docHTMLCellRe      = regexp.MustCompile(`(?is)<t[hd]\b[^>]*>(.*?)</t[hd]>`)
	docHTMLTagRe       = regexp.MustCompile(`<[^>]+>`)
	docAllGeminiSecRe  = regexp.MustCompile(`(?m)^##\s+All\s+Gemini\s+(\d+)\s+models\b.*$`)
	docNextH2Re        = regexp.MustCompile(`(?m)^##\s+`)
	docPricingAnchorRe = regexp.MustCompile(`(?m)^##\s+.*?\{#([a-z0-9][a-z0-9.\-_]*)\}\s*$`)
	docPriceThroughRe  = regexp.MustCompile(`\$([0-9]+(?:\.[0-9]+)?)\s+through\s+([A-Z][a-z]+\s+\d{1,2},\s+\d{4})`)
	docPriceStartingRe = regexp.MustCompile(`\$([0-9]+(?:\.[0-9]+)?)\s+starting\s+([A-Z][a-z]+\s+\d{1,2},\s+\d{4})`)
	docUSDAmountRe     = regexp.MustCompile(`\$([0-9]+(?:\.[0-9]+)?)`)
	docMultiSpaceRe    = regexp.MustCompile(`\s+`)
)

func isActiveShutdownValue(raw string) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	v = strings.Trim(v, "*_` ")
	if v == "" || v == "-" || v == "—" || v == "–" || v == "n/a" || v == "none" || v == "tbd" || v == "active" {
		return true
	}
	if strings.Contains(v, "no shutdown") ||
		strings.Contains(v, "not announced") ||
		strings.Contains(v, "not deprecated") ||
		strings.Contains(v, "no deprecation") {
		return true
	}
	return false
}

// ParseDeprecatedModelsFromDoc extracts deprecated model identifiers and shutdown reasons
// from Google's public Gemini API markdown documentation (prose notices, bulleted model
// lifecycle schedules, and markdown tables).
func ParseDeprecatedModelsFromDoc(markdown string) map[string]string {
	deprecated := make(map[string]string)
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")

	var currentBulletModel string
	currentBulletIndent := -1
	tableShutdownCol := -1

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// 1. Prose deprecation notices (e.g., "`gemini-4-argon` is deprecated").
		for _, m := range docProseDepRegex.FindAllStringSubmatch(line, -1) {
			if len(m) >= 2 {
				norm := NormalizeModelID(m[1])
				if norm != "" {
					deprecated[norm] = trimmed
				}
			}
		}

		// 2. Markdown table parsing.
		if strings.HasPrefix(trimmed, "|") && strings.Count(trimmed, "|") >= 2 {
			currentBulletModel = ""
			cells := strings.Split(strings.Trim(trimmed, "|"), "|")
			isSeparator := true
			for i := range cells {
				cells[i] = strings.TrimSpace(cells[i])
				cellClean := strings.Trim(cells[i], "-: ")
				if cellClean != "" {
					isSeparator = false
				}
			}
			if isSeparator {
				continue
			}

			// Detect header row containing "Model" and a "Shutdown" / "Deprecation" column.
			foundModelHdr := false
			foundShutCol := -1
			for idx, c := range cells {
				lc := strings.ToLower(c)
				if strings.Contains(lc, "model") {
					foundModelHdr = true
				}
				if foundShutCol == -1 && (strings.Contains(lc, "shutdown") || strings.Contains(lc, "discontinu")) {
					foundShutCol = idx
				}
			}
			if foundModelHdr && foundShutCol >= 0 {
				tableShutdownCol = foundShutCol
				continue
			}

			if tableShutdownCol >= 0 && tableShutdownCol < len(cells) && len(cells) > 0 {
				shutVal := cells[tableShutdownCol]
				if !isActiveShutdownValue(shutVal) {
					for _, cm := range docCodeSpanRe.FindAllStringSubmatch(cells[0], -1) {
						if len(cm) >= 2 {
							norm := NormalizeModelID(cm[1])
							if norm != "" {
								deprecated[norm] = shutVal
							}
						}
					}
				}
			}
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			tableShutdownCol = -1
			if strings.HasPrefix(trimmed, "#") {
				currentBulletModel = ""
				currentBulletIndent = -1
			}
			continue
		}

		// 3. Bulleted model schedule entries:
		//    * `gemini-4-argon`
		//      * Release date: ...
		//      * Shutdown date: ...
		if bm := docBulletModelRe.FindStringSubmatch(line); len(bm) >= 3 {
			currentBulletIndent = len(bm[1])
			currentBulletModel = NormalizeModelID(bm[2])
			continue
		}

		if currentBulletModel != "" {
			indent := len(line) - len(strings.TrimLeft(line, " \t"))
			if indent <= currentBulletIndent && (strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "-")) {
				currentBulletModel = ""
				currentBulletIndent = -1
				continue
			}
			if indent > currentBulletIndent {
				lower := strings.ToLower(trimmed)
				if strings.Contains(lower, "shutdown") {
					if colonIdx := strings.IndexByte(trimmed, ':'); colonIdx != -1 {
						val := trimmed[colonIdx+1:]
						if !isActiveShutdownValue(val) {
							deprecated[currentBulletModel] = strings.TrimSpace(val)
						}
					}
				}
			}
		}
	}

	// 4. HTML <table> schedule blocks (e.g., ai.google.dev deprecations.md.txt tables).
	for _, tbl := range docHTMLTableRe.FindAllStringSubmatch(markdown, -1) {
		if len(tbl) < 2 {
			continue
		}
		htmlShutdownCol := -1
		for _, row := range docHTMLRowRe.FindAllStringSubmatch(tbl[1], -1) {
			if len(row) < 2 {
				continue
			}
			rawCells := docHTMLCellRe.FindAllStringSubmatch(row[1], -1)
			if len(rawCells) == 0 {
				continue
			}
			cells := make([]string, len(rawCells))
			for i, rc := range rawCells {
				if len(rc) >= 2 {
					cells[i] = strings.TrimSpace(docHTMLTagRe.ReplaceAllString(rc[1], " "))
				}
			}
			foundModelHdr := false
			foundShutCol := -1
			for idx, c := range cells {
				lc := strings.ToLower(c)
				if strings.Contains(lc, "model") {
					foundModelHdr = true
				}
				if foundShutCol == -1 && (strings.Contains(lc, "shutdown") || strings.Contains(lc, "discontinu")) {
					foundShutCol = idx
				}
			}
			if foundModelHdr && foundShutCol >= 0 {
				htmlShutdownCol = foundShutCol
				continue
			}
			if htmlShutdownCol >= 0 && htmlShutdownCol < len(cells) {
				shutVal := cells[htmlShutdownCol]
				if !isActiveShutdownValue(shutVal) {
					for _, cm := range docCodeSpanRe.FindAllStringSubmatch(rawCells[0][1], -1) {
						if len(cm) >= 2 {
							norm := NormalizeModelID(cm[1])
							if norm != "" {
								deprecated[norm] = shutVal
							}
						}
					}
				}
			}
		}
	}

	return deprecated
}

// DocModelPricing holds parsed standard-tier pricing and Free Tier availability from pricing.md.txt.
type DocModelPricing struct {
	FreeTierAvailable bool
	Pricing           ModelPricing
}

func isSpecializedOrNonGAModel(norm string) bool {
	if !strings.HasPrefix(norm, "gemini-") {
		return true
	}
	excludedSubstrings := []string{
		"-live",
		"-tts",
		"-image",
		"-transcribe",
		"-omni",
		"-nano-banana",
		"-preview",
		"-exp",
		"-robotics",
		"-embedding",
		"-decision",
	}
	for _, sub := range excludedSubstrings {
		if strings.Contains(norm, sub) {
			return true
		}
	}
	return false
}

// ParseActiveGAModelsFromDoc extracts general-purpose GA Gemini model IDs from
// `## All Gemini <N> models` (`N >= 3`) tables in models.md.txt.
func ParseActiveGAModelsFromDoc(markdown string) []string {
	text := strings.ReplaceAll(markdown, "\r\n", "\n")
	matches := docAllGeminiSecRe.FindAllStringSubmatchIndex(text, -1)
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) < 4 {
			continue
		}
		genNum, err := strconv.Atoi(text[m[2]:m[3]])
		if err != nil || genNum < 3 {
			continue
		}
		secStart := m[1]
		secBody := text[secStart:]
		if nxt := docNextH2Re.FindStringIndex(secBody); nxt != nil {
			secBody = secBody[:nxt[0]]
		}
		tbl := docHTMLTableRe.FindStringSubmatch(secBody)
		if len(tbl) < 2 {
			continue
		}
		for _, row := range docHTMLRowRe.FindAllStringSubmatch(tbl[1], -1) {
			if len(row) < 2 {
				continue
			}
			rawCells := docHTMLCellRe.FindAllStringSubmatch(row[1], -1)
			if len(rawCells) < 2 || len(rawCells[1]) < 2 {
				continue
			}
			for _, cm := range docCodeSpanRe.FindAllStringSubmatch(rawCells[1][1], -1) {
				if len(cm) < 2 {
					continue
				}
				norm := NormalizeModelID(cm[1])
				if norm == "" || isSpecializedOrNonGAModel(norm) {
					continue
				}
				seen[norm] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

func parseEffectiveUSD(cell string, now time.Time) (float64, bool) {
	// Evaluate scheduled date-scoped pricing transitions first (e.g.,
	// "$0.75 through December 31, 2026. $1.50 starting January 1, 2027.").
	// Strip storage-price clauses so cache read prices aren't confused with per-hour storage.
	cleaned := cell
	if idx := strings.Index(strings.ToLower(cleaned), "per hour"); idx != -1 {
		// Keep only the portion before the storage price amount preceding "per hour".
		if dollar := strings.LastIndex(cleaned[:idx], "$"); dollar > 0 {
			cleaned = cleaned[:dollar]
		}
	}

	nowDate := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	if sm := docPriceStartingRe.FindStringSubmatch(cleaned); len(sm) == 3 {
		if startDate, err := time.Parse("January 2, 2006", sm[2]); err == nil && !nowDate.Before(startDate) {
			if v, pErr := strconv.ParseFloat(sm[1], 64); pErr == nil {
				return v, true
			}
		}
	}
	if tm := docPriceThroughRe.FindStringSubmatch(cleaned); len(tm) == 3 {
		if endDate, err := time.Parse("January 2, 2006", tm[2]); err == nil && !nowDate.After(endDate) {
			if v, pErr := strconv.ParseFloat(tm[1], 64); pErr == nil {
				return v, true
			}
		}
	}
	if m := docUSDAmountRe.FindStringSubmatch(cleaned); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

// ParseModelPricingFromDoc parses per-model Standard-tier pricing and Free Tier availability
// from pricing.md.txt as of now.
func ParseModelPricingFromDoc(markdown string, now time.Time) map[string]DocModelPricing {
	text := strings.ReplaceAll(markdown, "\r\n", "\n")
	anchors := docPricingAnchorRe.FindAllStringSubmatchIndex(text, -1)
	result := make(map[string]DocModelPricing)

	for i, a := range anchors {
		if len(a) < 4 {
			continue
		}
		modelID := NormalizeModelID(text[a[2]:a[3]])
		if modelID == "" {
			continue
		}
		secStart := a[1]
		secEnd := len(text)
		if i+1 < len(anchors) {
			secEnd = anchors[i+1][0]
		}
		secBody := text[secStart:secEnd]
		if stdIdx := strings.Index(secBody, "Standard"); stdIdx != -1 {
			secBody = secBody[stdIdx:]
		}
		tbl := docHTMLTableRe.FindStringSubmatch(secBody)
		if len(tbl) < 2 {
			continue
		}

		var entry DocModelPricing
		var gotIn, gotOut bool
		for _, row := range docHTMLRowRe.FindAllStringSubmatch(tbl[1], -1) {
			if len(row) < 2 {
				continue
			}
			rawCells := docHTMLCellRe.FindAllStringSubmatch(row[1], -1)
			if len(rawCells) < 3 {
				continue
			}
			c0 := strings.ToLower(strings.TrimSpace(docMultiSpaceRe.ReplaceAllString(docHTMLTagRe.ReplaceAllString(rawCells[0][1], " "), " ")))
			c1 := strings.ToLower(strings.TrimSpace(docMultiSpaceRe.ReplaceAllString(docHTMLTagRe.ReplaceAllString(rawCells[1][1], " "), " ")))
			c2 := strings.TrimSpace(docMultiSpaceRe.ReplaceAllString(docHTMLTagRe.ReplaceAllString(rawCells[2][1], " "), " "))

			switch {
			case strings.Contains(c0, "input price"):
				entry.FreeTierAvailable = !strings.Contains(c1, "not available")
				if v, ok := parseEffectiveUSD(c2, now); ok {
					entry.Pricing.InputPer1M = v
					gotIn = true
				}
			case strings.Contains(c0, "output price"):
				if v, ok := parseEffectiveUSD(c2, now); ok {
					entry.Pricing.OutputPer1M = v
					gotOut = true
				}
			case strings.Contains(c0, "context caching"):
				if v, ok := parseEffectiveUSD(c2, now); ok {
					entry.Pricing.CachedInputPer1M = v
				}
			}
		}
		if gotIn && gotOut {
			result[modelID] = entry
		}
	}
	return result
}

func approxEqualUSD(a, b float64) bool {
	return math.Abs(a-b) <= 0.0005
}

func verifyDefaultConfigCatalogDrift(client *http.Client, modelsURL, deprecationsURL, pricingURL string, now time.Time) ([]string, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(DefaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse DefaultConfigJSON: %w", err)
	}

	modelsDoc, err := fetchBoundedMarkdownDoc(client, modelsURL)
	if err != nil {
		return nil, err
	}
	depDoc, err := fetchBoundedMarkdownDoc(client, deprecationsURL)
	if err != nil {
		return nil, err
	}
	pricingDoc, err := fetchBoundedMarkdownDoc(client, pricingURL)
	if err != nil {
		return nil, err
	}

	deprecatedInDocs := ParseDeprecatedModelsFromDoc(depDoc)
	for k, v := range ParseDeprecatedModelsFromDoc(modelsDoc) {
		if _, exists := deprecatedInDocs[k]; !exists {
			deprecatedInDocs[k] = v
		}
	}

	var findings []string

	// 1. Check for newly launched GA models missing from DefaultConfigJSON.
	gaModels := ParseActiveGAModelsFromDoc(modelsDoc)
	paidModels := cfg.Profiles["paid"].Models
	freeModels := cfg.Profiles["free"].Models
	for _, m := range gaModels {
		if _, isDep := deprecatedInDocs[m]; isDep {
			continue
		}
		if _, hasPrice := cfg.Pricing[m]; !hasPrice {
			findings = append(findings, fmt.Sprintf("new GA model %q missing from DefaultConfigJSON.pricing", m))
		}
		if _, hasPaid := paidModels[m]; !hasPaid {
			findings = append(findings, fmt.Sprintf("new GA model %q missing from DefaultConfigJSON.profiles.paid", m))
		}
	}

	// 2. Check pricing and Free Tier availability for embedded catalog models present in pricing.md.txt.
	docPricing := ParseModelPricingFromDoc(pricingDoc, now)
	pricingKeys := make([]string, 0, len(cfg.Pricing))
	for k := range cfg.Pricing {
		pricingKeys = append(pricingKeys, k)
	}
	sort.Strings(pricingKeys)

	for _, m := range pricingKeys {
		wantPrice := cfg.Pricing[m]
		dp, ok := docPricing[m]
		if !ok {
			continue
		}
		if !approxEqualUSD(wantPrice.InputPer1M, dp.Pricing.InputPer1M) ||
			!approxEqualUSD(wantPrice.CachedInputPer1M, dp.Pricing.CachedInputPer1M) ||
			!approxEqualUSD(wantPrice.OutputPer1M, dp.Pricing.OutputPer1M) {
			findings = append(findings, fmt.Sprintf(
				"pricing drift for %q: embedded (in=$%.3f cached=$%.3f out=$%.3f) != live docs (in=$%.3f cached=$%.3f out=$%.3f)",
				m,
				wantPrice.InputPer1M, wantPrice.CachedInputPer1M, wantPrice.OutputPer1M,
				dp.Pricing.InputPer1M, dp.Pricing.CachedInputPer1M, dp.Pricing.OutputPer1M,
			))
		}
		if _, inFree := freeModels[m]; inFree && !dp.FreeTierAvailable {
			findings = append(findings, fmt.Sprintf("free tier drift for %q: listed in DefaultConfigJSON.profiles.free but marked Not available in live pricing docs", m))
		}
	}

	return findings, nil
}

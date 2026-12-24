package config

import (
	"regexp"
	"strings"
)

var (
	docProseDepRegex = regexp.MustCompile("(?i)`([a-z0-9][a-z0-9.\\-_]*)`\\s+(?:is\\s+deprecated|has\\s+been\\s+deprecated|is\\s+retired|was\\s+retired)")
	docBulletModelRe = regexp.MustCompile("^([ \\t]*)[*\\-]\\s+`([a-zA-Z0-9][a-zA-Z0-9.\\-_]*)`\\s*$")
	docCodeSpanRe    = regexp.MustCompile("`([a-zA-Z0-9][a-zA-Z0-9.\\-_]*)`")
	docHTMLTableRe   = regexp.MustCompile(`(?is)<table\b[^>]*>(.*?)</table>`)
	docHTMLRowRe     = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	docHTMLCellRe    = regexp.MustCompile(`(?is)<t[hd]\b[^>]*>(.*?)</t[hd]>`)
	docHTMLTagRe     = regexp.MustCompile(`<[^>]+>`)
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

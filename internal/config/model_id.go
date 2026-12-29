package config

import "strings"

// NormalizeModelID canonicalizes a model identifier by trimming whitespace, lowercasing,
// stripping optional API resource prefixes ("models/", "tunedModels/") and ":action" suffixes,
// and capping length to MaxModelIDLen.
func NormalizeModelID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "/")
	if strings.HasPrefix(s, "v1beta/") {
		s = strings.TrimPrefix(s, "v1beta/")
	} else if strings.HasPrefix(s, "v1alpha/") {
		s = strings.TrimPrefix(s, "v1alpha/")
	} else if strings.HasPrefix(s, "v1/") {
		s = strings.TrimPrefix(s, "v1/")
	}
	if strings.HasPrefix(s, "models/") {
		s = strings.TrimPrefix(s, "models/")
	} else if strings.HasPrefix(s, "tunedmodels/") {
		s = strings.TrimPrefix(s, "tunedmodels/")
	}
	if idx := strings.IndexByte(s, ':'); idx != -1 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if len(s) > MaxModelIDLen {
		s = s[:MaxModelIDLen]
	}
	return s
}

// IsValidModelID reports whether id is a canonical, non-empty model identifier
// starting with an ASCII letter or digit and containing only [a-z0-9.-_] within MaxModelIDLen.
func IsValidModelID(id string) bool {
	if len(id) == 0 || len(id) > MaxModelIDLen {
		return false
	}
	first := id[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		valid := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '-' || c == '_'
		if !valid {
			return false
		}
	}
	return true
}

// lookupModelOrPrefix resolves normModel in catalog by exact match first, falling back to
// the longest canonical "<key>-*" snapshot prefix match (tie-breaking lexicographically).
func lookupModelOrPrefix[T any](catalog map[string]T, normModel string) (T, bool) {
	var zero T
	if len(catalog) == 0 || normModel == "" {
		return zero, false
	}
	if val, found := catalog[normModel]; found {
		return val, true
	}
	var bestKey string
	var bestVal T
	for key, val := range catalog {
		normKey := NormalizeModelID(key)
		if normKey == "" {
			continue
		}
		if normKey == normModel {
			return val, true
		}
		if strings.HasPrefix(normModel, normKey+"-") {
			if len(normKey) > len(bestKey) || (len(normKey) == len(bestKey) && normKey < bestKey) {
				bestKey = normKey
				bestVal = val
			}
		}
	}
	if bestKey != "" {
		return bestVal, true
	}
	return zero, false
}

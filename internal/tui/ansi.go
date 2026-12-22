package tui

import (
	"regexp"
	"strings"
)

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// StripAnsi removes ANSI escape sequences from string s.
func StripAnsi(s string) string {
	return ansiRegex.ReplaceAllString(s, "")
}

// runeWidth returns the monospace terminal column width of a single non-ANSI rune.
func runeWidth(r rune) int {
	if r < 32 || r == 0x7F || (r >= 0x80 && r <= 0x9F) {
		return 0
	}
	if r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF || (r >= 0x0300 && r <= 0x036F) {
		return 0
	}
	if (r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x2600 && r <= 0x26FF && r != 0x26A0 && r != 0x2600) ||
		(r >= 0x1100 && r <= 0x115F) ||
		(r >= 0x2E80 && r <= 0x303E) ||
		(r >= 0x3040 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF01 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) {
		return 2
	}
	return 1
}

// VisibleWidth calculates the visual monospace column width of a string,
// accounting for ANSI escapes, emojis, wide runes, and zero-width characters.
func VisibleWidth(s string) int {
	clean := StripAnsi(s)
	w := 0
	for _, r := range clean {
		w += runeWidth(r)
	}
	return w
}

// PadRight pads s on the right with spaces to achieve targetWidth visible columns.
func PadRight(s string, targetWidth int) string {
	vw := VisibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-vw)
}

// PadLeft pads s on the left with spaces to achieve targetWidth visible columns.
func PadLeft(s string, targetWidth int) string {
	vw := VisibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return strings.Repeat(" ", targetWidth-vw) + s
}

// TruncateVisible truncates string s to a maximum visible width using runeWidth,
// preserving ANSI sequences and resetting active SGR formatting on truncation.
func TruncateVisible(s string, maxVisible int) string {
	if maxVisible <= 0 {
		return ""
	}
	if VisibleWidth(s) <= maxVisible {
		return s
	}
	var out strings.Builder
	currW := 0
	inEsc := false
	sawAnsi := false
	for _, r := range s {
		if r == 0x1b {
			inEsc = true
			sawAnsi = true
			out.WriteRune(r)
			continue
		}
		if inEsc {
			out.WriteRune(r)
			if r != '[' && r >= 0x40 && r <= 0x7E {
				inEsc = false
			}
			continue
		}
		rw := runeWidth(r)
		if currW+rw > maxVisible {
			break
		}
		out.WriteRune(r)
		currW += rw
	}
	if sawAnsi {
		out.WriteString("\033[0m")
	}
	return out.String()
}

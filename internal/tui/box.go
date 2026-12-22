package tui

import "strings"

// MakeBoxTop formats the top rounded border of a 76-column box with a title.
func MakeBoxTop(title string) string {
	const maxTitleWidth = BoxOuterWidth - 6 // 76 - VisibleWidth("╭─ ") - VisibleWidth(" ─╮")
	if VisibleWidth(title) > maxTitleWidth {
		title = TruncateVisible(title, maxTitleWidth)
	}
	prefix := "╭─ " + title + " "
	pWidth := VisibleWidth(prefix)
	dashes := max(1, (BoxOuterWidth-1)-pWidth) // 76 - 1 ('╮')
	return prefix + strings.Repeat("─", dashes) + "╮"
}

// MakeBoxBottom formats the bottom rounded border of a 76-column box.
func MakeBoxBottom() string {
	return "╰" + strings.Repeat("─", BoxOuterWidth-2) + "╯"
}

// MakeBoxRow formats a single 76-column box row with left-aligned content.
func MakeBoxRow(content string) string {
	vw := VisibleWidth(content)
	if vw > BoxInnerWidth {
		content = TruncateVisible(content, BoxInnerWidth)
		vw = VisibleWidth(content)
	}
	return "│ " + content + strings.Repeat(" ", BoxInnerWidth-vw) + " │"
}

// MakeBoxRowSplit formats a single 76-column box row with left and right aligned content.
func MakeBoxRowSplit(left, right string) string {
	return "│ " + FormatRowSplit(left, right, BoxInnerWidth) + " │"
}

// FormatRowSplit formats an unbordered row with left and right content bounded and padded to totalWidth.
func FormatRowSplit(left, right string, totalWidth int) string {
	if totalWidth <= 0 {
		return left + " " + right
	}
	leftW := VisibleWidth(left)
	rightW := VisibleWidth(right)
	if leftW+1+rightW > totalWidth {
		maxRight := totalWidth - 2
		if maxRight < 0 {
			return TruncateVisible(left+" "+right, totalWidth)
		}
		if rightW > maxRight {
			right = TruncateVisible(right, maxRight)
			rightW = VisibleWidth(right)
		}
		maxLeft := max(0, totalWidth-1-rightW)
		if leftW > maxLeft {
			left = TruncateVisible(left, maxLeft)
			leftW = VisibleWidth(left)
		}
	}
	space := max(1, totalWidth-leftW-rightW)
	return left + strings.Repeat(" ", space) + right
}

// FormatScreen ensures every single line clears to the right (\033[K)
// and clears remaining lines to the bottom of the screen (\033[J).
func FormatScreen(raw string) string {
	lines := strings.Split(raw, "\n")
	var b strings.Builder
	for i, line := range lines {
		b.WriteString(line)
		b.WriteString("\033[K") // Clear to end of line
		if i < len(lines)-1 {
			b.WriteRune('\n')
		}
	}
	b.WriteString("\033[J") // Clear from cursor to bottom of screen
	return b.String()
}

func writeLine(b *strings.Builder, s string) {
	b.WriteString(s)
	b.WriteByte('\n')
}

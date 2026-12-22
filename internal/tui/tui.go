// Package tui implements the ANSI terminal user interface, ASCII box drawing,
// responsive line budgets, WCAG-accessible indicators, and interactive keypress navigation.
package tui

import (
	"gemtop/internal/config"
)

// Fixed TUI layout dimensions and minimum terminal size budgets.
const (
	BoxOuterWidth          = 76
	BoxInnerWidth          = 72 // 1 ("│") + 1 (" ") + 72 + 1 (" ") + 1 ("│") = 76 columns total.
	CompactHeightThreshold = 28
	MinTermCols            = 80
	MinTermRows            = 24
)

// QuotaCatalog supplies model quota limits, profile names, and deprecation metadata to the TUI.
type QuotaCatalog interface {
	LimitsForModel(profileName, modelName string) config.ModelLimits
	SortedProfileNames() []string
	ModelDeprecationInfo(modelName string) (deprecated bool, replacement string)
	IsModelDeprecated(modelName string) bool
}

func resolveCatalog(catalog QuotaCatalog) QuotaCatalog {
	if catalog != nil {
		return catalog
	}
	return config.NewDefaultCatalog()
}

// Renderer encapsulates ANSI color configuration for rendering TUI frames without mutable package globals.
type Renderer struct {
	ColorEnabled bool
}

// NewRenderer constructs a Renderer with ANSI color output enabled or disabled.
func NewRenderer(colorEnabled bool) *Renderer {
	return &Renderer{ColorEnabled: colorEnabled}
}

func (r *Renderer) ansi(code string) string {
	if r != nil && !r.ColorEnabled {
		return ""
	}
	return code
}

// RenderStatusBadge provides WCAG 2.1 accessible double-encoded status indicators.
func (r *Renderer) RenderStatusBadge(percent int) string {
	if percent >= 90 {
		return r.ansi("\033[1;31m") + "[CRIT]" + r.ansi("\033[0m")
	}
	if percent >= 80 {
		return r.ansi("\033[1;33m") + "[WARN]" + r.ansi("\033[0m")
	}
	return r.ansi("\033[32m") + "[OK]" + r.ansi("\033[0m")
}

// RenderStatusBadge provides WCAG 2.1 accessible double-encoded status indicators with color enabled.
func RenderStatusBadge(percent int) string {
	return NewRenderer(true).RenderStatusBadge(percent)
}

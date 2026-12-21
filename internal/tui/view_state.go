package tui

import (
	"sync"

	"gemtop/internal/config"
)

// ModalKind identifies the currently active full-screen TUI overlay.
type ModalKind int

const (
	// ModalNone renders the primary empty or active dashboard view.
	ModalNone ModalKind = iota
	// ModalHelp renders the keybinding and metric definitions overlay.
	ModalHelp
	// ModalQuotas renders the AI Studio vs. Antigravity quota explainer overlay.
	ModalQuotas
)

// DensityMode controls how much visual detail is shown per model and section.
type DensityMode int

const (
	// DensityAuto selects Compact (h <= 24), Standard (25..33), or Detailed (h >= 34) from terminal height.
	DensityAuto DensityMode = iota
	// DensityCompact forces dense 1-line-per-model tables to maximize visible models.
	DensityCompact
	// DensityDetailed shows bottleneck capacity bars and expanded diagnostics when height allows.
	DensityDetailed
)

// String returns a human-readable label for the density mode.
func (d DensityMode) String() string {
	switch d {
	case DensityCompact:
		return "compact"
	case DensityDetailed:
		return "detailed"
	default:
		return "auto"
	}
}

// ScrollSection identifies which section table receives [↑/↓] / [j/k] scroll events when overflowing.
type ScrollSection int

const (
	// SectionAIStudio directs scroll input to the AI Studio API models table.
	SectionAIStudio ScrollSection = iota
	// SectionAntigravity directs scroll input to the Antigravity models table.
	SectionAntigravity
)

// ViewSnapshot is an immutable snapshot of TUI presentation state for a single render frame.
type ViewSnapshot struct {
	IsPaused          bool
	SortBy            string
	ActiveModal       ModalKind
	Density           DensityMode
	FocusSection      ScrollSection
	AIStudioScroll    int
	AntigravityScroll int
	ScrollOffset      int
}

// ViewState encapsulates mutable TUI-only presentation state (pause, sort metric, modal overlays,
// density mode, and per-section viewport scroll offsets) independently of core gateway telemetry.
type ViewState struct {
	mu                sync.RWMutex
	isPaused          bool
	sortBy            string
	activeModal       ModalKind
	density           DensityMode
	focusSection      ScrollSection
	aiStudioScroll    int
	antigravityScroll int
}

// NewViewState constructs a ViewState initialized with defaultSortBy ("tokens", "requests", or "cost").
func NewViewState(defaultSortBy string) *ViewState {
	switch defaultSortBy {
	case config.SortByRequests, config.SortByCost:
	default:
		defaultSortBy = config.SortByTokens
	}
	return &ViewState{
		sortBy: defaultSortBy,
	}
}

// Snapshot returns a thread-safe immutable copy of the current TUI presentation state.
func (v *ViewState) Snapshot() ViewSnapshot {
	if v == nil {
		return ViewSnapshot{SortBy: config.SortByTokens}
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	activeOffset := v.aiStudioScroll
	if v.focusSection == SectionAntigravity {
		activeOffset = v.antigravityScroll
	}
	return ViewSnapshot{
		IsPaused:          v.isPaused,
		SortBy:            v.sortBy,
		ActiveModal:       v.activeModal,
		Density:           v.density,
		FocusSection:      v.focusSection,
		AIStudioScroll:    v.aiStudioScroll,
		AntigravityScroll: v.antigravityScroll,
		ScrollOffset:      activeOffset,
	}
}

// TogglePause flips the screen-refresh pause flag and returns the new state.
func (v *ViewState) TogglePause() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.isPaused = !v.isPaused
	return v.isPaused
}

// ToggleHelp toggles the Help overlay and closes any other modal.
func (v *ViewState) ToggleHelp() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeModal == ModalHelp {
		v.activeModal = ModalNone
	} else {
		v.activeModal = ModalHelp
	}
}

// ToggleQuotas toggles the Quotas overlay and closes any other modal.
func (v *ViewState) ToggleQuotas() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeModal == ModalQuotas {
		v.activeModal = ModalNone
	} else {
		v.activeModal = ModalQuotas
	}
}

// CloseModal dismisses any open overlay.
func (v *ViewState) CloseModal() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.activeModal = ModalNone
}

// CycleDensity cycles the layout density mode: Auto -> Compact -> Detailed -> Auto.
func (v *ViewState) CycleDensity() DensityMode {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch v.density {
	case DensityAuto:
		v.density = DensityCompact
	case DensityCompact:
		v.density = DensityDetailed
	default:
		v.density = DensityAuto
	}
	return v.density
}

// SetDensity explicitly sets the layout density mode (useful for tests).
func (v *ViewState) SetDensity(mode DensityMode) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.density = mode
}

// ToggleScrollSection switches keyboard scroll focus between the AI Studio and Antigravity tables.
func (v *ViewState) ToggleScrollSection() ScrollSection {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.focusSection == SectionAIStudio {
		v.focusSection = SectionAntigravity
	} else {
		v.focusSection = SectionAIStudio
	}
	return v.focusSection
}

// SetFocusSection explicitly sets which table receives scroll input.
func (v *ViewState) SetFocusSection(sec ScrollSection) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.focusSection = sec
}

// ToggleSort cycles sorting between "tokens", "requests", and "cost" and resets scroll offsets to 0.
func (v *ViewState) ToggleSort() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch v.sortBy {
	case config.SortByTokens:
		v.sortBy = config.SortByRequests
	case config.SortByRequests:
		v.sortBy = config.SortByCost
	default:
		v.sortBy = config.SortByTokens
	}
	v.aiStudioScroll = 0
	v.antigravityScroll = 0
	return v.sortBy
}

// ScrollBy adjusts the focused section's scroll offset by delta within [0, max(0, totalItems-pageSize)]
// when no modal overlay is active, returning the clamped offset.
func (v *ViewState) ScrollBy(delta, totalItems, pageSize int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeModal != ModalNone {
		if v.focusSection == SectionAntigravity {
			return v.antigravityScroll
		}
		return v.aiStudioScroll
	}
	if v.focusSection == SectionAntigravity {
		cur := ClampScrollOffset(v.antigravityScroll, totalItems, pageSize)
		v.antigravityScroll = ClampScrollOffset(cur+delta, totalItems, pageSize)
		return v.antigravityScroll
	}
	cur := ClampScrollOffset(v.aiStudioScroll, totalItems, pageSize)
	v.aiStudioScroll = ClampScrollOffset(cur+delta, totalItems, pageSize)
	return v.aiStudioScroll
}

// SetScrollOffset sets the focused section's scroll offset directly (useful for tests).
func (v *ViewState) SetScrollOffset(offset int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.focusSection == SectionAntigravity {
		v.antigravityScroll = offset
	} else {
		v.aiStudioScroll = offset
	}
}

// ResetScroll resets both section scroll offsets to 0.
func (v *ViewState) ResetScroll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.aiStudioScroll = 0
	v.antigravityScroll = 0
}

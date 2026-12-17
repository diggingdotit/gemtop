package tui

import "sync"

// ModalKind identifies the currently active full-screen TUI overlay.
type ModalKind int

const (
	// ModalNone renders the primary empty or active dashboard view.
	ModalNone ModalKind = iota
	// ModalHelp renders the keybinding and metric definitions overlay.
	ModalHelp
	// ModalQuotas renders the Google Gemini quota portal links overlay.
	ModalQuotas
)

// ViewSnapshot is an immutable snapshot of TUI presentation state for a single render frame.
type ViewSnapshot struct {
	IsPaused     bool
	SortBy       string
	ActiveModal  ModalKind
	ScrollOffset int
}

// ViewState encapsulates mutable TUI-only presentation state (pause, sort metric, modal overlays,
// and active-model viewport scroll offset) independently of core gateway telemetry.
type ViewState struct {
	mu           sync.RWMutex
	isPaused     bool
	sortBy       string
	activeModal  ModalKind
	scrollOffset int
}

// NewViewState constructs a ViewState initialized with defaultSortBy ("tokens" or "requests").
func NewViewState(defaultSortBy string) *ViewState {
	if defaultSortBy != "requests" {
		defaultSortBy = "tokens"
	}
	return &ViewState{
		sortBy: defaultSortBy,
	}
}

// Snapshot returns a thread-safe immutable copy of the current TUI presentation state.
func (v *ViewState) Snapshot() ViewSnapshot {
	if v == nil {
		return ViewSnapshot{SortBy: "tokens"}
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return ViewSnapshot{
		IsPaused:     v.isPaused,
		SortBy:       v.sortBy,
		ActiveModal:  v.activeModal,
		ScrollOffset: v.scrollOffset,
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

// ToggleSort switches between "tokens" and "requests" sorting and resets scroll offset to 0.
func (v *ViewState) ToggleSort() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.sortBy == "tokens" {
		v.sortBy = "requests"
	} else {
		v.sortBy = "tokens"
	}
	v.scrollOffset = 0
	return v.sortBy
}

// ScrollBy adjusts the viewport scroll offset by delta within [0, max(0, totalItems-pageSize)]
// when no modal overlay is active, returning the clamped offset.
func (v *ViewState) ScrollBy(delta, totalItems, pageSize int) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.activeModal != ModalNone {
		return v.scrollOffset
	}
	cur := ClampScrollOffset(v.scrollOffset, totalItems, pageSize)
	v.scrollOffset = ClampScrollOffset(cur+delta, totalItems, pageSize)
	return v.scrollOffset
}

// SetScrollOffset sets the scroll offset directly (useful for tests).
func (v *ViewState) SetScrollOffset(offset int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.scrollOffset = offset
}

// ResetScroll resets the viewport scroll offset to 0.
func (v *ViewState) ResetScroll() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.scrollOffset = 0
}

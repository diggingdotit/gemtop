package tui

import (
	"context"
	"io"
	"os"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

// Named ASCII control key constants for raw-mode keyboard handling.
const (
	keyCtrlC = 3
	keyTab   = 9
	keyCtrlL = 12
	keyEsc   = 27
)

// HandleKeypresses processes interactive user keypresses from os.Stdin in cbreak mode.
func HandleKeypresses(state *stats.GatewayState, view *ViewState, catalog QuotaCatalog, cancel context.CancelFunc, triggerRender chan struct{}) {
	HandleKeypressesFromReaderWithHeight(os.Stdin, state, view, catalog, cancel, triggerRender, func() int {
		_, h := terminal.GetTerminalSize()
		return h
	})
}

// HandleKeypressesFromReader processes interactive keypresses and ANSI arrow escape sequences from r
// using an explicit pageSizeFn override (primarily for tests).
func HandleKeypressesFromReader(r io.Reader, state *stats.GatewayState, view *ViewState, catalog QuotaCatalog, cancel context.CancelFunc, triggerRender chan struct{}, pageSizeFn func() int) {
	if pageSizeFn == nil {
		pageSizeFn = func() int { return 2 }
	}
	handleKeypresses(r, state, view, catalog, cancel, triggerRender, func(vs ViewSnapshot) (int, int) {
		now := time.Now()
		total, _ := ResolveSectionScrollBounds(state.DashboardView(now), vs, MinTermRows, now)
		return total, max(1, pageSizeFn())
	})
}

// HandleKeypressesFromReaderWithHeight processes interactive keypresses from r using the dynamic
// per-section layout budget for the terminal height returned by heightFn.
func HandleKeypressesFromReaderWithHeight(r io.Reader, state *stats.GatewayState, view *ViewState, catalog QuotaCatalog, cancel context.CancelFunc, triggerRender chan struct{}, heightFn func() int) {
	if heightFn == nil {
		heightFn = func() int { return MinTermRows }
	}
	handleKeypresses(r, state, view, catalog, cancel, triggerRender, func(vs ViewSnapshot) (int, int) {
		now := time.Now()
		return ResolveSectionScrollBounds(state.DashboardView(now), vs, heightFn(), now)
	})
}

func handleKeypresses(r io.Reader, state *stats.GatewayState, view *ViewState, catalog QuotaCatalog, cancel context.CancelFunc, triggerRender chan struct{}, boundsFn func(ViewSnapshot) (int, int)) {
	cat := resolveCatalog(catalog)
	defer terminal.RecoverWithTerminalRestore("keypress handler", func() {
		cancel()
	})
	if view == nil {
		view = NewViewState(config.SortByTokens)
	}

	scrollBy := func(delta int) {
		total, pageSize := boundsFn(view.Snapshot())
		view.ScrollBy(delta, total, pageSize)
	}

	notifyRender := func() {
		if triggerRender == nil {
			return
		}
		select {
		case triggerRender <- struct{}{}:
		default:
		}
	}

	buf := make([]byte, 32)
	for {
		n, err := r.Read(buf)
		if n > len(buf) {
			n = len(buf)
		}
		if n > 0 {
			data := buf[:n]
			for len(data) > 0 {
				b := data[0]
				if b == keyEsc { // Escape or ANSI escape sequence.
					if len(data) >= 2 && data[1] == '[' {
						// CSI sequence: scan until final byte (0x40..0x7E) so no trailing bytes leak as literal keys.
						end := 2
						for end < len(data) && (data[end] < 0x40 || data[end] > 0x7E) {
							end++
						}
						if end < len(data) {
							if end == 2 {
								switch data[2] {
								case 'A': // Up arrow (\x1b[A).
									scrollBy(-1)
								case 'B': // Down arrow (\x1b[B).
									scrollBy(1)
								}
							}
							data = data[end+1:]
						} else {
							data = nil
						}
						notifyRender()
						continue
					}
					if len(data) >= 3 && data[1] == 'O' {
						// SS3 application cursor mode (\x1bOA / \x1bOB).
						switch data[2] {
						case 'A':
							scrollBy(-1)
						case 'B':
							scrollBy(1)
						}
						data = data[3:]
						notifyRender()
						continue
					}
					// Bare Escape closes open overlays.
					view.CloseModal()
					data = data[1:]
					notifyRender()
					continue
				}

				data = data[1:]
				switch b {
				case 'q', 'Q', keyCtrlC:
					cancel()
					return
				case keyTab: // Switch keyboard scroll focus between AI Studio and Antigravity tables.
					view.ToggleScrollSection()
				case 'v', 'V': // Cycle density mode (Auto -> Compact -> Detailed).
					view.CycleDensity()
				case keyCtrlL: // Force immediate screen redraw.
					// Handled by notifyRender() below.
				case ' ':
					view.TogglePause()
				case 'j', 'J':
					scrollBy(1)
				case 'k', 'K':
					scrollBy(-1)
				case 'h', 'H', '?':
					view.ToggleHelp()
				case 'l', 'L':
					view.ToggleQuotas()
				case 'c', 'C':
					state.Reset()
					view.ResetScroll()
				case 's', 'S':
					view.ToggleSort()
				case 'p', 'P':
					state.CycleProfile(cat.SortedProfileNames())
				}
				notifyRender()
			}
		}
		if err != nil {
			return
		}
	}
}

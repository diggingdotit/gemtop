package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Section 6: Terminal Raw Mode & Input Handling

// windowSize mirrors the POSIX struct winsize for TIOCGWINSZ ioctl operations.
type windowSize struct {
	rows uint16
	cols uint16
	x    uint16
	y    uint16
}

// getTerminalSize inspects the terminal dimensions via POSIX TIOCGWINSZ ioctl with stty fallback, defaulting to 80x24.
func getTerminalSize() (int, int) {
	var ws windowSize
	// Query standard terminal file descriptors (stdout, stdin, stderr) directly via kernel ioctl
	for _, fd := range []uintptr{os.Stdout.Fd(), os.Stdin.Fd(), os.Stderr.Fd()} {
		_, _, err := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
		if err == 0 && ws.cols > 0 && ws.rows > 0 {
			return int(ws.cols), int(ws.rows)
		}
	}

	// Fallback to stty command if ioctl is unsupported on unusual PTY or environment
	cmd := exec.Command("stty", "size")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err == nil {
		parts := strings.Fields(string(out))
		if len(parts) == 2 {
			h, errH := strconv.Atoi(parts[0])
			w, errW := strconv.Atoi(parts[1])
			if errH == nil && errW == nil && w > 0 && h > 0 {
				return w, h
			}
		}
	}
	return 80, 24
}

// setRawMode enables cbreak non-echo mode on the terminal for single-keypress interaction.
func setRawMode() (*exec.Cmd, error) {
	cmd := exec.Command("stty", "cbreak", "-echo")
	cmd.Stdin = os.Stdin
	return cmd, cmd.Run()
}

// restoreTerminal restores normal echo terminal line buffering, cursor visibility, and primary screen buffer.
func restoreTerminal() {
	cmd := exec.Command("stty", "-cbreak", "echo")
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
	fmt.Print("\033[?25h\033[?1049l")
	_ = os.Stdout.Sync()
}

// recoverWithTerminalRestore catches runtime panics, restores the terminal to a safe state,
// logs diagnostic information to stderr, and initiates clean process termination or calls onError.
func recoverWithTerminalRestore(source string, onError func()) {
	if r := recover(); r != nil {
		restoreTerminal()
		fmt.Fprintf(os.Stderr, "\n🚨 gemtop unexpected panic in %s: %v\n", source, r)
		debug.PrintStack()
		if onError != nil {
			onError()
		} else {
			os.Exit(2)
		}
	}
}

// handleKeypresses processes interactive user keypresses in cbreak mode.
func handleKeypresses(state *GatewayState, cancel context.CancelFunc, triggerRender chan struct{}) {
	defer recoverWithTerminalRestore("keypress handler", func() {
		cancel()
	})
	reader := bufio.NewReader(os.Stdin)
	for {
		b, err := reader.ReadByte()
		if err != nil {
			return
		}
		switch b {
		case 'q', 'Q', 3: // Ctrl+C.
			cancel()
			return
		case ' ':
			state.Lock()
			state.IsPaused = !state.IsPaused
			state.Unlock()
		case 'h', 'H', '?':
			state.Lock()
			state.ShowHelp = !state.ShowHelp
			state.ShowQuotas = false
			state.Unlock()
		case 'l', 'L':
			state.Lock()
			state.ShowQuotas = !state.ShowQuotas
			state.ShowHelp = false
			state.Unlock()
		case 27: // Escape.
			state.Lock()
			state.ShowHelp = false
			state.ShowQuotas = false
			state.Unlock()
		case 'c', 'C':
			state.Lock()
			for _, m := range state.Models {
				m.WindowHistory = nil
				m.History5m = nil
				m.RPM = 0
				m.TPM = 0
			}
			state.Unlock()
		case 's', 'S':
			state.Lock()
			if state.SortBy == "tokens" {
				state.SortBy = "requests"
			} else {
				state.SortBy = "tokens"
			}
			state.Unlock()
		case 'p', 'P':
			state.Lock()
			profilesLock.RLock()
			var pKeys []string
			for k := range profiles {
				pKeys = append(pKeys, k)
			}
			sort.Strings(pKeys)
			profilesLock.RUnlock()

			if len(pKeys) > 0 {
				idx := 0
				for i, k := range pKeys {
					if k == state.CurrentProfile {
						idx = (i + 1) % len(pKeys)
						break
					}
				}
				state.CurrentProfile = pKeys[idx]
			}
			state.Unlock()
		}

		select {
		case triggerRender <- struct{}{}:
		default:
		}
	}
}

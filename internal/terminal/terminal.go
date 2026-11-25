// Package terminal implements POSIX terminal controls, dimensions discovery,
// raw mode management, ANSI escape sequence sanitization, and panic recovery hooks.
package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unsafe"
)

// windowSize mirrors the POSIX struct winsize for TIOCGWINSZ ioctl operations.
type windowSize struct {
	rows uint16
	cols uint16
	x    uint16
	y    uint16
}

// GetTerminalSize inspects the terminal dimensions via POSIX TIOCGWINSZ ioctl with stty fallback, defaulting to 80x24.
func GetTerminalSize() (int, int) {
	var ws windowSize
	// Query standard terminal file descriptors (stdout, stdin, stderr) directly via kernel ioctl
	for _, fd := range []uintptr{os.Stdout.Fd(), os.Stdin.Fd(), os.Stderr.Fd()} {
		// #nosec G103 -- TIOCGWINSZ ioctl requires passing a pointer to the stack-allocated windowSize struct.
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

// SetRawMode enables cbreak non-echo mode on the terminal for single-keypress interaction.
func SetRawMode() (*exec.Cmd, error) {
	cmd := exec.Command("stty", "cbreak", "-echo")
	cmd.Stdin = os.Stdin
	return cmd, cmd.Run()
}

// RestoreTerminal restores normal echo terminal line buffering, cursor visibility, and primary screen buffer.
func RestoreTerminal() {
	cmd := exec.Command("stty", "-cbreak", "echo")
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
	fmt.Print("\033[?25h\033[?1049l")
	_ = os.Stdout.Sync()
}

// RecoverWithTerminalRestore catches runtime panics, restores the terminal to a safe state,
// logs diagnostic information to stderr, and initiates clean process termination or calls onError.
func RecoverWithTerminalRestore(source string, onError func()) {
	if r := recover(); r != nil {
		RestoreTerminal()
		fmt.Fprintf(os.Stderr, "\n🚨 gemtop unexpected panic in %s: %v\n", source, r)
		debug.PrintStack()
		if onError != nil {
			onError()
		} else {
			os.Exit(2)
		}
	}
}

// SanitizeTerminalString strips non-printable ASCII, C0/C1 control characters (including ESC / ANSI, CSI, OSC),
// Unicode bidirectional override runes, and line breaks to prevent terminal injection and visual spoofing.
func SanitizeTerminalString(s string) string {
	var b strings.Builder
	for _, r := range s {
		// Block C0 controls (0-31), DEL (127), C1 8-bit controls (128-159: CSI, OSC, etc.), and invalid UTF-8 / replacement runes
		if r < 32 || r == 127 || (r >= 0x80 && r <= 0x9F) || r == '\uFFFD' {
			b.WriteRune('?')
			continue
		}
		// Block Unicode Bidirectional Control runes (Trojan Source attacks / RTL spoofing)
		if unicode.Is(unicode.Bidi_Control, r) {
			b.WriteRune('?')
			continue
		}
		// Block line and paragraph separators
		if r == 0x2028 || r == 0x2029 {
			b.WriteRune('?')
			continue
		}
		// Only allow printable characters
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		} else {
			b.WriteRune('?')
		}
	}
	return b.String()
}

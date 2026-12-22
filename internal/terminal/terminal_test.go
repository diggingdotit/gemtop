package terminal

import (
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSanitizeTerminalStringInjection(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		// C0 control codes
		{"hello\x1b[31mworld\x07", "hello?[31mworld?"},
		// C1 8-bit controls (0x9B CSI, 0x9D OSC)
		{"test\x9bmodel\x9d", "test?model?"},
		// Unicode Bidi Override (RLO \u202E)
		{"model\u202Ereversed", "model?reversed"},
		// Line separator \u2028
		{"line\u2028split", "line?split"},
		// Valid UTF-8 printable runes should be preserved
		{"gemini-3.8-flash", "gemini-3.8-flash"},
		{"モデル-flash-日本語", "モデル-flash-日本語"},
	}

	for _, tt := range tests {
		got := SanitizeTerminalString(tt.input)
		if got != tt.expected {
			t.Errorf("SanitizeTerminalString(%q) = %q; want %q", tt.input, got, tt.expected)
		}
	}
}

func TestRecoverWithTerminalRestoreOnError(t *testing.T) {
	onErrorCalled := false
	func() {
		defer RecoverWithTerminalRestore("test source", func() {
			onErrorCalled = true
		})
		panic("simulated test panic")
	}()

	if !onErrorCalled {
		t.Errorf("expected onError to be called during panic recovery")
	}
}

func TestRecoverWithTerminalRestoreNoPanic(t *testing.T) {
	onErrorCalled := false
	func() {
		defer RecoverWithTerminalRestore("test source", func() {
			onErrorCalled = true
		})
	}()

	if onErrorCalled {
		t.Errorf("expected onError NOT to be called when no panic occurs")
	}
}

func TestRestoreTerminalSafeExecution(t *testing.T) {
	// RestoreTerminal should be safe to call multiple times even in test environments without a tty.
	for i := 0; i < 3; i++ {
		RestoreTerminal()
	}
}

func TestGetTerminalSizeDimensions(t *testing.T) {
	w, h := GetTerminalSize()
	if w <= 0 || h <= 0 {
		t.Errorf("GetTerminalSize() = (%d, %d); expected positive dimensions", w, h)
	}
	// Default or detected should at least be >= 10 columns and rows
	if w < 10 || h < 5 {
		t.Errorf("GetTerminalSize() = (%d, %d); suspiciously small dimensions", w, h)
	}
}

func TestRestoreTerminalAlternateScreenBufferSequence(t *testing.T) {
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("failed to create pipe: %v", err)
	}
	oldStdout := os.Stdout
	os.Stdout = wPipe

	RestoreTerminal()

	_ = wPipe.Close()
	os.Stdout = oldStdout

	buf := make([]byte, 1024)
	n, _ := rPipe.Read(buf)
	output := string(buf[:n])

	// Must contain both cursor reveal (\033[?25h) and alternate screen exit (\033[?1049l)
	if !strings.Contains(output, "\033[?25h") {
		t.Errorf("RestoreTerminal() missing cursor reveal escape sequence; got: %q", output)
	}
	if !strings.Contains(output, "\033[?1049l") {
		t.Errorf("RestoreTerminal() missing alternate screen buffer exit escape sequence; got: %q", output)
	}
}

func TestWinchSignalRegistration(t *testing.T) {
	winchChan := make(chan os.Signal, 1)
	signal.Notify(winchChan, syscall.SIGWINCH)
	defer signal.Stop(winchChan)

	// Send SIGWINCH to self to verify kernel delivery and channel receipt
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGWINCH); err != nil {
		t.Fatalf("failed to send SIGWINCH: %v", err)
	}

	select {
	case sig := <-winchChan:
		if sig != syscall.SIGWINCH {
			t.Errorf("expected SIGWINCH, got: %v", sig)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("timed out waiting for SIGWINCH signal delivery")
	}
}

func FuzzSanitizeTerminalString(f *testing.F) {
	f.Add("hello\x1b[31mworld\x07")
	f.Add("test\x9bmodel\x9d")
	f.Add("model\u202Ereversed\u2028split")
	f.Add("gemini-3.8-flash")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		out := SanitizeTerminalString(input)
		for _, r := range out {
			if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == '\u2028' || r == '\u2029' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
				t.Errorf("unsanitized control/bidi rune %U remained in output %q", r, out)
			}
		}
	})
}

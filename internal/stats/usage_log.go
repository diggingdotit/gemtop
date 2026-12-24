package stats

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/terminal"
)

// UsageLogEntry represents a single sanitized, strictly numeric JSONL telemetry record
// appended for each completed proxy or Antigravity turn. It never contains API keys,
// prompt text, response bodies, or local filesystem paths.
type UsageLogEntry struct {
	Timestamp           string `json:"ts"`
	Source              string `json:"source"`
	Profile             string `json:"profile"`
	Model               string `json:"model"`
	StatusCode          int    `json:"status_code"`
	PromptTokens        int    `json:"prompt_tokens"`
	OutputTokens        int    `json:"output_tokens"`
	ThoughtsTokens      int    `json:"thoughts_tokens,omitempty"`
	ToolUsePromptTokens int    `json:"tool_use_prompt_tokens,omitempty"`
	CachedTokens        int    `json:"cached_tokens"`
	TotalTokens         int    `json:"total_tokens"`
}

// UsageLogger appends newline-delimited JSON telemetry records to a 0600 owner-only file
// confined via os.OpenRoot to block directory traversal and symlink following.
type UsageLogger struct {
	mu     sync.Mutex
	file   *os.File
	closed bool
}

// NewUsageLogger opens or creates an append-only 0600 JSONL usage log at filePath.
// Existing non-regular targets (directories, symlinks, FIFOs) are rejected.
func NewUsageLogger(filePath string) (*UsageLogger, error) {
	if strings.TrimSpace(filePath) == "" {
		return nil, errors.New("usage log path must not be empty")
	}
	clean := filepath.Clean(filePath)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if base == "" || base == "." || base == ".." || base == string(filepath.Separator) {
		return nil, fmt.Errorf("invalid usage log filename %q", filePath)
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create usage log directory: %w", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to open usage log directory: %w", err)
	}
	defer func() { _ = root.Close() }()

	if info, statErr := root.Lstat(base); statErr == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("usage log target %q is not a regular file", base)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to inspect usage log target: %w", statErr)
	}

	f, err := root.OpenFile(base, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("failed to open usage log file: %w", err)
	}

	// Verify the opened file descriptor itself is a regular file (eliminates Lstat-to-OpenFile TOCTOU).
	finfo, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to stat opened usage log: %w", err)
	}
	if !finfo.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("usage log target %q is not a regular file", base)
	}

	if err := f.Chmod(0600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("failed to enforce 0600 permissions on usage log: %w", err)
	}

	return &UsageLogger{
		file: f,
	}, nil
}

// Write sanitizes and appends a single UsageLogEntry as a compact JSONL line.
func (l *UsageLogger) Write(entry UsageLogEntry) error {
	if l == nil {
		return nil
	}

	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	entry.Source = terminal.SanitizeTerminalString(entry.Source)
	if entry.Source == "" {
		entry.Source = config.SourceProxy
	}
	entry.Profile = terminal.SanitizeTerminalString(entry.Profile)
	entry.Model = terminal.SanitizeTerminalString(entry.Model)
	entry.PromptTokens = max(0, entry.PromptTokens)
	entry.OutputTokens = max(0, entry.OutputTokens)
	entry.ThoughtsTokens = max(0, entry.ThoughtsTokens)
	entry.ToolUsePromptTokens = max(0, entry.ToolUsePromptTokens)
	entry.CachedTokens = max(0, entry.CachedTokens)
	entry.TotalTokens = max(0, entry.TotalTokens)

	line, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errors.New("usage logger is closed")
	}
	_, err = l.file.Write(line)
	return err
}

// Close flushes pending writes to disk and closes the underlying file handle.
func (l *UsageLogger) Close() error {
	if l == nil {
		return nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true

	return errors.Join(l.file.Sync(), l.file.Close())
}

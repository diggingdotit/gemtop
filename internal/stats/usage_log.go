package stats

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/fsutil"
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
	f, err := fsutil.OpenAppendRegular0600(filePath)
	if err != nil {
		return nil, err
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

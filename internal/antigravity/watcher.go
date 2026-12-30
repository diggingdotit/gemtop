// Package antigravity implements a passive, read-only, byte-offset polling watcher
// for local Antigravity JSONL transcripts across CLI, Desktop App, IDE, and subagents.
// It obeys Clean Architecture as a pure inbound adapter: parsing is isolated into
// pure functions and completions are emitted via a callback without importing proxy or TUI.
package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/fsutil"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

const (
	// DefaultPollInterval is the default polling cadence for transcript discovery and tailing.
	DefaultPollInterval = 1500 * time.Millisecond

	// maxLineBytes caps the memory buffered for any single JSONL line to prevent OOM on huge tool outputs.
	maxLineBytes = 256 * 1024

	// readBufSize is the bufio.Reader buffer size used when scanning appended transcript lines.
	readBufSize = 32 * 1024

	// maxWatchedFiles bounds the number of concurrent transcript cursors tracked in memory.
	maxWatchedFiles = 64

	// maxKnownOffsets bounds the historical file-offset memory retained for files outside the active top-64 window.
	maxKnownOffsets = 1024
)

// DefaultPatterns returns the standard Antigravity transcript glob patterns under the user's home directory.
func DefaultPatterns() []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".gemini", "antigravity*", "brain", "*", ".system_generated", "logs", "transcript.jsonl"),
	}
}

// Option configures a Watcher instance.
type Option func(*Watcher)

// WithPatterns overrides the transcript glob patterns scanned by the Watcher.
func WithPatterns(patterns ...string) Option {
	return func(w *Watcher) {
		w.patterns = append([]string(nil), patterns...)
	}
}

// WithPollInterval overrides the polling cadence used by Watcher.Run.
func WithPollInterval(d time.Duration) Option {
	return func(w *Watcher) {
		if d > 0 {
			w.pollInterval = d
		}
	}
}

type fileCursor struct {
	offset    int64
	lastModel string
	modTime   time.Time
}

// Watcher passively polls Antigravity transcript.jsonl files via byte offsets
// and emits normalized model token usage completions through onCompletion.
type Watcher struct {
	patterns     []string
	pollInterval time.Duration
	onCompletion func(model string, usage stats.UsageMetadata)
	cursors      map[string]*fileCursor
	knownOffsets map[string]int64
	initialized  bool
}

// NewWatcher creates a passive Antigravity transcript watcher.
func NewWatcher(onCompletion func(model string, usage stats.UsageMetadata), opts ...Option) *Watcher {
	w := &Watcher{
		patterns:     DefaultPatterns(),
		pollInterval: DefaultPollInterval,
		onCompletion: onCompletion,
		cursors:      make(map[string]*fileCursor),
		knownOffsets: make(map[string]int64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(w)
		}
	}
	return w
}

// Run polls for Antigravity transcript updates until ctx is cancelled.
func (w *Watcher) Run(ctx context.Context) {
	// Initial poll seeks to EOF on pre-existing transcripts so historical turns are not replayed.
	w.PollOnce()

	ticker := time.NewTicker(w.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.PollOnce()
		}
	}
}

type discoveredFile struct {
	path    string
	size    int64
	modTime time.Time
}

// PollOnce discovers matching transcript.jsonl files and reads any newly appended
// complete lines since the last byte offset. Returns the number of completions emitted.
func (w *Watcher) PollOnce() int {
	files, allFiles := w.discoverFiles()

	if !w.initialized {
		limit := min(len(allFiles), maxKnownOffsets)
		for i := 0; i < limit; i++ {
			w.knownOffsets[allFiles[i].path] = allFiles[i].size
		}
		for _, df := range files {
			w.cursors[df.path] = &fileCursor{
				offset:    df.size,
				lastModel: seedLastModel(df.path, df.size),
				modTime:   df.modTime,
			}
		}
		w.initialized = true
		return 0
	}

	activeSet := make(map[string]bool, len(files))
	emitted := 0

	for _, df := range files {
		activeSet[df.path] = true
		cur, exists := w.cursors[df.path]
		if !exists {
			if knownOff, seenBefore := w.knownOffsets[df.path]; seenBefore {
				if knownOff > df.size {
					knownOff = 0
				}
				cur = &fileCursor{
					offset:    knownOff,
					lastModel: seedLastModel(df.path, knownOff),
					modTime:   df.modTime,
				}
			} else {
				// Newly created conversation discovered after startup: read from offset 0.
				cur = &fileCursor{offset: 0, modTime: df.modTime}
			}
			w.cursors[df.path] = cur
		} else {
			cur.modTime = df.modTime
			if df.size < cur.offset {
				// File was truncated or rotated: rewind safely to 0.
				cur.offset = 0
			}
		}

		if df.size <= cur.offset {
			w.recordKnownOffset(df.path, cur.offset)
			continue
		}

		emitted += w.readAppendedLines(df.path, cur)
		w.recordKnownOffset(df.path, cur.offset)
	}

	// Prune cursors for deleted or evicted files to keep active cursor memory bounded,
	// while retaining their last known offset so resumed pre-existing files do not replay from 0.
	for path, cur := range w.cursors {
		if !activeSet[path] {
			w.recordKnownOffset(path, cur.offset)
			delete(w.cursors, path)
		}
	}

	return emitted
}

func (w *Watcher) recordKnownOffset(path string, offset int64) {
	if _, exists := w.knownOffsets[path]; !exists && len(w.knownOffsets) >= maxKnownOffsets {
		for k := range w.knownOffsets {
			if _, active := w.cursors[k]; !active {
				delete(w.knownOffsets, k)
				break
			}
		}
	}
	w.knownOffsets[path] = offset
}

func (w *Watcher) discoverFiles() (active []discoveredFile, all []discoveredFile) {
	seen := make(map[string]bool)
	var files []discoveredFile

	for _, pat := range w.patterns {
		matches, err := filepath.Glob(pat)
		if err != nil {
			continue
		}
		for _, m := range matches {
			clean := filepath.Clean(m)
			if seen[clean] {
				continue
			}
			info, err := os.Lstat(clean)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			seen[clean] = true
			files = append(files, discoveredFile{
				path:    clean,
				size:    info.Size(),
				modTime: info.ModTime(),
			})
		}
	}

	if len(files) > maxWatchedFiles {
		sort.Slice(files, func(i, j int) bool {
			if files[i].modTime.Equal(files[j].modTime) {
				return files[i].path < files[j].path
			}
			return files[i].modTime.After(files[j].modTime)
		})
		return files[:maxWatchedFiles], files
	}

	return files, files
}

// seedLastModel inspects at most the trailing 64 KB of an existing transcript on startup
// to recover the conversation's active model without emitting historical completions,
// ensuring an immediate post-startup CHECKPOINT (/compact) event is attributed accurately.
func seedLastModel(path string, size int64) string {
	if size <= 0 {
		return ""
	}
	f, _, err := fsutil.OpenRegularReadOnly(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	const seedTailBytes = 64 * 1024
	if size > seedTailBytes {
		if _, err := f.Seek(size-seedTailBytes, io.SeekStart); err != nil {
			return ""
		}
	}

	br := bufio.NewReaderSize(f, readBufSize)
	if size > seedTailBytes {
		// Discard potentially partial leading line after mid-file seek.
		_, _, _, _ = readBoundedLine(br, maxLineBytes)
	}

	lastModel := ""
	for {
		line, _, oversized, complete := readBoundedLine(br, maxLineBytes)
		if !complete {
			break
		}
		if oversized || len(line) == 0 {
			continue
		}
		_, _, _, updated := parseTranscriptLine(line, lastModel)
		if updated != "" {
			lastModel = updated
		}
	}
	return lastModel
}

func (w *Watcher) readAppendedLines(path string, cur *fileCursor) int {
	// Open strictly read-only via os.OpenRoot to block traversal and symlink following.
	f, _, err := fsutil.OpenRegularReadOnly(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()

	if cur.offset > 0 {
		if _, err := f.Seek(cur.offset, io.SeekStart); err != nil {
			return 0
		}
	}

	br := bufio.NewReaderSize(f, readBufSize)
	emitted := 0

	for {
		line, consumed, oversized, complete := readBoundedLine(br, maxLineBytes)
		if !complete {
			// Trailing partial line without '\n'; leave cur.offset untouched until the next poll.
			break
		}
		cur.offset += int64(consumed)
		if oversized || len(line) == 0 {
			continue
		}

		model, usage, emit, updatedModel := parseTranscriptLine(line, cur.lastModel)
		if updatedModel != "" {
			cur.lastModel = updatedModel
		}
		if emit && model != "" {
			emitted++
			if w.onCompletion != nil {
				w.onCompletion(model, usage)
			}
		}
	}

	return emitted
}

// readBoundedLine reads a single '\n'-terminated line from br while bounding memory to limit bytes.
// If the line exceeds limit, it drains until '\n' and reports oversized=true so the caller can advance
// its byte offset without OOM. If EOF is reached before '\n', complete=false is returned.
func readBoundedLine(br *bufio.Reader, limit int) (line []byte, consumed int, oversized bool, complete bool) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		consumed += len(frag)

		if !oversized && len(frag) > 0 {
			if len(buf)+len(frag) <= limit {
				buf = append(buf, frag...)
			} else {
				oversized = true
				buf = nil
			}
		}

		if err == nil {
			return buf, consumed, oversized, true
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		// EOF or read error before newline: incomplete line.
		return nil, 0, false, false
	}
}

// transcriptEvent extracts strictly non-sensitive metadata and numeric token fields
// from an Antigravity transcript.jsonl line without unmarshaling prompt/response "content"
// onto the heap for PLANNER_RESPONSE or CHECKPOINT turns.
type transcriptEvent struct {
	Type            string `json:"type"`
	Status          string `json:"status"`
	Model           string `json:"model"`
	InputTokens     int    `json:"input_tokens"`
	CacheReadTokens int    `json:"cache_read_tokens"`
	OutputTokens    int    `json:"output_tokens"`
}

// transcriptContentEvent is unmarshaled only for settings-change notices that need
// to parse a model selection change from the "content" field.
type transcriptContentEvent struct {
	Content string `json:"content"`
}

var settingsModelChangeRegex = regexp.MustCompile(`(?i)Model Selection[^.\n]*?\bto\s+([^.\n<]+)`)

// parseTranscriptLine is a pure function that parses one JSONL line into an optional
// normalized model completion and updated conversation active model.
func parseTranscriptLine(line []byte, lastModel string) (model string, usage stats.UsageMetadata, emit bool, updatedModel string) {
	var ev transcriptEvent
	if err := json.Unmarshal(line, &ev); err != nil {
		return "", stats.UsageMetadata{}, false, ""
	}

	evType := strings.ToUpper(strings.TrimSpace(ev.Type))
	switch evType {
	case "USER_SETTINGS_CHANGE":
		if m := normalizeTranscriptModel(ev.Model); m != "" {
			return "", stats.UsageMetadata{}, false, m
		}
		var ce transcriptContentEvent
		if err := json.Unmarshal(line, &ce); err == nil {
			if m := extractSettingsModel(ce.Content); m != "" {
				return "", stats.UsageMetadata{}, false, m
			}
		}
		return "", stats.UsageMetadata{}, false, ""

	case "PLANNER_RESPONSE":
		status := strings.ToUpper(strings.TrimSpace(ev.Status))
		if status != "" && status != "DONE" {
			return "", stats.UsageMetadata{}, false, ""
		}

		resolved := normalizeTranscriptModel(ev.Model)
		if resolved != "" {
			updatedModel = resolved
		} else {
			resolved = lastModel
		}
		if resolved == "" {
			return "", stats.UsageMetadata{}, false, ""
		}

		u, ok := buildAdditiveUsage(ev.InputTokens, ev.CacheReadTokens, ev.OutputTokens)
		if !ok {
			return "", stats.UsageMetadata{}, false, updatedModel
		}
		return resolved, u, true, updatedModel

	case "CHECKPOINT":
		if lastModel == "" {
			return "", stats.UsageMetadata{}, false, ""
		}
		u, ok := buildAdditiveUsage(ev.InputTokens, ev.CacheReadTokens, ev.OutputTokens)
		if !ok {
			return "", stats.UsageMetadata{}, false, ""
		}
		return lastModel, u, true, ""

	default:
		// Fast-path skip unless the raw JSON line mentions USER_SETTINGS_CHANGE
		// (matches both literal <USER_SETTINGS_CHANGE> and HTML-escaped \u003cUSER_SETTINGS_CHANGE\u003e).
		if !bytes.Contains(line, []byte("USER_SETTINGS_CHANGE")) {
			return "", stats.UsageMetadata{}, false, ""
		}
		var ce transcriptContentEvent
		if err := json.Unmarshal(line, &ce); err != nil {
			return "", stats.UsageMetadata{}, false, ""
		}
		// Only honour embedded <USER_SETTINGS_CHANGE> notices, ignoring arbitrary prose/tool output.
		if start := strings.Index(ce.Content, "<USER_SETTINGS_CHANGE>"); start >= 0 {
			segment := ce.Content[start+len("<USER_SETTINGS_CHANGE>"):]
			if end := strings.Index(segment, "</USER_SETTINGS_CHANGE>"); end >= 0 {
				segment = segment[:end]
			}
			if m := extractSettingsModel(segment); m != "" {
				return "", stats.UsageMetadata{}, false, m
			}
		}
		return "", stats.UsageMetadata{}, false, ""
	}
}

// buildAdditiveUsage maps Antigravity's separate uncached input_tokens and cache_read_tokens
// into Gemini-compatible UsageMetadata where PromptTokenCount includes cached tokens.
func buildAdditiveUsage(inputTokens, cacheReadTokens, outputTokens int) (stats.UsageMetadata, bool) {
	if inputTokens < 0 {
		inputTokens = 0
	}
	if cacheReadTokens < 0 {
		cacheReadTokens = 0
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	promptTotal := inputTokens + cacheReadTokens
	total := promptTotal + outputTokens
	if total <= 0 {
		return stats.UsageMetadata{}, false
	}
	return stats.UsageMetadata{
		PromptTokenCount:        promptTotal,
		CachedContentTokenCount: cacheReadTokens,
		CandidatesTokenCount:    outputTokens,
		TotalTokenCount:         total,
	}, true
}

func extractSettingsModel(content string) string {
	m := settingsModelChangeRegex.FindStringSubmatch(content)
	if len(m) < 2 {
		return ""
	}
	return normalizeTranscriptModel(m[1])
}

var nonModelCharRegex = regexp.MustCompile(`[^a-z0-9.\-_]+`)
var multiDashRegex = regexp.MustCompile(`-+`)

// normalizeTranscriptModel converts raw or human-readable Antigravity model identifiers
// (e.g. "gemini-4-carbon-medium", "Gemini 4 Carbon (Medium)", "Claude 4.5 Sonnet")
// into sanitized canonical lowercase IDs bounded to config.MaxModelIDLen.
func normalizeTranscriptModel(raw string) string {
	clean := terminal.SanitizeTerminalString(raw)
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return ""
	}

	// If already a canonical hyphenated model ID (no spaces or parens), delegate directly.
	if !strings.ContainsAny(clean, " \t()") {
		norm := config.NormalizeModelID(clean)
		if !config.IsValidModelID(norm) {
			return ""
		}
		return norm
	}

	// Convert human-readable label (e.g. "Gemini 4 Carbon (Medium)") to kebab-case.
	lower := strings.ToLower(clean)
	lower = strings.NewReplacer("(", " ", ")", " ").Replace(lower)
	lower = nonModelCharRegex.ReplaceAllString(lower, "-")
	lower = multiDashRegex.ReplaceAllString(lower, "-")
	lower = strings.Trim(lower, "-.")
	norm := config.NormalizeModelID(lower)
	if !config.IsValidModelID(norm) {
		return ""
	}
	return norm
}

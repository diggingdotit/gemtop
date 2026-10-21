// Package main implements gemtop, a zero-install, real-time terminal capacity
// monitor and local transparent reverse proxy gateway for the Google Gemini API.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unsafe"

	// Embed IANA timezone database to support Pacific midnight rollover evaluations.
	_ "time/tzdata"
)

// Section 2: Data Models & Go Types

// UsageMetadata represents the trailing token usage metadata returned by the Gemini API.
type UsageMetadata struct {
	PromptTokenCount        int `json:"promptTokenCount"`
	CandidatesTokenCount    int `json:"candidatesTokenCount"`
	TotalTokenCount         int `json:"totalTokenCount"`
	CachedContentTokenCount int `json:"cachedContentTokenCount"`
}

// GeminiResponse represents a minimal Gemini API response payload containing usage metadata.
type GeminiResponse struct {
	UsageMetadata UsageMetadata `json:"usageMetadata"`
}

// RequestSample records a discrete timestamped request sample used for rolling window metrics.
type RequestSample struct {
	Timestamp time.Time
	Tokens    int
}

// ModelStats holds real-time telemetry, sliding-window rates, and cumulative quotas for a model.
type ModelStats struct {
	Name         string
	LastSeen     time.Time
	TotalReqs    int
	TotalTokens  int
	PromptTokens int
	OutputTokens int
	CachedTokens int

	// Rolling 60-second window.
	WindowHistory []RequestSample
	RPM           int
	TPM           int

	// 5-minute churn tracking.
	History5m    []RequestSample
	ChurnPercent float64

	// Daily requests counter (resets 00:00 Pacific Time).
	RPD int
}

// GatewayState maintains global gateway health, HTTP status breakdowns, and model metrics.
type GatewayState struct {
	sync.RWMutex
	Models          map[string]*ModelStats
	Total2xx        int
	Total4xx        int
	Total429        int
	Total5xx        int
	Last429Time     time.Time
	Last429RetryIn  time.Duration
	LastClientError string
	LastClientTime  time.Time
	StartTime       time.Time
	IsPaused        bool
	SortBy          string // "tokens" or "requests"
	ShowHelp        bool
	ShowQuotas      bool
	CurrentProfile       string
	HasDeprecatedModels  bool
	DeprecatedModels     []string
	BaselineMajorVersion int
}

// ModelLimits specifies quota limits for requests per minute (RPM), tokens per minute (TPM), and daily requests (RPD).
type ModelLimits struct {
	RPM int `json:"rpm"`
	TPM int `json:"tpm"`
	RPD int `json:"rpd"` // 0 indicates Unlimited (Inf).
}

// Profile groups quota limit definitions for multiple models under an environment tier.
type Profile struct {
	Description string                 `json:"description,omitempty"`
	APIKey      string                 `json:"api_key,omitempty"`
	Models      map[string]ModelLimits `json:"models"`
}

// DiskState defines the JSON schema for atomic state persistence in ~/.gemtop-state.json.
type DiskState struct {
	Date      string         `json:"date"` // YYYY-MM-DD in Pacific Time.
	RPDCounts map[string]int `json:"rpdCounts"`
	TotalReqs map[string]int `json:"totalReqs"`
	Tokens    map[string]int `json:"tokens"`
	Total2xx  int            `json:"total2xx"`
	Total4xx  int            `json:"total4xx"`
	Total429  int            `json:"total429"`
	Total5xx  int            `json:"total5xx"`
}

// AppConfig represents unified configuration for gemtop.
type AppConfig struct {
	Port              int                `json:"port,omitempty"`
	Target            string             `json:"target,omitempty"`
	APIKey            string             `json:"api_key,omitempty"`
	RefreshIntervalMS int                `json:"refresh_interval_ms,omitempty"`
	DefaultProfile    string             `json:"default_profile,omitempty"`
	DefaultSortBy     string             `json:"default_sort_by,omitempty"`
	TimeoutSeconds    int                `json:"timeout_seconds,omitempty"`
	AllowedHosts      []string           `json:"allowed_hosts,omitempty"`
	Profiles          map[string]Profile `json:"profiles,omitempty"`
}

// Embedded default configuration JSON containing active Gemini 3.8, 3.5, and 3.1 models.
const defaultConfigJSON = `{
  "port": 8080,
  "target": "https://generativelanguage.googleapis.com",
  "refresh_interval_ms": 1000,
  "default_profile": "paid",
  "default_sort_by": "tokens",
  "timeout_seconds": 60,
  "allowed_hosts": ["localhost", "127.0.0.1", "::1"],
  "profiles": {
    "paid": {
      "description": "Google Gemini Paid Tier (Default)",
      "models": {
        "gemini-3.8-flash":        { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-3.5-flash-lite":   { "rpm": 1000, "tpm": 4000000, "rpd": 0 },
        "gemini-3.1-pro-preview":  { "rpm": 360,  "tpm": 2000000, "rpd": 0 }
      }
    },
    "free": {
      "description": "Google Gemini Free Tier",
      "models": {
        "gemini-3.8-flash":        { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-3.5-flash-lite":   { "rpm": 15, "tpm": 1000000, "rpd": 1500 },
        "gemini-3.1-pro-preview":  { "rpm": 2,  "tpm": 32000,   "rpd": 50 }
      }
    }
  }
}`

// Global configuration flags and runtime state.
var (
	flagPort         = flag.Int("port", 0, "Local loopback port (localhost:<port>)")
	flagProfile      = flag.String("profile", "", "Active quota profile (paid, free, or custom profile name)")
	flagConfigFile   = flag.String("config", "~/.gemtop.json", "Path to unified configuration JSON")
	flagProfilesFile = flag.String("profiles-file", "~/.gemtop-profiles.json", "Path to legacy custom profiles JSON (optional)")
	flagOverride     = flag.String("override", "", "Ad-hoc limit override (e.g. model:rpm=30,rpd=3000)")
	flagTarget       = flag.String("target", "", "Target upstream URL (e.g. https://generativelanguage.googleapis.com)")
	flagTimeout      = flag.Int("timeout", 0, "Upstream response header timeout in seconds (default 60)")
	flagPlain        = flag.Bool("plain", false, "Non-interactive accessible stream mode")
	flagNoColor      = flag.Bool("no-color", false, "Strips all ANSI colors; activates monochrome layout")
	flagStateFile    = flag.String("state-file", "", "Custom path to session state JSON file (default ~/.gemtop-state.json or ~/.gemtop-state-<port>.json)")
	flagAutoPort     = flag.Bool("auto-port", false, "Automatically bind to the next available loopback port if target port is already in use")

	keySanitizer = regexp.MustCompile(`([?&]key=)[^&]+`)
	pacificLoc   *time.Location
	profiles     = make(map[string]Profile)
	profilesLock sync.RWMutex
	stateFile    string
	colorEnabled       = true
	appConfig          AppConfig
	geminiMajorRegex   = regexp.MustCompile(`^gemini-(\d+)(?:\.[0-9]+)?`)
	driftDetected      bool
	driftLegacyModels  []string
	driftBaselineMajor int
)

const maxTailBuf = 64 * 1024 // 64 KB bounded tail buffer.

// extractGeminiMajorVersion extracts the major generation number from a model identifier
// (e.g., returns 3 for "gemini-3.8-flash", 1 for "gemini-1.5-flash", or 0 if unparseable).
func extractGeminiMajorVersion(modelName string) int {
	m := geminiMajorRegex.FindStringSubmatch(strings.ToLower(strings.TrimSpace(modelName)))
	if len(m) >= 2 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			return v
		}
	}
	return 0
}

// Section 4: Quota Profiles, Hybrid Configuration & Atomic Persistence

// loadAppConfig loads unified settings from embedded JSON defaults and optional ~/.gemtop.json.
func loadAppConfig(configPath string) (*AppConfig, error) {
	var cfg AppConfig
	if err := json.Unmarshal([]byte(defaultConfigJSON), &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse embedded default config: %w", err)
	}

	// Compute baseline major version across embedded default models
	baselineMajor := 0
	for _, prof := range cfg.Profiles {
		for mName := range prof.Models {
			if v := extractGeminiMajorVersion(mName); v > baselineMajor {
				baselineMajor = v
			}
		}
	}
	driftBaselineMajor = baselineMajor
	driftDetected = false
	driftLegacyModels = nil

	resolvedPath := expandHome(configPath)
	if data, err := os.ReadFile(resolvedPath); err == nil {
		// Attempt to unmarshal user config over defaults.
		var userCfg AppConfig
		if err := json.Unmarshal(data, &userCfg); err == nil {
			// Drift Detection: inspect all user-configured model names
			var offending []string
			seenOffending := make(map[string]bool)
			for _, prof := range userCfg.Profiles {
				for mName := range prof.Models {
					if v := extractGeminiMajorVersion(mName); v > 0 && v < baselineMajor {
						if !seenOffending[mName] {
							seenOffending[mName] = true
							offending = append(offending, mName)
						}
					}
				}
			}
			if len(offending) > 0 {
				driftDetected = true
				driftLegacyModels = offending
			}

			if userCfg.Port > 0 {
				cfg.Port = userCfg.Port
			}
			if userCfg.Target != "" {
				cfg.Target = userCfg.Target
			}
			if userCfg.APIKey != "" {
				cfg.APIKey = userCfg.APIKey
			}
			if userCfg.RefreshIntervalMS > 0 {
				cfg.RefreshIntervalMS = userCfg.RefreshIntervalMS
			}
			if userCfg.DefaultProfile != "" {
				cfg.DefaultProfile = userCfg.DefaultProfile
			}
			if userCfg.DefaultSortBy != "" {
				cfg.DefaultSortBy = userCfg.DefaultSortBy
			}
			if userCfg.TimeoutSeconds > 0 {
				cfg.TimeoutSeconds = userCfg.TimeoutSeconds
			}
			if len(userCfg.AllowedHosts) > 0 {
				cfg.AllowedHosts = append(userCfg.AllowedHosts, userCfg.AllowedHosts...)
			}
			if len(userCfg.Profiles) > 0 {
				if cfg.Profiles == nil {
					cfg.Profiles = make(map[string]Profile)
				}
				for pName, pDef := range userCfg.Profiles {
					existing, exists := cfg.Profiles[pName]
					if !exists {
						cfg.Profiles[pName] = pDef
					} else {
						// Merge models
						if existing.Models == nil {
							existing.Models = make(map[string]ModelLimits)
						}
						for mName, mLimit := range pDef.Models {
							existing.Models[mName] = mLimit
						}
						if pDef.Description != "" {
							existing.Description = pDef.Description
						}
						if pDef.APIKey != "" {
							existing.APIKey = pDef.APIKey
						}
						cfg.Profiles[pName] = existing
					}
				}
			}
		}
	}

	return &cfg, nil
}

// saveAppConfig serializes config into formatted JSON and writes it atomically to ~/.gemtop.json
// (or targetPath if specified) with secure POSIX permissions 0600.
func saveAppConfig(config AppConfig, targetPath ...string) error {
	filePath := expandHome("~/.gemtop.json")
	if len(targetPath) > 0 && targetPath[0] != "" {
		filePath = expandHome(targetPath[0])
	}

	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to serialize app config: %w", err)
	}

	dir := filepath.Dir(filePath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".gemtop-config-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary config file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()

	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to set 0600 permissions on temp config: %w", err)
	}

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write config bytes: %w", err)
	}

	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to sync temp config to disk: %w", err)
	}

	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to close temp config file: %w", err)
	}

	if err := os.Rename(tmpName, filePath); err != nil {
		return fmt.Errorf("failed to atomically commit config file: %w", err)
	}

	return nil
}

// ensureSecureConfigPermissions verifies and secures POSIX permissions on ~/.gemtop.json during application shutdown.
// If the file exists and its permissions are wider than 0600 (owner read/write only), it locks down the file to 0600
// and prints a security log.
func ensureSecureConfigPermissions(targetPath ...string) error {
	filePath := expandHome("~/.gemtop.json")
	if len(targetPath) > 0 && targetPath[0] != "" {
		filePath = expandHome(targetPath[0])
	}

	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to stat config file: %w", err)
	}

	perm := info.Mode().Perm()
	if perm != 0600 {
		if err := os.Chmod(filePath, 0600); err != nil {
			return fmt.Errorf("failed to lock down config permissions: %w", err)
		}
		fmt.Printf("🔒 Secured %s permissions to 0600 (was %04o)\n", filePath, perm)
	}
	return nil
}

// initProfiles populates built-in paid and free quota presets from appConfig.
func initProfiles() {
	profilesLock.Lock()
	defer profilesLock.Unlock()

	for k := range profiles {
		delete(profiles, k)
	}
	for pName, pDef := range appConfig.Profiles {
		profiles[pName] = pDef
	}
}

// resolveStateFilePath returns the isolated session state file path for an instance.
// If an explicit path is provided via cliStateFile, it is expanded and used directly.
// Otherwise, if port is non-zero and not 8080, it isolates state to ~/.gemtop-state-<port>.json.
func resolveStateFilePath(cliStateFile string, port int) string {
	if cliStateFile != "" {
		return expandHome(cliStateFile)
	}
	if port > 0 && port != 8080 {
		return expandHome(fmt.Sprintf("~/.gemtop-state-%d.json", port))
	}
	return expandHome("~/.gemtop-state.json")
}

// expandHome expands leading tilde characters to the user's home directory.
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// loadCustomProfiles loads custom quota profiles from the specified JSON file.
func loadCustomProfiles(filePath string) {
	resolved := expandHome(filePath)
	data, err := os.ReadFile(resolved)
	if err != nil {
		return // Custom profiles file is optional.
	}

	var custom map[string]Profile
	if err := json.Unmarshal(data, &custom); err != nil {
		return
	}

	profilesLock.Lock()
	defer profilesLock.Unlock()
	for name, p := range custom {
		profiles[name] = p
	}
}

// applyOverride parses and applies ad-hoc model quota overrides.
func applyOverride(activeProfile, overrideStr string) {
	if overrideStr == "" {
		return
	}

	// Expected syntax: model:rpm=30,tpm=2000000,rpd=3000
	parts := strings.Split(overrideStr, ":")
	if len(parts) != 2 {
		return
	}
	model := strings.TrimSpace(parts[0])
	rules := strings.Split(parts[1], ",")

	profilesLock.Lock()
	defer profilesLock.Unlock()

	p, exists := profiles[activeProfile]
	if !exists {
		p = Profile{Description: "Custom Active Profile", Models: make(map[string]ModelLimits)}
	}
	limits := p.Models[model]

	for _, rule := range rules {
		kv := strings.Split(strings.TrimSpace(rule), "=")
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		val, err := strconv.Atoi(strings.TrimSpace(kv[1]))
		if err != nil {
			continue
		}
		switch key {
		case "rpm":
			limits.RPM = val
		case "tpm":
			limits.TPM = val
		case "rpd":
			limits.RPD = val
		}
	}

	p.Models[model] = limits
	profiles[activeProfile] = p
}

// getLimitsForModel returns quota limits for a model within the given profile.
func getLimitsForModel(profileName, modelName string) ModelLimits {
	profilesLock.RLock()
	defer profilesLock.RUnlock()

	if prof, ok := profiles[profileName]; ok {
		if limits, found := prof.Models[modelName]; found {
			return limits
		}
	}

	// Safe fallback limits if model is unlisted.
	if profileName == "free" {
		return ModelLimits{RPM: 15, TPM: 1000000, RPD: 1500}
	}
	return ModelLimits{RPM: 1000, TPM: 4000000, RPD: 0}
}

// saveDiskState writes gateway metrics to disk atomically with permissions 0600.
func saveDiskState(state *GatewayState) {
	if stateFile == "" {
		return
	}

	state.RLock()
	nowPacific := time.Now().In(pacificLoc)
	todayStr := nowPacific.Format("2006-01-02")

	disk := DiskState{
		Date:      todayStr,
		RPDCounts: make(map[string]int),
		TotalReqs: make(map[string]int),
		Tokens:    make(map[string]int),
		Total2xx:  state.Total2xx,
		Total4xx:  state.Total4xx,
		Total429:  state.Total429,
		Total5xx:  state.Total5xx,
	}

	for name, m := range state.Models {
		disk.RPDCounts[name] = m.RPD
		disk.TotalReqs[name] = m.TotalReqs
		disk.Tokens[name] = m.TotalTokens
	}
	state.RUnlock()

	data, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return
	}

	dir := filepath.Dir(stateFile)
	tmp, err := os.CreateTemp(dir, ".gemtop-*.tmp")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // Clean up if rename fails
	}()

	_ = tmp.Chmod(0600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, stateFile)
}

// loadDiskState loads prior session statistics from ~/.gemtop-state.json (or legacy ~/.gemtop.json if present).
func loadDiskState(state *GatewayState) {
	if stateFile == "" {
		return
	}
	data, err := os.ReadFile(stateFile)
	if err != nil {
		// Fallback: check legacy state path if user upgraded
		legacyPath := expandHome("~/.gemtop.json")
		if legacyData, legacyErr := os.ReadFile(legacyPath); legacyErr == nil {
			var legacyDisk DiskState
			if err := json.Unmarshal(legacyData, &legacyDisk); err == nil && legacyDisk.Date != "" {
				data = legacyData
			} else {
				return
			}
		} else {
			return
		}
	}

	var disk DiskState
	if err := json.Unmarshal(data, &disk); err != nil {
		return
	}

	nowPacific := time.Now().In(pacificLoc)
	todayStr := nowPacific.Format("2006-01-02")
	isSameDay := disk.Date == todayStr

	state.Lock()
	defer state.Unlock()

	state.Total2xx = disk.Total2xx
	state.Total4xx = disk.Total4xx
	state.Total429 = disk.Total429
	state.Total5xx = disk.Total5xx

	for name, rpd := range disk.RPDCounts {
		m, exists := state.Models[name]
		if !exists {
			m = &ModelStats{
				Name:          name,
				LastSeen:      time.Now(),
				WindowHistory: make([]RequestSample, 0),
				History5m:     make([]RequestSample, 0),
			}
			state.Models[name] = m
		}
		if isSameDay {
			m.RPD = rpd
		} else {
			m.RPD = 0 // Section 4.3: Daily midnight rollover reset.
		}
		if reqs, ok := disk.TotalReqs[name]; ok {
			m.TotalReqs = reqs
		}
		if toks, ok := disk.Tokens[name]; ok {
			m.TotalTokens = toks
		}
	}
}

// checkPacificMidnightRollover resets daily RPD counters when Pacific date changes.
func checkPacificMidnightRollover(state *GatewayState, lastDate *string) {
	nowPacific := time.Now().In(pacificLoc)
	currentDate := nowPacific.Format("2006-01-02")

	if *lastDate != "" && *lastDate != currentDate {
		state.Lock()
		for _, m := range state.Models {
			m.RPD = 0
		}
		state.Unlock()
		saveDiskState(state)
	}
	*lastDate = currentDate
}

// Section 3: Reverse Proxy & Stream Pipeline

// resolveModelName extracts the model ID from the request URL path.
func resolveModelName(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p == "models" && i+1 < len(parts) {
			rawModel := parts[i+1]
			if rawModel == "" {
				continue
			}
			// Strip action suffix like :generateContent or :countTokens.
			if idx := strings.Index(rawModel, ":"); idx != -1 {
				rawModel = rawModel[:idx]
			}
			if rawModel != "" {
				return sanitizeTerminalString(rawModel)
			}
		}
	}
	return "system-or-meta"
}

// inspectingReadCloser transparently proxies bytes to the client while tapping the trailing 64 KB.
type inspectingReadCloser struct {
	rc         io.ReadCloser
	statusCode int
	modelName  string
	headers    http.Header
	state      *GatewayState
	tailBuf    []byte
	mu         sync.Mutex
	completed  bool
}

// newInspectingReadCloser constructs an inspectingReadCloser stream tap.
func newInspectingReadCloser(rc io.ReadCloser, statusCode int, modelName string, headers http.Header, state *GatewayState) *inspectingReadCloser {
	return &inspectingReadCloser{
		rc:         rc,
		statusCode: statusCode,
		modelName:  modelName,
		headers:    headers,
		state:      state,
		tailBuf:    make([]byte, 0, 8192),
	}
}

// Read implements io.Reader, piping bytes directly and storing only the tail buffer.
func (r *inspectingReadCloser) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	if n > 0 {
		r.mu.Lock()
		r.tailBuf = append(r.tailBuf, p[:n]...)
		// Section 5.4: Buffer safety caps tail inspection buffer at 64 KB.
		if len(r.tailBuf) > maxTailBuf {
			copy(r.tailBuf, r.tailBuf[len(r.tailBuf)-maxTailBuf:])
			r.tailBuf = r.tailBuf[:maxTailBuf]
		}
		r.mu.Unlock()
	}
	if err == io.EOF {
		r.mu.Lock()
		r.finishLocked()
		r.mu.Unlock()
	}
	return n, err
}

// Close implements io.Closer, finalizing stream accounting and closing the underlying stream.
func (r *inspectingReadCloser) Close() error {
	r.mu.Lock()
	r.finishLocked()
	r.mu.Unlock()
	return r.rc.Close()
}

// extractUsageMetadata parses usageMetadata from the tail buffer.
func extractUsageMetadata(data []byte) (UsageMetadata, bool) {
	key := []byte(`"usageMetadata"`)
	idx := bytes.LastIndex(data, key)
	if idx == -1 {
		return UsageMetadata{}, false
	}
	braceOffset := bytes.IndexByte(data[idx:], '{')
	if braceOffset == -1 {
		return UsageMetadata{}, false
	}
	start := idx + braceOffset
	depth := 0
	end := -1
scanLoop:
	for i := start; i < len(data); i++ {
		switch data[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i + 1
				break scanLoop
			}
		}
	}
	if end == -1 {
		return UsageMetadata{}, false
	}
	var meta UsageMetadata
	if err := json.Unmarshal(data[start:end], &meta); err == nil {
		if meta.TotalTokenCount > 0 || meta.PromptTokenCount > 0 || meta.CandidatesTokenCount > 0 {
			return meta, true
		}
	}
	return UsageMetadata{}, false
}

// sanitizeTerminalString strips non-printable ASCII, C0/C1 control characters (including ESC / ANSI, CSI, OSC),
// Unicode bidirectional override runes, and line breaks to prevent terminal injection and visual spoofing.
func sanitizeTerminalString(s string) string {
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

// extractErrorMessage extracts readable error information from API error responses.
func extractErrorMessage(data []byte, statusCode int) string {
	type ErrorResponse struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	var errResp ErrorResponse
	if err := json.Unmarshal(data, &errResp); err == nil && errResp.Error.Message != "" {
		msg := sanitizeTerminalString(errResp.Error.Message)
		if len(msg) > 40 {
			msg = msg[:37] + "..."
		}
		return fmt.Sprintf("%d %s (%s)", statusCode, http.StatusText(statusCode), msg)
	}
	return fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode))
}

// finishLocked processes usage metadata and updates telemetry state upon stream conclusion.
func (r *inspectingReadCloser) finishLocked() {
	if r.completed {
		return
	}
	r.completed = true

	usage, hasUsage := extractUsageMetadata(r.tailBuf)

	var retryIn time.Duration
	if r.statusCode == http.StatusTooManyRequests {
		if ra := r.headers.Get("Retry-After"); ra != "" {
			if secs, err := strconv.Atoi(ra); err == nil {
				retryIn = time.Duration(secs) * time.Second
			}
		}
	}

	var clientErr string
	if r.statusCode >= 400 {
		clientErr = extractErrorMessage(r.tailBuf, r.statusCode)
	}

	// Section 3.5: Decoupled Accounting Rule.
	r.state.recordCompletion(r.modelName, r.statusCode, usage, hasUsage, retryIn, clientErr)

	if *flagPlain {
		r.state.printPlainLog(r.modelName, r.statusCode, usage, hasUsage)
	}
}

// recordCompletion atomically updates gateway and model metrics for a finished request.
func (s *GatewayState) recordCompletion(modelName string, statusCode int, usage UsageMetadata, hasUsage bool, retryIn time.Duration, clientErr string) {
	s.Lock()
	defer s.Unlock()

	now := time.Now()

	switch {
	case statusCode >= 200 && statusCode < 300:
		s.Total2xx++
	case statusCode == http.StatusTooManyRequests:
		s.Total429++
		s.Total4xx++
		s.Last429Time = now
		s.Last429RetryIn = retryIn
	case statusCode >= 400 && statusCode < 500:
		s.Total4xx++
	case statusCode >= 500:
		s.Total5xx++
	}

	if statusCode >= 400 && clientErr != "" {
		s.LastClientError = clientErr
		s.LastClientTime = now
	}

	const maxTrackedModels = 64
	m, exists := s.Models[modelName]
	if !exists {
		// Section 5.6: Bounded model map cardinality prevents memory exhaustion.
		if len(s.Models) >= maxTrackedModels {
			var oldestName string
			var oldestTime time.Time
			for name, existingModel := range s.Models {
				if oldestName == "" || existingModel.LastSeen.Before(oldestTime) {
					oldestName = name
					oldestTime = existingModel.LastSeen
				}
			}
			delete(s.Models, oldestName)
		}

		m = &ModelStats{
			Name:          modelName,
			WindowHistory: make([]RequestSample, 0),
			History5m:     make([]RequestSample, 0),
		}
		s.Models[modelName] = m
	}

	m.LastSeen = now
	m.TotalReqs++
	m.RPD++

	tokensAdded := 0
	if hasUsage {
		tokensAdded = usage.TotalTokenCount
		m.TotalTokens += usage.TotalTokenCount
		m.PromptTokens += usage.PromptTokenCount
		m.OutputTokens += usage.CandidatesTokenCount
		m.CachedTokens += usage.CachedContentTokenCount
	}

	sample := RequestSample{
		Timestamp: now,
		Tokens:    tokensAdded,
	}
	m.WindowHistory = append(m.WindowHistory, sample)
	m.History5m = append(m.History5m, sample)
}

// recalculateWindows refreshes rolling 60-second and 5-minute sliding metrics.
func (s *GatewayState) recalculateWindows(now time.Time) {
	s.Lock()
	defer s.Unlock()

	cutoff60s := now.Add(-60 * time.Second)
	cutoff5m := now.Add(-5 * time.Minute)
	cutoffPrior4m := now.Add(-4 * time.Minute)

	for _, m := range s.Models {
		valid60 := m.WindowHistory[:0]
		rpm := 0
		tpm := 0
		for _, samp := range m.WindowHistory {
			if samp.Timestamp.After(cutoff60s) {
				valid60 = append(valid60, samp)
				rpm++
				tpm += samp.Tokens
			}
		}
		m.WindowHistory = valid60
		m.RPM = rpm
		m.TPM = tpm

		valid5m := m.History5m[:0]
		recent1mTokens := 0
		prior4mTokens := 0
		for _, samp := range m.History5m {
			if samp.Timestamp.After(cutoff5m) {
				valid5m = append(valid5m, samp)
				if samp.Timestamp.After(cutoff60s) {
					recent1mTokens += samp.Tokens
				} else if samp.Timestamp.After(cutoffPrior4m) {
					prior4mTokens += samp.Tokens
				}
			}
		}
		m.History5m = valid5m

		priorAvgPerMin := float64(prior4mTokens) / 3.0
		if priorAvgPerMin > 0 {
			m.ChurnPercent = ((float64(recent1mTokens) - priorAvgPerMin) / priorAvgPerMin) * 100.0
		} else if recent1mTokens > 0 {
			m.ChurnPercent = 100.0
		} else {
			m.ChurnPercent = 0.0
		}
	}
}

// printPlainLog logs timestamped metrics formatted for screen reader accessibility.
func (s *GatewayState) printPlainLog(modelName string, statusCode int, _ UsageMetadata, _ bool) {
	s.RLock()
	profName := s.CurrentProfile
	rpm := 0
	tpm := 0
	rpd := 0
	if m := s.Models[modelName]; m != nil {
		rpm = m.RPM
		tpm = m.TPM
		rpd = m.RPD
	}
	s.RUnlock()

	limits := getLimitsForModel(profName, modelName)
	nowStr := time.Now().Format("15:04:05")

	rpmPct := 0
	if limits.RPM > 0 {
		rpmPct = int(float64(rpm) / float64(limits.RPM) * 100)
	}
	tpmPct := 0
	if limits.TPM > 0 {
		tpmPct = int(float64(tpm) / float64(limits.TPM) * 100)
	}

	status := "OK"
	if rpmPct >= 90 || tpmPct >= 90 {
		status = "CRIT ! NEAR LIMIT"
	} else if rpmPct >= 80 || tpmPct >= 80 {
		status = "WARN"
	}

	fmt.Printf("[%s] %s: %d/%d RPM (%d%%), %s/%s TPM (%d%%), RPD: %d/%s. Status: %s. (HTTP %d)\n",
		nowStr,
		modelName,
		rpm, limits.RPM, rpmPct,
		formatCount(tpm), formatCount(limits.TPM), tpmPct,
		rpd, formatRPD(limits.RPD),
		status,
		statusCode,
	)
}

// Section 5: Security & Host Validation

// isAllowedHost verifies that the Host header matches loopback destinations or configured allowed_hosts to mitigate DNS rebinding.
func isAllowedHost(hostHeader string) bool {
	host := hostHeader
	if h, _, err := net.SplitHostPort(hostHeader); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return true
	}

	// Check configured allowed hosts
	for _, allowed := range appConfig.AllowedHosts {
		clean := allowed
		if h, _, err := net.SplitHostPort(clean); err == nil {
			clean = h
		}
		clean = strings.Trim(clean, "[]")
		clean = strings.TrimSuffix(strings.ToLower(clean), ".")
		if host == clean {
			return true
		}
	}

	return false
}

// isAllowedOrigin verifies that the Origin header (if present) targets a local loopback origin,
// mitigating drive-by cross-origin attacks (CSRF) from untrusted browser websites.
func isAllowedOrigin(originHeader string) bool {
	if originHeader == "" {
		return true
	}
	u, err := url.Parse(originHeader)
	if err != nil {
		return false
	}
	return isAllowedHost(u.Host)
}

// sanitizeURL removes sensitive API keys from logged URL query parameters.
func sanitizeURL(rawURL string) string {
	return keySanitizer.ReplaceAllString(rawURL, "$1[REDACTED]")
}

// Section 6 & 7: ANSI Terminal Formatting & Layout

// ansi returns ANSI escape sequences unless color is disabled.
func ansi(code string) string {
	if !colorEnabled {
		return ""
	}
	return code
}

// formatCount formats large numbers into compact k/M representations.
func formatCount(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000.0)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}

// formatCountExact formats numbers with standard comma thousand separators.
func formatCountExact(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	s := strconv.Itoa(n)
	var res []string
	for len(s) > 3 {
		res = append([]string{s[len(s)-3:]}, res...)
		s = s[:len(s)-3]
	}
	if len(s) > 0 {
		res = append([]string{s}, res...)
	}
	return strings.Join(res, ",")
}

// formatRPD renders daily request counts or "Inf" if unlimited.
func formatRPD(rpd int) string {
	if rpd == 0 {
		return "Inf"
	}
	return formatCountExact(rpd)
}

// renderBar draws a visual capacity progress bar.
func renderBar(current, limit, width int) string {
	if width <= 0 {
		width = 25
	}
	if limit <= 0 {
		fill := 8
		if fill > width {
			fill = width
		}
		return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
	}
	ratio := float64(current) / float64(limit)
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	fill := int(math.Round(ratio * float64(width)))
	if fill > width {
		fill = width
	}
	return "[" + strings.Repeat("█", fill) + strings.Repeat("░", width-fill) + "]"
}

// renderStatusBadge provides WCAG 2.1 accessible double-encoded status indicators.
func renderStatusBadge(percent int) string {
	if percent >= 90 {
		return ansi("\033[1;31m") + "[CRIT]" + ansi("\033[0m")
	}
	if percent >= 80 {
		return ansi("\033[1;33m") + "[WARN]" + ansi("\033[0m")
	}
	return ansi("\033[32m") + "[OK]" + ansi("\033[0m")
}

var ansiRegex = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripAnsi(s string) string {
	return ansiRegex.ReplaceAllString(s, "")
}

func visibleWidth(s string) int {
	clean := stripAnsi(s)
	w := 0
	for _, r := range clean {
		if r == 0x200B || r == 0xFEFF || (r >= 0x0300 && r <= 0x036F) {
			continue
		}
		if (r >= 0x1F300 && r <= 0x1F9FF) || (r >= 0x2600 && r <= 0x26FF && r != 0x26A0 && r != 0x2600) {
			w += 2
		} else {
			w += 1
		}
	}
	return w
}

func padRight(s string, targetWidth int) string {
	vw := visibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return s + strings.Repeat(" ", targetWidth-vw)
}

func padLeft(s string, targetWidth int) string {
	vw := visibleWidth(s)
	if vw >= targetWidth {
		return s
	}
	return strings.Repeat(" ", targetWidth-vw) + s
}

func truncateVisible(s string, maxVisible int) string {
	if visibleWidth(s) <= maxVisible {
		return s
	}
	var out strings.Builder
	currW := 0
	inEsc := false
	for _, r := range s {
		if r == 0x1b {
			inEsc = true
			out.WriteRune(r)
			continue
		}
		if inEsc {
			out.WriteRune(r)
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
			}
			continue
		}
		if currW+1 > maxVisible {
			break
		}
		out.WriteRune(r)
		currW++
	}
	return out.String()
}

const BoxInnerWidth = 72 // 1 ("│") + 1 (" ") + 72 + 1 (" ") + 1 ("│") = 76 columns total.

func makeBoxTop(title string) string {
	prefix := "╭─ " + title + " "
	pWidth := visibleWidth(prefix)
	dashes := 75 - pWidth // 76 - 1 ('╮')
	if dashes < 1 {
		dashes = 1
	}
	return prefix + strings.Repeat("─", dashes) + "╮"
}

func makeBoxBottom() string {
	return "╰" + strings.Repeat("─", 74) + "╯"
}

func makeBoxRow(content string) string {
	vw := visibleWidth(content)
	if vw > BoxInnerWidth {
		content = truncateVisible(content, BoxInnerWidth)
		vw = visibleWidth(content)
	}
	return "│ " + content + strings.Repeat(" ", BoxInnerWidth-vw) + " │"
}

func makeBoxRowSplit(left, right string) string {
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	space := BoxInnerWidth - leftW - rightW
	if space < 1 {
		space = 1
	}
	return "│ " + left + strings.Repeat(" ", space) + right + " │"
}

func formatRowSplit(left, right string, totalWidth int) string {
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	space := totalWidth - leftW - rightW
	if space < 1 {
		space = 1
	}
	return left + strings.Repeat(" ", space) + right
}

// formatScreen ensures every single line clears to the right (\033[K)
// and clears remaining lines to the bottom of the screen (\033[J).
func formatScreen(raw string) string {
	lines := strings.Split(raw, "\n")
	var b strings.Builder
	for i, line := range lines {
		b.WriteString(line)
		b.WriteString("\033[K") // Clear to end of line
		if i < len(lines)-1 {
			b.WriteRune('\n')
		}
	}
	b.WriteString("\033[J") // Clear from cursor to bottom of screen
	return b.String()
}

// renderSparkline generates a 10-bucket Unicode sparkline depicting 5-minute activity trends.
func renderSparkline(samples []RequestSample, totalBuckets int) string {
	runes := []rune{' ', ' ', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	buckets := make([]int, totalBuckets)
	now := time.Now()
	bucketDuration := (5 * time.Minute) / time.Duration(totalBuckets)

	for _, s := range samples {
		age := now.Sub(s.Timestamp)
		if age >= 0 && age < 5*time.Minute {
			bIdx := totalBuckets - 1 - int(age/bucketDuration)
			if bIdx >= 0 && bIdx < totalBuckets {
				buckets[bIdx] += s.Tokens
			}
		}
	}

	maxTokens := 0
	for _, v := range buckets {
		if v > maxTokens {
			maxTokens = v
		}
	}

	var sb strings.Builder
	for _, v := range buckets {
		if maxTokens == 0 || v == 0 {
			sb.WriteRune(' ')
			continue
		}
		idx := int(float64(v) / float64(maxTokens) * float64(len(runes)-1))
		if idx >= len(runes) {
			idx = len(runes) - 1
		}
		sb.WriteRune(runes[idx])
	}
	return sb.String()
}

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

// writeLine appends string s and a newline byte to the builder without heap allocations.
func writeLine(b *strings.Builder, s string) {
	b.WriteString(s)
	b.WriteByte('\n')
}

// renderEmptyState formats the initial empty state layout when no traffic has been received.
func renderEmptyState(state *GatewayState, port int) string {
	var buf strings.Builder
	pName := state.CurrentProfile
	profilesLock.RLock()
	profDesc := profiles[pName].Description
	if profDesc == "" {
		profDesc = pName
	}
	profilesLock.RUnlock()

	writeLine(&buf, makeBoxTop("gemtop ────────────────────────────────── [ v0.8.0-local ]"))
	writeLine(&buf, makeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ generativelanguage.googleapis.com", port)))
	writeLine(&buf, makeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), "Status: ● READY & LISTENING"))
	writeLine(&buf, makeBoxBottom())
	buf.WriteByte('\n')

	buf.WriteString(" 👋 Ready for traffic! No requests received yet.\n\n")

	if state.HasDeprecatedModels {
		baseline := state.BaselineMajorVersion
		if baseline == 0 {
			baseline = 3
		}
		offending := ""
		if len(state.DeprecatedModels) > 0 {
			offending = fmt.Sprintf(" (%s)", strings.Join(state.DeprecatedModels, ", "))
		}
		buf.WriteString(fmt.Sprintf(" ⚠️  Notice: Your ~/.gemtop.json contains legacy models (version < v%d%s).\n     Run without ~/.gemtop.json to inherit the embedded v0.8.0 defaults.\n\n", baseline, offending))
	}
	buf.WriteString(" How to connect your environment:\n")
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
	buf.WriteString(" • Environment Setup (Terminal):\n")
	buf.WriteString("   export GEMINI_API_KEY=\"your-gemini-api-key\"\n")
	buf.WriteString(fmt.Sprintf("   export GEMINI_API_ENDPOINT=\"http://localhost:%d\"\n\n", port))
	buf.WriteString(" • Quick Test (in another terminal):\n")
	buf.WriteString(fmt.Sprintf("   curl \"http://localhost:%d/v1beta/models?key=$GEMINI_API_KEY\"\n", port))
	buf.WriteString(fmt.Sprintf("   # or: curl -H \"x-goog-api-key: $GEMINI_API_KEY\" http://localhost:%d/v1beta/models\n\n", port))
	buf.WriteString(" • In IDEs / Coding Assistants (VS Code, Cursor, JetBrains):\n")
	buf.WriteString(fmt.Sprintf("   Point Gemini Base URL / Endpoint to: http://localhost:%d\n\n", port))
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
	buf.WriteString(fmt.Sprintf(" [q] Quit   [h] Help   [p] Change Profile (Current: %s)   [l] Quotas\n", profDesc))

	return buf.String()
}

// renderHelpOverlay displays keybindings and metric definitions.
func renderHelpOverlay() string {
	var b strings.Builder
	writeLine(&b, makeBoxTop("HELP & METRIC DEFINITIONS"))
	writeLine(&b, makeBoxRow("RPM: Requests Per Minute (Total API calls in rolling 60s window)"))
	writeLine(&b, makeBoxRow("TPM: Tokens Per Minute   (Input + Output tokens in rolling 60s window)"))
	writeLine(&b, makeBoxRow("RPD: Requests Per Day    (Daily requests, resets midnight Pacific Time)"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("DIAGNOSTICS:"))
	writeLine(&b, makeBoxRow("4xx: Client errors (400 Bad Request, 403 Invalid Key, 404 Model Not Met)"))
	writeLine(&b, makeBoxRow("429: Provider Throttled (Rate limit ceiling reached)"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("KEYBINDINGS:"))
	writeLine(&b, makeBoxRow("[Space] Pause/Resume screen refresh (background counters keep running)"))
	writeLine(&b, makeBoxRow("[c]     Clear current session counters"))
	writeLine(&b, makeBoxRow("[p]     Cycle active quota profile (Paid ➔ Free ➔ Custom)"))
	writeLine(&b, makeBoxRow("[s]     Toggle sorting metric (Tokens vs Requests)"))
	writeLine(&b, makeBoxRow("[l]     View Google Gemini Quota Portals & Limit discovery links"))
	writeLine(&b, makeBoxRow("[q]     Clean shutdown"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("Press [Esc] or [h] to close this help screen."))
	writeLine(&b, makeBoxBottom())
	return b.String()
}

// renderQuotaOverlay displays direct navigation links to Google AI Studio and Google Cloud Quota portals.
func renderQuotaOverlay() string {
	var b strings.Builder
	writeLine(&b, makeBoxTop("GOOGLE GEMINI QUOTA PORTALS & LIMITS"))
	writeLine(&b, makeBoxRow("Google does not expose real-time rate limits via Developer API keys."))
	writeLine(&b, makeBoxRow("Find your exact allocated tier, limits, and request increases at:"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("1. Google AI Studio (API Keys & Tier / Billing Setup):"))
	writeLine(&b, makeBoxRow("   https://aistudio.google.com/app/apikey"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("2. Google Cloud Console (Request Quota Increase):"))
	writeLine(&b, makeBoxRow("   https://console.cloud.google.com/iam-admin/quotas"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("3. Official Gemini API Pricing & Rate Limits Overview:"))
	writeLine(&b, makeBoxRow("   https://ai.google.dev/pricing"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("TIER SUMMARY:"))
	writeLine(&b, makeBoxRow("• Free: 15 RPM / 1M TPM / 1500 RPD (Gemini 3.8/3.5 Flash), Prompts may train models"))
	writeLine(&b, makeBoxRow("• Paid: 1000 RPM / 4M TPM / Inf RPD (Pay-as-you-go), Data is private"))
	writeLine(&b, makeBoxRow("• Custom: Configurable via ~/.gemtop.json or GCP Quota Increase requests"))
	writeLine(&b, makeBoxRow(""))
	writeLine(&b, makeBoxRow("Press [Esc] or [l] to close this quota screen."))
	writeLine(&b, makeBoxBottom())
	return b.String()
}

// modelOrder pairs a model statistics record with its sorting score.
type modelOrder struct {
	m     *ModelStats
	score int
}

// renderDashboardHeader formats the top proxy status header box.
func renderDashboardHeader(buf *strings.Builder, pName string, activeModelsCount int, uptimeStr string, statusLabel string, port int) {
	writeLine(buf, makeBoxTop("gemtop ────────────────────────────────── [ v0.8.0-local ]"))
	writeLine(buf, makeBoxRow(fmt.Sprintf("Proxy:   http://localhost:%d ➔ generativelanguage.googleapis.com", port)))
	writeLine(buf, makeBoxRowSplit(fmt.Sprintf("Profile: [ %s ]", pName), fmt.Sprintf("Active Models: %-2d   Uptime: %s", activeModelsCount, uptimeStr)))
	writeLine(buf, makeBoxRowSplit("Status:  "+statusLabel, "Host Filter: ACTIVE (Dual-Stack)"))
	writeLine(buf, makeBoxBottom())
}

// renderAggregateTotalsSection formats the aggregate metrics and context caching efficiency box.
func renderAggregateTotalsSection(buf *strings.Builder, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens int, churnStr string, spark string) {
	sumInOut := totPromptTokens + totOutputTokens
	inPct := 0
	outPct := 0
	if sumInOut > 0 {
		inPct = int(float64(totPromptTokens) / float64(sumInOut) * 100)
		outPct = 100 - inPct
	}
	inBar := renderBar(totPromptTokens, sumInOut, 16)
	outBar := renderBar(totOutputTokens, sumInOut, 5)

	cachingHitRate := 0
	if totPromptTokens+totCachedTokens > 0 {
		cachingHitRate = int(float64(totCachedTokens) / float64(totPromptTokens+totCachedTokens) * 100)
	}

	writeLine(buf, makeBoxTop("[Σ] AGGREGATE TOTALS (All Models)"))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Throughput:  %-3d RPM       TPM: %-7s tokens/min", totRPM, formatCount(totTPM)),
		fmt.Sprintf("Churn: %s", churnStr),
	))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Activity:    %s (5m trend)", spark),
		fmt.Sprintf("Today: %s reqs · %s tokens", formatCountExact(totTodayReqs), formatCount(totTodayTokens)),
	))
	writeLine(buf, makeBoxRowSplit(
		fmt.Sprintf("Token Split: In: %s (%d%%) %s", formatCount(totPromptTokens), inPct, inBar),
		fmt.Sprintf("Out: %s (%d%%) %s", formatCount(totOutputTokens), outPct, outBar),
	))
	writeLine(buf, makeBoxRow(
		fmt.Sprintf("Efficiency:  %s tokens reused via Context Caching (%d%% hit rate)", formatCount(totCachedTokens), cachingHitRate),
	))
	writeLine(buf, makeBoxBottom())
}

// renderTopModelsSection formats the top active models metrics ranking.
func renderTopModelsSection(buf *strings.Builder, ordered []modelOrder, pName string, topLimit, h int) {
	buf.WriteString(fmt.Sprintf(" TOP %d ACTIVE MODELS (Last 15m)\n", topLimit))
	buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")

	topCount := topLimit
	if len(ordered) < topCount {
		topCount = len(ordered)
	}

	totalTrafficScore := 0
	for _, o := range ordered {
		totalTrafficScore += o.score
	}

	for i := 0; i < topCount; i++ {
		m := ordered[i].m
		limits := getLimitsForModel(pName, m.Name)

		trafficShare := 0
		if totalTrafficScore > 0 {
			trafficShare = int(float64(ordered[i].score) / float64(totalTrafficScore) * 100)
		}

		seenAgo := time.Since(m.LastSeen)
		seenStr := fmt.Sprintf("%ds", int(seenAgo.Seconds()))
		if seenAgo.Minutes() >= 1 {
			seenStr = fmt.Sprintf("%dm", int(seenAgo.Minutes()))
		}

		rpmPct := 0
		if limits.RPM > 0 {
			rpmPct = int(float64(m.RPM) / float64(limits.RPM) * 100)
		}
		rpmLeft := limits.RPM - m.RPM
		if rpmLeft < 0 {
			rpmLeft = 0
		}
		rpmBadge := renderStatusBadge(rpmPct)

		tpmPct := 0
		if limits.TPM > 0 {
			tpmPct = int(float64(m.TPM) / float64(limits.TPM) * 100)
		}
		tpmBadge := renderStatusBadge(tpmPct)
		modelChurn := fmt.Sprintf("▲ +%.0f%%", m.ChurnPercent)
		if m.ChurnPercent < 0 {
			modelChurn = fmt.Sprintf("▼ %.0f%%", m.ChurnPercent)
		} else if m.ChurnPercent == 0 {
			modelChurn = "▬  0%"
		}

		rpdPct := 0
		if limits.RPD > 0 {
			rpdPct = int(float64(m.RPD) / float64(limits.RPD) * 100)
		}
		rpdBadge := renderStatusBadge(rpdPct)
		rpdLeftStr := ""
		if limits.RPD > 0 {
			left := limits.RPD - m.RPD
			if left < 0 {
				left = 0
			}
			rpdLeftStr = fmt.Sprintf("(%s left)", formatCountExact(left))
		}

		barWidth := 20
		mTitle := fmt.Sprintf(" #%d %s", i+1, m.Name)
		mMeta := fmt.Sprintf("[ %2d%% of traffic ]  Seen: %s", trafficShare, seenStr)
		writeLine(buf, formatRowSplit(mTitle, mMeta, 76))

		rpmRatio := padLeft(strconv.Itoa(m.RPM), 6) + " / " + padRight(strconv.Itoa(limits.RPM), 6)
		buf.WriteString(fmt.Sprintf("    RPM  %s  %s  %s  %s  Left: %d\n",
			renderBar(m.RPM, limits.RPM, barWidth),
			rpmRatio,
			padLeft(fmt.Sprintf("%d%%", rpmPct), 4),
			padRight(rpmBadge, 8),
			rpmLeft,
		))

		tpmRatio := padLeft(formatCount(m.TPM), 6) + " / " + padRight(formatCount(limits.TPM), 6)
		buf.WriteString(fmt.Sprintf("    TPM  %s  %s  %s  %s  %s\n",
			renderBar(m.TPM, limits.TPM, barWidth),
			tpmRatio,
			padLeft(fmt.Sprintf("%d%%", tpmPct), 4),
			padRight(tpmBadge, 8),
			modelChurn,
		))

		rpdLimitStr := "Inf"
		if limits.RPD > 0 {
			rpdLimitStr = formatCountExact(limits.RPD)
		}
		rpdRatio := padLeft(formatCountExact(m.RPD), 6) + " / " + padRight(rpdLimitStr, 6)
		if h < 28 {
			buf.WriteString(fmt.Sprintf("    RPD  %s  %s  %s  %s  %s\n",
				renderBar(m.RPD, limits.RPD, barWidth),
				rpdRatio,
				padLeft(fmt.Sprintf("%d%%", rpdPct), 4),
				padRight(rpdBadge, 8),
				rpdLeftStr,
			))
		} else {
			buf.WriteString(fmt.Sprintf("    RPD  %s  %s  %s  %s  %s\n\n",
				renderBar(m.RPD, limits.RPD, barWidth),
				rpdRatio,
				padLeft(fmt.Sprintf("%d%%", rpdPct), 4),
				padRight(rpdBadge, 8),
				rpdLeftStr,
			))
		}
	}

	if len(ordered) > topCount {
		remCount := len(ordered) - topCount
		var remNames []string
		for i := topCount; i < len(ordered); i++ {
			remNames = append(remNames, ordered[i].m.Name)
		}
		remLine := fmt.Sprintf("  + %d other inactive/minor model (%s) ➔ [<1%% of traffic]", remCount, strings.Join(remNames, ", "))
		if visibleWidth(remLine) > 76 {
			remLine = truncateVisible(remLine, 76)
		}
		writeLine(buf, remLine)
	}
}

// renderGatewayHealthSection formats the gateway status breakdown and diagnostics footer.
func renderGatewayHealthSection(buf *strings.Builder, state *GatewayState, h int) {
	if h < 28 {
		lastIssueStr := "None"
		if state.LastClientError != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm ago", int(ago.Minutes()))
			}
			lastIssueStr = fmt.Sprintf("%s (%s)", state.LastClientError, agoStr)
		}
		healthLine := fmt.Sprintf(" Health: %dx 2xx │ %dx 4xx │ %dx 429 │ %dx 5xx │ Last Issue: %s",
			state.Total2xx, state.Total4xx, state.Total429, state.Total5xx, lastIssueStr)
		if visibleWidth(healthLine) > 76 {
			healthLine = truncateVisible(healthLine, 76)
		}
		writeLine(buf, healthLine)
		writeLine(buf, " [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	} else {
		buf.WriteString(" ────────────────────────────────────────────────────────────────────────────\n")
		buf.WriteString(" GATEWAY HEALTH & DIAGNOSTICS\n")
		buf.WriteString(fmt.Sprintf(" Status Breakdown: %dx 2xx OK │ %dx 4xx Client Error │ %dx 429 Throttle │ %dx 5xx\n",
			state.Total2xx, state.Total4xx, state.Total429, state.Total5xx))

		if state.LastClientError != "" {
			ago := time.Since(state.LastClientTime)
			agoStr := fmt.Sprintf("%ds ago", int(ago.Seconds()))
			if ago.Minutes() >= 1 {
				agoStr = fmt.Sprintf("%dm %ds ago", int(ago.Minutes()), int(ago.Seconds())%60)
			}
			buf.WriteString(fmt.Sprintf(" Last Issue:       %s · %s\n", state.LastClientError, agoStr))
		} else {
			buf.WriteString(" Last Issue:       None (100% nominal)\n")
		}

		if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
			buf.WriteString(" Quota Portal:     https://console.cloud.google.com/iam-admin/quotas\n")
		}

		if state.HasDeprecatedModels {
			baseline := state.BaselineMajorVersion
			if baseline == 0 {
				baseline = 3
			}
			offending := ""
			if len(state.DeprecatedModels) > 0 {
				offending = fmt.Sprintf(" (%s)", strings.Join(state.DeprecatedModels, ", "))
			}
			buf.WriteString(fmt.Sprintf(" Drift Warning:   ⚠️ ~/.gemtop.json contains legacy models < v%d%s\n", baseline, offending))
		}
		buf.WriteString("\n [q] Quit   [Space] Pause   [h/?] Help   [p] Profile   [l] Quotas   [s] Sort")
	}
}

// renderActiveDashboard formats the main operational telemetry dashboard.
func renderActiveDashboard(state *GatewayState, port int, termHeight ...int) string {
	state.RLock()
	defer state.RUnlock()

	h := 24
	if len(termHeight) > 0 && termHeight[0] > 0 {
		h = termHeight[0]
	}

	var buf strings.Builder
	pName := state.CurrentProfile
	activeModelsCount := len(state.Models)
	uptime := time.Since(state.StartTime)
	uptimeStr := fmt.Sprintf("%02dh %02dm", int(uptime.Hours()), int(uptime.Minutes())%60)

	statusLabel := ansi("\033[32m") + "● NOMINAL" + ansi("\033[0m")
	if state.IsPaused {
		statusLabel = ansi("\033[33m") + "⏸ PAUSED" + ansi("\033[0m")
	} else if state.Total429 > 0 && time.Since(state.Last429Time) < 5*time.Minute {
		statusLabel = ansi("\033[1;31m") + "🛑 THROTTLED" + ansi("\033[0m")
	}

	renderDashboardHeader(&buf, pName, activeModelsCount, uptimeStr, statusLabel, port)

	totRPM, totTPM, totTodayReqs, totTodayTokens := 0, 0, 0, 0
	totPromptTokens, totOutputTokens, totCachedTokens := 0, 0, 0
	var all5mSamples []RequestSample
	var ordered []modelOrder

	for _, m := range state.Models {
		totRPM += m.RPM
		totTPM += m.TPM
		totTodayReqs += m.RPD
		totTodayTokens += m.TotalTokens
		totPromptTokens += m.PromptTokens
		totOutputTokens += m.OutputTokens
		totCachedTokens += m.CachedTokens
		all5mSamples = append(all5mSamples, m.History5m...)

		score := m.TotalTokens
		if state.SortBy == "requests" {
			score = m.TotalReqs
		}
		ordered = append(ordered, modelOrder{m: m, score: score})
	}

	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].score > ordered[j].score
	})

	aggChurn := 0.0
	if len(state.Models) > 0 {
		churnSum := 0.0
		for _, m := range state.Models {
			churnSum += m.ChurnPercent
		}
		aggChurn = churnSum / float64(len(state.Models))
	}
	churnStr := fmt.Sprintf("▲ +%.0f%%", aggChurn)
	if aggChurn < 0 {
		churnStr = fmt.Sprintf("▼ %.0f%%", aggChurn)
	} else if aggChurn == 0 {
		churnStr = "▬  0%"
	}

	spark := renderSparkline(all5mSamples, 10)
	renderAggregateTotalsSection(&buf, totRPM, totTPM, totTodayReqs, totTodayTokens, totPromptTokens, totOutputTokens, totCachedTokens, churnStr, spark)

	topLimit := 3
	if h < 28 {
		topLimit = 2
	}

	renderTopModelsSection(&buf, ordered, pName, topLimit, h)
	renderGatewayHealthSection(&buf, state, h)

	res := buf.String()
	if h < 28 {
		lines := strings.Split(res, "\n")
		if len(lines) > 24 {
			res = strings.Join(lines[:24], "\n")
		}
	}
	return res
}

// Section 6: Terminal Raw Mode & Input Handling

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

// main initializes the gateway, starts the HTTP reverse proxy, and runs the TUI loop.
func main() {
	flag.Parse()

	// Section 6.3: NO_COLOR Compliance.
	if os.Getenv("NO_COLOR") != "" || *flagNoColor {
		colorEnabled = false
	}

	// Section 4.3: America/Los_Angeles Pacific Time location for midnight rollover.
	var err error
	pacificLoc, err = time.LoadLocation("America/Los_Angeles")
	if err != nil {
		pacificLoc = time.FixedZone("PST", -8*3600)
	}

	// Load unified hybrid configuration (Embedded Defaults + ~/.gemtop.json overlay)
	cfg, cfgErr := loadAppConfig(*flagConfigFile)
	if cfgErr != nil {
		log.Printf("Warning: failed to load config: %v", cfgErr)
		var defaultCfg AppConfig
		_ = json.Unmarshal([]byte(defaultConfigJSON), &defaultCfg)
		cfg = &defaultCfg
	}
	appConfig = *cfg

	// Apply CLI flag overrides over config file settings (standard precedence)
	port := appConfig.Port
	if *flagPort > 0 {
		port = *flagPort
	}
	if port <= 0 {
		port = 8080
	}

	// Section 3.1 & 5.1: Dual-Stack loopback binding strictly to localhost with auto-port support.
	addr := "localhost:" + strconv.Itoa(port)
	listener, err := net.Listen("tcp", addr)
	if err != nil && *flagAutoPort && (strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE)) {
		originalPort := port
		for offset := 1; offset <= 10; offset++ {
			tryPort := originalPort + offset
			tryAddr := "localhost:" + strconv.Itoa(tryPort)
			if l, tryErr := net.Listen("tcp", tryAddr); tryErr == nil {
				listener = l
				port = tryPort
				addr = tryAddr
				err = nil
				fmt.Printf("ℹ️  Port %d was in use; auto-port bound to %s\n", originalPort, addr)
				break
			}
		}
	}
	if err != nil {
		// Section 6.8: Port collision handling.
		if strings.Contains(err.Error(), "address already in use") || errors.Is(err, syscall.EADDRINUSE) {
			fmt.Fprintf(os.Stderr, "❌ Error: Port %d is in use. Run with -port=%d or use -auto-port\n", port, port+1)
			os.Exit(1)
		}
		log.Fatalf("Failed to bind on %s: %v", addr, err)
	}

	activeProfile := appConfig.DefaultProfile
	if *flagProfile != "" {
		activeProfile = *flagProfile
	}
	if activeProfile == "" {
		activeProfile = "paid"
	}

	targetStr := appConfig.Target
	if *flagTarget != "" {
		targetStr = *flagTarget
	}
	if targetStr == "" {
		targetStr = "https://generativelanguage.googleapis.com"
	}

	initProfiles()
	loadCustomProfiles(*flagProfilesFile)
	applyOverride(activeProfile, *flagOverride)

	// Multi-instance state isolation: defaults to ~/.gemtop-state.json (or ~/.gemtop-state-<port>.json for non-default ports)
	stateFile = resolveStateFilePath(*flagStateFile, port)

	sortByMetric := "tokens"
	if appConfig.DefaultSortBy != "" {
		sortByMetric = appConfig.DefaultSortBy
	}

	gatewayState := &GatewayState{
		Models:               make(map[string]*ModelStats),
		StartTime:            time.Now(),
		SortBy:               sortByMetric,
		CurrentProfile:       activeProfile,
		HasDeprecatedModels:  driftDetected,
		DeprecatedModels:     driftLegacyModels,
		BaselineMajorVersion: driftBaselineMajor,
	}

	loadDiskState(gatewayState)

	targetURL, err := url.Parse(targetStr)
	if err != nil {
		log.Fatalf("Invalid target URL: %v", err)
	}
	if targetURL.Scheme != "https" && targetURL.Scheme != "http" {
		log.Fatalf("Invalid target URL scheme: %s (must be http or https)", targetURL.Scheme)
	}

	timeoutSec := 60
	if appConfig.TimeoutSeconds > 0 {
		timeoutSec = appConfig.TimeoutSeconds
	}
	if *flagTimeout > 0 {
		timeoutSec = *flagTimeout
	}

	proxy := httputil.NewSingleHostReverseProxy(targetURL)
	proxy.FlushInterval = -1 // Section 3.3: Streaming flush.
	proxy.Transport = &http.Transport{
		DisableCompression:    true, // Prevents automatic gzip injection.
		ResponseHeaderTimeout: time.Duration(timeoutSec) * time.Second,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
	}

	director := proxy.Director
	proxy.Director = func(req *http.Request) {
		director(req)
		req.Host = targetURL.Host
		req.Header.Del("Accept-Encoding") // Section 3.2: Gzip prevention.

		// Fallback: If client did not provide an API key in query params or headers,
		// inject key from active profile, appConfig, or ambient environment variables ONLY for safe local non-cross-origin requests.
		if req.URL.Query().Get("key") == "" && req.Header.Get("x-goog-api-key") == "" && req.Header.Get("Authorization") == "" {
			if isAllowedOrigin(req.Header.Get("Origin")) && req.Header.Get("Sec-Fetch-Site") != "cross-site" {
				keyToInject := ""
				profilesLock.RLock()
				if prof, ok := profiles[activeProfile]; ok && prof.APIKey != "" {
					keyToInject = prof.APIKey
				}
				profilesLock.RUnlock()
				if keyToInject == "" && appConfig.APIKey != "" {
					keyToInject = appConfig.APIKey
				}
				if keyToInject == "" {
					keyToInject = os.Getenv("GEMINI_API_KEY")
				}
				if keyToInject == "" {
					keyToInject = os.Getenv("GOOGLE_API_KEY")
				}
				if keyToInject != "" {
					req.Header.Set("x-goog-api-key", keyToInject)
				}
			}
		}
	}

	proxy.ErrorHandler = func(rw http.ResponseWriter, req *http.Request, _ error) {
		gatewayState.Lock()
		gatewayState.Total5xx++
		sanitizedURL := sanitizeURL(req.URL.String())
		errMsg := fmt.Sprintf("502 Bad Gateway (Upstream error for %s)", sanitizedURL)
		if len(errMsg) > 60 {
			errMsg = errMsg[:57] + "..."
		}
		gatewayState.LastClientError = errMsg
		gatewayState.LastClientTime = time.Now()
		gatewayState.Unlock()

		http.Error(rw, "Bad Gateway: Upstream connection error", http.StatusBadGateway)
	}

	proxy.ModifyResponse = func(res *http.Response) error {
		modelName := resolveModelName(res.Request.URL.Path)
		res.Body = newInspectingReadCloser(res.Body, res.StatusCode, modelName, res.Header, gatewayState)
		return nil
	}

	handler := http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Section 5.2: Host header validation (DNS rebinding guard).
		if !isAllowedHost(req.Host) {
			http.Error(rw, "Forbidden: Invalid Host Header (gemtop loopback guard)", http.StatusForbidden)
			return
		}
		// Section 5.3: Origin validation (Anti-CSRF / Drive-by cross-site attack guard).
		if origin := req.Header.Get("Origin"); origin != "" && !isAllowedOrigin(origin) {
			http.Error(rw, "Forbidden: Cross-origin request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		// Section 5.3: Fetch metadata cross-site guard.
		if fetchSite := req.Header.Get("Sec-Fetch-Site"); fetchSite == "cross-site" {
			http.Error(rw, "Forbidden: Cross-site request blocked by gemtop security policy", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(rw, req)
	})

	// Section 5.7: HTTP server timeout hardening against slow connection starvation.
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20, // 1 MB limit
	}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Proxy error: %v", err)
			cancel()
		}
	}()

	// Section 6.1: Terminal raw mode guard.
	fi, err := os.Stdin.Stat()
	isTerminal := err == nil && (fi.Mode()&os.ModeCharDevice) != 0

	sigChan := make(chan os.Signal, 2)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	go func() {
		<-sigChan
		cancel()
		// If a second termination signal arrives while shutting down, force terminal restoration and terminate immediately.
		<-sigChan
		if isTerminal && !*flagPlain {
			restoreTerminal()
		}
		os.Exit(130)
	}()

	triggerRender := make(chan struct{}, 1)

	// Section 6.1: Instant responsive window resize via POSIX SIGWINCH signal.
	winchChan := make(chan os.Signal, 1)
	signal.Notify(winchChan, syscall.SIGWINCH)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-winchChan:
				select {
				case triggerRender <- struct{}{}:
				default:
				}
			}
		}
	}()

	if isTerminal && !*flagPlain {
		if _, err := setRawMode(); err == nil {
			defer restoreTerminal()
			defer recoverWithTerminalRestore("main loop", nil)
			fmt.Print("\033[?1049h\033[?25l") // Enter alternate screen buffer and hide cursor.
		}
		go handleKeypresses(gatewayState, cancel, triggerRender)
	}

	refreshDuration := 1 * time.Second
	if appConfig.RefreshIntervalMS > 0 {
		refreshDuration = time.Duration(appConfig.RefreshIntervalMS) * time.Millisecond
	}
	ticker := time.NewTicker(refreshDuration)
	defer ticker.Stop()

	flushTicker := time.NewTicker(30 * time.Second)
	defer flushTicker.Stop()

	lastPacificDate := ""
	firstRender := true

	if !*flagPlain {
		fmt.Print("\033[2J\033[H")
	}

	renderScreen := func() {
		if *flagPlain {
			return
		}
		w, h := getTerminalSize()
		if w < 80 || h < 24 {
			fmt.Print("\033[H\033[2J")
			fmt.Printf("[gemtop: Terminal too small (need 80x24, currently %dx%d). Enlarge window or run with -plain]\n", w, h)
			return
		}

		gatewayState.RLock()
		showHelp := gatewayState.ShowHelp
		showQuotas := gatewayState.ShowQuotas
		modelCount := len(gatewayState.Models)
		gatewayState.RUnlock()

		var output string
		if showQuotas {
			output = renderQuotaOverlay()
		} else if showHelp {
			output = renderHelpOverlay()
		} else if modelCount == 0 {
			output = renderEmptyState(gatewayState, port)
		} else {
			output = renderActiveDashboard(gatewayState, port, h)
		}

		fmt.Print("\033[H" + formatScreen(output))
	}

	for {
		select {
		case <-ctx.Done():
			saveDiskState(gatewayState)
			if err := ensureSecureConfigPermissions(); err != nil {
				log.Printf("warning: secure config permissions check: %v", err)
			}
			if !*flagPlain && isTerminal {
				restoreTerminal()
			}
			shutdownCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = server.Shutdown(shutdownCtx)
			sCancel()
			fmt.Println("\ngemtop: Clean shutdown completed.")
			return

		case <-flushTicker.C:
			saveDiskState(gatewayState)

		case <-triggerRender:
			renderScreen()

		case now := <-ticker.C:
			checkPacificMidnightRollover(gatewayState, &lastPacificDate)
			gatewayState.recalculateWindows(now)

			gatewayState.RLock()
			isPaused := gatewayState.IsPaused
			gatewayState.RUnlock()

			if isPaused && !firstRender {
				continue
			}
			firstRender = false
			renderScreen()
		}
	}
}

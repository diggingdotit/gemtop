package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"gemtop/internal/config"
	"gemtop/internal/stats"
	"gemtop/internal/terminal"
)

const (
	// DefaultUsagePollInterval is the default polling cadence for official `agy usage` quotas.
	DefaultUsagePollInterval = time.Duration(config.DefaultAntigravityUsagePollSeconds) * time.Second

	// MinUsagePollInterval is the safety floor enforced on positive polling intervals.
	MinUsagePollInterval = time.Duration(config.MinAntigravityUsagePollSeconds) * time.Second

	// DefaultUsageTimeout caps each `agy usage --output-format json` invocation.
	DefaultUsageTimeout = 5 * time.Second

	// maxUsageOutputBytes bounds subprocess stdout and stderr buffering to 64 KB.
	maxUsageOutputBytes = 64 * 1024

	// maxUsageGroups bounds parsed quota group cardinality.
	maxUsageGroups = 16
)

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		l.truncated = true
		return len(p), nil
	}
	remain := l.limit - l.buf.Len()
	if remain > 0 {
		chunk := p
		if len(chunk) > remain {
			chunk = p[:remain]
			l.truncated = true
		}
		_, _ = l.buf.Write(chunk)
	} else {
		l.truncated = true
	}
	return len(p), nil
}

// UsageCommandRunner executes the `agy` binary without a shell and returns bounded stdout or stderr context on error.
type UsageCommandRunner func(ctx context.Context, binPath string, args ...string) (stdout []byte, stderr []byte, err error)

// UsagePollerOption configures a UsagePoller instance.
type UsagePollerOption func(*UsagePoller)

// WithUsagePollInterval overrides the polling cadence (clamped to MinUsagePollInterval when positive).
func WithUsagePollInterval(d time.Duration) UsagePollerOption {
	return func(p *UsagePoller) {
		if d <= 0 {
			p.pollInterval = 0
			return
		}
		if d < MinUsagePollInterval {
			d = MinUsagePollInterval
		}
		p.pollInterval = d
	}
}

// WithUsageTimeout overrides the per-invocation subprocess timeout.
func WithUsageTimeout(d time.Duration) UsagePollerOption {
	return func(p *UsagePoller) {
		if d > 0 {
			p.timeout = d
		}
	}
}

// WithUsageLookPath overrides exec.LookPath for deterministic testing.
func WithUsageLookPath(fn func(file string) (string, error)) UsagePollerOption {
	return func(p *UsagePoller) {
		if fn != nil {
			p.lookPath = fn
		}
	}
}

// WithUsageCommandRunner overrides subprocess execution for deterministic testing.
func WithUsageCommandRunner(fn UsageCommandRunner) UsagePollerOption {
	return func(p *UsagePoller) {
		if fn != nil {
			p.runCmd = fn
		}
	}
}

// WithUsageClock overrides the clock used for UpdatedAt timestamps in snapshots.
func WithUsageClock(fn func() time.Time) UsagePollerOption {
	return func(p *UsagePoller) {
		if fn != nil {
			p.nowFn = fn
		}
	}
}

// UsagePoller polls `agy usage --output-format json` non-blockingly and emits official
// AntigravityQuotaSnapshot updates (or explicit fallback states) via onUpdate.
type UsagePoller struct {
	pollInterval time.Duration
	timeout      time.Duration
	lookPath     func(file string) (string, error)
	runCmd       UsageCommandRunner
	nowFn        func() time.Time
	onUpdate     func(stats.AntigravityQuotaSnapshot)
	inFlight     atomic.Bool
}

// NewUsagePoller constructs a UsagePoller emitting snapshots via onUpdate.
func NewUsagePoller(onUpdate func(stats.AntigravityQuotaSnapshot), opts ...UsagePollerOption) *UsagePoller {
	p := &UsagePoller{
		pollInterval: DefaultUsagePollInterval,
		timeout:      DefaultUsageTimeout,
		lookPath:     exec.LookPath,
		runCmd:       defaultUsageCommandRunner,
		nowFn:        time.Now,
		onUpdate:     onUpdate,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

func defaultUsageCommandRunner(ctx context.Context, binPath string, _ ...string) ([]byte, []byte, error) {
	if filepath.Base(binPath) != "agy" {
		return nil, nil, errors.New("unexpected agy binary path")
	}
	cmd := exec.CommandContext(ctx, binPath, "usage", "--output-format", "json")
	cmd.WaitDelay = 500 * time.Millisecond
	stdout := &limitedBuffer{limit: maxUsageOutputBytes}
	stderr := &limitedBuffer{limit: maxUsageOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	return stdout.buf.Bytes(), stderr.buf.Bytes(), err
}

// PollInterval returns the effective polling duration (0 if disabled).
func (p *UsagePoller) PollInterval() time.Duration {
	if p == nil {
		return 0
	}
	return p.pollInterval
}

// Run immediately polls once and repeats on pollInterval until ctx is cancelled.
// If pollInterval <= 0, it records polling-disabled status once and returns immediately.
func (p *UsagePoller) Run(ctx context.Context) {
	if p == nil {
		return
	}
	if p.pollInterval <= 0 {
		if p.onUpdate != nil {
			p.onUpdate(stats.AntigravityQuotaSnapshot{
				Available: false,
				Source:    "agy /usage",
				Reason:    "CLI polling disabled",
				UpdatedAt: p.nowFn().UTC(),
			})
		}
		return
	}

	p.PollOnce(ctx)

	ticker := time.NewTicker(p.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.PollOnce(ctx)
		}
	}
}

// PollOnce executes a single non-overlapping `agy usage --output-format json` poll.
func (p *UsagePoller) PollOnce(ctx context.Context) stats.AntigravityQuotaSnapshot {
	if p == nil {
		return stats.AntigravityQuotaSnapshot{}
	}
	if !p.inFlight.CompareAndSwap(false, true) {
		return stats.AntigravityQuotaSnapshot{}
	}
	defer p.inFlight.Store(false)

	now := p.nowFn().UTC()
	snap := stats.AntigravityQuotaSnapshot{
		Available: false,
		Source:    "agy /usage",
		UpdatedAt: now,
	}

	binPath, err := p.lookPath("agy")
	if err != nil || strings.TrimSpace(binPath) == "" {
		snap.Reason = "agy CLI not found"
		if p.onUpdate != nil {
			p.onUpdate(snap)
		}
		return snap
	}

	runCtx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	stdout, stderr, runErr := p.runCmd(runCtx, binPath, "usage", "--output-format", "json")
	if runErr != nil {
		snap.Reason = classifyUsageError(runCtx, runErr, stdout, stderr)
		if p.onUpdate != nil {
			p.onUpdate(snap)
		}
		return snap
	}

	groups, parseErr := ParseUsageJSON(stdout)
	if parseErr != nil {
		snap.Reason = classifyUsageError(runCtx, parseErr, stdout, stderr)
		if p.onUpdate != nil {
			p.onUpdate(snap)
		}
		return snap
	}

	snap.Available = true
	snap.Groups = groups
	if p.onUpdate != nil {
		p.onUpdate(snap)
	}
	return snap
}

func classifyUsageError(ctx context.Context, err error, stdout, stderr []byte) string {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return "agy /usage timed out"
	}
	combined := strings.ToLower(string(stderr) + " " + string(stdout) + " " + err.Error())
	switch {
	case strings.Contains(combined, "byok") ||
		strings.Contains(combined, "api key") ||
		strings.Contains(combined, "unauth") ||
		strings.Contains(combined, "not logged in") ||
		strings.Contains(combined, "login") ||
		strings.Contains(combined, "sign in"):
		return "BYOK / unauthenticated"
	case strings.Contains(combined, "not found") || strings.Contains(combined, "no such file"):
		return "agy CLI not found"
	default:
		return "agy /usage unavailable"
	}
}

type rawPoolLimit struct {
	RemainingPercentage *float64 `json:"remaining_percentage"`
	RemainingCamel      *float64 `json:"remainingPercentage"`
	RemainingFraction   *float64 `json:"remaining_fraction"`
	RemainingFracCamel  *float64 `json:"remainingFraction"`
	ResetTime           string   `json:"reset_time"`
	ResetTimeCamel      string   `json:"resetTime"`
}

type rawUsageBucket struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Window              string   `json:"window"`
	RemainingFraction   *float64 `json:"remaining_fraction"`
	RemainingFracCamel  *float64 `json:"remainingFraction"`
	RemainingPercentage *float64 `json:"remaining_percentage"`
	RemainingCamel      *float64 `json:"remainingPercentage"`
	ResetTime           string   `json:"reset_time"`
	ResetTimeCamel      string   `json:"resetTime"`
}

type rawCommandGroup struct {
	Name    string           `json:"name"`
	Buckets []rawUsageBucket `json:"buckets"`
}

type rawCommandData struct {
	Groups []rawCommandGroup `json:"groups"`
}

type rawUsageCommand struct {
	Name string          `json:"name"`
	Data *rawCommandData `json:"data"`
}

type rawGroupLimits struct {
	FiveHourLimit      *rawPoolLimit `json:"five_hour_limit"`
	FiveHourLimitCamel *rawPoolLimit `json:"fiveHourLimit"`
	WeeklyLimit        *rawPoolLimit `json:"weekly_limit"`
	WeeklyLimitCamel   *rawPoolLimit `json:"weeklyLimit"`
}

type rawUsageGroup struct {
	GroupName      string         `json:"group_name"`
	GroupNameCamel string         `json:"groupName"`
	Limits         rawGroupLimits `json:"limits"`
}

type rawUsageResponse struct {
	Command          *rawUsageCommand  `json:"command"`
	Groups           []rawCommandGroup `json:"groups"`
	ModelGroups      []rawUsageGroup   `json:"model_groups"`
	ModelGroupsCamel []rawUsageGroup   `json:"modelGroups"`
}

func isThirdPartyQuotaGroup(name string, buckets []rawUsageBucket) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(lower, "claude") ||
		strings.Contains(lower, "gpt") ||
		strings.Contains(lower, "openai") ||
		strings.Contains(lower, "anthropic") {
		return true
	}
	if len(buckets) > 0 {
		allThirdParty := true
		for _, b := range buckets {
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(b.ID)), "3p-") {
				allThirdParty = false
				break
			}
		}
		if allThirdParty {
			return true
		}
	}
	return false
}

// ParseUsageJSON parses `agy usage --output-format json` payloads into sanitized Google/Gemini quota groups,
// filtering out third-party (Claude/GPT) pools while supporting both the live
// `command.data.groups[].buckets[]` CLI envelope and legacy `model_groups` payloads.
func ParseUsageJSON(raw []byte) ([]stats.AntigravityQuotaGroup, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty agy usage response")
	}

	var resp rawUsageResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return nil, fmt.Errorf("invalid agy usage JSON: %w", err)
	}

	cmdGroups := resp.Groups
	if resp.Command != nil && resp.Command.Data != nil && len(resp.Command.Data.Groups) > 0 {
		cmdGroups = resp.Command.Data.Groups
	}
	if len(cmdGroups) > 0 {
		groups := make([]stats.AntigravityQuotaGroup, 0, min(len(cmdGroups), maxUsageGroups))
		for i, cg := range cmdGroups {
			if len(groups) >= maxUsageGroups {
				break
			}
			name := terminal.SanitizeTerminalString(strings.TrimSpace(cg.Name))
			if isThirdPartyQuotaGroup(name, cg.Buckets) {
				continue
			}
			if name == "" {
				name = fmt.Sprintf("Pool %d", i+1)
			}
			var fiveHour, weekly stats.AntigravityPoolLimit
			for _, b := range cg.Buckets {
				pl := parsePoolLimit(&rawPoolLimit{
					RemainingPercentage: b.RemainingPercentage,
					RemainingCamel:      b.RemainingCamel,
					RemainingFraction:   b.RemainingFraction,
					RemainingFracCamel:  b.RemainingFracCamel,
					ResetTime:           b.ResetTime,
					ResetTimeCamel:      b.ResetTimeCamel,
				})
				win := strings.ToLower(strings.TrimSpace(b.Window))
				id := strings.ToLower(strings.TrimSpace(b.ID))
				bName := strings.ToLower(strings.TrimSpace(b.Name))
				switch {
				case win == "5h" || win == "five_hour" || strings.Contains(id, "5h") || strings.Contains(bName, "five hour"):
					fiveHour = pl
				case win == "weekly" || win == "7d" || strings.Contains(id, "weekly") || strings.Contains(bName, "weekly"):
					weekly = pl
				}
			}
			groups = append(groups, stats.AntigravityQuotaGroup{
				GroupName: name,
				FiveHour:  fiveHour,
				Weekly:    weekly,
			})
		}
		if len(groups) == 0 {
			return nil, errors.New("agy usage response contains no Gemini quota groups")
		}
		return groups, nil
	}

	rawGroups := resp.ModelGroups
	if len(rawGroups) == 0 {
		rawGroups = resp.ModelGroupsCamel
	}
	if len(rawGroups) == 0 {
		return nil, errors.New("agy usage response contains no quota groups")
	}

	groups := make([]stats.AntigravityQuotaGroup, 0, min(len(rawGroups), maxUsageGroups))
	for i, rg := range rawGroups {
		if len(groups) >= maxUsageGroups {
			break
		}
		name := strings.TrimSpace(rg.GroupName)
		if name == "" {
			name = strings.TrimSpace(rg.GroupNameCamel)
		}
		name = terminal.SanitizeTerminalString(name)
		if isThirdPartyQuotaGroup(name, nil) {
			continue
		}
		if name == "" {
			name = fmt.Sprintf("Pool %d", i+1)
		}

		fiveRaw := rg.Limits.FiveHourLimit
		if fiveRaw == nil {
			fiveRaw = rg.Limits.FiveHourLimitCamel
		}
		weekRaw := rg.Limits.WeeklyLimit
		if weekRaw == nil {
			weekRaw = rg.Limits.WeeklyLimitCamel
		}

		groups = append(groups, stats.AntigravityQuotaGroup{
			GroupName: name,
			FiveHour:  parsePoolLimit(fiveRaw),
			Weekly:    parsePoolLimit(weekRaw),
		})
	}
	if len(groups) == 0 {
		return nil, errors.New("agy usage response contains no Gemini quota groups")
	}
	return groups, nil
}

func parsePoolLimit(raw *rawPoolLimit) stats.AntigravityPoolLimit {
	if raw == nil {
		return stats.AntigravityPoolLimit{}
	}
	var pct int
	valPtr := raw.RemainingPercentage
	if valPtr == nil {
		valPtr = raw.RemainingCamel
	}
	if valPtr != nil {
		pct = min(100, max(0, int(*valPtr+0.5)))
	} else {
		fracPtr := raw.RemainingFraction
		if fracPtr == nil {
			fracPtr = raw.RemainingFracCamel
		}
		if fracPtr != nil {
			pct = min(100, max(0, int((*fracPtr*100.0)+0.5)))
		}
	}
	resetStr := strings.TrimSpace(raw.ResetTime)
	if resetStr == "" {
		resetStr = strings.TrimSpace(raw.ResetTimeCamel)
	}
	var resetAt time.Time
	if resetStr != "" {
		if parsed, err := time.Parse(time.RFC3339, resetStr); err == nil {
			resetAt = parsed.UTC()
		}
	}
	return stats.AntigravityPoolLimit{
		RemainingPercent: pct,
		ResetTime:        resetAt,
	}
}

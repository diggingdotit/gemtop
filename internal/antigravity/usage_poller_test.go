package antigravity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gemtop/internal/stats"
)

func TestParseUsageJSONSnakeAndCamelCase(t *testing.T) {
	payload := `{
		"model_groups": [
			{
				"group_name": "Gemini models",
				"limits": {
					"five_hour_limit": { "remaining_percentage": 85, "reset_time": "2026-12-19T08:00:00Z" },
					"weekly_limit":    { "remaining_percentage": 92, "reset_time": "2026-12-21T00:00:00Z" }
				}
			},
			{
				"groupName": "Gemini\u001b[31m Pro models",
				"limits": {
					"fiveHourLimit": { "remainingPercentage": 40.4, "resetTime": "2026-12-19T07:30:00Z" },
					"weeklyLimit":   { "remainingPercentage": 120,  "resetTime": "2026-12-22T12:00:00Z" }
				}
			},
			{
				"groupName": "Claude and GPT models",
				"limits": {
					"fiveHourLimit": { "remainingPercentage": 100 },
					"weeklyLimit":   { "remainingPercentage": 100 }
				}
			}
		]
	}`

	groups, err := ParseUsageJSON([]byte(payload))
	if err != nil {
		t.Fatalf("ParseUsageJSON unexpected error: %v", err)
	}
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups (including Claude), got %d", len(groups))
	}

	g0 := groups[0]
	if g0.GroupName != "Gemini models" || g0.FiveHour.RemainingPercent != 85 || g0.Weekly.RemainingPercent != 92 {
		t.Errorf("unexpected group 0: %+v", g0)
	}
	wantFive := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
	if !g0.FiveHour.ResetTime.Equal(wantFive) {
		t.Errorf("g0.FiveHour.ResetTime = %s; want %s", g0.FiveHour.ResetTime, wantFive)
	}

	g1 := groups[1]
	if strings.ContainsRune(g1.GroupName, '\x1b') {
		t.Errorf("expected ANSI escape stripped from GroupName, got %q", g1.GroupName)
	}
	if g1.FiveHour.RemainingPercent != 40 || g1.Weekly.RemainingPercent != 100 {
		t.Errorf("expected clamped camelCase percentages 40/100, got %+v", g1)
	}

	g2 := groups[2]
	if g2.GroupName != "Claude and GPT models" || g2.FiveHour.RemainingPercent != 100 || g2.Weekly.RemainingPercent != 100 {
		t.Errorf("unexpected Claude group 2: %+v", g2)
	}
}

func TestUsagePollerFallbacksAndTimeout(t *testing.T) {
	fixedNow := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// 1. Missing binary -> graceful fallback.
	var lastSnap stats.AntigravityQuotaSnapshot
	pMissing := NewUsagePoller(
		func(s stats.AntigravityQuotaSnapshot) { lastSnap = s },
		WithUsageLookPath(func(string) (string, error) { return "", errors.New("not found") }),
		WithUsageClock(func() time.Time { return fixedNow }),
	)
	if pMissing.pollInterval != 15*time.Second {
		t.Fatalf("expected default 15s poll interval, got %v", pMissing.pollInterval)
	}
	res := pMissing.PollOnce(context.Background())
	if res.Available || res.Reason != "agy CLI not found" || !lastSnap.UpdatedAt.Equal(fixedNow) {
		t.Errorf("unexpected missing CLI fallback: res=%+v last=%+v", res, lastSnap)
	}

	// 2. BYOK / unauthenticated stderr -> explicit reason.
	pByok := NewUsagePoller(
		nil,
		WithUsageLookPath(func(string) (string, error) { return "/usr/local/bin/agy", nil }),
		WithUsageCommandRunner(func(context.Context, string, ...string) ([]byte, []byte, error) {
			return nil, []byte("Error: quota not available in BYOK API key mode"), errors.New("exit 1")
		}),
	)
	resByok := pByok.PollOnce(context.Background())
	if resByok.Available || resByok.Reason != "BYOK / unauthenticated" {
		t.Errorf("unexpected BYOK fallback: %+v", resByok)
	}

	// 3. Timeout cancellation -> timeout reason.
	pTimeout := NewUsagePoller(
		nil,
		WithUsageTimeout(20*time.Millisecond),
		WithUsageLookPath(func(string) (string, error) { return "/usr/local/bin/agy", nil }),
		WithUsageCommandRunner(func(ctx context.Context, _ string, _ ...string) ([]byte, []byte, error) {
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}),
	)
	resTimeout := pTimeout.PollOnce(context.Background())
	if resTimeout.Available || resTimeout.Reason != "agy /usage timed out" {
		t.Errorf("unexpected timeout fallback: %+v", resTimeout)
	}

	// 4. Interval clamping (< 5s positive clamps to 5s, 0 disables).
	pFloor := NewUsagePoller(nil, WithUsagePollInterval(2*time.Second))
	if pFloor.pollInterval != 5*time.Second {
		t.Errorf("expected 2s poll interval clamped to 5s floor, got %v", pFloor.pollInterval)
	}
	pDisabled := NewUsagePoller(
		func(s stats.AntigravityQuotaSnapshot) { lastSnap = s },
		WithUsagePollInterval(0),
	)
	if pDisabled.pollInterval != 0 {
		t.Errorf("expected 0 poll interval for disabled mode, got %v", pDisabled.pollInterval)
	}
	pDisabled.Run(context.Background())
	if lastSnap.Available || lastSnap.Reason != "CLI polling disabled" {
		t.Errorf("expected disabled notification, got %+v", lastSnap)
	}
}

func TestUsagePollerSingleFlightUnderRace(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32

	p := NewUsagePoller(
		nil,
		WithUsageLookPath(func(string) (string, error) { return "/usr/local/bin/agy", nil }),
		WithUsageCommandRunner(func(context.Context, string, ...string) ([]byte, []byte, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
			}
			return []byte(`{"model_groups":[{"group_name":"Gemini models","limits":{"five_hour_limit":{"remaining_percentage":90},"weekly_limit":{"remaining_percentage":95}}}]}`), nil, nil
		}),
	)

	done := make(chan stats.AntigravityQuotaSnapshot, 1)
	go func() {
		done <- p.PollOnce(context.Background())
	}()

	<-started
	// Second overlapping call must return immediately without spawning a second command.
	skipped := p.PollOnce(context.Background())
	if skipped.Available || skipped.Reason != "" {
		t.Errorf("expected empty snapshot from single-flight skip, got %+v", skipped)
	}

	close(release)
	first := <-done
	if !first.Available || len(first.Groups) != 1 || first.Groups[0].FiveHour.RemainingPercent != 90 {
		t.Errorf("expected completed first poll snapshot, got %+v", first)
	}
	if calls.Load() != 1 {
		t.Errorf("expected exactly 1 command invocation during single-flight overlap, got %d", calls.Load())
	}
}

func TestParseUsageJSONCommandDataEnvelope(t *testing.T) {
	livePayload := `{
		"conversation_id": "",
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{
								"id": "gemini-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 0.6744878888130188,
								"reset_time": "2026-12-23T22:10:58Z"
							},
							{
								"id": "gemini-5h",
								"name": "Five Hour Limit Remaining",
								"window": "5h",
								"remaining_fraction": 0.5969874858856201,
								"reset_time": "2026-12-22T04:15:07Z"
							}
						]
					},
					{
						"name": "Claude and GPT models",
						"buckets": [
							{
								"id": "3p-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 1
							},
							{
								"id": "3p-5h",
								"name": "Five Hour Limit Remaining",
								"window": "5h",
								"remaining_fraction": 1
							}
						]
					}
				]
			}
		}
	}`

	groups, err := ParseUsageJSON([]byte(livePayload))
	if err != nil {
		t.Fatalf("ParseUsageJSON(livePayload) unexpected error: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 groups (Gemini + Claude), got %d: %+v", len(groups), groups)
	}
	if groups[0].GroupName != "Gemini Models" || groups[0].FiveHour.RemainingPercent != 60 || groups[0].Weekly.RemainingPercent != 67 {
		t.Errorf("unexpected Gemini Models group: %+v", groups[0])
	}
	if groups[0].FiveHour.ResetTime.Format(time.RFC3339) != "2026-12-22T04:15:07Z" || groups[0].Weekly.ResetTime.Format(time.RFC3339) != "2026-12-23T22:10:58Z" {
		t.Errorf("unexpected reset times: 5h=%s wk=%s", groups[0].FiveHour.ResetTime, groups[0].Weekly.ResetTime)
	}
	if groups[1].GroupName != "Claude and GPT models" || groups[1].FiveHour.RemainingPercent != 100 || groups[1].Weekly.RemainingPercent != 100 {
		t.Errorf("unexpected Claude group: %+v", groups[1])
	}
	if !groups[1].FiveHour.ResetTime.IsZero() || !groups[1].Weekly.ResetTime.IsZero() {
		t.Errorf("expected zero reset times when omitted, got 5h=%s wk=%s", groups[1].FiveHour.ResetTime, groups[1].Weekly.ResetTime)
	}
}

func FuzzParseUsageJSON(f *testing.F) {
	f.Add([]byte(`{"model_groups":[{"group_name":"Gemini models","limits":{"five_hour_limit":{"remaining_percentage":80},"weekly_limit":{"remaining_percentage":90}}}]}`))
	f.Add([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"5h","remaining_fraction":0.5,"reset_time":"2026-12-22T04:15:07Z"}]}]}}}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(`not-json`))

	f.Fuzz(func(t *testing.T, data []byte) {
		groups, err := ParseUsageJSON(data)
		if err != nil {
			return
		}
		for _, g := range groups {
			if g.FiveHour.RemainingPercent < 0 || g.FiveHour.RemainingPercent > 100 {
				t.Errorf("out-of-range 5h percent %d for %q", g.FiveHour.RemainingPercent, g.GroupName)
			}
			if g.Weekly.RemainingPercent < 0 || g.Weekly.RemainingPercent > 100 {
				t.Errorf("out-of-range weekly percent %d for %q", g.Weekly.RemainingPercent, g.GroupName)
			}
		}
	})
}

func TestUsagePollerTimeoutWithInheritedPipeGrandchild(t *testing.T) {
	dir := t.TempDir()
	fakeAgy := filepath.Join(dir, "agy")
	// Spawn a background grandchild inheriting stdout/stderr pipes, then sleep.
	// Without cmd.WaitDelay, cmd.Run() would block for 10s even after ctx kills the parent.
	script := "#!/bin/sh\nsleep 10 &\nwait\n"
	if err := os.WriteFile(fakeAgy, []byte(script), 0700); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, _, err := defaultUsageCommandRunner(ctx, fakeAgy)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error from defaultUsageCommandRunner, got nil")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("defaultUsageCommandRunner hung for %v (WaitDelay not enforcing bounded pipe close)", elapsed)
	}
}

func TestParseUsageJSONFreeTierWeeklyOnly(t *testing.T) {
	freePayload := `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Models",
						"buckets": [
							{
								"id": "gemini-weekly",
								"name": "Weekly Limit Remaining",
								"window": "weekly",
								"remaining_fraction": 0.9646056,
								"reset_time": "2027-01-08T23:40:52Z"
							}
						]
					}
				]
			}
		}
	}`

	groups, err := ParseUsageJSON([]byte(freePayload))
	if err != nil {
		t.Fatalf("ParseUsageJSON(freePayload) unexpected error: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("expected 1 group (Gemini Models), got %d: %+v", len(groups), groups)
	}
	g := groups[0]
	if !g.FiveHour.Omitted {
		t.Errorf("expected FiveHour.Omitted=true when 5h bucket is absent, got %+v", g.FiveHour)
	}
	if g.Weekly.Omitted || g.Weekly.RemainingPercent != 96 {
		t.Errorf("expected Weekly.Omitted=false and RemainingPercent=96, got %+v", g.Weekly)
	}
}

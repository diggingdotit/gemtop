package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WeeklyAnchor represents a timezone-aware weekly reset boundary for Antigravity quotas.
type WeeklyAnchor struct {
	Weekday  time.Weekday
	Hour     int
	Minute   int
	Location *time.Location
	Raw      string
	Set      bool
}

var weekdayAliases = map[string]time.Weekday{
	"sun":       time.Sunday,
	"sunday":    time.Sunday,
	"mon":       time.Monday,
	"monday":    time.Monday,
	"tue":       time.Tuesday,
	"tues":      time.Tuesday,
	"tuesday":   time.Tuesday,
	"wed":       time.Wednesday,
	"wednesday": time.Wednesday,
	"thu":       time.Thursday,
	"thur":      time.Thursday,
	"thurs":     time.Thursday,
	"thursday":  time.Thursday,
	"fri":       time.Friday,
	"friday":    time.Friday,
	"sat":       time.Saturday,
	"saturday":  time.Saturday,
}

// ParseAntigravityWeekStart parses "Day HH:MM [TZ]" (e.g. "Thu 14:00 UTC",
// "Thu 14:00 Europe/London", or bare "Thu 14:00" interpreted in time.Local).
// An empty or whitespace-only spec returns an unset WeeklyAnchor and nil error.
func ParseAntigravityWeekStart(spec string) (WeeklyAnchor, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return WeeklyAnchor{}, nil
	}
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || len(fields) > 3 {
		return WeeklyAnchor{}, fmt.Errorf("invalid antigravity_week_start %q: expected \"Day HH:MM [TZ]\"", trimmed)
	}

	wd, ok := weekdayAliases[strings.ToLower(fields[0])]
	if !ok {
		return WeeklyAnchor{}, fmt.Errorf("invalid weekday %q in antigravity_week_start", fields[0])
	}

	hm := strings.Split(fields[1], ":")
	if len(hm) != 2 || len(hm[1]) != 2 || len(hm[0]) == 0 || len(hm[0]) > 2 {
		return WeeklyAnchor{}, fmt.Errorf("invalid time %q in antigravity_week_start: expected HH:MM", fields[1])
	}
	hour, err := strconv.Atoi(hm[0])
	if err != nil || hour < 0 || hour > 23 {
		return WeeklyAnchor{}, fmt.Errorf("invalid hour %q in antigravity_week_start", hm[0])
	}
	minute, err := strconv.Atoi(hm[1])
	if err != nil || minute < 0 || minute > 59 {
		return WeeklyAnchor{}, fmt.Errorf("invalid minute %q in antigravity_week_start", hm[1])
	}

	loc := time.Local
	if len(fields) == 3 {
		loaded, err := time.LoadLocation(fields[2])
		if err != nil {
			return WeeklyAnchor{}, fmt.Errorf("invalid timezone %q in antigravity_week_start: %w", fields[2], err)
		}
		loc = loaded
	}

	return WeeklyAnchor{
		Weekday:  wd,
		Hour:     hour,
		Minute:   minute,
		Location: loc,
		Raw:      trimmed,
		Set:      true,
	}, nil
}

// WindowBounds returns the UTC [start, nextReset) boundaries of the weekly cycle
// containing now. Returns ok=false when the anchor is unset.
func (a WeeklyAnchor) WindowBounds(now time.Time) (start, nextReset time.Time, ok bool) {
	if !a.Set || a.Location == nil {
		return time.Time{}, time.Time{}, false
	}
	if now.IsZero() {
		now = time.Now()
	}
	nowLoc := now.In(a.Location)
	daysBack := (int(nowLoc.Weekday()) - int(a.Weekday) + 7) % 7
	candidate := time.Date(nowLoc.Year(), nowLoc.Month(), nowLoc.Day()-daysBack, a.Hour, a.Minute, 0, 0, a.Location)
	if candidate.After(nowLoc) {
		candidate = time.Date(candidate.Year(), candidate.Month(), candidate.Day()-7, a.Hour, a.Minute, 0, 0, a.Location)
	}
	nextLoc := time.Date(candidate.Year(), candidate.Month(), candidate.Day()+7, a.Hour, a.Minute, 0, 0, a.Location)
	return candidate.UTC(), nextLoc.UTC(), true
}

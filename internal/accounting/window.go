// Package accounting holds the pure, side-effect free rules for budget windows,
// token estimation, pricing and balance projection. Nothing here persists or
// logs request content.
package accounting

import (
	"time"
	_ "time/tzdata" // Windows has no system zoneinfo; DST rules must always resolve.
)

const defaultTimezone = "America/Chicago"

// maxOverrideHorizon is the longest possible daily window (a 25h fall-back day).
// A "next reset" further away than this cannot describe the current window.
const maxOverrideHorizon = 25 * time.Hour

func loadZone(tz string) *time.Location {
	if tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	loc, err := time.LoadLocation(defaultTimezone)
	if err != nil { // unreachable with embedded tzdata
		return time.UTC
	}
	return loc
}

// WindowBounds returns the budget window containing now as [windowStart, resetAt).
// Boundaries are calendar wall-clock times in tz, so a window lasts 23h on the
// spring-forward day and 25h on the fall-back day. An unknown tz falls back to
// America/Chicago.
//
// serverOverride is a verified upstream reset timestamp and applies only to the
// window it describes:
//   - upcoming (at most 25h away): it replaces the calculated reset, and the
//     window starts at the same wall-clock time one calendar day earlier;
//   - already passed inside the current calendar window: spend before it belongs
//     to the previous window, so the window starts there;
//   - anything else is stale and ignored.
func WindowBounds(now time.Time, tz string, resetHour, resetMinute int, serverOverride *time.Time) (windowStart, resetAt time.Time) {
	loc := loadZone(tz)
	if resetHour < 0 || resetHour > 23 {
		resetHour = 0
	}
	if resetMinute < 0 || resetMinute > 59 {
		resetMinute = 0
	}
	local := now.In(loc)
	y, m, d := local.Date()
	today := wallClock(y, m, d, resetHour, resetMinute, loc)
	if now.Before(today) {
		windowStart, resetAt = wallClock(y, m, d-1, resetHour, resetMinute, loc), today
	} else {
		windowStart, resetAt = today, wallClock(y, m, d+1, resetHour, resetMinute, loc)
	}

	if serverOverride == nil || serverOverride.IsZero() {
		return windowStart, resetAt
	}
	override := serverOverride.In(loc)
	switch {
	case override.Equal(resetAt):
	case override.After(now) && !override.After(now.Add(maxOverrideHorizon)):
		if start := override.AddDate(0, 0, -1); !start.After(now) {
			windowStart, resetAt = start, override
		}
	case !override.After(now) && override.After(windowStart):
		windowStart = override
	}
	return windowStart, resetAt
}

// wallClock resolves a local wall-clock time. When DST skips that time (some
// zones skip midnight itself), it returns the first instant after the gap, so a
// boundary can never land on the wrong calendar day.
func wallClock(y int, m time.Month, d, hour, minute int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, hour, minute, 0, 0, loc)
	if t.Hour() == hour && t.Minute() == minute {
		return t
	}
	want := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	got := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
	start, end := t.ZoneBounds()
	if got.Before(want) && !end.IsZero() {
		return end
	}
	if got.After(want) && !start.IsZero() {
		return start
	}
	return t
}

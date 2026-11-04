package calendar

import (
	"regexp"
	"slices"
	"time"
)

// Local wall-clock times (WP P5-time). ICS local times and recurrences are
// wall-clock values: a weekly 09:00 meeting stays at 09:00 across a DST
// change. Go's time.Date picks either occurrence of a repeated time and
// either side of a skipped one depending on the zone's sign, so tally does
// the wall-clock work itself: recurrences are expanded on wall times held in
// UTC (no DST arithmetic) and each wall time is then mapped to an instant
// with RFC 5545 §3.3.5's rule.

// wallOf returns the wall clock of t in loc as a UTC time.
func wallOf(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

// fromWall returns the instant, in loc, at which loc's wall clock reads w (a
// wall time held in UTC). Per RFC 5545 §3.3.5 a repeated local time (a
// fall-back hour) is its first occurrence, and a local time skipped by a
// forward jump is read with the UTC offset in effect before the jump
// (02:30 on a US spring-forward day is 03:30 daylight time).
func fromWall(w time.Time, loc *time.Location) time.Time {
	if loc == time.UTC {
		return w
	}
	var offs []int
	for _, d := range []time.Duration{-48 * time.Hour, -24 * time.Hour, 0, 24 * time.Hour, 48 * time.Hour} {
		if _, o := w.Add(d).In(loc).Zone(); !slices.Contains(offs, o) {
			offs = append(offs, o)
		}
	}
	var best time.Time
	found := false
	for _, o := range offs {
		c := w.Add(-time.Duration(o) * time.Second)
		if wallOf(c, loc).Equal(w) && (!found || c.Before(best)) {
			best, found = c, true
		}
	}
	if found {
		return best.In(loc)
	}
	// In a gap: read w with the offset before the jump. That instant lies in
	// the new period, less than the size of the jump after its start.
	for _, o := range offs {
		c := w.Add(-time.Duration(o) * time.Second)
		start, _ := c.In(loc).ZoneBounds()
		if start.IsZero() {
			continue
		}
		_, prev := start.Add(-time.Nanosecond).In(loc).Zone()
		_, cur := c.In(loc).Zone()
		if prev == o && cur > o && c.Sub(start) < time.Duration(cur-o)*time.Second {
			return c.In(loc)
		}
	}
	return time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), w.Second(), w.Nanosecond(), loc)
}

// addWallDays returns the instant n calendar days after t on t's wall clock
// in its location, mapped with [fromWall]; for a DATE value the wall time is
// that date's midnight. AddDate would normalize a skipped local midnight
// with Go's rules, so an all-day event before a day whose midnight is
// skipped (America/Santiago 2026-09-06) would end an hour early, and one on
// that day would end an hour late.
func addWallDays(t icsTime, n int) time.Time {
	loc := t.t.Location()
	w := wallOf(t.t, loc)
	if t.date {
		w = time.Date(w.Year(), w.Month(), w.Day(), 0, 0, 0, 0, time.UTC)
	}
	return fromWall(w.AddDate(0, 0, n), loc)
}

// untilUTCRe matches an RRULE whose UNTIL is a UTC instant (…Z), which must
// be turned into a wall time before a wall-clock expansion.
var untilUTCRe = regexp.MustCompile(`(?i)(?:^|;)\s*UNTIL=\d{8}T\d{6}Z`)

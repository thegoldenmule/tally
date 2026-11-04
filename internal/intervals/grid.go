package intervals

import (
	"fmt"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// DayBounds returns the local day d in loc as the UTC interval
// [d.Start(loc), d.AddDays(1).Start(loc)). It is 23 or 25 hours long on DST
// days (23.5 or 24.5 hours in Australia/Lord_Howe).
func DayBounds(d model.LocalDate, loc *time.Location) Interval {
	return Interval{Start: d.Start(loc).UTC(), End: d.AddDays(1).Start(loc).UTC()}
}

// SplitDays cuts iv at every local day start in loc strictly inside it. An
// interval that starts or ends exactly at a day start is not cut there.
func SplitDays(iv Interval, loc *time.Location) []Interval {
	if Empty(iv) {
		return []Interval{}
	}
	var cuts []time.Time
	first := model.DateOf(iv.Start.In(loc))
	last := model.DateOf(iv.End.In(loc))
	for d := first.AddDays(1); !last.Before(d); d = d.AddDays(1) {
		cuts = append(cuts, d.Start(loc).UTC())
	}
	return Split(iv, cuts)
}

// DayGridLines returns the grid lines of local day d in loc, ascending, as
// UTC instants. A grid line is a local wall-clock time whose minutes since
// local midnight are a multiple of gridMinutes, on day d:
//   - a wall time inside a spring-forward gap yields no line;
//   - a wall time inside a fall-back overlap yields one line per occurrence;
//   - the start of the day ([model.LocalDate.Start]) is always a line, even
//     when 00:00 itself is skipped.
//
// The algorithm walks the zone periods of the day with [time.Time.ZoneBounds]
// and, in each period, maps every grid wall time through that period's fixed
// offset, keeping the instants that fall inside the period. This is exact
// for any offset, including half-hour shifts.
func DayGridLines(d model.LocalDate, loc *time.Location, gridMinutes int) []time.Time {
	if gridMinutes <= 0 {
		panic(fmt.Sprintf("intervals: grid minutes %d must be positive", gridMinutes))
	}
	b := DayBounds(d, loc)
	lines := []time.Time{b.Start}
	midnightUTC := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	for segStart := b.Start; segStart.Before(b.End); {
		local := segStart.In(loc)
		_, offset := local.Zone()
		_, zoneEnd := local.ZoneBounds()
		segEnd := b.End
		if !zoneEnd.IsZero() && zoneEnd.Before(segEnd) {
			segEnd = zoneEnd.UTC()
		}
		off := time.Duration(offset) * time.Second
		for m := 0; m < 24*60; m += gridMinutes {
			t := midnightUTC.Add(time.Duration(m)*time.Minute - off)
			if !t.Before(segStart) && t.Before(segEnd) {
				lines = append(lines, t)
			}
		}
		segStart = segEnd
	}
	slices.SortFunc(lines, time.Time.Compare)
	return slices.CompactFunc(lines, time.Time.Equal)
}

// Grid returns every grid line g of loc with window.Start <= g < window.End,
// ascending (see [DayGridLines] for the definition of a grid line).
func Grid(loc *time.Location, gridMinutes int, window Interval) []time.Time {
	out := make([]time.Time, 0)
	if Empty(window) {
		return out
	}
	first := model.DateOf(window.Start.In(loc)).AddDays(-1)
	last := model.DateOf(window.End.In(loc)).AddDays(1)
	for d := first; !last.Before(d); d = d.AddDays(1) {
		for _, g := range DayGridLines(d, loc, gridMinutes) {
			if !g.Before(window.Start) && g.Before(window.End) {
				out = append(out, g)
			}
		}
	}
	// A local date skipped by an offset change (Pacific/Apia 2011-12-30)
	// has an empty day whose start line is the next day's start: keep it once.
	return slices.CompactFunc(out, time.Time.Equal)
}

// SnapMode selects how [Snap] rounds.
type SnapMode string

// SnapMode values.
const (
	// SnapFloor moves to the latest grid line <= t.
	SnapFloor SnapMode = "floor"
	// SnapCeil moves to the earliest grid line >= t.
	SnapCeil SnapMode = "ceil"
	// SnapNearest moves to whichever of floor and ceil is closer in absolute
	// time; a tie goes to the later line (ceil).
	SnapNearest SnapMode = "nearest"
)

// Snap moves t to a grid line of loc. If t is on a line, every mode returns
// t (in UTC).
func Snap(t time.Time, loc *time.Location, gridMinutes int, mode SnapMode) time.Time {
	t = t.UTC()
	d := model.DateOf(t.In(loc))
	var lines []time.Time
	for _, day := range []model.LocalDate{d.AddDays(-1), d, d.AddDays(1)} {
		lines = append(lines, DayGridLines(day, loc, gridMinutes)...)
	}
	i, found := slices.BinarySearchFunc(lines, t, time.Time.Compare)
	if found {
		return t
	}
	// lines[i-1] < t < lines[i]; both exist because every day starts with a line.
	floor, ceil := lines[i-1], lines[i]
	switch mode {
	case SnapFloor:
		return floor
	case SnapCeil:
		return ceil
	case SnapNearest:
		if t.Sub(floor) < ceil.Sub(t) {
			return floor
		}
		return ceil
	default:
		panic(fmt.Sprintf("intervals: unknown snap mode %q", mode))
	}
}

// WallTime returns the first instant on local day d in loc whose wall clock
// reads minutes since midnight (0–1440; 1440 is the start of the next day).
// A wall time inside a spring-forward gap maps to the end of the gap, and a
// repeated (fall-back) wall time maps to its first occurrence. It is used for
// work hours and review_time.
func WallTime(d model.LocalDate, loc *time.Location, minutes int) time.Time {
	b := DayBounds(d, loc)
	if minutes >= 24*60 {
		return b.End
	}
	midnightUTC := time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC)
	best := b.End
	for segStart := b.Start; segStart.Before(b.End); {
		local := segStart.In(loc)
		_, offset := local.Zone()
		_, zoneEnd := local.ZoneBounds()
		segEnd := b.End
		if !zoneEnd.IsZero() && zoneEnd.Before(segEnd) {
			segEnd = zoneEnd.UTC()
		}
		t := midnightUTC.Add(time.Duration(minutes)*time.Minute - time.Duration(offset)*time.Second)
		switch {
		case !t.Before(segStart) && t.Before(segEnd):
			return t // first period that contains the wall time
		case t.Before(segStart) && segStart.Before(best):
			// The wall time was skipped by the jump into this period (or,
			// for the first period, by a day that starts after midnight).
			best = segStart
		}
		segStart = segEnd
	}
	return best
}

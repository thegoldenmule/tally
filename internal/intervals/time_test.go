package intervals

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// timeDay is one entry of testdata/time/days.json (WP P5-time), shared with
// the TypeScript mirror (ui/src/lib/intervals.time.test.ts).
type timeDay struct {
	Zone    string            `json:"zone"`
	Date    string            `json:"date"`
	Start   time.Time         `json:"start"`
	End     time.Time         `json:"end"`
	Hours   float64           `json:"hours"`
	Lines15 *int              `json:"lines15"`
	Wall    map[string]string `json:"wall"`
	Skipped bool              `json:"skipped"`
}

func loadTimeDays(t *testing.T) []timeDay {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "time", "days.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Days []timeDay `json:"days"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Days) == 0 {
		t.Fatal("no days")
	}
	return f.Days
}

// TestTimeDays checks DayBounds, DayGridLines, WallTime, SplitDays and Snap
// against the hand-computed day facts: DST days of 23, 25, 23.5 and 24.5
// hours, half-hour and 45-minute offsets, UTC+14 and UTC−12, days skipped by
// a historical offset change, a skipped midnight, leap days and year ends.
func TestTimeDays(t *testing.T) {
	for _, c := range loadTimeDays(t) {
		name := c.Zone + " " + c.Date
		loc, err := time.LoadLocation(c.Zone)
		if err != nil {
			t.Fatal(err)
		}
		d := model.MustParseLocalDate(c.Date)
		b := DayBounds(d, loc)
		if !b.Start.Equal(c.Start) || !b.End.Equal(c.End) {
			t.Errorf("%s: bounds %v–%v, want %v–%v", name, b.Start, b.End, c.Start, c.End)
			continue
		}
		if got := Len(b).Hours(); got != c.Hours {
			t.Errorf("%s: %vh, want %vh", name, got, c.Hours)
		}
		if c.Skipped {
			// No instant has this local date; the neighbours meet.
			if prev := DayBounds(d.AddDays(-1), loc); !prev.End.Equal(b.Start) || !Empty(b) {
				t.Errorf("%s: skipped day %v, previous ends %v", name, b, prev.End)
			}
			continue
		}
		if model.DateOf(b.Start.In(loc)) != d || model.DateOf(b.End.Add(-time.Nanosecond).In(loc)) != d || model.DateOf(b.End.In(loc)) == d {
			t.Errorf("%s: bounds do not hug the local date", name)
		}
		lines := DayGridLines(d, loc, 15)
		if c.Lines15 != nil && len(lines) != *c.Lines15 {
			t.Errorf("%s: %d grid lines, want %d", name, len(lines), *c.Lines15)
		}
		for i, g := range lines {
			if g.Before(b.Start) || !g.Before(b.End) {
				t.Errorf("%s: line %v outside the day", name, g)
			}
			if w := g.In(loc); i > 0 && (w.Minute()%15 != 0 || w.Second() != 0) {
				t.Errorf("%s: line %v is not on a 15-minute wall time", name, w)
			}
		}
		if got := Grid(loc, 15, b); len(got) != len(lines) {
			t.Errorf("%s: Grid over the day has %d lines, DayGridLines %d", name, len(got), len(lines))
		}
		for hhmm, want := range c.Wall {
			m, err := model.ClockTime(hhmm).Minutes()
			if err != nil {
				t.Fatal(err)
			}
			if got := WallTime(d, loc, m); !got.Equal(mustTime(t, want)) {
				t.Errorf("%s: wall %s = %v, want %s", name, hhmm, got, want)
			}
		}
		// An interval from an hour before to an hour after the day splits
		// exactly at its bounds.
		pieces := SplitDays(Interval{Start: b.Start.Add(-time.Hour), End: b.End.Add(time.Hour)}, loc)
		if len(pieces) != 3 || !pieces[1].Start.Equal(b.Start) || !pieces[1].End.Equal(b.End) {
			t.Errorf("%s: SplitDays %v", name, pieces)
		}
		// Snapping just inside the day never leaves it.
		if s := Snap(b.Start.Add(time.Minute), loc, 60, SnapFloor); !s.Equal(b.Start) {
			t.Errorf("%s: floor of the first minute is %v, want the day start", name, s)
		}
		if s := Snap(b.End.Add(-time.Minute), loc, 15, SnapCeil); !s.Equal(b.End) {
			t.Errorf("%s: ceil of the last minute is %v, want the day end", name, s)
		}
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	x, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// TestNonLeapCenturyDates: 2100 is not a leap year, 2028 and 2000 are.
func TestNonLeapCenturyDates(t *testing.T) {
	if _, err := model.ParseLocalDate("2100-02-29"); err == nil {
		t.Error("2100-02-29 parsed")
	}
	for _, c := range []struct{ d, next string }{{"2100-02-28", "2100-03-01"}, {"2028-02-28", "2028-02-29"}, {"2000-02-28", "2000-02-29"}, {"2026-12-31", "2027-01-01"}} {
		if got := model.MustParseLocalDate(c.d).AddDays(1).String(); got != c.next {
			t.Errorf("%s + 1 = %s, want %s", c.d, got, c.next)
		}
	}
}

package intervals

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

var t0 = time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)

// randList returns up to n random intervals on a 0–120 minute axis, some
// empty, overlapping or touching.
func randList(rng *rand.Rand, n int) []Interval {
	out := make([]Interval, rng.IntN(n+1))
	for i := range out {
		a, b := rng.IntN(120), rng.IntN(120)
		if rng.IntN(4) != 0 && a > b {
			a, b = b, a
		}
		out[i] = New(t0.Add(time.Duration(a)*time.Minute), t0.Add(time.Duration(b)*time.Minute))
	}
	return out
}

// bits is the brute-force model: minute m is set when [m, m+1) is covered.
func bits(a []Interval) [120]bool {
	var b [120]bool
	for _, iv := range a {
		for m := 0; m < 120; m++ {
			at := t0.Add(time.Duration(m) * time.Minute)
			if !at.Before(iv.Start) && at.Before(iv.End) {
				b[m] = true
			}
		}
	}
	return b
}

func fromBits(b [120]bool) []Interval {
	out := []Interval{}
	for m := 0; m < 120; m++ {
		if !b[m] {
			continue
		}
		s := m
		for m < 120 && b[m] {
			m++
		}
		out = append(out, New(t0.Add(time.Duration(s)*time.Minute), t0.Add(time.Duration(m)*time.Minute)))
	}
	return out
}

func TestAlgebraAgainstBruteForce(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for i := 0; i < 2000; i++ {
		a, b := randList(rng, 6), randList(rng, 6)
		ba, bb := bits(a), bits(b)
		var or, and, minus [120]bool
		for m := range ba {
			or[m], and[m], minus[m] = ba[m] || bb[m], ba[m] && bb[m], ba[m] && !bb[m]
		}
		check := func(name string, got []Interval, want [120]bool) {
			t.Helper()
			if !IsNormalized(got) {
				t.Fatalf("%s(%v, %v) = %v is not normalized", name, a, b, got)
			}
			if w := fromBits(want); !slices.Equal(got, w) {
				t.Fatalf("%s(%v, %v)\n got %v\nwant %v", name, a, b, got, w)
			}
		}
		check("union", Union(append(slices.Clone(a), b...)), or)
		check("intersect", Intersect(a, b), and)
		check("subtract", Subtract(a, b), minus)
		if Total(a) != time.Duration(len(fromBitsMinutes(ba)))*time.Minute {
			t.Fatalf("total(%v) = %v", a, Total(a))
		}
		// SubtractInto agrees with Subtract for each interval of a.
		var into []Interval
		for _, iv := range Union(a) {
			into = SubtractInto(into, iv, Union(b))
		}
		check("subtract_into", into, minus)
		// Merge with 0 joins only touching intervals, which union already did.
		if got := Merge(a, 0); !slices.Equal(got, Union(a)) {
			t.Fatalf("merge(%v, 0) = %v", a, got)
		}
		// Sweep: the union of all segments is the union of the sets, and
		// each segment's keys are exactly the sets covering it.
		segs := Sweep([]Set{{Key: "a", Intervals: a}, {Key: "b", Intervals: b}})
		var cover []Interval
		for k, s := range segs {
			cover = append(cover, New(s.Start, s.End))
			if k > 0 && segs[k-1].End.Equal(s.Start) && slices.Equal(segs[k-1].Keys, s.Keys) {
				t.Fatalf("sweep left mergeable neighbours: %v", segs)
			}
			for _, key := range []string{"a", "b"} {
				src := map[string][]Interval{"a": a, "b": b}[key]
				in := len(Subtract([]Interval{New(s.Start, s.End)}, src)) == 0
				if in != slices.Contains(s.Keys, key) {
					t.Fatalf("sweep segment %v: key %s coverage %v", s, key, in)
				}
			}
		}
		check("sweep_cover", Union(cover), or)
	}
}

func fromBitsMinutes(b [120]bool) []int {
	var out []int
	for m, v := range b {
		if v {
			out = append(out, m)
		}
	}
	return out
}

func TestSplitAndMerge(t *testing.T) {
	iv := New(t0, t0.Add(time.Hour))
	got := Split(iv, []time.Time{t0.Add(40 * time.Minute), t0, t0.Add(10 * time.Minute), t0.Add(10 * time.Minute), t0.Add(2 * time.Hour)})
	want := []Interval{New(t0, t0.Add(10*time.Minute)), New(t0.Add(10*time.Minute), t0.Add(40*time.Minute)), New(t0.Add(40*time.Minute), t0.Add(time.Hour))}
	if !slices.Equal(got, want) {
		t.Fatalf("split = %v", got)
	}
	if got := Split(New(t0, t0), nil); len(got) != 0 {
		t.Fatalf("split of empty = %v", got)
	}
	m := Merge([]Interval{New(t0, t0.Add(10*time.Minute)), New(t0.Add(20*time.Minute), t0.Add(30*time.Minute)), New(t0.Add(41*time.Minute), t0.Add(50*time.Minute))}, 10*time.Minute)
	if want := []Interval{New(t0, t0.Add(30*time.Minute)), New(t0.Add(41*time.Minute), t0.Add(50*time.Minute))}; !slices.Equal(m, want) {
		t.Fatalf("merge = %v", m)
	}
}

func TestGridLinesUnusualZones(t *testing.T) {
	cases := []struct {
		tz, date string
		grid     int
		n        int    // number of lines in the day
		first    string // first line (day start), UTC
	}{
		{"America/Chicago", "2026-03-08", 60, 23, "2026-03-08T06:00:00Z"},
		{"America/Chicago", "2026-11-01", 60, 25, "2026-11-01T05:00:00Z"},
		{"America/Chicago", "2026-11-01", 15, 100, "2026-11-01T05:00:00Z"},
		{"America/Santiago", "2026-09-06", 60, 23, "2026-09-06T04:00:00Z"},    // 00:00 does not exist; the day starts at 01:00
		{"Australia/Lord_Howe", "2026-10-04", 60, 23, "2026-10-03T13:30:00Z"}, // 02:00 jumps to 02:30: no 02:00 line in a 23.5-hour day
		{"Asia/Kolkata", "2026-11-02", 30, 48, "2026-11-01T18:30:00Z"},
	}
	for _, c := range cases {
		loc, err := time.LoadLocation(c.tz)
		if err != nil {
			t.Fatal(err)
		}
		lines := DayGridLines(model.MustParseLocalDate(c.date), loc, c.grid)
		if len(lines) != c.n || lines[0].Format(time.RFC3339) != c.first {
			t.Errorf("%s %s /%d: %d lines from %v, want %d from %s", c.tz, c.date, c.grid, len(lines), lines[0], c.n, c.first)
		}
		if !slices.IsSortedFunc(lines, time.Time.Compare) {
			t.Errorf("%s %s: lines not sorted", c.tz, c.date)
		}
		b := DayBounds(model.MustParseLocalDate(c.date), loc)
		for _, l := range lines {
			if l.Before(b.Start) || !l.Before(b.End) {
				t.Errorf("%s %s: line %v outside the day %v", c.tz, c.date, l, b)
			}
		}
	}
}

func TestWallTime(t *testing.T) {
	ch, _ := time.LoadLocation("America/Chicago")
	sa, _ := time.LoadLocation("America/Santiago")
	cases := []struct {
		loc     *time.Location
		date    string
		minutes int
		want    string
	}{
		{ch, "2026-11-02", 8 * 60, "2026-11-02T14:00:00Z"},
		{ch, "2026-11-02", 24 * 60, "2026-11-03T06:00:00Z"},
		{ch, "2026-03-08", 2*60 + 30, "2026-03-08T08:00:00Z"}, // in the gap → 03:00 CDT
		{ch, "2026-11-01", 60 + 30, "2026-11-01T06:30:00Z"},   // repeated → first (CDT)
		{sa, "2026-09-06", 0, "2026-09-06T04:00:00Z"},         // skipped midnight → day start
		{sa, "2026-09-06", 30, "2026-09-06T04:00:00Z"},
		{sa, "2026-09-06", 9 * 60, "2026-09-06T12:00:00Z"},
	}
	for _, c := range cases {
		if got := WallTime(model.MustParseLocalDate(c.date), c.loc, c.minutes).UTC().Format(time.RFC3339); got != c.want {
			t.Errorf("WallTime(%s, %s, %d) = %s, want %s", c.date, c.loc, c.minutes, got, c.want)
		}
	}
}

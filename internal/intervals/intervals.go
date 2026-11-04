// Package intervals is tally's interval algebra (PLAN.md §6): union,
// intersect, subtract, split, merge, snap, grid lines, local-day bounds and a
// keyed sweep over half-open UTC intervals.
//
// It is pure and allocation-light, and it is mirrored by ui/src/lib/intervals.ts.
// Both implementations must pass the shared vectors in
// testdata/vectors/intervals (contract C5); the README there is the
// normative definition of every operation.
//
// Conventions:
//   - An [Interval] is half-open, [Start, End). An interval with
//     Start >= End is empty.
//   - A list is normalized when it is sorted by start, non-overlapping and
//     non-touching, with empty intervals dropped. Every function that returns
//     a list returns it normalized, except [Split] and [SplitDays], whose
//     pieces touch by design.
//   - List inputs need not be normalized; they are never modified.
//   - Local calendar arithmetic always goes through [model.LocalDate.Start],
//     never time.Date plus 24h, so DST days are 23 or 25 hours long and zones
//     whose DST jump skips midnight work (PLAN.md §6.3).
package intervals

import (
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// Interval is a half-open UTC time range [Start, End). It is the model type,
// so engine inputs and outputs need no conversion.
type Interval = model.Interval

// New returns the interval [start, end).
func New(start, end time.Time) Interval { return Interval{Start: start, End: end} }

// Empty reports whether iv contains no instant (Start >= End).
func Empty(iv Interval) bool { return !iv.Start.Before(iv.End) }

// Len returns the length of iv, or 0 when it is empty.
func Len(iv Interval) time.Duration {
	if Empty(iv) {
		return 0
	}
	return iv.End.Sub(iv.Start)
}

// Overlaps reports whether a and b share at least one instant. Touching
// intervals do not overlap.
func Overlaps(a, b Interval) bool {
	return a.Start.Before(b.End) && b.Start.Before(a.End) && !Empty(a) && !Empty(b)
}

// Clip returns the part of iv inside w (possibly empty).
func Clip(iv, w Interval) Interval {
	s, e := iv.Start, iv.End
	if w.Start.After(s) {
		s = w.Start
	}
	if w.End.Before(e) {
		e = w.End
	}
	return Interval{Start: s, End: e}
}

// Total returns the summed length of the normalized form of a, so
// overlapping parts are counted once.
func Total(a []Interval) time.Duration {
	var d time.Duration
	for _, iv := range norm(a) {
		d += iv.End.Sub(iv.Start)
	}
	return d
}

// Union normalizes a: it drops empty intervals, sorts by start and merges
// intervals that overlap or touch.
func Union(a []Interval) []Interval {
	out := make([]Interval, 0, len(a))
	for _, iv := range a {
		if !Empty(iv) {
			out = append(out, iv)
		}
	}
	if len(out) <= 1 {
		return out
	}
	slices.SortFunc(out, func(x, y Interval) int {
		if c := x.Start.Compare(y.Start); c != 0 {
			return c
		}
		return x.End.Compare(y.End)
	})
	n := 0
	for _, iv := range out[1:] {
		last := &out[n]
		if !iv.Start.After(last.End) { // overlaps or touches
			if iv.End.After(last.End) {
				last.End = iv.End
			}
			continue
		}
		n++
		out[n] = iv
	}
	return out[:n+1]
}

// IsNormalized reports whether a is sorted, non-overlapping and
// non-touching, with no empty intervals.
func IsNormalized(a []Interval) bool {
	for i, iv := range a {
		if Empty(iv) || (i > 0 && !a[i-1].End.Before(iv.Start)) {
			return false
		}
	}
	return true
}

// norm returns a itself when it is already normalized (it is only read),
// and its union otherwise. It keeps Subtract and Intersect from copying a
// normalized operand on every call.
func norm(a []Interval) []Interval {
	if IsNormalized(a) {
		return a
	}
	return Union(a)
}

// Intersect returns the instants in both a and b, normalized. Touching
// intervals do not intersect.
func Intersect(a, b []Interval) []Interval {
	x, y := norm(a), norm(b)
	out := make([]Interval, 0)
	i, j := 0, 0
	for i < len(x) && j < len(y) {
		iv := Clip(x[i], y[j])
		if !Empty(iv) {
			out = append(out, iv)
		}
		if x[i].End.Before(y[j].End) {
			i++
		} else {
			j++
		}
	}
	return out
}

// Subtract returns the instants in a and not in b, normalized.
func Subtract(a, b []Interval) []Interval {
	x, y := norm(a), norm(b)
	out := make([]Interval, 0, len(x))
	j := 0
	for _, iv := range x {
		cur := iv
		for j < len(y) && !y[j].End.After(cur.Start) {
			j++
		}
		k := j
		for k < len(y) && y[k].Start.Before(cur.End) {
			if y[k].Start.After(cur.Start) {
				out = append(out, Interval{Start: cur.Start, End: y[k].Start})
			}
			if y[k].End.After(cur.Start) {
				cur.Start = y[k].End
			}
			if !cur.Start.Before(cur.End) {
				break
			}
			k++
		}
		if cur.Start.Before(cur.End) {
			out = append(out, cur)
		}
	}
	return out
}

// SubtractInto appends the parts of iv not in cut to dst and returns the
// extended slice. cut must be normalized (see [IsNormalized]); it is found
// by binary search, so subtracting many small intervals from one long cut
// list costs no allocation beyond dst. It is the hot-path form of
// Subtract([]Interval{iv}, cut).
func SubtractInto(dst []Interval, iv Interval, cut []Interval) []Interval {
	if Empty(iv) {
		return dst
	}
	// First cut interval that ends after iv starts.
	lo, hi := 0, len(cut)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if cut[m].End.After(iv.Start) {
			hi = m
		} else {
			lo = m + 1
		}
	}
	cur := iv.Start
	for k := lo; k < len(cut) && cut[k].Start.Before(iv.End); k++ {
		if cut[k].Start.After(cur) {
			dst = append(dst, Interval{Start: cur, End: cut[k].Start})
		}
		if cut[k].End.After(cur) {
			cur = cut[k].End
		}
	}
	if cur.Before(iv.End) {
		dst = append(dst, Interval{Start: cur, End: iv.End})
	}
	return dst
}

// Split cuts iv at every distinct instant strictly inside it. Instants on the
// edges, outside, or repeated are ignored. The pieces are in order and touch;
// they are not coalesced. An empty iv yields no pieces.
func Split(iv Interval, at []time.Time) []Interval {
	if Empty(iv) {
		return []Interval{}
	}
	cuts := make([]time.Time, 0, len(at))
	for _, t := range at {
		if t.After(iv.Start) && t.Before(iv.End) {
			cuts = append(cuts, t)
		}
	}
	slices.SortFunc(cuts, time.Time.Compare)
	cuts = slices.CompactFunc(cuts, time.Time.Equal)
	out := make([]Interval, 0, len(cuts)+1)
	s := iv.Start
	for _, c := range cuts {
		out = append(out, Interval{Start: s, End: c})
		s = c
	}
	return append(out, Interval{Start: s, End: iv.End})
}

// Merge is [Union] followed by joining neighbours whose gap
// (next.Start − prev.End, measured from the already merged end) is at most
// maxGap. This is idle_threshold bridging.
func Merge(a []Interval, maxGap time.Duration) []Interval {
	u := Union(a)
	if len(u) <= 1 {
		return u
	}
	n := 0
	for _, iv := range u[1:] {
		last := &u[n]
		if iv.Start.Sub(last.End) <= maxGap {
			if iv.End.After(last.End) {
				last.End = iv.End
			}
			continue
		}
		n++
		u[n] = iv
	}
	return u[:n+1]
}

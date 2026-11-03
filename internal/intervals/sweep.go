package intervals

import (
	"slices"
	"strings"
	"time"
)

// Set is a keyed list of intervals, the input of [Sweep].
type Set struct {
	Key       string     `json:"key"`
	Intervals []Interval `json:"intervals"`
}

// Segment is a stretch of time over which the set of active keys is
// constant, the output of [Sweep].
type Segment struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	// Keys is sorted ascending (byte order) and never empty.
	Keys []string `json:"keys"`
}

// Sweep cuts the timeline at every interval edge of sets and returns, in
// ascending order, the pieces with at least one active key. Sets with the
// same key are unioned first. Consecutive pieces that touch and have an
// identical key set are merged.
func Sweep(sets []Set) []Segment {
	byKey := map[string][]Interval{}
	for _, s := range sets {
		byKey[s.Key] = append(byKey[s.Key], s.Intervals...)
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	lists := make([][]Interval, len(keys))
	var edges []time.Time
	for i, k := range keys {
		lists[i] = Union(byKey[k])
		for _, iv := range lists[i] {
			edges = append(edges, iv.Start, iv.End)
		}
	}
	slices.SortFunc(edges, time.Time.Compare)
	edges = slices.CompactFunc(edges, time.Time.Equal)

	out := make([]Segment, 0)
	pos := make([]int, len(keys)) // per key: first interval whose End > current piece start
	for e := 0; e+1 < len(edges); e++ {
		a, b := edges[e], edges[e+1]
		var active []string
		for i := range keys {
			l := lists[i]
			for pos[i] < len(l) && !l[pos[i]].End.After(a) {
				pos[i]++
			}
			if pos[i] < len(l) && !l[pos[i]].Start.After(a) && !l[pos[i]].End.Before(b) {
				active = append(active, keys[i])
			}
		}
		if len(active) == 0 {
			continue
		}
		if n := len(out); n > 0 && out[n-1].End.Equal(a) && slices.Equal(out[n-1].Keys, active) {
			out[n-1].End = b
			continue
		}
		out = append(out, Segment{Start: a, End: b, Keys: active})
	}
	return out
}

// String renders a segment for test failure messages.
func (s Segment) String() string {
	return s.Start.UTC().Format(time.RFC3339) + "–" + s.End.UTC().Format(time.RFC3339) + "[" + strings.Join(s.Keys, ",") + "]"
}

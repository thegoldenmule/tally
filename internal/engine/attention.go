package engine

import (
	"cmp"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// fullWeight is the coverage weight of undivided attention. split_even gives
// each of n concurrent sessions fullWeight/n, which is exact for every n that
// divides 2520 (1–10, 12, 14, 15, …), so coverage sums stay integers.
const fullWeight int64 = 2520

// attSeg is a stretch of Claude attention after the cross-session sweep
// (PLAN.md §6.1 step 2) and suspend subtraction (step 3).
type attSeg struct {
	iv    intervals.Interval
	piece int
	w     int64 // coverage weight, fullWeight = 1
}

// buildAttention resolves overlap across sessions with parallel_attribution
// and subtracts system.suspended intervals.
func (r *run) buildAttention() {
	policy := r.s.ParallelAttribution
	var edges []time.Time
	for _, p := range r.pieces {
		edges = append(edges, p.iv.Start, p.iv.End)
	}
	if policy != model.AttributionSplitEven && policy != model.AttributionLongest {
		policy = model.AttributionLastPrompt
		for _, s := range r.sessions {
			edges = append(edges, s.human...) // the winner can change at each interaction
		}
	}
	slices.SortFunc(edges, time.Time.Compare)
	edges = slices.CompactFunc(edges, time.Time.Equal)

	// longest: each piece's session-level connected engaged block.
	var compLen []time.Duration
	var compStart []time.Time
	if policy == model.AttributionLongest {
		compLen = make([]time.Duration, len(r.pieces))
		compStart = make([]time.Time, len(r.pieces))
		bySession := map[string][]intervals.Interval{}
		for _, p := range r.pieces {
			bySession[p.session] = append(bySession[p.session], p.iv)
		}
		comps := map[string][]intervals.Interval{}
		for s, ivs := range bySession {
			comps[s] = intervals.Union(ivs)
		}
		for i, p := range r.pieces {
			for _, c := range comps[p.session] {
				if !c.Start.After(p.iv.Start) && !c.End.Before(p.iv.End) {
					compLen[i], compStart[i] = intervals.Len(c), c.Start
					break
				}
			}
		}
	}

	order := make([]int, len(r.pieces))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		return cmp.Or(r.pieces[a].iv.Start.Compare(r.pieces[b].iv.Start), cmp.Compare(a, b))
	})

	segs := make([]attSeg, 0, len(edges))
	lastSeg := make([]int, len(r.pieces)) // piece → 1 + index of its latest segment in segs
	emit := func(a, b time.Time, p int, w int64) {
		if j := lastSeg[p] - 1; j >= 0 && segs[j].w == w && segs[j].iv.End.Equal(a) {
			segs[j].iv.End = b
			return
		}
		lastSeg[p] = len(segs) + 1
		segs = append(segs, attSeg{iv: intervals.New(a, b), piece: p, w: w})
	}
	var active []int
	next := 0
	for e := 0; e+1 < len(edges); e++ {
		a, b := edges[e], edges[e+1]
		active = slices.DeleteFunc(active, func(p int) bool { return !r.pieces[p].iv.End.After(a) })
		for next < len(order) && !r.pieces[order[next]].iv.Start.After(a) {
			if r.pieces[order[next]].iv.End.After(a) {
				active = append(active, order[next])
			}
			next++
		}
		switch {
		case len(active) == 0:
		case len(active) == 1:
			emit(a, b, active[0], fullWeight)
		case policy == model.AttributionSplitEven:
			w := fullWeight / int64(len(active))
			for _, p := range active {
				emit(a, b, p, w)
			}
		case policy == model.AttributionLongest:
			best := active[0]
			for _, p := range active[1:] {
				if c := cmp.Or(cmp.Compare(compLen[p], compLen[best]), -compStart[p].Compare(compStart[best]),
					-cmp.Compare(r.pieces[p].session, r.pieces[best].session)); c > 0 {
					best = p
				}
			}
			emit(a, b, best, fullWeight)
		default: // last_prompt
			best, bestAt := -1, time.Time{}
			for _, p := range active {
				at, _ := lastAtOrBefore(r.sessions[r.pieces[p].session].human, a)
				if best < 0 {
					best, bestAt = p, at
					continue
				}
				if c := cmp.Or(at.Compare(bestAt), -cmp.Compare(r.pieces[p].session, r.pieces[best].session)); c > 0 {
					best, bestAt = p, at
				}
			}
			emit(a, b, best, fullWeight)
		}
	}

	// Step 3: subtract suspended intervals.
	r.att = make([]attSeg, 0, len(segs))
	susp := intervals.Union(r.in.Suspended)
	var buf []intervals.Interval
	for _, s := range segs {
		buf = intervals.SubtractInto(buf[:0], s.iv, susp)
		for _, iv := range buf {
			r.att = append(r.att, attSeg{iv: iv, piece: s.piece, w: s.w})
		}
	}
	slices.SortFunc(r.att, func(a, b attSeg) int {
		return cmp.Or(a.iv.Start.Compare(b.iv.Start), cmp.Compare(a.piece, b.piece))
	})
}

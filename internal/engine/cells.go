package engine

import (
	"cmp"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// sub is one free piece of a cell (a cell minus entries and gap marks can
// fall apart into several pieces) with the items that cover it.
type sub struct {
	iv      intervals.Interval
	contrib []contrib
}

type contrib struct {
	item  int
	units int64 // covered nanoseconds × item weight
}

// keyUnits is one key's coverage in a cell.
type keyUnits struct {
	key      int
	units    int64
	meeting  bool      // a meeting contributes to this key here
	earliest time.Time // earliest start of this key's evidence (item.start) in the cell
}

// cellInfo is one grid cell of the local day (PLAN.md §6.1 step 7).
type cellInfo struct {
	iv      intervals.Interval
	subs    []sub
	freeLen time.Duration
	partial bool
	keys    []keyUnits // sorted by key index
	winner  int        // key index, or -1
	// frag: three or more keys compete in the cell.
	frag bool
	// contested: meeting_precedence = conflict and the contested overlap
	// claims the cell, so it gets no proposal.
	contested bool
	winUnits  int64 // the winner's coverage (fraction of the cell: winUnits / (freeLen × fullWeight))
}

// The original grid is shared by contest detection and the ordinary review.
func (r *run) buildCells() {
	if r.cells != nil {
		return
	}
	lines := intervals.DayGridLines(r.day, r.loc, r.grid)
	r.cells = make([]cellInfo, len(lines))
	for i, l := range lines {
		end := r.bounds.End
		if i+1 < len(lines) {
			end = lines[i+1]
		}
		c := &r.cells[i]
		c.iv = intervals.New(l, end)
		c.winner = -1
		for _, f := range intervals.Subtract([]intervals.Interval{c.iv}, r.blocked) {
			c.subs = append(c.subs, sub{iv: f})
			c.freeLen += intervals.Len(f)
		}
		c.partial = c.freeLen < intervals.Len(c.iv)
	}

	// Distribute items over the cells they touch.
	for idx := range r.items {
		it := &r.items[idx]
		ci, _ := slices.BinarySearchFunc(r.cells, it.iv.Start, func(c cellInfo, t time.Time) int {
			if !c.iv.End.After(t) {
				return -1
			}
			if c.iv.Start.After(t) {
				return 1
			}
			return 0
		})
		for ; ci < len(r.cells) && r.cells[ci].iv.Start.Before(it.iv.End); ci++ {
			c := &r.cells[ci]
			for s := range c.subs {
				ov := intervals.Clip(it.iv, c.subs[s].iv)
				if intervals.Empty(ov) {
					continue
				}
				c.subs[s].contrib = append(c.subs[s].contrib, contrib{item: idx, units: int64(intervals.Len(ov)) * it.w})
				c.addKey(it.key, int64(intervals.Len(ov))*it.w, it.kind == model.EvidenceMeeting, it.start)
			}
		}
	}

	fill := r.s.MinCellFill
	for i := range r.cells {
		c := &r.cells[i]
		if c.freeLen <= 0 {
			continue
		}
		competing := 0
		for _, k := range c.keys {
			if k.units > 0 {
				competing++
			}
		}
		c.frag = competing >= 3
		if c.partial && float64(c.freeLen) < fill*float64(intervals.Len(c.iv)) {
			continue // the free part is too small to propose anything
		}
		if len(r.contested) > 0 {
			var contested time.Duration
			for _, s := range c.subs {
				contested += intervals.Total(intervals.Intersect([]intervals.Interval{s.iv}, r.contested))
			}
			if contested > 0 && float64(contested) >= fill*float64(c.freeLen) {
				c.contested = true
				continue
			}
		}
		best := -1
		for j := range c.keys {
			if c.keys[j].units > 0 && (best < 0 || r.beats(&c.keys[j], &c.keys[best])) {
				best = j
			}
		}
		if best < 0 {
			continue
		}
		need := fill * float64(c.freeLen) * float64(fullWeight)
		if float64(c.keys[best].units) >= need {
			c.winner = c.keys[best].key
			c.winUnits = c.keys[best].units
		}
	}
}

func (c *cellInfo) addKey(key int, units int64, meeting bool, at time.Time) {
	j, found := slices.BinarySearchFunc(c.keys, key, func(k keyUnits, key int) int { return cmp.Compare(k.key, key) })
	if !found {
		c.keys = slices.Insert(c.keys, j, keyUnits{key: key, earliest: at})
	}
	k := &c.keys[j]
	k.units += units
	k.meeting = k.meeting || meeting
	if at.Before(k.earliest) {
		k.earliest = at
	}
}

// beats orders cell candidates: most coverage, then a meeting, then the
// earliest-starting evidence (where the turn or meeting itself starts, not
// where it enters the cell), then the key's text (PLAN.md §6.1 step 7).
func (r *run) beats(a, b *keyUnits) bool {
	if a.units != b.units {
		return a.units > b.units
	}
	if a.meeting != b.meeting {
		return a.meeting
	}
	if !a.earliest.Equal(b.earliest) {
		return a.earliest.Before(b.earliest)
	}
	return keyString(r.keys[a.key]) < keyString(r.keys[b.key])
}

// prop is a proposal under construction (PLAN.md §6.1 step 8).
type prop struct {
	id    string
	iv    intervals.Interval
	key   int
	cells []int
	// units per item index, only the winning key's items.
	units map[int]int64
}

func (r *run) winnerTouches(key int, s sub) bool {
	return slices.ContainsFunc(s.contrib, func(ct contrib) bool { return r.items[ct.item].key == key })
}

// buildProposals merges adjacent winning cell pieces with the same key.
func (r *run) buildProposals() {
	r.dismissedRanges = nil
	var props []*prop
	var cur *prop
	// Pieces join the open proposal only when they touch it and share its
	// key, so an entry or gap mark always ends a proposal.
	for ci := range r.cells {
		c := &r.cells[ci]
		if c.winner < 0 {
			cur = nil
			continue
		}
		for _, s := range c.subs {
			// A free piece of a winning cell that the winner does not
			// touch at all (an entry or gap mark split the cell) would be a
			// proposal without evidence: leave it out. So is a piece in the
			// time of a dismissed proposal for the same project: the user
			// already said no to it.
			if !r.winnerTouches(c.winner, s) {
				cur = nil
				continue
			}
			if r.inDismissedRange(s.iv, r.keys[c.winner].ProjectID) {
				r.dismissedRanges = append(r.dismissedRanges, s.iv)
				cur = nil
				continue
			}
			if cur == nil || cur.key != c.winner || !cur.iv.End.Equal(s.iv.Start) {
				cur = &prop{iv: s.iv, key: c.winner, units: map[int]int64{}}
				props = append(props, cur)
			} else {
				cur.iv.End = s.iv.End
			}
			if n := len(cur.cells); n == 0 || cur.cells[n-1] != ci {
				cur.cells = append(cur.cells, ci)
			}
			for _, ct := range s.contrib {
				if r.items[ct.item].key == c.winner {
					cur.units[ct.item] += ct.units
				}
			}
		}
	}
	dismissed := map[string]bool{}
	for _, id := range r.in.DismissedProposalIDs {
		dismissed[id] = true
	}
	r.props = r.props[:0]
	for _, p := range props {
		p.id = ProposalID(r.day, p.iv.Start, p.iv.End, r.keys[p.key])
		if dismissed[p.id] {
			r.dismissedRanges = append(r.dismissedRanges, p.iv)
			continue
		}
		r.props = append(r.props, p)
	}
}

// inDismissedRange reports whether iv overlaps the time of a dismissed
// proposal for project (Inputs.DismissedRanges).
func (r *run) inDismissedRange(iv intervals.Interval, project string) bool {
	for _, d := range r.in.DismissedRanges {
		if d.ProjectID == project && intervals.Overlaps(intervals.New(d.Start, d.End), iv) {
			return true
		}
	}
	return false
}

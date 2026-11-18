package engine

import (
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

type settlement struct {
	meetings []int
	pieces   []item // disjoint, in chronological order
}

// A contest includes overlapping counted occurrences: a Give action on any
// of them can book their shared time. Settle the whole contest or leave all
// its items and conflict cards to ordinary meeting precedence.
func (r *run) findSettlements(turns, meetings []item) {
	if !r.s.Conflicts.PreferClient || len(turns) == 0 || len(meetings) == 0 || len(r.in.Catalog.Clients) == 0 {
		return
	}
	var group []int
	var span intervals.Interval
	settle := func() {
		if len(group) == 0 {
			return
		}
		client, other, ok := r.contestClient(group, turns, span)
		if !ok {
			return
		}
		r.buildCells()
		var reserved []intervals.Interval
		for _, c := range r.cells {
			if !intervals.Overlaps(c.iv, span) {
				continue
			}
			// Give and Split on a fragmented card own the whole grid cell.
			if c.frag {
				return
			}
			if c.winner >= 0 && r.keys[c.winner] != client && r.keys[c.winner] != other {
				for _, s := range c.subs {
					if r.winnerTouches(c.winner, s) {
						reserved = append(reserved, s.iv)
					}
				}
			}
		}
		pieces := subtractItems(settleMeetingTime(client, span, turns, meetings), intervals.Union(reserved))
		slices.SortFunc(pieces, func(a, b item) int { return a.iv.Start.Compare(b.iv.Start) })
		if !accountSettlement(client, pieces) {
			return
		}
		r.settlements = append(r.settlements, settlement{meetings: slices.Clone(group), pieces: pieces})
	}
	// Canonical occurrences are sorted by start. An overlap covered entirely
	// by entries or gap marks cannot connect two contests.
	for j, mt := range r.meetings {
		if !mt.counted || r.fullyPinned(mt.inDay) {
			continue
		}
		if len(group) == 0 || r.fullyPinned(intervals.Clip(span, mt.inDay)) {
			settle()
			group = group[:0]
			span = mt.inDay
		} else if mt.inDay.End.After(span.End) {
			span.End = mt.inDay.End
		}
		group = append(group, j)
	}
	settle()
}

// A settlement requires at least one whole client second after reservations.
// The client gets the whole seconds in its exact union. Carry the client's
// remaining fraction into the meeting so both allocations sum to the whole
// seconds of available meeting time, including across pinned breaks.
func accountSettlement(client model.ProjectKey, pieces []item) bool {
	var clientTime time.Duration
	for _, p := range pieces {
		if p.m.key == client {
			clientTime += intervals.Len(p.iv)
		}
	}
	if clientTime < time.Second {
		return false
	}
	var clientCarry time.Duration
	meetingCarry := clientTime % time.Second
	for i := range pieces {
		p := &pieces[i]
		carry := &meetingCarry
		if p.m.key == client {
			carry = &clientCarry
		}
		duration := intervals.Len(p.iv)
		total := *carry + duration
		p.totalsAdjustment = total.Truncate(time.Second) - duration
		*carry = total % time.Second
	}
	return true
}

// All occurrences must agree on the meeting key. An internal meeting may
// also have coding on its own key. A client meeting competes only with
// coding on a single internal key. Turns already exclude pinned time.
func (r *run) contestClient(group []int, turns []item, span intervals.Interval) (clientKey, internalKey model.ProjectKey, ok bool) {
	meeting := r.meetings[group[0]].m.key
	if meeting.ProjectID == "" {
		return model.ProjectKey{}, model.ProjectKey{}, false
	}
	for _, j := range group[1:] {
		if r.meetings[j].m.key != meeting {
			return model.ProjectKey{}, model.ProjectKey{}, false
		}
	}

	clientMeeting := r.isClientKey(meeting)
	var other model.ProjectKey
	for _, t := range turns {
		if !intervals.Overlaps(span, t.iv) {
			continue
		}
		key := t.m.key
		if !clientMeeting && key == meeting {
			continue
		}
		if key.ProjectID == "" || (other.ProjectID != "" && key != other) {
			return model.ProjectKey{}, model.ProjectKey{}, false
		}
		other = key
	}
	if other.ProjectID == "" || r.isClientKey(other) == clientMeeting {
		return model.ProjectKey{}, model.ProjectKey{}, false
	}
	if clientMeeting {
		return meeting, other, true
	}
	return other, meeting, true
}

func (r *run) isClientKey(k model.ProjectKey) bool {
	id := r.projects[k.ProjectID].ClientID
	return k.Billable && id != "" && slices.ContainsFunc(r.in.Catalog.Clients, func(c model.Client) bool { return c.ID == id })
}

// Both item lists already exclude entries and gap marks. Client meetings own
// their intervals. Client turns own the union of their attention outside those
// meetings. The other meetings keep everything left.
func settleMeetingTime(client model.ProjectKey, span intervals.Interval, turns, meetings []item) []item {
	var preferred []item
	var covered, free []intervals.Interval
	assign := func(it item) {
		it.iv = intervals.Clip(it.iv, span)
		free = intervals.SubtractInto(free[:0], it.iv, covered)
		if len(free) == 0 {
			return
		}
		covered = intervals.Union(append(covered, it.iv))
		it.w = fullWeight
		for _, iv := range free {
			it.iv = iv
			preferred = append(preferred, it)
		}
	}
	for _, mt := range meetings {
		if mt.m.key == client {
			assign(mt)
		}
	}
	for _, t := range turns {
		if t.m.key == client {
			assign(t)
		}
	}
	// Concurrent internal meetings keep the remainder once, in the same
	// canonical occurrence order used for duplicate meetings.
	for _, mt := range meetings {
		if mt.m.key != client {
			assign(mt)
		}
	}
	return preferred
}

// Overlay disjoint settlement pieces on the scored grid. The rest of each
// original free sub retains its ordinary winner and coverage for confidence.
func (r *run) applySettlements() {
	first := len(r.items)
	for _, contest := range r.settlements {
		for _, j := range contest.meetings {
			r.meetings[j].settled = true
		}
		r.items = append(r.items, contest.pieces...)
	}

	cells := make([]cellInfo, 0, len(r.cells))
	idx := first
	for _, c := range r.cells {
		if idx == len(r.items) || !r.items[idx].iv.Start.Before(c.iv.End) {
			cells = append(cells, c)
			continue
		}
		for _, s := range c.subs {
			start := s.iv.Start
			for idx < len(r.items) && r.items[idx].iv.Start.Before(s.iv.End) {
				it := &r.items[idx]
				iv := intervals.Clip(s.iv, it.iv)
				if start.Before(iv.Start) {
					cells = append(cells, r.ordinaryPart(c, s, intervals.New(start, iv.Start)))
				}
				d := intervals.Len(iv)
				units := int64(d) * fullWeight
				cells = append(cells, cellInfo{iv: iv, winner: it.key, freeLen: d, winUnits: units,
					subs: []sub{{iv: iv, contrib: []contrib{{item: idx, units: units}}}}})
				start = iv.End
				if it.iv.End.After(s.iv.End) {
					break // this item continues in the next grid cell
				}
				idx++
			}
			if start.Before(s.iv.End) {
				cells = append(cells, r.ordinaryPart(c, s, intervals.New(start, s.iv.End)))
			}
		}
	}
	r.cells = cells
}

func (r *run) ordinaryPart(c cellInfo, s sub, iv intervals.Interval) cellInfo {
	part := sub{iv: iv}
	for _, ct := range s.contrib {
		it := &r.items[ct.item]
		if it.key == c.winner {
			// A snapped winner can extend past its evidence. Preserve the
			// source of that decision, counting only the actual overlap.
			units := int64(intervals.Len(intervals.Clip(it.iv, iv))) * it.w
			part.contrib = append(part.contrib, contrib{item: ct.item, units: units})
		}
	}
	c.iv = iv
	c.subs = []sub{part}
	return c
}

package engine

import (
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// A contest includes overlapping counted occurrences: a Give action on any
// of them can book their shared time. Settle the whole contest or leave all
// its items and conflict cards to ordinary meeting precedence.
func (r *run) applyClientPrecedence(turns, meetings []item) ([]item, []item, []item) {
	if !r.s.Conflicts.PreferClient || len(turns) == 0 || len(meetings) == 0 || len(r.in.Catalog.Clients) == 0 {
		return turns, meetings, nil
	}
	var group []int
	var span intervals.Interval
	var settled []intervals.Interval
	var preferred []item
	settle := func() {
		if len(group) == 0 {
			return
		}
		client, ok := r.contestClient(group, turns, span)
		if !ok {
			return
		}
		for _, j := range group {
			r.meetings[j].settled = true
		}
		pieces := settleMeetingTime(client, span, turns, meetings)
		r.indexSettlementEdges(pieces)
		preferred = append(preferred, pieces...)
		settled = append(settled, span)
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
	cut := intervals.Union(settled)
	return subtractItems(turns, cut), subtractItems(meetings, cut), preferred
}

// Score each piece on its exact edges. For totals, count whole seconds from
// the start of each uninterrupted stretch of settled time. A shared edge
// then has one accounting boundary on both sides. Keep the outer edges exact
// so entries, gap marks and neighbouring proposals retain their durations.
func (r *run) indexSettlementEdges(pieces []item) {
	slices.SortFunc(pieces, func(a, b item) int { return a.iv.Start.Compare(b.iv.Start) })
	if r.precedenceEdges == nil {
		r.precedenceEdges = make(map[time.Time]time.Time)
	}
	var start, end time.Time
	for _, p := range pieces {
		if !end.Equal(p.iv.Start) {
			start = p.iv.Start
		}
		end = p.iv.End
		r.precedenceEdges[p.iv.Start] = start.Add(p.iv.Start.Sub(start).Truncate(time.Second))
		r.precedenceEdges[end] = end
	}
}

// All occurrences must agree on the meeting key. An internal meeting may
// also have coding on its own key. A client meeting competes only with
// coding on a single internal key. Turns already exclude pinned time.
func (r *run) contestClient(group []int, turns []item, span intervals.Interval) (model.ProjectKey, bool) {
	meeting := r.meetings[group[0]].m.key
	if meeting.ProjectID == "" {
		return model.ProjectKey{}, false
	}
	for _, j := range group[1:] {
		if r.meetings[j].m.key != meeting {
			return model.ProjectKey{}, false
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
			return model.ProjectKey{}, false
		}
		other = key
	}
	if other.ProjectID == "" || r.isClientKey(other) == clientMeeting {
		return model.ProjectKey{}, false
	}
	if clientMeeting {
		return meeting, true
	}
	return other, true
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

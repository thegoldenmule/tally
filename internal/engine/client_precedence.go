package engine

import (
	"slices"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// A contest includes overlapping counted occurrences: a Give action on any
// of them can book their shared time. Settle the whole contest or leave all
// its items and conflict cards to ordinary meeting precedence.
func (r *run) applyClientPrecedence(turns, meetings []item) ([]item, []item, []item) {
	if !r.s.Conflicts.PreferClient || len(r.att) == 0 || len(meetings) == 0 || len(r.in.Catalog.Clients) == 0 {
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
		preferred = append(preferred, settleMeetingTime(client, span, turns, meetings)...)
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
	for _, it := range preferred {
		r.precedenceEdges = append(r.precedenceEdges, it.iv.Start, it.iv.End)
	}
	cut := intervals.Union(settled)
	return subtractItems(turns, cut), subtractItems(meetings, cut), preferred
}

// contestClient requires every claim to be mapped, exactly one client key,
// and internal work. Distinct tasks for the same client still need a choice.
func (r *run) contestClient(group []int, turns []item, span intervals.Interval) (model.ProjectKey, bool) {
	var client model.ProjectKey
	var internal, attention bool
	consider := func(k model.ProjectKey) bool {
		if k.ProjectID == "" {
			return false
		}
		id := r.projects[k.ProjectID].ClientID
		if !k.Billable || id == "" || !slices.ContainsFunc(r.in.Catalog.Clients, func(c model.Client) bool { return c.ID == id }) {
			internal = true
			return true
		}
		if client.ProjectID != "" && k != client {
			return false
		}
		client = k
		return true
	}
	for _, j := range group {
		if !consider(r.meetings[j].m.key) {
			return client, false
		}
	}
	for _, t := range turns {
		if intervals.Overlaps(span, t.iv) {
			attention = true
			if !consider(t.m.key) {
				return client, false
			}
		}
	}
	// Accepting the client suggestion removes its free attention. The entry
	// and its matching evidence still explain the settled meeting remainder.
	if client.ProjectID == "" && internal {
		for _, e := range r.dayEntries {
			key := model.ProjectKey{ProjectID: e.ProjectID, TaskID: e.TaskID, Billable: e.Billable}
			iv := intervals.Clip(span, intervals.New(e.Start, e.End))
			if key.Billable && !intervals.Empty(iv) && slices.ContainsFunc(r.att, func(a attSeg) bool {
				return intervals.Overlaps(a.iv, iv) && r.pieces[a.piece].m.key == key
			}) {
				attention = true
				if !consider(key) {
					return client, false
				}
			}
		}
	}
	return client, attention && internal && client.ProjectID != ""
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

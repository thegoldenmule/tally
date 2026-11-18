package engine

import (
	"cmp"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// meetingInfo is one calendar occurrence with its qualification and mapping.
type meetingInfo struct {
	occ *model.CalendarOccurrence
	// counted: the occurrence is busy time (PLAN.md §6.1 step 4).
	counted   bool
	tentative bool
	m         *mapping
	inDay     intervals.Interval
	// prompts are the sessions that prompted a coding agent during the meeting.
	prompts  []string
	contests []meetingContest
}

// qualifies decides whether an occurrence counts as busy time. Excluded:
// all-day, cancelled, declined, transparent (free), unanswered invitations
// (needs_action) the user did not organize, and tentative ones unless
// count_tentative. An occurrence without an RSVP for the user (none: a
// personal event, or no identity email matched) counts like an accepted one.
func qualifies(m *model.CalendarOccurrence, countTentative bool) (counted, tentative bool) {
	tentative = m.Status == model.MeetingTentative || m.MyRSVP == model.RSVPTentative
	switch {
	case m.AllDay, m.Status == model.MeetingCancelled, m.MyRSVP == model.RSVPDeclined,
		m.Transparency == model.Transparent, m.MyRSVP == model.RSVPNeedsAction && !m.OrganizerIsMe:
		return false, tentative
	case tentative && !countTentative:
		return false, tentative
	}
	return !m.End.Before(m.Start) && m.End.After(m.Start), tentative
}

func (r *run) buildMeetings() {
	r.meetings = make([]meetingInfo, len(r.in.Meetings))
	for i := range r.in.Meetings {
		occ := &r.in.Meetings[i]
		mi := &r.meetings[i]
		mi.occ = occ
		mi.counted, mi.tentative = qualifies(occ, r.s.CountTentative)
		mi.m = r.mapMeeting(occ)
		mi.inDay = intervals.Clip(intervals.New(occ.Start, occ.End), r.bounds)
		if mi.counted {
			mi.prompts = r.promptsDuring(intervals.New(occ.Start, occ.End))
			mi.contests = []meetingContest{{iv: mi.inDay, prompts: mi.prompts}}
		}
	}
}

func (r *run) promptsDuring(iv intervals.Interval) []string {
	var prompts []string
	seen := map[string]bool{}
	for _, x := range r.in.Interactions {
		if x.Kind == model.InteractionPrompt && !x.At.Before(iv.Start) && x.At.Before(iv.End) && !seen[x.SessionID] {
			seen[x.SessionID] = true
			prompts = append(prompts, x.SessionID)
		}
	}
	for _, t := range r.in.Turns {
		if !t.PromptAt.Before(iv.Start) && t.PromptAt.Before(iv.End) && !seen[t.SessionID] {
			seen[t.SessionID] = true
			prompts = append(prompts, t.SessionID)
		}
	}
	slices.Sort(prompts)
	return prompts
}

// item is one piece of time-creating evidence inside the day, after entries
// and gap marks were subtracted (step 6) and meeting precedence applied
// (step 4). Cells (step 7) add up items.
type item struct {
	iv   intervals.Interval
	kind model.EvidenceKind
	ref  string
	key  int // index into run.keys
	w    int64
	m    *mapping
	att  int // index into run.att for turn items, else -1
	meet int // index into run.meetings for meeting items, else -1
	// start is where the evidence itself starts (the turn's own engaged
	// start, the meeting's start), for the "earliest-starting evidence"
	// tie-break of step 7.
	start time.Time
}

// keyIndex interns a project key.
func (r *run) keyIndex(k model.ProjectKey) int {
	if i, ok := r.keyIdx[k]; ok {
		return i
	}
	r.keys = append(r.keys, k)
	r.keyIdx[k] = len(r.keys) - 1
	return len(r.keys) - 1
}

// overlapClaim is Claude attention that overlapped a counted meeting,
// before precedence, per key, rule and checkout.
type overlapClaim struct {
	key      int
	m        *mapping
	refs     map[string]bool
	sessions map[string]bool
	label    string
	units    int64
}

func (r *run) buildItems() {
	var blocked []intervals.Interval
	for _, e := range r.in.Entries {
		blocked = append(blocked, intervals.New(e.Start, e.End))
	}
	for _, g := range r.in.GapMarks {
		blocked = append(blocked, intervals.New(g.Start, g.End))
	}
	r.blocked = intervals.Intersect(blocked, []intervals.Interval{r.bounds})

	turnItems := make([]item, 0, len(r.att)+len(r.att)/4)
	var meetItems []item
	var buf []intervals.Interval
	for i, a := range r.att {
		iv := intervals.Clip(a.iv, r.bounds)
		if intervals.Empty(iv) {
			continue
		}
		p := &r.pieces[a.piece]
		turnItems = append(turnItems, item{iv: iv, kind: model.EvidenceTurn, ref: r.turns[p.turn].ref,
			key: r.keyIndex(p.m.key), w: a.w, m: p.m, att: i, meet: -1, start: r.turns[p.turn].own.Start})
	}
	// Overlapping meetings with the same key count once: the earlier one (in
	// canonical order) owns the overlap. Meetings with different keys compete
	// in the cells like any other evidence.
	sameKey := map[model.ProjectKey][]intervals.Interval{}
	for j := range r.meetings {
		mi := &r.meetings[j]
		if !mi.counted || intervals.Empty(mi.inDay) {
			continue
		}
		cut := intervals.Union(sameKey[mi.m.key])
		sameKey[mi.m.key] = append(sameKey[mi.m.key], mi.inDay)
		buf = intervals.SubtractInto(buf[:0], mi.inDay, cut)
		for _, f := range buf {
			meetItems = append(meetItems, item{iv: f, kind: model.EvidenceMeeting, ref: mi.occ.OccurrenceKey,
				key: r.keyIndex(mi.m.key), w: fullWeight, m: mi.m, att: -1, meet: j, start: mi.occ.Start})
		}
	}

	// Claims expose only the time left available by entries and gap marks.
	freeTurns := subtractItems(turnItems, r.blocked)
	slices.SortStableFunc(freeTurns, byItemStart)
	freeMeetings := subtractItems(meetItems, r.blocked)
	for _, mt := range freeMeetings {
		c := &r.meetings[mt.meet].contests[0]
		c.claims = r.collectClaims(c.claims, freeTurns, mt.iv)
	}
	var preferred []item
	if r.s.Conflicts.PreferClient {
		turnItems, meetItems, preferred = r.applyClientPrecedence(turnItems, meetItems)
	}

	if len(preferred) == 0 {
		turnItems, meetItems = freeTurns, freeMeetings
	} else {
		// Compute weighted shares over their original interval, then pin.
		// Accepting one share must not redistribute the others on recompute.
		turnItems = subtractItems(turnItems, r.blocked)
		meetItems = subtractItems(meetItems, r.blocked)
		preferred = subtractItems(preferred, r.blocked)
		for _, it := range preferred {
			r.precedenceEdges = append(r.precedenceEdges, it.iv.Start, it.iv.End)
		}
	}

	switch r.s.MeetingPrecedence {
	case model.ClaudeOverMeeting:
		meetItems = subtractItems(meetItems, itemIntervals(turnItems))
	case model.MeetingConflict:
		r.contested = intervals.Intersect(itemIntervals(turnItems), itemIntervals(meetItems))
		turnItems = subtractItems(turnItems, r.contested)
		meetItems = subtractItems(meetItems, r.contested)
	default: // meeting_over_claude
		turnItems = subtractItems(turnItems, itemIntervals(meetItems))
	}
	r.items = slices.Concat(turnItems, meetItems, preferred)
	slices.SortFunc(r.items, func(a, b item) int {
		return cmp.Or(a.iv.Start.Compare(b.iv.Start), a.iv.End.Compare(b.iv.End), cmp.Compare(a.kind, b.kind), cmp.Compare(a.ref, b.ref))
	})
}

func secondsOf(units int64) int64 {
	den := fullWeight * int64(time.Second)
	return (units + den/2) / den
}

// meetingContest is the range and evidence one multitasking action can resolve.
type meetingContest struct {
	iv      intervals.Interval
	prompts []string
	claims  []*overlapClaim
}

// collectClaims accumulates the pre-precedence attention in one free meeting interval.
func (r *run) collectClaims(claims []*overlapClaim, turnItems []item, iv intervals.Interval) []*overlapClaim {
	for ti := range turnItems { // sorted by start
		tt := &turnItems[ti]
		if !tt.iv.Start.Before(iv.End) {
			break
		}
		ov := intervals.Clip(tt.iv, iv)
		if intervals.Empty(ov) {
			continue
		}
		var c *overlapClaim
		for _, x := range claims {
			if x.key == tt.key && x.m.ruleID == tt.m.ruleID && x.m.root == tt.m.root && x.m.branch == tt.m.branch {
				c = x
				break
			}
		}
		if c == nil {
			c = &overlapClaim{key: tt.key, m: tt.m, refs: map[string]bool{}, sessions: map[string]bool{}, label: r.itemLabel(tt)}
			claims = append(claims, c)
		}
		c.refs[tt.ref] = true
		c.sessions[r.pieces[r.att[tt.att].piece].session] = true
		c.units += int64(intervals.Len(ov)) * tt.w
	}
	return claims
}

func itemIntervals(items []item) []intervals.Interval {
	out := make([]intervals.Interval, len(items))
	for i, it := range items {
		out[i] = it.iv
	}
	return intervals.Union(out)
}

func subtractItems(items []item, cut []intervals.Interval) []item {
	if len(cut) == 0 {
		return items
	}
	var buf []intervals.Interval
	out := make([]item, 0, len(items))
	for _, it := range items {
		buf = intervals.SubtractInto(buf[:0], it.iv, cut)
		for _, f := range buf {
			c := it
			c.iv = f
			out = append(out, c)
		}
	}
	return out
}

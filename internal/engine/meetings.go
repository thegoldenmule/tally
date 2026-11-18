package engine

import (
	"cmp"
	"maps"
	"slices"
	"strings"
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
	prompts []string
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
			seen := map[string]bool{}
			for _, x := range r.in.Interactions {
				if x.Kind == model.InteractionPrompt && !x.At.Before(occ.Start) && x.At.Before(occ.End) && !seen[x.SessionID] {
					seen[x.SessionID] = true
					mi.prompts = append(mi.prompts, x.SessionID)
				}
			}
			for _, t := range r.in.Turns {
				if !t.PromptAt.Before(occ.Start) && t.PromptAt.Before(occ.End) && !seen[t.SessionID] {
					seen[t.SessionID] = true
					mi.prompts = append(mi.prompts, t.SessionID)
				}
			}
			slices.Sort(mi.prompts)
		}
	}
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

type claimGroup struct {
	key          int
	ruleID, root string
}

// overlapClaim is coding attention that overlapped a counted meeting before precedence.
type overlapClaim struct {
	claimGroup
	branch   string
	linked   bool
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
		buf = intervals.SubtractInto(buf[:0], iv, r.blocked)
		for _, f := range buf {
			turnItems = append(turnItems, item{iv: f, kind: model.EvidenceTurn, ref: r.turns[p.turn].ref,
				key: r.keyIndex(p.m.key), w: a.w, m: p.m, att: i, meet: -1, start: r.turns[p.turn].own.Start})
		}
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
		cut := intervals.Union(append(slices.Clone(r.blocked), sameKey[mi.m.key]...))
		sameKey[mi.m.key] = append(sameKey[mi.m.key], mi.inDay)
		buf = intervals.SubtractInto(buf[:0], mi.inDay, cut)
		for _, f := range buf {
			meetItems = append(meetItems, item{iv: f, kind: model.EvidenceMeeting, ref: mi.occ.OccurrenceKey,
				key: r.keyIndex(mi.m.key), w: fullWeight, m: mi.m, att: -1, meet: j, start: mi.occ.Start})
		}
	}

	// Subtracting blocked time can reorder pieces, and the claims loop below
	// stops at the first item starting after the meeting: sort by start.
	slices.SortStableFunc(turnItems, func(a, b item) int { return a.iv.Start.Compare(b.iv.Start) })

	// Overlap between Claude and each counted meeting, before precedence.
	r.claims = make([][]*overlapClaim, len(r.meetings))
	for _, mt := range meetItems {
		for ti := range turnItems { // sorted by start
			tt := &turnItems[ti]
			if !tt.iv.Start.Before(mt.iv.End) {
				break
			}
			ov := intervals.Clip(tt.iv, mt.iv)
			if intervals.Empty(ov) {
				continue
			}
			p := &r.pieces[r.att[tt.att].piece]
			for span, link := range r.displaySpans(p.seg.RepoID, ov) {
				group := claimGroup{key: tt.key, ruleID: tt.m.ruleID, root: tt.m.root}
				if link != nil {
					group.root = cleanSlash(r.parentLane(link).RepoRoot)
					if group.root == "" {
						group.root = link.MainRepoID
					}
				}
				var c *overlapClaim
				for _, x := range r.claims[mt.meet] {
					if x.claimGroup == group && x.branch == tt.m.branch {
						c = x
						break
					}
				}
				if c == nil {
					c = &overlapClaim{claimGroup: group, branch: tt.m.branch, refs: map[string]bool{}, sessions: map[string]bool{}, label: r.itemLabel(tt, link)}
					r.claims[mt.meet] = append(r.claims[mt.meet], c)
				}
				c.linked = c.linked || link != nil
				c.refs[tt.ref] = true
				c.sessions[p.session] = true
				c.units += int64(intervals.Len(span)) * tt.w
			}
		}
	}

	for i, claims := range r.claims {
		r.claims[i] = foldClaims(claims)
	}

	ivsOf := func(items []item) []intervals.Interval {
		out := make([]intervals.Interval, len(items))
		for i, it := range items {
			out[i] = it.iv
		}
		return intervals.Union(out)
	}
	minus := func(items []item, cut []intervals.Interval) []item {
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
	switch r.s.MeetingPrecedence {
	case model.ClaudeOverMeeting:
		meetItems = minus(meetItems, ivsOf(turnItems))
	case model.MeetingConflict:
		r.contested = intervals.Intersect(ivsOf(turnItems), ivsOf(meetItems))
		turnItems = minus(turnItems, r.contested)
		meetItems = minus(meetItems, r.contested)
	default: // meeting_over_claude
		turnItems = minus(turnItems, ivsOf(meetItems))
	}
	r.items = append(turnItems, meetItems...)
	slices.SortFunc(r.items, func(a, b item) int {
		return cmp.Or(a.iv.Start.Compare(b.iv.Start), a.iv.End.Compare(b.iv.End), cmp.Compare(a.kind, b.kind), cmp.Compare(a.ref, b.ref))
	})
}

func secondsOf(units int64) int64 {
	den := fullWeight * int64(time.Second)
	return (units + den/2) / den
}

// Branches distinguish ordinary checkout claims. When a linked checkout
// contributes, combine that repository's claims for the same mapping.
func foldClaims(claims []*overlapClaim) []*overlapClaim {
	groups := map[claimGroup]*overlapClaim{}
	for _, c := range claims {
		if c.linked {
			groups[c.claimGroup] = nil
		}
	}
	if len(groups) == 0 {
		return claims
	}
	out := claims[:0]
	for _, c := range claims {
		dest, folded := groups[c.claimGroup]
		if !folded {
			out = append(out, c)
			continue
		}
		if dest == nil {
			groups[c.claimGroup] = c
			out = append(out, c)
			continue
		}
		// Keep the ordinary candidate ID when all checkouts share a branch.
		// A claim spanning branches identifies the repo and mapping alone.
		if dest.branch != c.branch {
			dest.label = strings.TrimSuffix(dest.label, " · "+dest.branch)
			dest.branch = ""
		}
		dest.units += c.units
		maps.Copy(dest.refs, c.refs)
		maps.Copy(dest.sessions, c.sessions)
	}
	return out
}

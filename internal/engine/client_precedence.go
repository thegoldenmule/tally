package engine

import (
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// meetingClaims compares full project/task/billable keys. Two tasks for the
// same client can still require a choice.
type meetingClaims struct {
	client              model.ProjectKey
	internal, ambiguous bool
}

func (r *run) considerKey(claims *meetingClaims, k model.ProjectKey) {
	if k.ProjectID == "" {
		return
	}
	id := r.projects[k.ProjectID].ClientID
	if !k.Billable || id == "" || !slices.ContainsFunc(r.in.Catalog.Clients, func(c model.Client) bool { return c.ID == id }) {
		claims.internal = true
		return
	}
	if claims.client.ProjectID != "" && claims.client != k {
		claims.ambiguous = true
	}
	claims.client = k
}

func (c meetingClaims) mixed() bool { return !c.ambiguous && c.internal && c.client.ProjectID != "" }

func (r *run) classifyMeeting(mt *meetingInfo, turns []item) meetingClaims {
	var c meetingClaims
	if mt.m.key.ProjectID == "" {
		return c
	}
	r.considerKey(&c, mt.m.key)
	for _, claim := range mt.original.claims {
		if claim.units > 0 {
			r.considerKey(&c, r.keys[claim.key])
		}
	}
	// If the client suggestion has since been accepted, its original evidence
	// still explains why there is no conflict on the remainder of the meeting.
	if !c.mixed() && !c.ambiguous && slices.ContainsFunc(r.blocked, func(iv intervals.Interval) bool { return intervals.Overlaps(iv, mt.inDay) }) {
		for _, turn := range turns {
			if turn.w > 0 && intervals.Overlaps(turn.iv, mt.inDay) {
				r.considerKey(&c, turn.m.key)
			}
		}
	}
	return c
}

type itemSweep struct{ pending, active []item }

func (s *itemSweep) at(t time.Time) []item {
	s.active = slices.DeleteFunc(s.active, func(it item) bool { return !it.iv.End.After(t) })
	for len(s.pending) > 0 && !s.pending[0].iv.Start.After(t) {
		s.active = append(s.active, s.pending[0])
		s.pending = s.pending[1:]
	}
	return s.active
}

func byItemStart(a, b item) int { return a.iv.Start.Compare(b.iv.Start) }

func during(it item, iv intervals.Interval) item {
	it.iv = iv
	return it
}

// applyClientPrecedence replaces only intervals settled by the client rule,
// leaving all other items for the existing meeting policy and cell scorer.
func (r *run) applyClientPrecedence(turns, meetings []item) ([]item, []item, []item) {
	if len(turns) == 0 || len(meetings) == 0 || len(r.in.Catalog.Clients) == 0 {
		return turns, meetings, nil
	}
	claims := make([]meetingClaims, len(r.meetings))
	for j := range r.meetings {
		if r.meetings[j].counted && !r.fullyPinned(r.meetings[j].inDay) {
			claims[j] = r.classifyMeeting(&r.meetings[j], turns)
		}
	}
	if !slices.ContainsFunc(claims, meetingClaims.mixed) {
		return turns, meetings, nil
	}

	// The attention sweep already emits turns in start order. Meeting pieces
	// can be reordered by the subtraction of an earlier same-key meeting.
	ms := itemSweep{pending: slices.Clone(meetings)}
	slices.SortStableFunc(ms.pending, byItemStart)
	ts := itemSweep{pending: turns}
	var edges []time.Time
	for _, items := range [][]item{turns, meetings} {
		for _, it := range items {
			edges = append(edges, it.iv.Start, it.iv.End)
		}
	}
	slices.SortFunc(edges, time.Time.Compare)
	edges = slices.CompactFunc(edges, time.Time.Equal)

	var parts meetingPartition
	for i, start := range edges[:len(edges)-1] {
		mts, active := ms.at(start), ts.at(start)
		client, ok := sharedClient(mts, claims)
		if !ok {
			continue
		}
		parts.assign(mts, active, client, intervals.New(start, edges[i+1]))
	}
	if len(parts.preferred) == 0 {
		return turns, meetings, nil
	}
	r.hasClientContest = true
	if !r.s.Conflicts.PreferClient {
		return turns, meetings, nil
	}
	cut := intervals.Union(parts.replaced)
	turns = append(subtractItems(turns, cut), parts.remainingTurns...)
	meetings = append(subtractItems(meetings, cut), parts.remainingMeetings...)
	slices.SortStableFunc(turns, byItemStart)
	// A duplicate same-key occurrence can expose a Give/Split action even
	// when another occurrence owns all its scoring items.
	settled := itemIntervals(parts.preferred)
	disputed := intervals.Subtract(itemIntervals(turns), r.blocked)
	for j := range r.meetings {
		mi := &r.meetings[j]
		occurrence := []intervals.Interval{mi.inDay}
		if !mi.counted || len(intervals.Intersect(occurrence, settled)) == 0 {
			continue
		}
		mi.remaining = []meetingContest{}
		for _, iv := range intervals.Intersect(occurrence, disputed) {
			r.addRemainingContest(mi, iv, turns)
		}
	}

	return turns, meetings, parts.preferred
}

// All active meetings must admit the same client key. An unmapped meeting
// or a second client leaves their shared interval to ordinary precedence.
func sharedClient(mts []item, claims []meetingClaims) (model.ProjectKey, bool) {
	var client model.ProjectKey
	mixed := false
	for _, mt := range mts {
		c := claims[mt.meet]
		if mt.m.key.ProjectID == "" || c.ambiguous {
			return model.ProjectKey{}, false
		}
		if c.client.ProjectID != "" {
			if client.ProjectID != "" && client != c.client {
				return model.ProjectKey{}, false
			}
			client = c.client
		}
		mixed = mixed || c.mixed()
	}
	return client, mixed
}

type meetingPartition struct {
	preferred, remainingTurns, remainingMeetings []item
	replaced                                     []intervals.Interval
}

func (p *meetingPartition) prefer(it item, iv intervals.Interval) {
	p.preferred = append(p.preferred, during(it, iv))
	p.replaced = append(p.replaced, iv)
}

func (p *meetingPartition) assign(mts, turns []item, client model.ProjectKey, iv intervals.Interval) {
	if len(turns) == 0 {
		if len(mts) == 1 {
			p.prefer(mts[0], iv)
		}
		return
	}
	clientMeeting := slices.IndexFunc(mts, func(mt item) bool { return mt.m.key == client })
	if clientMeeting >= 0 && !slices.ContainsFunc(turns, func(t item) bool { return t.m.key.ProjectID == "" }) {
		p.prefer(mts[clientMeeting], iv)
		return
	}
	// Partition only when this interval contains a mapped claim for the
	// client rule. Otherwise leave competing turns at their ordinary weights.
	hasClientClaim := func(t item) bool {
		return t.m.key == client || (clientMeeting >= 0 && t.m.key.ProjectID != "")
	}
	if !slices.ContainsFunc(turns, hasClientClaim) {
		if len(mts) == 1 && !slices.ContainsFunc(turns, func(t item) bool { return t.key != mts[0].key }) {
			p.prefer(mts[0], iv)
		}
		return
	}

	// split_even defines shares, not instants. Place them contiguously in
	// canonical turn order inside the overlap. Allocate before subtracting
	// entries so accepting one share cannot redistribute the remaining ones.
	cursor := iv.Start
	for _, t := range turns {
		duration := time.Duration(int64(intervals.Len(iv)) * t.w / fullWeight)
		share := intervals.New(cursor, cursor.Add(duration))
		cursor = share.End
		if intervals.Empty(share) {
			continue
		}
		t.w = fullWeight
		switch {
		case clientMeeting >= 0 && t.m.key.ProjectID != "":
			p.prefer(mts[clientMeeting], share)
		case t.m.key == client:
			p.prefer(t, share)
		case len(mts) == 1 && t.key == mts[0].key:
			p.prefer(mts[0], share)
		default:
			// Ordinary meeting precedence decides this share.
			p.replaced = append(p.replaced, share)
			p.remainingTurns = append(p.remainingTurns, during(t, share))
			for _, mt := range mts {
				p.remainingMeetings = append(p.remainingMeetings, during(mt, share))
			}
		}
	}
	if cursor.Before(iv.End) && len(mts) == 1 {
		p.prefer(mts[0], intervals.New(cursor, iv.End))
	}
}

// A session prompted during the meeting can still contest both sides of a
// settled slice even though its prompt belongs to only the first range.
func (r *run) addRemainingContest(mi *meetingInfo, iv intervals.Interval, turns []item) {
	claims := r.collectClaims(nil, turns, iv)
	prompts := r.promptsDuring(iv)
	for _, session := range mi.original.prompts {
		if slices.ContainsFunc(claims, func(c *overlapClaim) bool { return c.sessions[session] }) {
			prompts = append(prompts, session)
		}
	}
	mi.remaining = append(mi.remaining, meetingContest{iv: iv, prompts: sortedSet(prompts), claims: claims})
}

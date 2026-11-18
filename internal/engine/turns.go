package engine

import (
	"path"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// idlePromptDelay is how long after a turn goes idle Claude Code sends
// Notification(idle_prompt) (messageIdleNotifThresholdMs, C0).
const idlePromptDelay = 60 * time.Second

// heartbeatGrace is added to the last heartbeat when nothing better closes a turn.
const heartbeatGrace = time.Minute

// Turn-end sources, in the order of model.Turn's godoc.
const (
	endStop        = "stop"
	endNextPrompt  = "next_prompt"
	endSessionEnd  = "session_end"
	endIdlePrompt  = "idle_prompt"
	endHeartbeat   = "heartbeat"
	endPromptFloor = "prompt" // every fallback lay before the prompt; clamped
)

// turnInfo is one turn after the single turn-close rule (PLAN.md §6.1 step 1).
type turnInfo struct {
	t   *model.Turn
	ref string // "<session_id>/<prompt_id>" (Evidence.Ref)
	// rawEnd is turn_end before the cap, and endBy says which rule produced it.
	rawEnd time.Time
	endBy  string
	capAt  time.Time // prompt + max_unattended_turn
	capped bool
	// own is the turn's engaged interval: [prompt − lead_in,
	// min(turn_end, cap) + tail_after_stop).
	own intervals.Interval
	// engaged is own, extended by a bridge to the next turn of the session
	// and clipped where the next turn's own interval starts.
	engaged intervals.Interval
	bridged bool
	// segs are the turn's segments and maps their rule mappings.
	segs []activitySegment
	maps []*mapping
}

// idleNote is one Notification(idle_prompt).
type idleNote struct {
	at       time.Time
	promptID string
}

// sessionIndex holds per-session instants used by the close rule and by
// last_prompt attribution.
type sessionIndex struct {
	prompts     []time.Time // UserPromptSubmit instants (interactions and turns)
	sessionEnds []time.Time
	idlePrompts []idleNote // in time order
	// promptAt maps the session's turn prompt ids to their prompt instants.
	promptAt map[string]time.Time
	// human is prompts plus SessionStart(startup|resume): the "latest human
	// interaction" of parallel_attribution = last_prompt.
	human []time.Time
}

func (r *run) indexSessions() {
	r.sessions = map[string]*sessionIndex{}
	get := func(id string) *sessionIndex {
		s := r.sessions[id]
		if s == nil {
			s = &sessionIndex{promptAt: map[string]time.Time{}}
			r.sessions[id] = s
		}
		return s
	}
	for _, x := range r.in.Interactions {
		s := get(x.SessionID)
		switch x.Kind {
		case model.InteractionPrompt:
			s.prompts = append(s.prompts, x.At)
			s.human = append(s.human, x.At)
		case model.InteractionSessionStart:
			if x.Detail == "startup" || x.Detail == "resume" {
				s.human = append(s.human, x.At)
			}
		case model.InteractionSessionEnd:
			s.sessionEnds = append(s.sessionEnds, x.At)
		case model.InteractionIdlePrompt:
			s.idlePrompts = append(s.idlePrompts, idleNote{at: x.At, promptID: x.PromptID})
		}
	}
	for i := range r.in.Turns {
		t := &r.in.Turns[i]
		s := get(t.SessionID)
		s.prompts = append(s.prompts, t.PromptAt)
		s.human = append(s.human, t.PromptAt)
		s.promptAt[t.PromptID] = t.PromptAt
	}
	for _, s := range r.sessions {
		slices.SortStableFunc(s.idlePrompts, func(a, b idleNote) int { return a.at.Compare(b.at) })
		for _, l := range []*[]time.Time{&s.prompts, &s.sessionEnds, &s.human} {
			slices.SortFunc(*l, time.Time.Compare)
			*l = slices.CompactFunc(*l, time.Time.Equal)
		}
	}
}

// firstAfter returns the first instant in sorted ts strictly after t.
func firstAfter(ts []time.Time, t time.Time) (time.Time, bool) {
	i, found := slices.BinarySearchFunc(ts, t, time.Time.Compare)
	if found {
		i++
	}
	if i < len(ts) {
		return ts[i], true
	}
	return time.Time{}, false
}

// lastAtOrBefore returns the last instant in sorted ts at or before t.
func lastAtOrBefore(ts []time.Time, t time.Time) (time.Time, bool) {
	i, found := slices.BinarySearchFunc(ts, t, time.Time.Compare)
	if found {
		return ts[i], true
	}
	if i > 0 {
		return ts[i-1], true
	}
	return time.Time{}, false
}

// idleFor returns the idle_prompt candidate of turn t: the first
// notification whose time − 60 s is after the prompt and that does not carry
// the prompt_id of an earlier turn of the session (a stale notification
// about the previous turn says nothing about this one).
func (s *sessionIndex) idleFor(t *model.Turn) (time.Time, bool) {
	for _, n := range s.idlePrompts {
		idleSince := n.at.Add(-idlePromptDelay)
		if !idleSince.After(t.PromptAt) {
			continue
		}
		if n.promptID != "" && n.promptID != t.PromptID {
			if at, ok := s.promptAt[n.promptID]; ok && at.Before(t.PromptAt) {
				continue
			}
		}
		return idleSince, true
	}
	return time.Time{}, false
}

// closeTurn applies the single turn-close rule (model.Turn, PLAN.md §6.1
// step 1): the matching Stop/StopFailure if there is one; otherwise the
// earliest of the session's next prompt, its next SessionEnd, its next
// idle_prompt − 60 s (see idleFor) and the last heartbeat + 1 min, over the
// candidates that exist after the prompt. The result is never before the
// prompt.
func (r *run) closeTurn(t *model.Turn) (time.Time, string) {
	if t.EndedAt != nil {
		if t.EndedAt.Before(t.PromptAt) {
			return t.PromptAt, endPromptFloor
		}
		return *t.EndedAt, endStop
	}
	s := r.sessions[t.SessionID]
	// The heartbeat candidate always exists (LastHeartbeatAt is the prompt
	// when the turn had no tool events). Ties keep the earlier-listed rule.
	end, by := t.LastHeartbeatAt.Add(heartbeatGrace), endHeartbeat
	consider := func(c time.Time, name string) {
		if !c.After(end) {
			end, by = c, name
		}
	}
	if c, ok := s.idleFor(t); ok {
		consider(c, endIdlePrompt)
	}
	if c, ok := firstAfter(s.sessionEnds, t.PromptAt); ok {
		consider(c, endSessionEnd)
	}
	if c, ok := firstAfter(s.prompts, t.PromptAt); ok {
		consider(c, endNextPrompt)
	}
	if end.Before(t.PromptAt) {
		end, by = t.PromptAt, endPromptFloor
	}
	return end, by
}

// buildTurns runs PLAN.md §6.1 step 1 for every turn and cuts the engaged
// intervals into per-directory pieces.
func (r *run) buildTurns() {
	lead, tail := r.s.LeadIn.Std(), r.s.TailAfterStop.Std()
	maxTurn, idle := r.s.MaxUnattendedTurn.Std(), r.s.IdleThreshold.Std()
	r.turns = make([]turnInfo, len(r.in.Turns))
	bySession := map[string][]int{}
	for i := range r.in.Turns {
		t := &r.in.Turns[i]
		ti := &r.turns[i]
		ti.t = t
		ti.ref = t.SessionID + "/" + t.PromptID
		ti.rawEnd, ti.endBy = r.closeTurn(t)
		ti.capAt = t.PromptAt.Add(maxTurn)
		eff := ti.rawEnd
		if eff.After(ti.capAt) {
			eff, ti.capped = ti.capAt, true
		}
		ti.own = intervals.New(t.PromptAt.Add(-lead), eff.Add(tail))
		ti.engaged = ti.own
		bySession[t.SessionID] = append(bySession[t.SessionID], i)
	}
	for _, idx := range bySession { // turns are already sorted by prompt
		for k := 0; k+1 < len(idx); k++ {
			cur, next := &r.turns[idx[k]], &r.turns[idx[k+1]]
			eff := cur.own.End.Add(-tail)
			if next.t.PromptAt.Sub(eff) <= idle && next.own.Start.After(cur.engaged.End) {
				cur.engaged.End = next.own.Start // bridge the idle gap
				cur.bridged = true
			}
			if cur.engaged.End.After(next.own.Start) {
				cur.engaged.End = next.own.Start // the newer turn owns the overlap
			}
		}
	}
	r.pieces = r.pieces[:0]
	r.hasPieces = make([]bool, len(r.turns))
	for i := range r.turns {
		ti := &r.turns[i]
		ti.segs = r.segments(ti)
		ti.maps = make([]*mapping, len(ti.segs))
		for j := range ti.segs {
			ti.maps[j] = r.mapActivity(ti.t, &ti.segs[j])
		}
		n := len(r.pieces)
		r.cutPieces(i)
		r.hasPieces[i] = len(r.pieces) > n
	}
}

// piece is a stretch of one turn's engaged time in one working directory.
type piece struct {
	iv      intervals.Interval
	turn    int
	session string
	lane    string // repo id, or model.DirKey(cwd) outside git
	seg     *activitySegment
	m       *mapping
}

// activitySegment carries the effective lane and keeps the observed checkout for rules.
type activitySegment struct {
	model.TurnSegment
	checkoutID string
}

// segments splits the engaged time at directory changes and recorded link boundaries.
// Include the lead-in, tail and any bridge even when a transition occurs mid-turn.
func (r *run) segments(ti *turnInfo) []activitySegment {
	original := ti.t.Segments
	if len(original) == 0 {
		original = []model.TurnSegment{{At: ti.t.PromptAt}}
	}
	var out []activitySegment
	for i, sg := range original {
		start, end := sg.At, ti.engaged.End
		if ti.own.End.After(end) {
			end = ti.own.End
		}
		if i == 0 {
			start = ti.own.Start
		}
		if i+1 < len(original) && original[i+1].At.Before(end) {
			end = original[i+1].At
		}
		cuts := []time.Time{start}
		for _, l := range r.links[sg.RepoID] {
			if l.From.After(start) && l.From.Before(end) {
				cuts = append(cuts, l.From)
			}
			if l.Until != nil && l.Until.After(start) && l.Until.Before(end) {
				cuts = append(cuts, *l.Until)
			}
		}
		slices.SortFunc(cuts, time.Time.Compare)
		for _, at := range slices.CompactFunc(cuts, time.Time.Equal) {
			seg := activitySegment{TurnSegment: sg}
			seg.At = at
			if l := r.linkAt(sg.RepoID, at); l != nil {
				seg.checkoutID, seg.RepoID = sg.RepoID, l.MainRepoID
				seg.RepoRoot = l.CheckoutRoot
			}
			out = append(out, seg)
		}
	}
	return out
}

func (r *run) linkAt(id string, at time.Time) *model.WorktreeLink {
	for i := range r.links[id] {
		l := &r.links[id][i]
		if !at.Before(l.From) && (l.Until == nil || at.Before(*l.Until)) {
			return l
		}
	}
	return nil
}

func (r *run) ignoredAt(id string, at time.Time) bool {
	l := r.linkAt(id, at)
	return r.repos[id].Ignored || (l != nil && r.repos[l.MainRepoID].Ignored)
}

func (r *run) ignored(seg *activitySegment) bool {
	return r.repos[seg.RepoID].Ignored || r.repos[seg.checkoutID].Ignored
}

// laneOf is the attribution key of a segment (PLAN.md §6.1 step 1).
func laneOf(seg *activitySegment) string {
	if seg.RepoID != "" {
		return seg.RepoID
	}
	return model.DirKey(seg.Cwd)
}

// checkoutRoot returns the distinct checkout path of linked activity.
func checkoutRoot(seg *activitySegment) string {
	if seg.checkoutID != "" {
		return seg.RepoRoot
	}
	return ""
}

// cutPieces splits turn i's engaged interval at its cwd changes. Pieces in
// ignored repos are dropped.
func (r *run) cutPieces(i int) {
	ti := &r.turns[i]
	segs := ti.segs
	for j := range segs {
		seg := &segs[j]
		s, e := ti.engaged.Start, ti.engaged.End
		if j > 0 && seg.At.After(s) {
			s = seg.At
		}
		if j+1 < len(segs) && segs[j+1].At.Before(e) {
			e = segs[j+1].At
		}
		if !s.Before(e) {
			continue
		}
		if r.ignored(seg) {
			continue
		}
		p := piece{iv: intervals.New(s, e), turn: i, session: ti.t.SessionID, lane: laneOf(seg), seg: seg, m: ti.maps[j]}
		if n := len(r.pieces); n > 0 {
			last := &r.pieces[n-1]
			if last.turn == i && last.lane == p.lane && last.m == p.m && last.seg.Branch == seg.Branch && last.seg.checkoutID == seg.checkoutID && last.iv.End.Equal(s) {
				last.iv.End = e
				continue
			}
		}
		r.pieces = append(r.pieces, p)
	}
}

// laneLabel is the human label of an attribution key.
func (r *run) laneLabel(lane string, seg *activitySegment) string {
	if seg != nil && seg.RepoID != "" {
		if repo, ok := r.repos[seg.RepoID]; ok && repo.Name != "" {
			return repo.Name
		}
		if seg.RepoRoot != "" {
			return path.Base(cleanSlash(seg.RepoRoot))
		}
		return seg.RepoID
	}
	if seg != nil && seg.Cwd != "" {
		return cleanSlash(seg.Cwd)
	}
	return lane
}

// repoName is the short name used in descriptions and evidence labels.
func (r *run) repoName(seg *activitySegment) string {
	if seg.RepoID != "" {
		return r.laneLabel("", seg)
	}
	if seg.Cwd != "" {
		return path.Base(cleanSlash(seg.Cwd))
	}
	return ""
}

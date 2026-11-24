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
	t      *model.Turn
	ref    string // "<session_id>/<prompt_id>" (Evidence.Ref)
	capped bool
	// own includes the lead-in and tail around the effective turn interval.
	own intervals.Interval
	// engaged is own, extended by a bridge to the next turn of the session
	// and clipped where the next turn's own interval starts.
	engaged intervals.Interval
	bridged bool
	// segs are the turn's segments and maps their rule mappings.
	segs []model.TurnSegment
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

// continuouslyActive checks each gap, including the ones at the prompt and
// recorded end. A late heartbeat alone cannot fill an earlier silent stretch.
func continuouslyActive(t *model.Turn, idle time.Duration) bool {
	if !t.Attended || t.EndedAt == nil {
		return false
	}
	prev := t.PromptAt
	for _, at := range t.Heartbeats { // canonical order
		if !at.After(prev) || at.After(*t.EndedAt) {
			continue
		}
		if at.Sub(prev) >= idle {
			return false
		}
		prev = at
	}
	return prev.After(t.PromptAt) && t.EndedAt.Sub(prev) < idle
}

// timeTurns closes and bridges turns before mapping activity to lanes.
func (r *run) timeTurns() {
	lead, tail := r.s.LeadIn.Std(), r.s.TailAfterStop.Std()
	maxTurn, idle := r.s.MaxUnattendedTurn.Std(), r.s.IdleThreshold.Std()
	r.turns = make([]turnInfo, len(r.in.Turns))
	bySession := map[string][]int{}
	for i := range r.in.Turns {
		t := &r.in.Turns[i]
		ti := &r.turns[i]
		ti.t = t
		ti.ref = t.SessionID + "/" + t.PromptID
		eff, _ := r.closeTurn(t)
		if capAt := t.PromptAt.Add(maxTurn); eff.After(capAt) && !continuouslyActive(t, idle) {
			eff, ti.capped = capAt, true
		}
		ti.own = intervals.New(t.PromptAt.Add(-lead), eff.Add(tail))
		ti.engaged = ti.own
		ti.segs = segmentsOf(t)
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
}

// buildTurns maps each segment and cuts the engaged intervals into pieces.
func (r *run) buildTurns() {
	r.timeTurns()
	r.pieces = r.pieces[:0]
	for i := range r.turns {
		ti := &r.turns[i]
		ti.maps = make([]*mapping, len(ti.segs))
		for j := range ti.segs {
			ti.maps[j] = r.mapActivity(ti.t, &ti.segs[j])
		}
		r.cutPieces(i)
	}
}

// piece is a stretch of one turn's engaged time in one working directory.
type piece struct {
	iv      intervals.Interval
	turn    int
	session string
	lane    string // repo id, or model.DirKey(cwd) outside git
	seg     *model.TurnSegment
	m       *mapping
}

// segmentRuns returns the turn's segments (a synthetic one when it has none).
func segmentsOf(t *model.Turn) []model.TurnSegment {
	if len(t.Segments) > 0 {
		return t.Segments
	}
	return []model.TurnSegment{{At: t.PromptAt}}
}

// laneOf is the attribution key of a segment (PLAN.md §6.1 step 1).
func laneOf(seg *model.TurnSegment) string {
	if seg.RepoID != "" {
		return seg.RepoID
	}
	return model.DirKey(seg.Cwd)
}

// segmentInterval cuts a turn interval at its recorded directory changes.
func (ti *turnInfo) segmentInterval(j int, iv intervals.Interval) intervals.Interval {
	if j > 0 && ti.segs[j].At.After(iv.Start) {
		iv.Start = ti.segs[j].At
	}
	if j+1 < len(ti.segs) && ti.segs[j+1].At.Before(iv.End) {
		iv.End = ti.segs[j+1].At
	}
	return iv
}

// cutPieces splits turn i's engaged interval at its cwd changes. Pieces in
// ignored repos are dropped.
func (r *run) cutPieces(i int) {
	ti := &r.turns[i]
	segs := ti.segs
	for j := range segs {
		seg := &segs[j]
		iv := ti.segmentInterval(j, ti.engaged)
		if intervals.Empty(iv) || r.repos[seg.RepoID].Ignored {
			continue
		}
		m := ti.maps[j]
		p := piece{iv: iv, turn: i, session: ti.t.SessionID, lane: m.lane, seg: seg, m: m}
		if n := len(r.pieces); n > 0 {
			last := &r.pieces[n-1]
			if last.turn == i && last.lane == p.lane && last.m == p.m && last.seg.Branch == seg.Branch && last.iv.End.Equal(iv.Start) {
				last.iv.End = iv.End
				continue
			}
		}
		r.pieces = append(r.pieces, p)
	}
}

// laneLabel is the human label of an attribution key.
func (r *run) laneLabel(lane string, seg *model.TurnSegment) string {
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
func (r *run) repoName(seg *model.TurnSegment) string {
	if seg.RepoID != "" {
		return r.laneLabel("", seg)
	}
	if seg.Cwd != "" {
		return path.Base(cleanSlash(seg.Cwd))
	}
	return ""
}

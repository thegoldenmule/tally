package engine

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// conflictDraft is a conflict before ids, proposal links and ignoring.
type conflictDraft struct {
	c model.Conflict
	// refs feed ConflictID in addition to entry ids, session ids,
	// occurrence keys and candidate keys.
	refs []string
	// own is the proposal this conflict is about (needs_project), if any.
	own string
	// ignoreAs also matches a persisted Ignore under the other (whole
	// meeting or narrowed range) identity of this card.
	ignoreAs string
}

func (r *run) addConflict(d conflictDraft) {
	c := &d.c
	c.Start, c.End = c.Start.UTC(), c.End.UTC()
	c.EntryIDs = sortedSet(c.EntryIDs)
	c.SessionIDs = sortedSet(c.SessionIDs)
	c.OccurrenceKeys = sortedSet(c.OccurrenceKeys)
	if c.ID == "" {
		c.ID = d.id()
	}
	// Persisted ignores include every distinct project key, even when its
	// coverage rounds to zero. Only positive-weight candidates are actionable.
	c.Candidates = slices.DeleteFunc(c.Candidates, func(p model.ConflictCandidate) bool { return p.Seconds == 0 })
	if c.Candidates == nil {
		c.Candidates = []model.ConflictCandidate{}
	}
	r.drafts = append(r.drafts, d)
}

func (d conflictDraft) id() string {
	c := &d.c
	refs := slices.Concat(d.refs, c.EntryIDs, c.SessionIDs, c.OccurrenceKeys)
	for _, cand := range c.Candidates {
		refs = append(refs, "key:"+keyString(cand.Key))
	}
	return ConflictID(c.Kind, c.Start, c.End, refs)
}

// candidateID identifies a claim by its provenance. Coverage and display
// labels can change without changing which party the user is choosing.
func candidateID(kind model.ConflictKind, key model.ProjectKey, provenance ...string) string {
	parts := []string{"tally/conflict-candidate/v1", string(kind), key.ProjectID, key.TaskID, boolStr(key.Billable)}
	return "cc-" + hashParts(append(parts, provenance...)...)
}

// candidateAcc accumulates one key's claim inside a conflict range.
type candidateAcc struct {
	key      int
	turn     int64 // units from turns
	meet     int64 // units from meetings
	refs     map[string]bool
	ruleUnit map[string]int64
	labels   map[string]int64
	sessions map[string]bool
	occs     map[string]bool
}

func newAcc(key int) *candidateAcc {
	return &candidateAcc{key: key, refs: map[string]bool{}, ruleUnit: map[string]int64{}, labels: map[string]int64{},
		sessions: map[string]bool{}, occs: map[string]bool{}}
}

func (a *candidateAcc) add(r *run, it *item, units int64) {
	if it.kind == model.EvidenceMeeting {
		a.meet += units
		a.occs[it.ref] = true
	} else {
		a.turn += units
		a.sessions[r.pieces[r.att[it.att].piece].session] = true
	}
	a.refs[it.ref] = true
	a.ruleUnit[it.m.ruleID] += units
	a.labels[r.itemLabel(it)] += units
}

func (a *candidateAcc) candidate(r *run) model.ConflictCandidate {
	src := model.EvidenceTurn
	if a.meet > a.turn {
		src = model.EvidenceMeeting
	}
	// A fragmented candidate is a whole key. Its dominant rule and source
	// can change as the same evidence gets different weights.
	key := r.keys[a.key]
	provenance := make([]string, 0, len(a.ruleUnit)+len(a.occs))
	for rule := range a.ruleUnit {
		provenance = append(provenance, "rule:"+rule)
	}
	slices.Sort(provenance)
	for _, ref := range sortedKeys(a.occs) {
		provenance = append(provenance, "meeting:"+ref)
	}
	return model.ConflictCandidate{
		CandidateID: candidateID(model.ConflictFragmented, key, provenance...),
		Key:         key,
		RuleID:      topString(a.ruleUnit),
		Source:      src,
		Refs:        sortedKeys(a.refs),
		Seconds:     secondsOf(a.turn + a.meet),
		Label:       topString(a.labels),
	}
}

// topString returns the key with the largest value (ties: smallest key).
func topString(m map[string]int64) string {
	best, bestV, first := "", int64(0), true
	for k, v := range m {
		if first || v > bestV || (v == bestV && k < best) {
			best, bestV, first = k, v, false
		}
	}
	return best
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func sortCandidates(cs []model.ConflictCandidate) {
	slices.SortFunc(cs, func(a, b model.ConflictCandidate) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.Source, b.Source), cmp.Compare(keyString(a.Key), keyString(b.Key)), cmp.Compare(a.RuleID, b.RuleID))
	})
}

// tieCandidates turns a rule tie into candidates, one per tied rule.
func (r *run) tieCandidates(kind model.ConflictKind, tie []*model.Rule, refs []string, seconds int64, src model.EvidenceKind, label string) []model.ConflictCandidate {
	// One rule can appear in multiple tie groups within a proposal.
	group := make([]string, 0, len(tie)+1)
	for _, rule := range tie {
		group = append(group, rule.ID)
	}
	slices.Sort(group)
	if src == model.EvidenceMeeting {
		group = append(group, refs...)
	}
	refs = sortedSet(refs)
	out := make([]model.ConflictCandidate, 0, len(tie))
	for _, rule := range tie {
		key := r.ruleKey(rule)
		id := candidateID(kind, key, append([]string{string(src), rule.ID}, group...)...)
		out = append(out, model.ConflictCandidate{CandidateID: id, Key: key, RuleID: rule.ID, Source: src, Refs: refs, Seconds: seconds, Label: label})
	}
	slices.SortFunc(out, func(a, b model.ConflictCandidate) int { return cmp.Compare(a.RuleID, b.RuleID) })
	return out
}

func tieDetail(tie []*model.Rule) string {
	ids := make([]string, len(tie))
	for i, t := range tie {
		ids[i] = t.ID
	}
	slices.Sort(ids)
	return fmt.Sprintf("rule_tie: rules %s have the same priority %d and all match (configuration error); fix their priorities", strings.Join(ids, ", "), tie[0].Priority)
}

// buildConflicts raises every conflict of PLAN.md §6.1 step 10, drops the
// ignored ones and links the rest to proposals.
func (r *run) buildConflicts() {
	r.drafts = r.drafts[:0]
	r.multitasking()
	r.overlaps()
	r.fragmented()
	r.unattended()
	r.needsProject()
	r.meetingUnmapped()

	ignored := map[string]bool{}
	for _, id := range r.in.IgnoredConflictIDs {
		ignored[id] = true
	}
	r.conflicts = r.conflicts[:0]
	r.propConflicts = map[string][]string{}
	seen := map[string]bool{}
	for _, d := range r.drafts {
		c := d.c
		if ignored[c.ID] || (d.ignoreAs != "" && ignored[d.ignoreAs]) || seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		c.ProposalIDs = []string{}
		if d.own != "" {
			c.ProposalIDs = append(c.ProposalIDs, d.own)
		} else {
			for _, p := range r.props {
				if intervals.Overlaps(p.iv, intervals.New(c.Start, c.End)) {
					c.ProposalIDs = append(c.ProposalIDs, p.id)
				}
			}
		}
		slices.Sort(c.ProposalIDs)
		for _, pid := range c.ProposalIDs {
			r.propConflicts[pid] = append(r.propConflicts[pid], c.ID)
		}
		r.conflicts = append(r.conflicts, c)
	}
	slices.SortFunc(r.conflicts, func(a, b model.Conflict) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID))
	})
	for pid := range r.propConflicts {
		slices.Sort(r.propConflicts[pid])
	}
}

// multitasking: prompting during a counted meeting (every precedence), or,
// with meeting_precedence = conflict, a meeting whose cells were left
// without a proposal because agent attention overlaps it. The detail
// names the agents of the sessions involved (Claude, Codex).
func (r *run) multitasking() {
	agents := r.sessionAgents()
	for j := range r.meetings {
		mi := &r.meetings[j]
		if !mi.counted || intervals.Empty(mi.inDay) || (mi.remaining != nil && len(mi.remaining) == 0) {
			continue
		}
		original := r.meetingConflict(mi, mi.original, agents)
		if original == nil {
			continue
		}
		if mi.remaining == nil {
			r.addConflict(*original)
			continue
		}
		// A persisted Ignore for the original contest covers all its fragments.
		// Keep that ID on the first card. Later cards need distinct IDs so
		// Give/Split can address each disjoint range independently.
		originalID := original.id()
		first := true
		for _, contest := range mi.remaining {
			d := r.meetingConflict(mi, contest, agents)
			if d == nil {
				continue
			}
			d.ignoreAs = originalID
			if first {
				d.ignoreAs = d.id() // honor a previously ignored range-specific ID
				d.c.ID = originalID
				first = false
			}
			r.addConflict(*d)
		}
	}
}

func (r *run) meetingConflict(mi *meetingInfo, contest meetingContest, agents sessionAgentMap) *conflictDraft {
	free := intervals.Subtract([]intervals.Interval{contest.iv}, r.blocked)
	if len(free) == 0 {
		return nil
	}
	contested := false
	if len(r.contested) > 0 {
		for _, c := range r.cells {
			if c.contested && intervals.Overlaps(c.iv, contest.iv) {
				contested = true
				break
			}
		}
	}
	if len(contest.prompts) == 0 && !contested {
		return nil
	}
	cands := []model.ConflictCandidate{{
		CandidateID: candidateID(model.ConflictMultitasking, mi.m.key, string(model.EvidenceMeeting), mi.m.ruleID, mi.occ.OccurrenceKey),
		Key:         mi.m.key, RuleID: mi.m.ruleID, Source: model.EvidenceMeeting, Refs: []string{mi.occ.OccurrenceKey},
		Seconds: int64(intervals.Total(free) / time.Second), Label: mi.occ.Title,
	}}
	sessions := slices.Clone(contest.prompts)
	for _, cl := range contest.claims {
		refs := sortedKeys(cl.refs)
		sessions = append(sessions, sortedKeys(cl.sessions)...)
		key := r.keys[cl.key]
		id := candidateID(model.ConflictMultitasking, key, string(model.EvidenceTurn), cl.m.ruleID, cl.m.root, cl.m.branch)
		cands = append(cands, model.ConflictCandidate{CandidateID: id, Key: key, RuleID: cl.m.ruleID, Source: model.EvidenceTurn,
			Refs: refs, Seconds: secondsOf(cl.units), Label: cl.label})
	}
	sortCandidates(cands[1:])
	detail := "Prompted " + agents.names(contest.prompts) + " during a meeting"
	if len(contest.prompts) == 0 {
		detail = agents.names(sessions) + " activity overlaps a meeting (meeting_precedence = conflict); the overlapping cells have no proposal"
	}
	return &conflictDraft{c: model.Conflict{
		Kind: model.ConflictMultitasking, Start: contest.iv.Start, End: contest.iv.End,
		SessionIDs: sessions, OccurrenceKeys: []string{mi.occ.OccurrenceKey}, Candidates: cands, Detail: detail,
	}}
}

// sessionAgentMap maps session ids to their coding agent.
type sessionAgentMap map[string]model.Agent

// sessionAgents returns the agent of every session in the inputs.
func (r *run) sessionAgents() sessionAgentMap {
	m := sessionAgentMap{}
	for _, t := range r.in.Turns {
		m[t.SessionID] = t.Agent.OrClaude()
	}
	for _, x := range r.in.Interactions {
		if _, ok := m[x.SessionID]; !ok {
			m[x.SessionID] = x.Agent.OrClaude()
		}
	}
	return m
}

// agentOrder is the order agents are named in conflict text.
var agentOrder = []model.Agent{model.AgentClaude, model.AgentCodex}

// agentName is an agent's display name.
func agentName(a model.Agent) string {
	switch a.OrClaude() {
	case model.AgentCodex:
		return "Codex"
	case model.AgentClaude:
		return "Claude"
	}
	return string(a)
}

// names names the agents of sessions for conflict text: "Claude",
// "Codex" or "Claude and Codex". A session the inputs do not know, or no
// session at all, counts as Claude.
func (m sessionAgentMap) names(sessions []string) string {
	seen := map[model.Agent]bool{}
	for _, s := range sessions {
		seen[m[s].OrClaude()] = true
	}
	if len(seen) == 0 {
		seen[model.AgentClaude] = true
	}
	var out []string
	for _, a := range agentOrder {
		if seen[a] {
			out = append(out, agentName(a))
			delete(seen, a)
		}
	}
	rest := make([]string, 0, len(seen))
	for a := range seen {
		rest = append(rest, agentName(a))
	}
	slices.Sort(rest)
	return strings.Join(append(out, rest...), " and ")
}

// overlaps: user entries overlapping each other.
func (r *run) overlaps() {
	es := r.dayEntries
	for i := range es {
		for j := i + 1; j < len(es) && es[j].Start.Before(es[i].End); j++ {
			ov := intervals.Clip(intervals.Clip(intervals.New(es[i].Start, es[i].End), intervals.New(es[j].Start, es[j].End)), r.bounds)
			if intervals.Empty(ov) {
				continue
			}
			r.addConflict(conflictDraft{c: model.Conflict{
				Kind: model.ConflictOverlap, Start: ov.Start, End: ov.End,
				EntryIDs: []string{es[i].ID, es[j].ID}, Detail: "Two timesheet entries overlap",
			}})
		}
	}
}

// fragmented: three or more keys competing inside one cell. Touching
// fragmented cells form one conflict. Cells whose proposal was dismissed
// are skipped: the user already said no to that time.
func (r *run) fragmented() {
	var run []int
	flush := func() {
		if len(run) == 0 {
			return
		}
		accs := map[int]*candidateAcc{}
		for _, ci := range run {
			for _, s := range r.cells[ci].subs {
				for _, ct := range s.contrib {
					it := &r.items[ct.item]
					if accs[it.key] == nil {
						accs[it.key] = newAcc(it.key)
					}
					accs[it.key].add(r, it, ct.units)
				}
			}
		}
		var cands []model.ConflictCandidate
		var sessions, occs []string
		for _, a := range accs {
			cands = append(cands, a.candidate(r))
			sessions = append(sessions, sortedKeys(a.sessions)...)
			occs = append(occs, sortedKeys(a.occs)...)
		}
		sortCandidates(cands)
		first, last := r.cells[run[0]], r.cells[run[len(run)-1]]
		r.addConflict(conflictDraft{c: model.Conflict{
			Kind: model.ConflictFragmented, Start: first.iv.Start, End: last.iv.End,
			SessionIDs: sessions, OccurrenceKeys: occs, Candidates: cands,
			Detail: fmt.Sprintf("%d keys compete inside one %d-minute cell", maxCompeting(r, run), r.grid),
		}})
		run = run[:0]
	}
	for ci := range r.cells {
		c := &r.cells[ci]
		if !c.frag || r.cellDismissed(c) {
			flush()
			continue
		}
		if len(run) > 0 && !r.cells[run[len(run)-1]].iv.End.Equal(c.iv.Start) {
			flush()
		}
		run = append(run, ci)
	}
	flush()
}

func maxCompeting(r *run, cells []int) int {
	best := 0
	for _, ci := range cells {
		n := 0
		for _, k := range r.cells[ci].keys {
			if k.units > 0 {
				n++
			}
		}
		best = max(best, n)
	}
	return best
}

func (r *run) cellDismissed(c *cellInfo) bool {
	if c.winner < 0 {
		return false
	}
	for _, d := range r.dismissedRanges {
		if intervals.Overlaps(d, c.iv) {
			return true
		}
	}
	return false
}

// fullyPinned reports whether iv is empty or entirely covered by entries
// and gap marks: the user already decided that time, so there is nothing to
// resolve.
func (r *run) fullyPinned(iv intervals.Interval) bool {
	return len(intervals.SubtractInto(nil, iv, r.blocked)) == 0
}

// unattended: a turn capped by max_unattended_turn. The range is the
// turn's engaged interval inside the day.
func (r *run) unattended() {
	for i := range r.turns {
		ti := &r.turns[i]
		if !ti.capped || !r.hasPieces[i] {
			continue
		}
		iv := intervals.Clip(ti.own, r.bounds)
		if r.fullyPinned(iv) {
			continue // entries and gap marks already cover the whole turn
		}
		r.addConflict(conflictDraft{c: model.Conflict{
			Kind: model.ConflictUnattendedCap, Start: iv.Start, End: iv.End, SessionIDs: []string{ti.t.SessionID},
			Detail: fmt.Sprintf("Turn %s ran %s (closed by %s); capped at max_unattended_turn %s",
				ti.t.PromptID, ti.rawEnd.Sub(ti.t.PromptAt).Round(time.Second), endByText(ti), r.s.MaxUnattendedTurn),
		}, refs: []string{"turn:" + ti.ref}})
	}
}

// endByText names the turn-close rule that ended a turn.
func endByText(ti *turnInfo) string {
	switch ti.endBy {
	case endStop:
		switch {
		case ti.t.EndKind == model.TurnEndStopFailure:
			return "its StopFailure"
		case ti.t.EndKind == model.TurnEndInterrupted:
			return "its interruption"
		case ti.t.Agent.OrClaude() == model.AgentCodex:
			return "its completion"
		}
		return "its Stop"
	case endNextPrompt:
		return "the next prompt, no Stop"
	case endSessionEnd:
		return "SessionEnd, no Stop"
	case endIdlePrompt:
		return "idle_prompt − 60 s, no Stop"
	case endHeartbeat:
		return "the last heartbeat + 1 min, no Stop"
	}
	return "its prompt"
}

// needsProject: a proposal with Claude evidence and no project. When the
// cause is a rule tie, the candidates are the tied rules.
func (r *run) needsProject() {
	for _, p := range r.props {
		if r.keys[p.key].ProjectID != "" {
			continue
		}
		var sessions []string
		var turnUnits int64
		ties := map[string][]*model.Rule{}
		tieRefs := map[string][]string{}
		tieUnits := map[string]int64{}
		tieLabel := map[string]string{}
		idxs := make([]int, 0, len(p.units))
		for idx := range p.units {
			idxs = append(idxs, idx)
		}
		slices.Sort(idxs) // the first label must not depend on map order
		for _, idx := range idxs {
			u := p.units[idx]
			it := &r.items[idx]
			if it.kind != model.EvidenceTurn {
				continue
			}
			turnUnits += u
			sessions = append(sessions, r.pieces[r.att[it.att].piece].session)
			if len(it.m.tie) > 0 {
				k := tieDetail(it.m.tie)
				ties[k] = it.m.tie
				tieRefs[k] = append(tieRefs[k], it.ref)
				tieUnits[k] += u
				if tieLabel[k] == "" {
					tieLabel[k] = r.itemLabel(it)
				}
			}
		}
		if turnUnits == 0 {
			continue
		}
		d := conflictDraft{own: p.id, c: model.Conflict{
			Kind: model.ConflictNeedsProject, Start: p.iv.Start, End: p.iv.End, SessionIDs: sessions,
			Detail: "No rule maps this activity to a project",
		}}
		if len(ties) > 0 {
			details := make([]string, 0, len(ties))
			for k := range ties {
				details = append(details, k)
			}
			slices.Sort(details)
			for _, k := range details {
				d.c.Candidates = append(d.c.Candidates, r.tieCandidates(d.c.Kind, ties[k], tieRefs[k], secondsOf(tieUnits[k]), model.EvidenceTurn, tieLabel[k])...)
			}
			d.c.Detail = strings.Join(details, "; ")
		}
		r.addConflict(d)
	}
}

// meetingUnmapped: a counted meeting that no rule maps to a project.
func (r *run) meetingUnmapped() {
	for j := range r.meetings {
		mi := &r.meetings[j]
		if !mi.counted || mi.m.key.ProjectID != "" || r.fullyPinned(mi.inDay) {
			continue
		}
		d := conflictDraft{c: model.Conflict{
			Kind: model.ConflictMeetingUnmapped, Start: mi.inDay.Start, End: mi.inDay.End,
			OccurrenceKeys: []string{mi.occ.OccurrenceKey}, Detail: "No rule maps this meeting to a project",
		}}
		if len(mi.m.tie) > 0 {
			d.c.Candidates = r.tieCandidates(d.c.Kind, mi.m.tie, []string{mi.occ.OccurrenceKey},
				int64(intervals.Len(mi.inDay)/time.Second), model.EvidenceMeeting, mi.occ.Title)
			d.c.Detail = tieDetail(mi.m.tie)
		}
		r.addConflict(d)
	}
}

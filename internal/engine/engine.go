// Package engine is tally's inference engine (PLAN.md §6): a pure,
// deterministic function from one local day's inputs to a [model.DayModel].
//
//	Propose(day, tz, inputs, settings) DayModel
//
// It does no I/O and reads no clock. The same inputs give byte-identical
// DayModel JSON whatever the order (or time.Location) of the input slices,
// because Propose first copies the inputs into a canonical order and UTC.
//
// The algorithm is PLAN.md §6.1, engine_version 2:
//
//  1. Turns become engaged intervals per session with the single turn-close
//     rule (see [model.Turn]), the max_unattended_turn cap, lead_in and
//     tail_after_stop, idle_threshold bridging, and a split at every cwd
//     change into pieces keyed by repo id or "dir:<path>".
//  2. A sweep resolves overlap across sessions with parallel_attribution
//     (last_prompt, split_even or longest).
//  3. system.suspended intervals are subtracted.
//  4. Client precedence resolves eligible meeting overlaps, then meeting_precedence applies.
//  5. Rules map every piece and meeting to a (project, task, billable) key.
//  6. Entries and gap marks are subtracted: user edits always win.
//  7. Every grid cell of the local day goes to the key with the most
//     coverage if it reaches min_cell_fill (partial cells next to entries and
//     gap marks keep their edge on the entry edge).
//  8. Adjacent cells with the same key merge into proposals with
//     deterministic ids ([ProposalID]), evidence, confidence and a
//     template description; dismissed proposals are left out.
//  9. Cells inside work_hours with no proposal, entry or gap mark are gaps.
//  10. Conflicts are raised (ids from [ConflictID]); ignored ones are left out.
//
// Interpretations the plan leaves open are documented where they are made:
// see qualifies (which meetings count), run.evaluate (rule ties) and
// confidenceOf (what "one source" means).
package engine

import (
	"cmp"
	"reflect"
	"regexp"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// Version is the engine_version of the algorithm (PLAN.md §6.1). Bump it
// whenever the output for the same inputs changes.
const Version = 2

// Ordinary days retain the original algorithm and review hashes.
const ordinaryVersion = 1

// defaultTicketRegex is used when settings.ticket_regex does not compile.
const defaultTicketRegex = `[A-Z][A-Z0-9]+-\d+`

// run holds the state of one Propose call.
type run struct {
	day    model.LocalDate
	loc    *time.Location
	bounds intervals.Interval
	s      model.Settings
	in     model.Inputs
	grid   int

	rules    []compiledRule
	mapCache map[string]*mapping
	repos    map[string]model.Repo
	projects map[string]model.Project
	tasks    map[string]model.Task
	ticket   *regexp.Regexp

	keys   []model.ProjectKey
	keyIdx map[model.ProjectKey]int

	sessions  map[string]*sessionIndex
	turns     []turnInfo
	pieces    []piece
	hasPieces []bool
	att       []attSeg
	meetings  []meetingInfo
	claims    [][]*overlapClaim
	items     []item
	blocked   []intervals.Interval // entries ∪ gap marks, inside the day
	contested []intervals.Interval // meeting_precedence = conflict overlap
	cells     []cellInfo

	precedenceEdges map[time.Time]time.Time // exact settlement edge → boundary for whole-second totals

	props           []*prop
	dismissedRanges []intervals.Interval
	drafts          []conflictDraft
	conflicts       []model.Conflict
	propConflicts   map[string][]string

	dayEntries  []model.Entry
	dayGapMarks []model.GapMark
}

// Propose computes the DayModel of local day `day` in time zone tz
// (PLAN.md §6). tz nil means UTC. It is pure: no I/O, no clock reads, and
// the inputs are not modified. ReadyForReview is left false; the API
// handler sets it because it needs the clock.
//
// tz must be a named IANA zone: resolve settings.timezone with
// [ResolveZone], never pass time.Local. A zone named "Local" still computes,
// but DayModel.Timezone and InputsHash then say "Local" and depend on the
// machine; Propose substitutes nothing.
//
// The caller passes every input item that overlaps the day plus
// idle_threshold on either side (see [model.Inputs]); items outside the
// day only influence it through turn closing and bridging.
func Propose(day model.LocalDate, tz *time.Location, in model.Inputs, s model.Settings) model.DayModel {
	if tz == nil {
		tz = time.UTC
	}
	in = canonical(in)
	r := prepareItems(day, tz, in, s)
	proposals, changed := r.review()
	dm := r.model(proposals)
	if changed {
		dm.EngineVersion = Version
		dm.Settings.Conflicts = s.Conflicts
	}
	dm.InputsHash = inputsHash(day, tz.String(), in, s, changed)
	return dm
}

// Compare the visible review after dismissals and ignores. On ordinary days
// there is only one scoring pass.
func (r *run) review() ([]model.Proposal, bool) {
	if len(r.precedenceEdges) == 0 {
		return r.score(r), false
	}
	s := r.s
	s.Conflicts.PreferClient = false
	ordinary := prepareItems(r.day, r.loc, r.in, s)
	base := ordinary.score(ordinary)
	proposals := r.score(ordinary)
	return proposals, !reflect.DeepEqual(proposals, base) || !reflect.DeepEqual(r.conflicts, ordinary.conflicts)
}

func (r *run) score(ordinary *run) []model.Proposal {
	r.buildCells()
	r.buildProposals()
	r.buildConflicts(ordinary)
	proposals := make([]model.Proposal, 0, len(r.props))
	for _, p := range r.props {
		proposals = append(proposals, r.proposal(p))
	}
	return proposals
}

// prepareItems maps and attributes canonical inputs through meeting precedence.
func prepareItems(day model.LocalDate, tz *time.Location, in model.Inputs, s model.Settings) *run {
	r := &run{
		day:      day,
		loc:      tz,
		bounds:   intervals.DayBounds(day, tz),
		s:        s,
		in:       in,
		grid:     s.GridMinutes,
		mapCache: map[string]*mapping{},
		repos:    map[string]model.Repo{},
		projects: map[string]model.Project{},
		tasks:    map[string]model.Task{},
		keyIdx:   map[model.ProjectKey]int{},
	}
	if r.grid <= 0 || r.grid > 24*60 {
		r.grid = 15
	}
	var err error
	if r.ticket, err = regexp.Compile(s.TicketRegex); err != nil || s.TicketRegex == "" {
		r.ticket = regexp.MustCompile(defaultTicketRegex)
	}
	for _, repo := range r.in.Repos {
		r.repos[repo.ID] = repo
	}
	for _, p := range r.in.Catalog.Projects {
		r.projects[p.ID] = p
	}
	for _, t := range r.in.Catalog.Tasks {
		r.tasks[t.ID] = t
	}
	r.rules = compileRules(r.in.Rules)
	for _, e := range r.in.Entries {
		if intervals.Overlaps(intervals.New(e.Start, e.End), r.bounds) {
			r.dayEntries = append(r.dayEntries, e)
		}
	}
	for _, g := range r.in.GapMarks {
		if intervals.Overlaps(intervals.New(g.Start, g.End), r.bounds) {
			r.dayGapMarks = append(r.dayGapMarks, g)
		}
	}

	r.indexSessions()
	r.buildTurns()     // step 1 (and step 5 for activity)
	r.buildAttention() // steps 2–3
	r.buildMeetings()  // step 4 qualification (and step 5 for meetings)
	r.buildItems()     // steps 4 and 6
	return r
}

// model assembles the DayModel.
func (r *run) model(proposals []model.Proposal) model.DayModel {
	dm := model.DayModel{
		Date:                 r.day,
		Timezone:             r.loc.String(),
		Start:                r.bounds.Start,
		End:                  r.bounds.End,
		EngineVersion:        ordinaryVersion,
		Status:               r.in.Status,
		ApprovedAt:           r.in.ApprovedAt,
		EntriesHash:          r.in.EntriesHash,
		WorkHours:            r.workHours(),
		Lanes:                r.lanes(),
		Proposals:            proposals,
		Entries:              nonNil(r.dayEntries),
		GapMarks:             nonNil(r.dayGapMarks),
		Conflicts:            nonNil(r.conflicts),
		DismissedProposalIDs: r.in.DismissedProposalIDs,
		IgnoredConflictIDs:   r.in.IgnoredConflictIDs,
		Settings:             model.DaySettings{Settings: r.s},
	}
	dm.Gaps = r.gaps(dm.WorkHours)
	dm.Totals = r.totals(dm)
	return dm
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// workHours maps today's work_hours ranges to UTC intervals.
func (r *run) workHours() []model.Interval {
	out := []model.Interval{}
	for _, cr := range r.s.WorkHours.For(r.day.Weekday()) {
		a, errA := cr.Start.Minutes()
		b, errB := cr.End.Minutes()
		if errA != nil || errB != nil {
			continue
		}
		iv := intervals.New(intervals.WallTime(r.day, r.loc, a), intervals.WallTime(r.day, r.loc, b))
		if !intervals.Empty(iv) {
			out = append(out, iv)
		}
	}
	return intervals.Union(out)
}

// gaps are work-hour regions with no proposal, entry or gap mark (step 9).
func (r *run) gaps(work []model.Interval) []model.Gap {
	var covered []intervals.Interval
	for _, p := range r.props {
		covered = append(covered, p.iv)
	}
	covered = append(covered, r.blocked...)
	out := []model.Gap{}
	for _, g := range intervals.Subtract(intervals.Intersect(work, []intervals.Interval{r.bounds}), covered) {
		out = append(out, model.Gap{Start: g.Start, End: g.End, Seconds: int64(intervals.Len(g) / time.Second)})
	}
	return out
}

// totals sums the day (entries clipped to the day; overlapping entries count
// once each, as on a timesheet).
func (r *run) totals(dm model.DayModel) model.Totals {
	t := model.Totals{ByProject: []model.ProjectTotal{}}
	by := map[string]*model.ProjectTotal{}
	get := func(id string) *model.ProjectTotal {
		if by[id] == nil {
			by[id] = &model.ProjectTotal{ProjectID: id}
		}
		return by[id]
	}
	for _, e := range dm.Entries {
		sec := int64(intervals.Len(intervals.Clip(intervals.New(e.Start, e.End), r.bounds)) / time.Second)
		t.EntrySeconds += sec
		pt := get(e.ProjectID)
		pt.EntrySeconds += sec
		if e.Billable {
			pt.BillableSeconds += sec
		}
	}
	accountingEdge := func(t time.Time) time.Time {
		if edge, ok := r.precedenceEdges[t]; ok {
			return edge
		}
		return t
	}
	for _, p := range dm.Proposals {
		sec := int64(accountingEdge(p.End).Sub(accountingEdge(p.Start)) / time.Second)
		t.ProposedSeconds += sec
		get(p.Key.ProjectID).ProposedSeconds += sec
	}
	for _, g := range dm.Gaps {
		t.GapSeconds += g.Seconds
	}
	var marks []intervals.Interval
	for _, g := range dm.GapMarks {
		marks = append(marks, intervals.Clip(intervals.New(g.Start, g.End), r.bounds))
	}
	t.MarkedSeconds = int64(intervals.Total(marks) / time.Second)
	ids := make([]string, 0, len(by))
	for id := range by {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		t.ByProject = append(t.ByProject, *by[id])
	}
	return t
}

// lanes builds the evidence lanes (PLAN.md §8.2).
func (r *run) lanes() model.Lanes {
	l := model.Lanes{Calendar: []model.MeetingBlock{}, Agents: []model.ActivityLane{}, Commits: []model.CommitMarker{}}
	for _, mi := range r.meetings {
		o := mi.occ
		if !intervals.Overlaps(intervals.New(o.Start, o.End), r.bounds) {
			continue
		}
		l.Calendar = append(l.Calendar, model.MeetingBlock{
			OccurrenceKey: o.OccurrenceKey, SourceID: o.SourceID, Title: o.Title, Start: o.Start, End: o.End,
			AllDay: o.AllDay, Status: o.Status, MyRSVP: o.MyRSVP, Transparency: o.Transparency,
			Counted: mi.counted, Key: mi.m.key, RuleID: mi.m.ruleID, MeetingURL: o.MeetingURL,
		})
	}

	lanes := map[string]*model.ActivityLane{}
	sizes := map[string]int{} // block capacity per lane: attention segments + turn segments
	for _, a := range r.att {
		sizes[r.pieces[a.piece].lane]++
	}
	for i := range r.turns {
		for j := range r.turns[i].segs {
			sizes[laneOf(&r.turns[i].segs[j])]++
		}
	}
	lane := func(p *piece) *model.ActivityLane {
		if lanes[p.lane] == nil {
			lanes[p.lane] = &model.ActivityLane{Key: p.lane, Label: r.laneLabel(p.lane, p.seg), RepoRoot: p.seg.RepoRoot,
				Blocks: make([]model.ActivityBlock, 0, sizes[p.lane])}
		}
		return lanes[p.lane]
	}
	// Turn blocks: each turn's own engaged interval, cut at its cwd changes.
	for i := range r.turns {
		ti := &r.turns[i]
		segs := ti.segs
		for j := range segs {
			seg := &segs[j]
			if seg.RepoID != "" && r.repos[seg.RepoID].Ignored {
				continue
			}
			s, e := ti.own.Start, ti.own.End
			if j > 0 && seg.At.After(s) {
				s = seg.At
			}
			if j+1 < len(segs) && segs[j+1].At.Before(e) {
				e = segs[j+1].At
			}
			iv := intervals.Clip(intervals.New(s, e), r.bounds)
			if intervals.Empty(iv) {
				continue
			}
			m := ti.maps[j]
			ln := lane(&piece{lane: laneOf(seg), seg: seg})
			if n := len(ln.Blocks); n > 0 {
				b := &ln.Blocks[n-1]
				if b.Kind == model.ActivityTurn && b.PromptID == ti.t.PromptID && b.SessionID == ti.t.SessionID &&
					b.End.Equal(iv.Start) && b.Branch == seg.Branch && b.Key == m.key && b.RuleID == m.ruleID {
					b.End = iv.End
					continue
				}
			}
			ln.Blocks = append(ln.Blocks, model.ActivityBlock{
				Kind: model.ActivityTurn, SessionID: ti.t.SessionID, Agent: ti.t.Agent.OrClaude(), PromptID: ti.t.PromptID,
				Start: iv.Start, End: iv.End, Branch: seg.Branch, Capped: ti.capped, Weight: 1, Key: m.key, RuleID: m.ruleID,
			})
		}
	}
	// Attention blocks: the post-sweep, post-suspend attention per key.
	type attKey struct {
		lane, session, branch, ruleID string
		agent                         model.Agent
		key                           model.ProjectKey
		w                             int64
	}
	last := map[attKey]int{}
	for _, a := range r.att {
		iv := intervals.Clip(a.iv, r.bounds)
		if intervals.Empty(iv) {
			continue
		}
		p := &r.pieces[a.piece]
		ln := lane(p)
		agent := r.turns[p.turn].t.Agent.OrClaude()
		k := attKey{p.lane, p.session, p.seg.Branch, p.m.ruleID, agent, p.m.key, a.w}
		if j, ok := last[k]; ok && ln.Blocks[j].End.Equal(iv.Start) {
			ln.Blocks[j].End = iv.End
			continue
		}
		last[k] = len(ln.Blocks)
		ln.Blocks = append(ln.Blocks, model.ActivityBlock{
			Kind: model.ActivityAttention, SessionID: p.session, Agent: agent, Start: iv.Start, End: iv.End, Branch: p.seg.Branch,
			Capped: r.turns[p.turn].capped, Weight: float64(a.w) / float64(fullWeight), Key: p.m.key, RuleID: p.m.ruleID,
		})
	}
	keys := make([]string, 0, len(lanes))
	for k := range lanes {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		ln := lanes[k]
		slices.SortStableFunc(ln.Blocks, func(a, b model.ActivityBlock) int {
			return cmp.Or(cmp.Compare(a.Kind, b.Kind), a.Start.Compare(b.Start), a.End.Compare(b.End),
				cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.PromptID, b.PromptID))
		})
		l.Agents = append(l.Agents, *ln)
	}
	for _, c := range r.in.Commits {
		if c.RepoID != "" && r.repos[c.RepoID].Ignored {
			continue
		}
		if !c.AuthorTime.Before(r.bounds.Start) && c.AuthorTime.Before(r.bounds.End) {
			l.Commits = append(l.Commits, model.CommitMarker{RepoID: c.RepoID, SHA: c.SHA, At: c.AuthorTime, Subject: c.Subject})
		}
	}
	return l
}

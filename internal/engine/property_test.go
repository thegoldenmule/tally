package engine

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// shuffled returns a copy of in with every slice in random order and every
// instant in a random time.Location, which must not change the output.
func shuffled(in model.Inputs, rng *rand.Rand) model.Inputs {
	locs := []*time.Location{time.UTC, time.FixedZone("x", -7*3600), time.FixedZone("y", 5*3600+1800)}
	mv := func(t time.Time) time.Time { return t.In(locs[rng.IntN(len(locs))]) }
	shuf := func(n int, swap func(i, j int)) { rng.Shuffle(n, swap) }
	out := in
	out.Turns = slices.Clone(in.Turns)
	for i := range out.Turns {
		t := out.Turns[i]
		t.PromptAt, t.LastHeartbeatAt = mv(t.PromptAt), mv(t.LastHeartbeatAt)
		if t.EndedAt != nil {
			e := mv(*t.EndedAt)
			t.EndedAt = &e
		}
		t.FilePaths = slices.Clone(t.FilePaths)
		shuf(len(t.FilePaths), func(i, j int) { t.FilePaths[i], t.FilePaths[j] = t.FilePaths[j], t.FilePaths[i] })
		t.Segments = slices.Clone(t.Segments)
		for j := range t.Segments {
			t.Segments[j].At = mv(t.Segments[j].At)
		}
		out.Turns[i] = t
	}
	shuf(len(out.Turns), func(i, j int) { out.Turns[i], out.Turns[j] = out.Turns[j], out.Turns[i] })
	out.Interactions = slices.Clone(in.Interactions)
	for i := range out.Interactions {
		out.Interactions[i].At = mv(out.Interactions[i].At)
	}
	shuf(len(out.Interactions), func(i, j int) { out.Interactions[i], out.Interactions[j] = out.Interactions[j], out.Interactions[i] })
	out.Meetings = slices.Clone(in.Meetings)
	for i := range out.Meetings {
		out.Meetings[i].Start, out.Meetings[i].End = mv(out.Meetings[i].Start), mv(out.Meetings[i].End)
	}
	shuf(len(out.Meetings), func(i, j int) { out.Meetings[i], out.Meetings[j] = out.Meetings[j], out.Meetings[i] })
	out.Commits = slices.Clone(in.Commits)
	shuf(len(out.Commits), func(i, j int) { out.Commits[i], out.Commits[j] = out.Commits[j], out.Commits[i] })
	out.Entries = slices.Clone(in.Entries)
	for i := range out.Entries {
		out.Entries[i].Start, out.Entries[i].End = mv(out.Entries[i].Start), mv(out.Entries[i].End)
	}
	shuf(len(out.Entries), func(i, j int) { out.Entries[i], out.Entries[j] = out.Entries[j], out.Entries[i] })
	out.GapMarks = slices.Clone(in.GapMarks)
	shuf(len(out.GapMarks), func(i, j int) { out.GapMarks[i], out.GapMarks[j] = out.GapMarks[j], out.GapMarks[i] })
	out.Suspended = slices.Clone(in.Suspended)
	shuf(len(out.Suspended), func(i, j int) { out.Suspended[i], out.Suspended[j] = out.Suspended[j], out.Suspended[i] })
	out.Rules = slices.Clone(in.Rules)
	shuf(len(out.Rules), func(i, j int) { out.Rules[i], out.Rules[j] = out.Rules[j], out.Rules[i] })
	out.Repos = slices.Clone(in.Repos)
	shuf(len(out.Repos), func(i, j int) { out.Repos[i], out.Repos[j] = out.Repos[j], out.Repos[i] })
	out.Catalog.Projects = slices.Clone(in.Catalog.Projects)
	shuf(len(out.Catalog.Projects), func(i, j int) {
		out.Catalog.Projects[i], out.Catalog.Projects[j] = out.Catalog.Projects[j], out.Catalog.Projects[i]
	})
	out.DismissedProposalIDs = slices.Clone(in.DismissedProposalIDs)
	shuf(len(out.DismissedProposalIDs), func(i, j int) {
		out.DismissedProposalIDs[i], out.DismissedProposalIDs[j] = out.DismissedProposalIDs[j], out.DismissedProposalIDs[i]
	})
	return out
}

// TestDeterminism: the same inputs give byte-identical DayModel JSON, also
// with the input slices shuffled and the instants in other locations, and
// Propose does not modify its inputs.
func TestDeterminism(t *testing.T) {
	scs := loadScenarios(t)
	scs = append(scs, randomScenarios(t, 20)...)
	for _, l := range scs {
		t.Run(l.sc.Name, func(t *testing.T) {
			before := marshal(t, l.in)
			want := marshal(t, Propose(l.sc.Date, l.loc, l.in, l.settings))
			if again := marshal(t, Propose(l.sc.Date, l.loc, l.in, l.settings)); !bytes.Equal(want, again) {
				t.Fatal("two runs over the same inputs differ")
			}
			if after := marshal(t, l.in); !bytes.Equal(before, after) {
				t.Fatal("Propose modified its inputs")
			}
			rng := rand.New(rand.NewPCG(1, uint64(len(l.sc.Name))))
			for i := 0; i < 8; i++ {
				got := marshal(t, Propose(l.sc.Date, l.loc, shuffled(l.in, rng), l.settings))
				if !bytes.Equal(want, got) {
					t.Fatalf("shuffle %d changes the output: %s", i, firstDiff(got, want))
				}
			}
		})
	}
}

// TestProperties checks the PLAN.md §16 engine properties on every golden
// scenario and on random days.
func TestProperties(t *testing.T) {
	scs := loadScenarios(t)
	scs = append(scs, randomScenarios(t, 300)...)
	for _, l := range scs {
		dm := Propose(l.sc.Date, l.loc, l.in, l.settings)
		if err := checkProperties(l, dm); err != nil {
			t.Errorf("%s: %v", l.sc.Name, err)
		}
	}
}

func checkProperties(l loaded, dm model.DayModel) error {
	day := intervals.DayBounds(l.sc.Date, l.loc)
	var pinned []intervals.Interval
	edges := map[time.Time]bool{}
	for _, e := range l.in.Entries {
		pinned = append(pinned, intervals.New(e.Start, e.End))
		edges[e.Start.UTC()], edges[e.End.UTC()] = true, true
	}
	for _, g := range l.in.GapMarks {
		pinned = append(pinned, intervals.New(g.Start, g.End))
		edges[g.Start.UTC()], edges[g.End.UTC()] = true, true
	}
	for _, g := range intervals.DayGridLines(l.sc.Date, l.loc, l.settings.GridMinutes) {
		edges[g] = true
	}
	edges[day.End] = true
	var weightedOverlaps []intervals.Interval
	if l.settings.Conflicts.PreferClient {
		for _, m := range dm.Lanes.Calendar {
			if !m.Counted {
				continue
			}
			// An overlapping unmapped meeting can interrupt client precedence.
			edges[m.Start], edges[m.End] = true, true
			for _, lane := range dm.Lanes.Agents {
				for _, b := range lane.Blocks {
					if b.Kind != model.ActivityAttention {
						continue
					}
					iv := intervals.Clip(intervals.New(b.Start, b.End), intervals.New(m.Start, m.End))
					if !intervals.Empty(iv) {
						if b.Weight < 1 {
							weightedOverlaps = append(weightedOverlaps, iv)
						}
						edges[iv.Start], edges[iv.End] = true, true
					}
				}
			}
		}
	}
	validEdge := func(t time.Time) bool {
		// With split_even an exact weighted share may end inside the overlap.
		return edges[t] || slices.ContainsFunc(weightedOverlaps, func(iv intervals.Interval) bool { return t.After(iv.Start) && t.Before(iv.End) })
	}
	var props []intervals.Interval
	for i, p := range dm.Proposals {
		iv := intervals.New(p.Start, p.End)
		if intervals.Empty(iv) {
			return fmt.Errorf("proposal %s is empty", p.ID)
		}
		if p.Start.Before(day.Start) || p.End.After(day.End) {
			return fmt.Errorf("proposal %s leaves the day", p.ID)
		}
		if ov := intervals.Intersect([]intervals.Interval{iv}, pinned); len(ov) > 0 {
			return fmt.Errorf("proposal %s %v overlaps an entry or gap mark at %v", p.ID, iv, ov[0])
		}
		if !validEdge(p.Start) || !validEdge(p.End) {
			return fmt.Errorf("proposal %s boundary %v–%v is outside the grid, pinned edges and meeting/attention boundaries", p.ID, p.Start, p.End)
		}
		if i > 0 && p.Start.Before(dm.Proposals[i-1].End) {
			return fmt.Errorf("proposals %s and %s overlap or are unsorted", dm.Proposals[i-1].ID, p.ID)
		}
		if p.ID != ProposalID(l.sc.Date, p.Start, p.End, p.Key) {
			return fmt.Errorf("proposal id %s is not hash(date, start, end, key)", p.ID)
		}
		if slices.Contains(l.in.DismissedProposalIDs, p.ID) {
			return fmt.Errorf("dismissed proposal %s is present", p.ID)
		}
		var ev int64
		timeEvidence := false
		for _, e := range p.Evidence {
			ev += e.Seconds
			timeEvidence = timeEvidence || e.Kind != model.EvidenceCommit
		}
		if !timeEvidence {
			return fmt.Errorf("proposal %s %v has no turn or meeting evidence", p.ID, iv)
		}
		if ev > int64(intervals.Len(iv)/time.Second)+int64(len(p.Evidence)) {
			return fmt.Errorf("proposal %s: evidence %ds exceeds its length", p.ID, ev)
		}
		props = append(props, iv)
	}
	for _, c := range dm.Conflicts {
		if slices.Contains(l.in.IgnoredConflictIDs, c.ID) {
			return fmt.Errorf("ignored conflict %s is present", c.ID)
		}
	}
	dayLen := int64(intervals.Len(day) / time.Second)
	pinnedSec := int64(intervals.Total(intervals.Intersect(pinned, []intervals.Interval{day})) / time.Second)
	if got := dm.Totals.ProposedSeconds + dm.Totals.GapSeconds + pinnedSec; got > dayLen {
		return fmt.Errorf("proposed + gaps + pinned = %ds > day %ds", got, dayLen)
	}
	work := int64(intervals.Total(dm.WorkHours) / time.Second)
	if dm.Totals.GapSeconds > work {
		return fmt.Errorf("gaps %ds exceed work hours %ds", dm.Totals.GapSeconds, work)
	}
	if ov := intervals.Intersect(props, gapsOf(dm)); len(ov) > 0 {
		return fmt.Errorf("a gap overlaps a proposal at %v", ov[0])
	}
	return nil
}

func gapsOf(dm model.DayModel) []intervals.Interval {
	var out []intervals.Interval
	for _, g := range dm.Gaps {
		out = append(out, intervals.New(g.Start, g.End))
	}
	return out
}

// randomScenarios builds random days that exercise every setting value.
func randomScenarios(t testing.TB, n int) []loaded {
	t.Helper()
	zones := []string{"America/Chicago", "America/Santiago", "Asia/Kolkata", "Australia/Lord_Howe", "UTC", "Europe/Berlin"}
	dates := []string{"2026-11-03", "2026-03-08", "2026-11-01", "2026-09-06", "2026-10-04", "2026-03-29", "2026-04-05"}
	var out []loaded
	for i := 0; i < n; i++ {
		rng := rand.New(rand.NewPCG(uint64(i), 42))
		loc := mustLoc(t, zones[rng.IntN(len(zones))])
		date := model.MustParseLocalDate(dates[rng.IntN(len(dates))])
		s := model.DefaultSettings(model.UpdateSourceOff)
		s.GridMinutes = model.GridMinuteOptions[rng.IntN(len(model.GridMinuteOptions))]
		s.MinCellFill = []float64{0.1, 0.34, 0.5, 1}[rng.IntN(4)]
		s.ParallelAttribution = []model.ParallelAttribution{model.AttributionLastPrompt, model.AttributionSplitEven, model.AttributionLongest}[rng.IntN(3)]
		s.MeetingPrecedence = []model.MeetingPrecedence{model.MeetingOverClaude, model.ClaudeOverMeeting, model.MeetingConflict}[rng.IntN(3)]
		s.CountTentative = rng.IntN(2) == 0
		s.WorkHours.Sun = []model.ClockRange{{Start: "00:00", End: "24:00"}}
		s.WorkHours.Sat = []model.ClockRange{{Start: "09:00", End: "12:00"}, {Start: "13:00", End: "17:30"}}
		s.Timezone = loc.String()
		in := randomInputs(rng, date, loc, 1+rng.IntN(5), 2+rng.IntN(30))
		out = append(out, loaded{sc: scenario{Name: fmt.Sprintf("random-%03d", i), Date: date, Timezone: loc.String()}, loc: loc, in: in, settings: s})
	}
	return out
}

// randomInputs generates sessions, turns, interactions, meetings, entries,
// gap marks, suspends and rules around one local day.
func randomInputs(rng *rand.Rand, date model.LocalDate, loc *time.Location, sessions, turnsPer int) model.Inputs {
	day := intervals.DayBounds(date, loc)
	start := day.Start.Add(-time.Hour)
	span := intervals.Len(day) + 2*time.Hour
	at := func() time.Time { return start.Add(time.Duration(rng.Int64N(int64(span/time.Second))) * time.Second) }
	roots := []string{apiRoot, webRoot, docsRoot, ""}
	in := model.Inputs{Catalog: model.Catalog{Clients: []model.Client{{ID: "client"}}, Projects: []model.Project{
		{ID: "p1", ClientID: "client", BillableDefault: true}, {ID: "p2"}, {ID: "p3", BillableDefault: true},
	}}}
	for _, r := range roots[:3] {
		in.Repos = append(in.Repos, model.Repo{ID: model.RepoIDForRoot(r), Root: r, Name: r[len("/Users/me/src/"):]})
	}
	for si := 0; si < sessions; si++ {
		sid := fmt.Sprintf("s%02d", si)
		cur := at()
		in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur, Kind: model.InteractionSessionStart, Detail: "startup"})
		for k := 0; k < turnsPer && cur.Before(day.End.Add(time.Hour)); k++ {
			cur = cur.Add(time.Duration(rng.IntN(40*60)) * time.Second)
			root := roots[rng.IntN(len(roots))]
			seg := model.TurnSegment{At: cur, Cwd: "/Users/me/tmp/x" + fmt.Sprint(si)}
			if root != "" {
				seg = model.TurnSegment{At: cur, Cwd: root, RepoID: model.RepoIDForRoot(root), RepoRoot: root, Branch: "feature/ABC-" + fmt.Sprint(rng.IntN(3))}
			}
			tu := model.Turn{SessionID: sid, PromptID: fmt.Sprintf("%s-p%03d", sid, k), PromptAt: cur, Segments: []model.TurnSegment{seg},
				FilePaths: []string{root + "/f" + fmt.Sprint(rng.IntN(4)) + ".go"}, Source: "hook", Attended: true}
			hb := cur.Add(time.Duration(rng.IntN(50*60)) * time.Second)
			tu.LastHeartbeatAt = hb
			if rng.IntN(3) == 0 && root != "" {
				tu.Segments = append(tu.Segments, model.TurnSegment{At: cur.Add(hb.Sub(cur) / 2), Cwd: roots[rng.IntN(3)], RepoID: model.RepoIDForRoot(roots[0]), RepoRoot: roots[0], Branch: "main"})
			}
			if rng.IntN(4) != 0 {
				e := hb.Add(time.Duration(rng.IntN(300)) * time.Second)
				tu.EndedAt, tu.EndKind = &e, model.TurnEndStop
			}
			in.Turns = append(in.Turns, tu)
			in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur, Kind: model.InteractionPrompt, PromptID: tu.PromptID})
			if rng.IntN(5) == 0 {
				in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: hb.Add(time.Minute), Kind: model.InteractionIdlePrompt})
			}
			cur = hb
		}
		if rng.IntN(2) == 0 {
			in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur.Add(time.Duration(rng.IntN(600)) * time.Second), Kind: model.InteractionSessionEnd, Detail: "other"})
		}
	}
	for i := rng.IntN(6); i > 0; i-- {
		s := at()
		in.Meetings = append(in.Meetings, model.CalendarOccurrence{OccurrenceKey: fmt.Sprintf("m%d", i), Start: s, End: s.Add(time.Duration(15+rng.IntN(90)) * time.Minute),
			Title: []string{"Standup", "1:1", "Planning"}[rng.IntN(3)], Status: []model.MeetingStatus{model.MeetingConfirmed, model.MeetingTentative}[rng.IntN(2)],
			MyRSVP: []model.RSVP{model.RSVPAccepted, model.RSVPDeclined, model.RSVPTentative, model.RSVPNone}[rng.IntN(4)], Transparency: model.Opaque})
	}
	// Entries and gap marks at arbitrary (off-grid) minutes; they may overlap.
	for i := rng.IntN(5); i > 0; i-- {
		s := at().Truncate(time.Minute)
		in.Entries = append(in.Entries, model.Entry{ID: fmt.Sprintf("e%d", i), Date: date, Start: s, End: s.Add(time.Duration(1+rng.IntN(120)) * time.Minute), ProjectID: "p1", Billable: true})
	}
	for i := rng.IntN(3); i > 0; i-- {
		s := at().Truncate(time.Minute)
		in.GapMarks = append(in.GapMarks, model.GapMark{GapID: fmt.Sprintf("g%d", i), Date: date, Start: s, End: s.Add(time.Duration(1+rng.IntN(60)) * time.Minute), Kind: model.GapBreak})
	}
	if rng.IntN(3) == 0 {
		s := at()
		in.Suspended = append(in.Suspended, model.Interval{Start: s, End: s.Add(time.Duration(rng.IntN(90)) * time.Minute)})
	}
	in.Rules = []model.Rule{
		{ID: "r1", Priority: 100, Enabled: true, Match: model.RuleMatch{Kind: model.MatchRepo, Value: model.RepoIDForRoot(apiRoot)}, Then: model.RuleThen{ProjectID: "p1"}},
		{ID: "r2", Priority: 100 + rng.IntN(2), Enabled: true, Match: model.RuleMatch{Kind: model.MatchBranchRegex, Value: "ABC-1$"}, Then: model.RuleThen{ProjectID: "p2"}},
		{ID: "r3", Priority: 50, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "(?i)standup"}, Then: model.RuleThen{ProjectID: "p3"}},
		{ID: "r4", Priority: 40, Enabled: true, Match: model.RuleMatch{Kind: model.MatchPathGlob, Value: "*.go"}, Then: model.RuleThen{ProjectID: "p3"}},
	}
	in.Status = model.DayOpen
	// Dismiss one proposal and ignore one conflict of a first run.
	dm := Propose(date, loc, in, model.DefaultSettings(model.UpdateSourceOff))
	if len(dm.Proposals) > 0 {
		in.DismissedProposalIDs = []string{dm.Proposals[rng.IntN(len(dm.Proposals))].ID}
	}
	if len(dm.Conflicts) > 0 {
		in.IgnoredConflictIDs = []string{dm.Conflicts[rng.IntN(len(dm.Conflicts))].ID}
	}
	return in
}

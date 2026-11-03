package engine

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"tally/internal/intervals"
	"tally/internal/model"
)

// heavyBudget is the PLAN.md §15.3 row C budget for one heavy day.
const heavyBudget = 20 * time.Millisecond

// heavyDay is a deliberately heavy day: 8 parallel sessions with about 500
// turns in all (many with cwd changes), 24 meetings, 30 entries and 12 gap
// marks at off-grid minutes, 200 commits, 60 rules of every kind, 5-minute
// cells and split_even (the most expensive attribution).
func heavyDay(tb testing.TB) (model.LocalDate, *time.Location, model.Inputs, model.Settings) {
	tb.Helper()
	loc := mustLoc(tb, "America/Chicago")
	date := model.MustParseLocalDate("2026-11-03")
	rng := rand.New(rand.NewPCG(7, 7))
	day := intervals.DayBounds(date, loc)
	roots := []string{apiRoot, webRoot, docsRoot}
	in := model.Inputs{Status: model.DayOpen, Catalog: model.Catalog{}}
	for i := 0; i < 20; i++ {
		in.Catalog.Projects = append(in.Catalog.Projects, model.Project{ID: fmt.Sprintf("p%02d", i), BillableDefault: i%2 == 0})
	}
	for _, r := range roots {
		in.Repos = append(in.Repos, model.Repo{ID: model.RepoIDForRoot(r), Root: r, Name: r[len("/Users/me/src/"):]})
	}
	for s := 0; s < 8; s++ {
		sid := fmt.Sprintf("session-%02d", s)
		cur := day.Start.Add(time.Duration(s*7) * time.Minute)
		in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur, Kind: model.InteractionSessionStart, Detail: "startup"})
		for k := 0; cur.Before(day.End); k++ {
			cur = cur.Add(time.Duration(30+rng.IntN(300)) * time.Second)
			root := roots[rng.IntN(len(roots))]
			tu := model.Turn{SessionID: sid, PromptID: fmt.Sprintf("%s/%04d", sid, k), PromptAt: cur, Attended: true, Source: "hook",
				Segments: []model.TurnSegment{{At: cur, Cwd: root, RepoID: model.RepoIDForRoot(root), RepoRoot: root, Branch: fmt.Sprintf("feature/ABC-%d", rng.IntN(9))}}}
			for f := 0; f < 4; f++ {
				tu.FilePaths = append(tu.FilePaths, fmt.Sprintf("%s/pkg%d/file%d.go", root, rng.IntN(5), rng.IntN(50)))
			}
			if rng.IntN(3) == 0 {
				r2 := roots[rng.IntN(len(roots))]
				tu.Segments = append(tu.Segments, model.TurnSegment{At: cur.Add(time.Minute), Cwd: r2 + "/sub", RepoID: model.RepoIDForRoot(r2), RepoRoot: r2, Branch: "main"})
			}
			hb := cur.Add(time.Duration(60+rng.IntN(900)) * time.Second)
			tu.LastHeartbeatAt = hb
			if rng.IntN(5) != 0 {
				e := hb.Add(20 * time.Second)
				tu.EndedAt, tu.EndKind = &e, model.TurnEndStop
			}
			in.Turns = append(in.Turns, tu)
			in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur, Kind: model.InteractionPrompt, PromptID: tu.PromptID})
			cur = hb.Add(time.Duration(rng.IntN(1500)) * time.Second)
		}
		in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: day.End, Kind: model.InteractionSessionEnd})
	}
	for i := 0; i < 24; i++ {
		s := day.Start.Add(time.Duration(6*60+i*37) * time.Minute)
		in.Meetings = append(in.Meetings, model.CalendarOccurrence{OccurrenceKey: fmt.Sprintf("m%02d", i), Start: s, End: s.Add(time.Duration(15+i%4*15) * time.Minute),
			Title: fmt.Sprintf("Meeting %d standup", i), Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque, Organizer: "lead@example.com"})
	}
	for i := 0; i < 30; i++ {
		s := day.Start.Add(time.Duration(i*47+3) * time.Minute)
		in.Entries = append(in.Entries, model.Entry{ID: fmt.Sprintf("e%02d", i), Date: date, Start: s, End: s.Add(time.Duration(7+i%5*4) * time.Minute), ProjectID: "p01"})
	}
	for i := 0; i < 12; i++ {
		s := day.Start.Add(time.Duration(i*113+29) * time.Minute)
		in.GapMarks = append(in.GapMarks, model.GapMark{GapID: fmt.Sprintf("g%02d", i), Date: date, Start: s, End: s.Add(11 * time.Minute), Kind: model.GapBreak})
	}
	for i := 0; i < 200; i++ {
		root := roots[i%3]
		in.Commits = append(in.Commits, model.Commit{RepoID: model.RepoIDForRoot(root), SHA: fmt.Sprintf("%040d", i), AuthorTime: day.Start.Add(time.Duration(i*7) * time.Minute), Subject: fmt.Sprintf("ABC-%d: change %d", i%9, i)})
	}
	kinds := []model.RuleMatch{
		{Kind: model.MatchBranchRegex, Value: "ABC-[1-3]$"}, {Kind: model.MatchPathGlob, Value: "pkg3/**/*.go"}, {Kind: model.MatchDir, Value: docsRoot + "/sub"},
		{Kind: model.MatchCalendarTitleRegex, Value: "(?i)meeting 1"}, {Kind: model.MatchCalendarOrganizer, Value: "lead@example.com"},
	}
	for i := 0; i < 60; i++ {
		m := kinds[i%len(kinds)]
		if i%6 == 5 {
			m = model.RuleMatch{Kind: model.MatchRepo, Value: model.RepoIDForRoot(roots[i%3])}
		}
		in.Rules = append(in.Rules, model.Rule{ID: fmt.Sprintf("r%02d", i), Priority: 1000 - i*10, Enabled: true, Match: m, Then: model.RuleThen{ProjectID: fmt.Sprintf("p%02d", i%20)}})
	}
	s := model.DefaultSettings(model.UpdateSourceOff)
	s.GridMinutes = 5
	s.ParallelAttribution = model.AttributionSplitEven
	s.Timezone = loc.String()
	return date, loc, in, s
}

// BenchmarkProposeHeavyDay measures Propose on the heavy day.
func BenchmarkProposeHeavyDay(b *testing.B) {
	date, loc, in, s := heavyDay(b)
	b.ReportAllocs()
	for b.Loop() {
		Propose(date, loc, in, s)
	}
}

// TestHeavyDayBudget enforces the ≤ 20 ms budget on the median of several runs.
func TestHeavyDayBudget(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing test (skipped with -short and -race)")
	}
	date, loc, in, s := heavyDay(t)
	dm := Propose(date, loc, in, s)
	if len(in.Turns) < 400 || len(dm.Proposals) == 0 {
		t.Fatalf("heavy day is not heavy: %d turns, %d proposals", len(in.Turns), len(dm.Proposals))
	}
	var runs []time.Duration
	for i := 0; i < 15; i++ {
		start := time.Now()
		Propose(date, loc, in, s)
		runs = append(runs, time.Since(start))
	}
	slices.Sort(runs)
	median := runs[len(runs)/2]
	t.Logf("heavy day: %d turns, %d proposals, %d conflicts; median %v", len(in.Turns), len(dm.Proposals), len(dm.Conflicts), median)
	if median > heavyBudget {
		t.Errorf("Propose took %v (median of %d), budget %v", median, len(runs), heavyBudget)
	}
}

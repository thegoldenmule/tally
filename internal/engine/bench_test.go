package engine

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// heavyBudget is the PLAN.md §15.3 row C budget for one heavy day.
const heavyBudget = 20 * time.Millisecond

// dayLoad sizes a synthetic day.
type dayLoad struct {
	sessions int           // parallel Claude sessions
	from     time.Duration // first activity, after local midnight
	span     time.Duration // how long the sessions keep prompting
	maxIdle  time.Duration // longest pause between a turn's last heartbeat and the next prompt
}

// heavyLoad is the budgeted heavy day: a very busy person running 4 Claude
// sessions in parallel from 07:00 to 21:00, a third of the turns changing
// directory.
var heavyLoad = dayLoad{sessions: 4, from: 7 * time.Hour, span: 14 * time.Hour, maxIdle: 10 * time.Minute}

// stressLoad is far beyond a human day: 8 sessions in parallel for all 24
// hours (about 480 turns, 4,000 activity blocks, a 1.9 MB DayModel). It is
// benchmarked, not budgeted.
var stressLoad = dayLoad{sessions: 8, from: 0, span: 24 * time.Hour, maxIdle: 25 * time.Minute}

// heavyDay builds a synthetic day of the given load with, in every case,
// 24 meetings, 30 entries and 12 gap marks at off-grid minutes, 200 commits,
// 60 rules of every kind, 5-minute cells and split_even (the most expensive
// attribution).
func heavyDay(tb testing.TB, load dayLoad) (model.LocalDate, *time.Location, model.Inputs, model.Settings) {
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
	for s := 0; s < load.sessions; s++ {
		sid := fmt.Sprintf("session-%02d", s)
		cur := day.Start.Add(load.from + time.Duration(s*7)*time.Minute)
		stop := day.Start.Add(load.from + load.span)
		in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur, Kind: model.InteractionSessionStart, Detail: "startup"})
		for k := 0; cur.Before(stop); k++ {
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
			cur = hb.Add(time.Duration(rng.Int64N(int64(load.maxIdle))))
		}
		in.Interactions = append(in.Interactions, model.Interaction{SessionID: sid, At: cur.Add(time.Minute), Kind: model.InteractionSessionEnd})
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

// BenchmarkProposeHeavyDay measures Propose on the budgeted heavy day.
func BenchmarkProposeHeavyDay(b *testing.B) { benchLoad(b, heavyLoad) }

// BenchmarkProposeStressDay measures Propose far beyond a human day.
func BenchmarkProposeStressDay(b *testing.B) { benchLoad(b, stressLoad) }

func benchLoad(b *testing.B, load dayLoad) {
	date, loc, in, s := heavyDay(b, load)
	b.ReportAllocs()
	for b.Loop() {
		Propose(date, loc, in, s)
	}
}

// TestHeavyDayBudget enforces the ≤ 20 ms budget on the fastest of several
// runs, each started after a GC. `go test ./...` runs packages in parallel,
// so on a small CI runner a single run (or even the median) also measures
// other packages' load and their GC; the minimum is the engine's own cost.
// The median is logged too.
func TestHeavyDayBudget(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("timing test (skipped with -short and -race)")
	}
	date, loc, in, s := heavyDay(t, heavyLoad)
	dm := Propose(date, loc, in, s)
	if len(in.Turns) < 200 || len(dm.Proposals) == 0 {
		t.Fatalf("heavy day is not heavy: %d turns, %d proposals", len(in.Turns), len(dm.Proposals))
	}
	var runs []time.Duration
	for i := 0; i < 25; i++ {
		runtime.GC()
		start := time.Now()
		Propose(date, loc, in, s)
		runs = append(runs, time.Since(start))
	}
	slices.Sort(runs)
	best, median := runs[0], runs[len(runs)/2]
	t.Logf("heavy day (%s/%s): %d turns, %d proposals, %d conflicts; fastest %v, median %v",
		runtime.GOOS, runtime.GOARCH, len(in.Turns), len(dm.Proposals), len(dm.Conflicts), best, median)
	if best > heavyBudget {
		t.Errorf("Propose took %v (fastest of %d, median %v), budget %v", best, len(runs), median, heavyBudget)
	}
}

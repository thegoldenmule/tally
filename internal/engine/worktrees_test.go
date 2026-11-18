package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func TestWorktreeRulesAndConflictCandidates(t *testing.T) {
	for _, root := range []string{apiNested, apiExternal, `C:\work\external`} {
		t.Run(root, func(t *testing.T) {
			const branch = "ui/wp3d-block-popovers"
			day := model.MustParseLocalDate("2026-11-18")
			at := ts3("2026-11-18T15:00:00Z")
			end := at.Add(30 * time.Minute)
			workID := model.RepoIDForRoot(root)
			mainID := model.RepoIDForRoot(apiRoot)
			turn := model.Turn{SessionID: "s", PromptID: "p", PromptAt: at, EndedAt: &end, Attended: true, Segments: []model.TurnSegment{{At: at, Cwd: root, RepoID: workID, RepoRoot: root, Branch: branch}}}
			in := model.Inputs{Turns: []model.Turn{turn}, Repos: []model.Repo{{ID: mainID, Name: "tally", Root: apiRoot}, {ID: workID, Name: "feature", Root: root}},
				WorktreeLinks: []model.WorktreeLink{{WorktreeRepoID: workID, MainRepoID: mainID, CheckoutRoot: root, From: at.Add(-time.Hour)}},
				Rules:         []model.Rule{apiRule("a"), apiRule("b")}}
			propose := func() model.DayModel { return Propose(day, time.UTC, in, model.DefaultSettings(model.UpdateSourceOff)) }
			dm := propose()
			if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != mainID {
				t.Fatalf("lanes: %+v", dm.Lanes.Agents)
			}
			found := false
			for _, c := range dm.Conflicts {
				for _, cand := range c.Candidates {
					found = true
					if cand.Label != "tally · "+branch {
						t.Fatalf("candidate %+v", cand)
					}
				}
			}
			if !found {
				t.Fatal("missing main-repo rule tie")
			}
			for _, local := range []model.Rule{rule("checkout", 1, model.MatchRepo, workID, "local", ""), rule("path", 1, model.MatchDir, strings.ReplaceAll(root, `\`, "/"), "local", "")} {
				in.Rules = append(in.Rules[:2], local)
				got := propose()
				for _, b := range got.Lanes.Agents[0].Blocks {
					if b.RuleID != local.ID || b.CheckoutRoot != root {
						t.Fatalf("checkout precedence/evidence: %+v", b)
					}
				}
			}
			for i := range in.Repos {
				in.Repos[i].Ignored = true
				if got := propose(); len(got.Lanes.Agents) != 0 || len(got.Proposals) != 0 || len(got.Conflicts) != 0 {
					t.Fatalf("ignored %s: %+v", in.Repos[i].ID, got)
				}
				in.Repos[i].Ignored = false
			}
			in.Repos[0].Ignored = true
			in.Interactions = []model.Interaction{{Kind: model.InteractionPrompt, At: at, SessionID: "s", RepoID: workID}}
			in.Meetings = []model.CalendarOccurrence{{OccurrenceKey: "meeting", Title: "Design", Start: at, End: end}}
			for _, c := range propose().Conflicts {
				if c.Kind == model.ConflictMultitasking {
					t.Fatal("ignored checkout prompt generated a meeting conflict")
				}
			}
			in.Meetings = nil
			in.Repos[0].Ignored = false
			// A single turn crossing both boundaries belongs to three successive intervals.
			from, until := at.Add(5*time.Minute), at.Add(20*time.Minute)
			in.WorktreeLinks[0].From, in.WorktreeLinks[0].Until = from, &until
			got := propose()
			spans := 0
			for _, l := range got.Lanes.Agents {
				for _, b := range l.Blocks {
					if b.Kind != model.ActivityTurn {
						continue
					}
					spans++
					if l.Key == mainID {
						if !b.Start.Equal(from) || !b.End.Equal(until) {
							t.Fatalf("main span: %+v", b)
						}
					} else if l.Key != workID || (b.End.After(from) && b.Start.Before(until)) {
						t.Fatalf("checkout span: %+v", b)
					}
				}
			}
			if spans != 3 {
				t.Fatalf("got %d turn intervals", spans)
			}
		})
	}
}

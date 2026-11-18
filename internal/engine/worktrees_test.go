package engine

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func TestWorktreeFoldPreservesGoldenDays(t *testing.T) {
	for _, day := range loadScenarios(t) {
		t.Run(day.sc.Name, func(t *testing.T) {
			in := day.in
			in.WorktreeLinks = nil
			propose := func() model.DayModel { return Propose(day.sc.Date, day.loc, in, day.settings) }
			baseline := propose()
			in.WorktreeLinks = []model.WorktreeLink{{WorktreeRepoID: "unused", MainRepoID: "parent", From: baseline.Start}}
			if got := propose(); !reflect.DeepEqual(got, baseline) || InputsHash(day.sc.Date, day.loc, in, day.settings) != baseline.InputsHash {
				t.Fatal("unrelated checkout invalidated day")
			}
			if len(day.in.WorktreeLinks) == 0 {
				return
			}
			in.WorktreeLinks = day.in.WorktreeLinks
			got := propose()
			if got.InputsHash == baseline.InputsHash || len(got.Lanes.Agents) != 1 || len(baseline.Lanes.Agents) != 3 {
				t.Fatal("expected two linked checkouts to fold")
			}
			got.InputsHash = baseline.InputsHash
			got.Lanes.Agents = baseline.Lanes.Agents
			if !reflect.DeepEqual(got, baseline) {
				t.Fatal("fold changed allocation, project mapping or supporting evidence")
			}
		})
	}
}

func TestWorktreeFoldAcrossCapAndLinks(t *testing.T) {
	s := reviewSettings()
	s.MaxUnattendedTurn = model.Duration(30 * time.Minute)
	turn := stopTurn("s", "p", apiExternal, "09:00:00", "09:50:00")
	child := turn.Segments[0].RepoID
	parent := model.RepoIDForRoot(apiRoot)
	from, end := at("09:05:00"), at("09:20:00")
	link := model.WorktreeLink{WorktreeRepoID: child, CheckoutRoot: apiExternal, MainRepoID: parent, MainRoot: apiRoot, From: from, Until: &end}
	in := model.Inputs{Turns: []model.Turn{turn}, Rules: []model.Rule{apiRule("parent")}, Repos: []model.Repo{{ID: parent, Root: apiRoot, Ignored: true}}}
	// The same SHA can be observed in both repositories. Its author time lies
	// inside the link and must not redirect either observation.
	for _, id := range []string{parent, child} {
		in.Commits = append(in.Commits, model.Commit{RepoID: id, SHA: "abc", AuthorTime: from, Subject: "shared history"})
	}
	for _, rules := range [][]model.Rule{in.Rules, append(slices.Clone(in.Rules), rule("checkout", 1, model.MatchRepo, child, "project", ""))} {
		in.Rules = rules
		in.WorktreeLinks = nil
		baseline := Propose(reviewDay, time.UTC, in, s)
		in.WorktreeLinks = []model.WorktreeLink{link}
		got := Propose(reviewDay, time.UTC, in, s)
		if !reflect.DeepEqual(baseline.Proposals, got.Proposals) || !reflect.DeepEqual(baseline.Conflicts, got.Conflicts) || !slices.ContainsFunc(got.Conflicts, func(c model.Conflict) bool { return c.Kind == model.ConflictUnattendedCap }) {
			t.Fatal("link changed proposals or unattended-cap conflict")
		}
		if !reflect.DeepEqual(got.Lanes.Commits, baseline.Lanes.Commits) {
			t.Fatalf("commit ownership changed: %+v", got.Lanes.Commits)
		}
		if len(got.Lanes.Agents) != 2 {
			t.Fatalf("expected checkout and parent lanes: %+v", got.Lanes.Agents)
		}
		for _, lane := range got.Lanes.Agents {
			for _, block := range lane.Blocks {
				if lane.Key == parent {
					if !block.Start.Equal(from) || !block.End.Equal(end) || block.CheckoutRepoID != child || block.CheckoutRoot != apiExternal || block.Branch != turn.Segments[0].Branch {
						t.Fatalf("linked block %+v", block)
					}
				} else if block.End.After(from) && block.Start.Before(end) {
					t.Fatalf("checkout includes linked time: %+v", block)
				}
			}
		}
		zone := time.FixedZone("recorded", -6*60*60)
		localEnd := end.In(zone)
		in.WorktreeLinks[0].From = from.In(zone)
		in.WorktreeLinks[0].Until = &localEnd
		if other := Propose(reviewDay, time.UTC, in, s); !reflect.DeepEqual(got, other) {
			t.Fatal("link timestamp location changed replay")
		}
		in.WorktreeLinks[0].From = at("10:00:00")
		in.WorktreeLinks[0].Until = nil
		if InputsHash(reviewDay, time.UTC, in, s) != baseline.InputsHash {
			t.Fatal("non-overlapping link on active checkout changed hash")
		}
	}
}

func TestWorktreeMultitaskingCandidateIdentity(t *testing.T) {
	s := reviewSettings()
	s.LeadIn, s.TailAfterStop = 0, 0
	var turns []model.Turn
	for i, root := range []string{apiRoot, apiNested, apiExternal} {
		t := stopTurn(root, "p", root, []string{"09:00:00", "09:05:00", "09:10:00"}[i], []string{"09:05:00", "09:10:00", "09:15:00"}[i])
		t.Segments[0].Branch = []string{"main", "nested", "external"}[i]
		turns = append(turns, t)
	}
	in := model.Inputs{Turns: turns, Meetings: []model.CalendarOccurrence{{OccurrenceKey: "sync", Start: at("09:00:00"), End: at("09:15:00")}}}
	parent := turns[0].Segments[0].RepoID
	for _, turn := range turns[1:] {
		seg := turn.Segments[0]
		in.WorktreeLinks = append(in.WorktreeLinks, model.WorktreeLink{MainRepoID: parent, MainRoot: apiRoot, WorktreeRepoID: seg.RepoID, CheckoutRoot: seg.RepoRoot, From: at("08:00:00")})
	}
	type wantClaim struct {
		root, branch string
		seconds      int64
		refs         []string
	}
	check := func(wants ...wantClaim) {
		t.Helper()
		for _, c := range Propose(reviewDay, time.UTC, in, s).Conflicts {
			if c.Kind != model.ConflictMultitasking {
				continue
			}
			if len(c.Candidates) != 1+len(wants) || c.Candidates[0].Source != model.EvidenceMeeting {
				t.Fatalf("expected meeting and %d coding candidates: %+v", len(wants), c.Candidates)
			}
			for _, want := range wants {
				id := candidateID(c.Kind, model.ProjectKey{}, string(model.EvidenceTurn), "", cleanSlash(want.root), want.branch)
				if !slices.ContainsFunc(c.Candidates[1:], func(got model.ConflictCandidate) bool {
					return got.CandidateID == id && got.Seconds == want.seconds && slices.Equal(got.Refs, sortedSet(want.refs))
				}) {
					t.Fatalf("missing claim %+v in %+v", want, c.Candidates)
				}
			}
			return
		}
		t.Fatal("no multitasking conflict")
	}
	mainRef, nestedRef, externalRef := apiRoot+"/p", apiNested+"/p", apiExternal+"/p"
	check(wantClaim{apiRoot, "main", 300, []string{mainRef}},
		wantClaim{apiRoot, "nested", 300, []string{nestedRef}},
		wantClaim{apiRoot, "external", 300, []string{externalRef}})
	for i := range in.Turns {
		in.Turns[i].Segments[0].Branch = "main"
	}
	check(wantClaim{apiRoot, "main", 900, []string{mainRef, nestedRef, externalRef}})

	// Only the middle minute of the nested checkout's turn is linked.
	until := at("09:08:00")
	in.WorktreeLinks[0].From, in.WorktreeLinks[0].Until = at("09:07:00"), &until
	check(wantClaim{apiRoot, "main", 660, []string{mainRef, nestedRef, externalRef}},
		wantClaim{apiNested, "main", 240, []string{nestedRef}})
}

func TestDayHashIgnoresPaddingAndCommitOnlyWorktrees(t *testing.T) {
	s := reviewSettings()
	turn := stopTurn("s", "p", apiExternal, "23:50:00", "23:55:00")
	id := turn.Segments[0].RepoID
	day := reviewDay.AddDays(1)
	in := model.Inputs{Turns: []model.Turn{turn}, Commits: []model.Commit{{RepoID: id, SHA: "sha", AuthorTime: at("00:05:00").AddDate(0, 0, 1)}}}
	baseline := InputsHash(day, time.UTC, in, s)
	in.WorktreeLinks = []model.WorktreeLink{{WorktreeRepoID: id, MainRepoID: "parent", From: at("23:30:00")}}
	if got := Propose(day, time.UTC, in, s); len(got.Lanes.Agents) != 0 || len(got.Lanes.Commits) != 1 || got.InputsHash != baseline || InputsHash(day, time.UTC, in, s) != baseline {
		t.Fatalf("link affected a day with only commit evidence: %+v", got.Lanes)
	}
}

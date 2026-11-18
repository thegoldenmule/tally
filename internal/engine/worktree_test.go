package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func TestAgentWorktreeOwnership(t *testing.T) {
	const root = "C:/src/app"
	const cwd = `C:\src\app\.claude\worktrees\agent-x\pkg`
	const checkout = `C:\src\app\.claude\worktrees\agent-x`
	id := model.RepoIDForRoot(root)
	parent := stopTurn("parent", "p1", root, "09:00:00", "09:30:00")
	parent.Segments[0].RepoRoot = `C:\src\app`
	agent := stopTurn("agent", "p2", checkout, "09:10:00", "09:25:00")
	agent.Agent = model.AgentCodex
	agent.Segments[0].Cwd = cwd
	parent.Segments[0].Branch, agent.Segments[0].Branch = "feature/ui", "feature/ui"
	in := model.Inputs{Turns: []model.Turn{parent, agent}, Interactions: promptsOf(parent, agent),
		Rules: []model.Rule{rule("parent", 100, model.MatchRepo, id, "app", "")},
		Meetings: []model.CalendarOccurrence{{OccurrenceKey: "sync", Start: at("09:05:00"), End: at("09:25:00"),
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}}}
	s := reviewSettings()
	s.ParallelAttribution = model.AttributionSplitEven
	dm := Propose(reviewDay, time.UTC, in, s)
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != id {
		t.Fatalf("want one parent lane, got %+v", dm.Lanes.Agents)
	}
	for _, b := range dm.Lanes.Agents[0].Blocks {
		if b.Key.ProjectID != "app" || b.Branch != "feature/ui" {
			t.Fatalf("lost parent rule or branch: %+v", b)
		}
	}
	var claims []model.ConflictCandidate
	for _, c := range dm.Conflicts {
		if c.Kind == model.ConflictMultitasking {
			for _, candidate := range c.Candidates {
				if candidate.Source == model.EvidenceTurn {
					claims = append(claims, candidate)
				}
			}
		}
	}
	if len(claims) != 1 || len(claims[0].Refs) != 2 {
		t.Fatalf("want a single same-branch claim with both turns: %+v", claims)
	}
	// File globs scoped to the parent still match relative to the recorded checkout.
	in.Turns = []model.Turn{agent}
	in.Turns[0].FilePaths = []string{cwd + `\file.go`}
	glob := rule("files", 150, model.MatchPathGlob, "pkg/*.go", "glob", "")
	glob.Match.RepoID = id
	in.Rules = append(in.Rules, glob)
	dm = Propose(reviewDay, time.UTC, in, s)
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Blocks[0].Key.ProjectID != "glob" {
		t.Fatalf("checkout-relative glob with parent repo scope: %+v", dm.Lanes.Agents)
	}
	// Backfill may know only the cwd. Directory rules can still target the actual checkout.
	in.Turns[0].Segments[0].RepoRoot, in.Turns[0].Segments[0].RepoID = "", ""
	in.Rules = append(in.Rules, rule("dir", 200, model.MatchDir, "C:/src/app/.claude/worktrees/agent-x", "dir", ""))
	dm = Propose(reviewDay, time.UTC, in, s)
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].RepoRoot != root || dm.Lanes.Agents[0].Blocks[0].Key.ProjectID != "dir" {
		t.Fatalf("cwd-only worktree with a dir rule: %+v", dm.Lanes.Agents)
	}
	in.Repos = []model.Repo{{ID: id, Root: root, Ignored: true}}
	if dm = Propose(reviewDay, time.UTC, in, s); len(dm.Lanes.Agents) != 0 {
		t.Fatalf("ignored parent still has activity: %+v", dm.Lanes.Agents)
	}
}

func TestUnrelatedDayHashWithRecordedWorktree(t *testing.T) {
	root := apiRoot + "/.claude/worktrees/x"
	in := model.Inputs{Turns: []model.Turn{stopTurn("s", "p", apiRoot, "09:00:00", "10:00:00")},
		Repos: []model.Repo{{ID: model.RepoIDForRoot(root), Root: root, Name: "x"}}}
	// Captured from main (60ce4c3), with a worktree in the global catalog only.
	if got := InputsHash(reviewDay, time.UTC, in, reviewSettings()); got != "3ebd380ecca8310a396896e5d22fbf29" {
		t.Fatal(got)
	}
}

func TestHistoricalWorktreeCommits(t *testing.T) {
	wt := apiRoot + "/.claude/worktrees/agent"
	parent := commit(apiRoot, "2026-11-03T09:10:00Z", "parent observation")
	child := parent
	child.RepoID, child.Subject = model.RepoIDForRoot(wt), "worktree observation"
	childOnly := child
	childOnly.SHA = "only-in-worktree"
	// Ordinary clones may have the same SHA too and keep their own evidence.
	clone := parent
	clone.RepoID = model.RepoIDForRoot(webRoot)
	in := model.Inputs{Turns: []model.Turn{stopTurn("s", "p", wt, "09:00:00", "10:00:00")},
		Repos: []model.Repo{{ID: child.RepoID, Root: wt}}, Rules: reviewRules(),
		Commits: []model.Commit{child, parent, childOnly, clone}}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if len(dm.Lanes.Commits) != 3 {
		t.Fatalf("commits %+v", dm.Lanes.Commits)
	}
	var refs []string
	for _, p := range dm.Proposals {
		for _, e := range p.Evidence {
			if e.Kind == model.EvidenceCommit {
				refs = append(refs, e.Ref)
				if e.Ref == parent.SHA && e.Label != parent.Subject {
					t.Errorf("expected parent's copy of shared SHA, got %+v", e)
				}
			}
		}
	}
	slices.Sort(refs)
	want := []string{parent.SHA, childOnly.SHA}
	slices.Sort(want)
	if !slices.Equal(refs, want) {
		t.Fatalf("proposal commit refs %v, want %v", refs, want)
	}
}

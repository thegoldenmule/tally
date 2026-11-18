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
	parent.Segments[0].RepoRoot = `c:\SRC\app`
	agent := stopTurn("agent", "p2", checkout, "09:10:00", "09:25:00")
	agent.Agent = model.AgentCodex
	agent.Segments[0].Cwd = cwd
	parent.Segments[0].Branch, agent.Segments[0].Branch = "feature/ui", "feature/ui"
	in := model.Inputs{Turns: []model.Turn{parent, agent}, Interactions: promptsOf(parent, agent),
		Repos: []model.Repo{{ID: id, Root: root}},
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
	// A checkout-specific repo rule wins before even a higher-priority parent rule.
	in.Rules = append(in.Rules, rule("checkout", 50, model.MatchRepo, agent.Segments[0].RepoID, "checkout", ""))
	dm = Propose(reviewDay, time.UTC, in, s)
	if got := dm.Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "checkout" {
		t.Fatalf("checkout rule: got %s", got)
	}
	in.Rules = append(in.Rules, rule("dir", 200, model.MatchDir, checkout, "dir", ""))
	dm = Propose(reviewDay, time.UTC, in, s)
	if got := dm.Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "dir" {
		t.Fatalf("checkout directory rule: got %s", got)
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
		Repos: []model.Repo{{ID: child.RepoID, Root: wt}, {ID: parent.RepoID, Root: apiRoot}}, Rules: reviewRules(),
		Commits: []model.Commit{child, parent, childOnly, clone}}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if len(dm.Lanes.Commits) != 3 {
		t.Fatalf("commits %+v", dm.Lanes.Commits)
	}
	for _, c := range []model.Commit{parent, childOnly, clone} {
		want := model.CommitMarker{RepoID: c.RepoID, SHA: c.SHA, At: c.AuthorTime, Subject: c.Subject}
		if !slices.Contains(dm.Lanes.Commits, want) {
			t.Errorf("missing marker %+v", want)
		}
	}
	var refs []string
	for _, p := range dm.Proposals {
		for _, e := range p.Evidence {
			if e.Kind == model.EvidenceCommit {
				refs = append(refs, e.Ref)
				if e.Ref == parent.SHA && e.Label != child.Subject {
					t.Errorf("expected checkout's copy of shared SHA, got %+v", e)
				}
			}
		}
	}
	slices.Sort(refs)
	want := []string{child.SHA, childOnly.SHA}
	slices.Sort(want)
	if !slices.Equal(refs, want) {
		t.Fatalf("proposal commit refs %v, want %v", refs, want)
	}
	in.Turns = nil
	if got := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Commits; len(got) != len(in.Commits) {
		t.Fatalf("markers without a folded lane: %+v", got)
	}
}

func TestFoldOnlyRecordedCheckoutRoot(t *testing.T) {
	const wt = "/repo/.claude/worktrees/x"
	for _, tc := range []struct {
		name, root, catalog string
		fold                bool
	}{
		{"checkout", wt, "/repo", true},
		{"unknown parent", wt, "/other", false},
		{"cwd alone", "", "/repo/nested", false},
		{"checkout containing cwd", "/repo", "/repo/nested", false},
		{"nested repo in worktree", wt + "/subrepo", "/repo", false},
		{"nested marker uses immediate parent", wt + "/.claude/worktrees/y", "/repo", false},
		{"empty name", "/repo/.claude/worktrees/", "/repo", false},
		{"double separator", "/repo/.claude/worktrees//x", "/repo", false},
		{"trailing separator", wt + "/", "/repo", false},
		{"parent traversal", "/else/../repo/.claude/worktrees/x", "/repo", false},
		{"current directory", "/repo/./.claude/worktrees/x", "/repo", false},
		{"dot name", "/repo/.claude/worktrees/.", "/repo", false},
		{"dotdot name", "/repo/.claude/worktrees/..", "/repo", false},
		{"home", "~/repo/.claude/worktrees/x", "~/repo", false},
		{"relative", "repo/.claude/worktrees/x", "repo", false},
		{"drive relative", "C:repo/.claude/worktrees/x", "C:repo", false},
		{"posix marker case", "/repo/.Claude/worktrees/x", "/repo", false},
		{"posix parent case", wt, "/Repo", false},
		{"drive", `c:\SRC\App\.CLAUDE\Worktrees\Agent`, "C:/src/app", true},
		{"unc", `\\SERVER\Share\App\.Claude\WORKTREES\X`, "//server/share/app", true},
		{"filesystem root", "/.claude/worktrees/x", "/", true},
		{"drive root", "c:/.Claude/Worktrees/X", `C:\`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := stopTurn("s", "p", tc.root, "09:00:00", "09:15:00")
			seg := &turn.Segments[0]
			seg.Cwd = "/repo/nested/.claude/worktrees/other/pkg"
			seg.RepoID = "recorded"
			if tc.root == "" {
				seg.RepoID = ""
			}
			in := model.Inputs{Turns: []model.Turn{turn}, Repos: []model.Repo{{ID: "catalog", Root: tc.catalog, Name: "parent"}}}
			if tc.root != "" {
				in.Repos = append(in.Repos, model.Repo{ID: seg.RepoID, Root: tc.root})
			}
			dm := Propose(reviewDay, time.UTC, in, reviewSettings())
			wantLane, wantRoot, wantCheckout := laneOf(seg), seg.RepoRoot, ""
			if tc.fold {
				wantLane, wantRoot, wantCheckout = "catalog", tc.catalog, tc.root
			}
			if len(dm.Lanes.Agents) != 1 {
				t.Fatalf("lanes %+v", dm.Lanes.Agents)
			}
			lane := dm.Lanes.Agents[0]
			if lane.Key != wantLane || lane.RepoRoot != wantRoot {
				t.Fatalf("lane (%q, %q), want (%q, %q)", lane.Key, lane.RepoRoot, wantLane, wantRoot)
			}
			for _, b := range lane.Blocks {
				if b.CheckoutRoot != wantCheckout {
					t.Errorf("%s checkout %q, want %q", b.Kind, b.CheckoutRoot, wantCheckout)
				}
			}
		})
	}
}

func TestFoldedBlocksKeepCheckoutChangesOnSameBranch(t *testing.T) {
	a, b := worktreeRoot, apiRoot+"/.claude/worktrees/second"
	turn := stopTurn("s", "p", a, "09:00:00", "09:20:00")
	turn.Segments[0].Branch = "feature"
	turn.Segments = append(turn.Segments, model.TurnSegment{At: at("09:10:00"), RepoRoot: b,
		RepoID: model.RepoIDForRoot(b), Cwd: b, Branch: "feature"})
	in := model.Inputs{Turns: []model.Turn{turn}, Repos: []model.Repo{{ID: "parent", Root: apiRoot}}}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != "parent" {
		t.Fatalf("lanes %+v", dm.Lanes.Agents)
	}
	for _, kind := range []model.ActivityBlockKind{model.ActivityTurn, model.ActivityAttention} {
		var paths []string
		for _, block := range dm.Lanes.Agents[0].Blocks {
			if block.Kind == kind {
				paths = append(paths, block.CheckoutRoot)
			}
		}
		if !slices.Equal(paths, []string{a, b}) {
			t.Errorf("%s paths %v", kind, paths)
		}
	}
}

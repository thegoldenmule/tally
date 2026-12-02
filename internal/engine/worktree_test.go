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
		Repos: []model.Repo{{ID: id, Root: root}},
		Rules: []model.Rule{rule("parent", 100, model.MatchRepo, id, "app", "")},
		Meetings: []model.CalendarOccurrence{{OccurrenceKey: "sync", Start: at("09:05:00"), End: at("09:25:00"),
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}}}
	s := reviewSettings()
	s.ParallelAttribution = model.AttributionSplitEven
	s.MeetingPrecedence = model.ClaudeOverMeeting // meeting_over_claude raises no card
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
	in.Turns[0].FilePaths = []string{`pkg\file.go`}
	dm = Propose(reviewDay, time.UTC, in, s)
	if got := dm.Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "glob" {
		t.Fatalf("relative Windows file path mapped to %q", got)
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
}

func TestWorktreeParentDirectoryRule(t *testing.T) {
	const root, checkout = "/src/app", "/elsewhere/app-feature"
	const remote = "https://example.org/team/app"
	parentID := model.RepoIDForRoot(root)
	turn := stopTurn("feature", "p", checkout, "09:00:00", "09:10:00")
	in := model.Inputs{Turns: []model.Turn{turn},
		Repos: []model.Repo{
			{ID: parentID, Root: root, RemoteURL: remote},
			{ID: turn.Segments[0].RepoID, Root: checkout, RemoteURL: remote},
		},
		Rules: []model.Rule{rule("app", 100, model.MatchDir, root, "P", "")}}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
	if len(lanes) != 1 || lanes[0].Key != parentID || len(lanes[0].Blocks) == 0 {
		t.Fatalf("want blocks in the parent lane, got %+v", lanes)
	}
	for _, b := range lanes[0].Blocks {
		if b.Key.ProjectID != "P" || b.CheckoutRoot != checkout {
			t.Errorf("worktree block lost its project or checkout: %+v", b)
		}
	}
}

func TestWorktreeIgnoreUsesRecordedRepo(t *testing.T) {
	turn := stopTurn("s", "p", worktreeRoot, "09:00:00", "10:00:00")
	childID := turn.Segments[0].RepoID
	in := model.Inputs{Turns: []model.Turn{turn},
		Repos: []model.Repo{{ID: "parent", Root: apiRoot, Ignored: true}, {ID: childID, Root: worktreeRoot}},
		Rules: []model.Rule{rule("checkout", 100, model.MatchRepo, childID, "project", "")}}
	s := reviewSettings()
	s.LeadIn, s.TailAfterStop = 0, 0
	dm := Propose(reviewDay, time.UTC, in, s)
	if len(dm.Proposals) != 1 || dm.Proposals[0].Key.ProjectID != "project" ||
		!dm.Proposals[0].Start.Equal(at("09:00:00")) || !dm.Proposals[0].End.Equal(at("10:00:00")) {
		t.Fatalf("unignored checkout should retain its hour: %+v", dm.Proposals)
	}
	// The home maps to no project, so the checkout's rule gives it its own lane.
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != childID || len(dm.Lanes.Agents[0].Blocks) != 2 {
		t.Fatalf("missing checkout turn or attention: %+v", dm.Lanes.Agents)
	}
	in.Repos[0].Ignored, in.Repos[1].Ignored = false, true
	dm = Propose(reviewDay, time.UTC, in, s)
	if len(dm.Proposals) != 0 || len(dm.Lanes.Agents) != 0 {
		t.Fatal("ignored checkout contributed activity")
	}
}

func TestWorktreeHashUsesLocalDaySegment(t *testing.T) {
	// Midnight in this zone falls at 06:00 UTC. The loader may include turns on either side.
	loc := time.FixedZone("UTC-6", -6*60*60)
	in := model.Inputs{Repos: []model.Repo{{ID: "parent", Root: apiRoot}}}
	s := reviewSettings()
	s.LeadIn, s.TailAfterStop = 0, 0
	// Hashes from main (60ce4c3) for the same padded inputs.
	for _, tc := range []struct {
		name, stop, switchRoot, mainHash string
		fold                             bool
	}{
		{"ended at 23:50", "05:50:00", "", "19ca54bb9c1daac3fc19c20903bf1840", false},
		{"touches midnight", "06:00:00", "", "1f263c8bd32cfa50f3065dd24e529c1e", false},
		{"changes to parent at midnight", "06:05:00", "06:00:00", "f7d751be1e7ba31263cbf3b34ae66c02", false},
		{"checkout crosses midnight", "06:05:00", "", "364db9b450cade28b776e9f19ec02262", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := stopTurn("s", "p", worktreeRoot, "05:45:00", tc.stop)
			if tc.switchRoot != "" {
				turn.Segments = append(turn.Segments, model.TurnSegment{At: at(tc.switchRoot), RepoRoot: apiRoot, RepoID: "parent"})
			}
			in.Turns = []model.Turn{turn}
			got := InputsHash(reviewDay, loc, in, s)
			if (got != tc.mainHash) != tc.fold {
				t.Errorf("hash %s, main encoding %s, want fold %v", got, tc.mainHash, tc.fold)
			}
			if dm := Propose(reviewDay, loc, in, s); dm.InputsHash != got {
				t.Errorf("proposal hash %s, cache hash %s", dm.InputsHash, got)
			}
		})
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
	// Activity in the parent or another checkout does not fold this checkout's SHA.
	for _, root := range []string{apiRoot, apiRoot + "/.claude/worktrees/sibling"} {
		in.Turns = []model.Turn{stopTurn("s", "p", root, "09:00:00", "10:00:00")}
		if got := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Commits; len(got) != len(in.Commits) {
			t.Errorf("activity only in %s lost a marker: %+v", root, got)
		}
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
		{"drive", `C:\src\App\.claude\worktrees\Agent`, "C:/src/App", true},
		{"drive case", `c:\src\App\.claude\worktrees\Agent`, "C:/src/App", false},
		{"drive parent case", `C:\SRC\App\.claude\worktrees\Agent`, "C:/src/App", false},
		{"drive marker case", `C:\src\App\.CLAUDE\worktrees\Agent`, "C:/src/App", false},
		{"unc", `\\SERVER\Share\App\.claude\worktrees\X`, "//SERVER/Share/App", true},
		{"unc case", `\\SERVER\Share\App\.claude\worktrees\X`, "//server/Share/App", false},
		{"filesystem root", "/.claude/worktrees/x", "/", true},
		{"drive root", "C:/.claude/worktrees/X", `C:\`, true},
		{"tilde name", "/repo/.claude/worktrees/~", "/repo", false},
		{"tilde-prefixed name", "/repo/.claude/worktrees/~user", "/repo", false},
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

func TestCaseDistinctCatalogParents(t *testing.T) {
	const root = `C:\Src\App`
	in := model.Inputs{Turns: []model.Turn{stopTurn("s", "p", root+`\.claude\worktrees\x`, "09:00:00", "10:00:00")},
		Repos: []model.Repo{{ID: "a", Root: "C:/Src/App"}, {ID: "z", Root: "C:/src/App"}}}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if got := dm.Lanes.Agents[0].Key; got != "a" {
		t.Errorf("folded into %s, want the exact parent a", got)
	}
}

func TestRecordedWindowsRulePaths(t *testing.T) {
	turn := stopTurn("s", "p", `\\HOST\share\App`, "09:00:00", "10:00:00")
	in := model.Inputs{Turns: []model.Turn{turn}, Rules: []model.Rule{
		rule("single-slash", 200, model.MatchDir, "/HOST/share/App", "posix", ""),
		rule("dir", 100, model.MatchDir, "//HOST/share/App", "unc", "")}}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if got := dm.Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "unc" {
		t.Errorf("recorded UNC directory mapped to %q", got)
	}
}

func TestWindowsDirTraversal(t *testing.T) {
	for _, volume := range []string{"C:", "//HOST/share"} {
		rules := compileRules([]model.Rule{
			rule("A", 100, model.MatchDir, volume+"/clients/A", "a", ""),
			rule("B", 100, model.MatchDir, volume+"/unused/../clients/B", "b", ""),
		})
		s := subject{cwd: volume + `/clients/A\..\B/./src`}
		if rules[0].matches(&s) || !rules[1].matches(&s) {
			t.Errorf("%s should match only B's directory rule", s.cwd)
		}
	}
}

func TestNestedWorktreeLanesAndCommits(t *testing.T) {
	inner := worktreeRoot + "/.claude/worktrees/inner"
	sibling := worktreeRoot + "/.claude/worktrees/sibling"
	in := model.Inputs{}
	for _, root := range []string{apiRoot, worktreeRoot, inner, sibling} {
		id := model.RepoIDForRoot(root)
		in.Repos = append(in.Repos, model.Repo{ID: id, Root: root})
		in.Turns = append(in.Turns, stopTurn(id, "p", root, "09:00:00", "09:15:00"))
		in.Commits = append(in.Commits, model.Commit{RepoID: id, SHA: "shared", AuthorTime: at("09:10:00")})
	}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes
	var roots, markers []string
	for _, lane := range lanes.Agents {
		roots = append(roots, lane.RepoRoot)
		for _, b := range lane.Blocks {
			if b.SessionID == model.RepoIDForRoot(inner) && b.CheckoutRoot != "" {
				t.Errorf("inner %s block folded into %s", b.Kind, lane.RepoRoot)
			}
		}
	}
	for _, marker := range lanes.Commits {
		markers = append(markers, marker.RepoID)
	}
	if len(roots) != 3 || len(markers) != 3 {
		t.Errorf("want three lanes and shared SHA markers, got lanes %v and markers %v", roots, markers)
	}
	for _, root := range []string{apiRoot, inner, sibling} {
		if !slices.Contains(roots, root) || !slices.Contains(markers, model.RepoIDForRoot(root)) {
			t.Errorf("missing lane or shared SHA marker for %s", root)
		}
	}
}

func TestRemoteKey(t *testing.T) {
	const gh = "github.com/acme/api"
	for _, tc := range []struct{ in, want string }{
		{"git@github.com:acme/api.git", gh},
		{"git@github.com:Acme/API", gh},
		{"github-work:acme/api.git", "github-work/acme/api"},
		{"github.com:acme/api", gh},
		{"https://github.com/acme/api.git", gh},
		{"https://github.com/acme/api/", gh},
		{"ssh://git@github.com:22/acme/api.git", gh},
		{"ssh://git@GitHub.com/acme/api", gh},
		{"https://gitlab.com/acme/api.git", "gitlab.com/acme/api"},
		{"/srv/git/api.git", "file:/srv/git/api"},
		{"/x/api", "file:/x/api"},
		{"/x/api/.git/", "file:/x/api"},
		{"/x/api/.git", "file:/x/api"},
		{"file:///srv/git/api.git", "file:/srv/git/api"},
		{`C:\git\API.git`, "file:c:/git/api"},
		{`C:\git\API\.git\`, "file:c:/git/api"},
		{"../api", ""},
		{"/srv/../git/api", ""},
		{"", ""},
		{"https://github.com/", ""},
	} {
		if got := remoteKey(tc.in); got != tc.want {
			t.Errorf("remoteKey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCheckoutsOfOneRemoteShareALane(t *testing.T) {
	const (
		feature = "/Users/me/src/acme-api-feature"         // git worktree add ../acme-api-feature
		codex   = "/Users/me/.codex/worktrees/a1/acme-api" // a Codex worktree: shorter than the main checkout
		clone   = "/Users/me/old/checkouts/acme-api"       // a second clone
		mainDir = "/Users/me/src/clients/acme/acme-api"
		bare    = "/Users/me/scratch/acme-api" // no remote
	)
	remotes := map[string]string{
		mainDir: "git@github.com:acme/api.git", feature: "git@github.com:acme/api.git",
		codex: "https://github.com/acme/api", clone: "ssh://git@github.com/Acme/api.git",
		webRoot: "git@github.com:acme/web.git", bare: "",
	}
	all := []string{mainDir, feature, codex, clone, webRoot, bare}
	build := func(active ...string) model.Inputs {
		in := model.Inputs{}
		for _, root := range all {
			id := model.RepoIDForRoot(root)
			first := at("08:00:00") // the main checkout came first; the codex worktree has no first-seen time
			if root != mainDir {
				first = at("08:30:00")
			}
			if root == codex {
				first = time.Time{}
			}
			in.Repos = append(in.Repos, model.Repo{ID: id, Root: root, RemoteURL: remotes[root], FirstSeen: first})
			in.Commits = append(in.Commits, model.Commit{RepoID: id, SHA: "shared", AuthorTime: at("09:10:00")})
		}
		for i, root := range active {
			in.Turns = append(in.Turns, stopTurn(root, "p", root, "09:00:00", "09:15:00"))
			in.Turns[i].Segments[0].Branch = "b" + root
		}
		return in
	}
	mainID := model.RepoIDForRoot(mainDir)

	dm := Propose(reviewDay, time.UTC, build(feature, codex, clone, webRoot, bare), reviewSettings())
	lanes := map[string]model.ActivityLane{}
	for _, l := range dm.Lanes.Agents {
		lanes[l.Key] = l
	}
	if len(lanes) != 3 {
		t.Fatalf("want main, web and the remote-less checkout, got %+v", dm.Lanes.Agents)
	}
	home, ok := lanes[mainID]
	if !ok || home.RepoRoot != mainDir {
		t.Fatalf("checkouts did not share the main checkout's lane: %+v", dm.Lanes.Agents)
	}
	var checkouts []string
	for _, b := range home.Blocks {
		if b.Kind == model.ActivityTurn {
			checkouts = append(checkouts, b.CheckoutRoot)
			if b.CheckoutRepoID != model.RepoIDForRoot(b.CheckoutRoot) || b.Branch != "b"+b.CheckoutRoot {
				t.Errorf("folded block lost its checkout or branch: %+v", b)
			}
		}
	}
	slices.Sort(checkouts)
	if want := []string{codex, clone, feature}; !slices.Equal(checkouts, want) {
		t.Errorf("checkouts %v, want %v", checkouts, want)
	}
	for _, root := range []string{webRoot, bare} {
		if l, ok := lanes[model.RepoIDForRoot(root)]; !ok || l.RepoRoot != root {
			t.Errorf("%s lost its own lane", root)
		}
	}
	// The shared SHA shows once for the folded checkouts, as the home repo's; web and the
	// remote-less checkout keep theirs, and so does the main checkout's own copy.
	var markers []string
	for _, m := range dm.Lanes.Commits {
		markers = append(markers, m.RepoID)
	}
	slices.Sort(markers)
	want := []string{mainID, model.RepoIDForRoot(webRoot), model.RepoIDForRoot(bare)}
	slices.Sort(want)
	if !slices.Equal(markers, want) {
		t.Errorf("markers %v, want %v", markers, want)
	}

	// Activity in the home checkout itself stays unfolded.
	dm = Propose(reviewDay, time.UTC, build(mainDir), reviewSettings())
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != mainID || dm.Lanes.Agents[0].Blocks[0].CheckoutRoot != "" {
		t.Fatalf("home checkout: %+v", dm.Lanes.Agents)
	}
	// A rule on a checkout still wins over the home repo's rule.
	in := build(clone)
	in.Rules = []model.Rule{
		rule("home", 200, model.MatchRepo, mainID, "home", ""),
		rule("clone", 100, model.MatchRepo, model.RepoIDForRoot(clone), "clone", ""),
	}
	if got := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "clone" {
		t.Errorf("checkout rule: got %q", got)
	}
	in.Rules = in.Rules[:1]
	if got := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents[0].Blocks[0].Key.ProjectID; got != "home" {
		t.Errorf("home repo rule: got %q", got)
	}
	// An ignored checkout keeps its time out of the shared lane.
	in = build(clone, mainDir)
	for i := range in.Repos {
		in.Repos[i].Ignored = in.Repos[i].Root == clone
	}
	dm = Propose(reviewDay, time.UTC, in, reviewSettings())
	for _, b := range dm.Lanes.Agents[0].Blocks {
		if b.CheckoutRoot == clone {
			t.Errorf("ignored checkout's time shown: %+v", b)
		}
	}
	// With the earliest checkout ignored, the clone's activity folds into feature.
	in = build(clone)
	for i := range in.Repos {
		in.Repos[i].Ignored = in.Repos[i].Root == mainDir
	}
	dm = Propose(reviewDay, time.UTC, in, reviewSettings())
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != model.RepoIDForRoot(feature) || dm.Lanes.Agents[0].RepoRoot != feature {
		t.Fatalf("want the clone's activity in %s, got %+v", feature, dm.Lanes.Agents)
	}
}

// A checkout folded into its home maps as the home does, so a lane is one project. A rule
// that covers the home as well (a catch-all directory, say) does not split the checkout off;
// only a rule for the checkout alone does, and then the checkout keeps its own lane.
func TestFoldedCheckoutMapsAsItsHome(t *testing.T) {
	const (
		home  = "/Users/me/projects/oci/ai-training-fed"
		clone = "/Users/me/projects/oci/automode-test"
	)
	homeID, cloneID := model.RepoIDForRoot(home), model.RepoIDForRoot(clone)
	build := func(rules ...model.Rule) model.Inputs {
		in := model.Inputs{Rules: rules, Repos: []model.Repo{
			{ID: homeID, Root: home, RemoteURL: "git@github.com:oci/ai-training-fed.git", FirstSeen: at("08:00:00")},
			{ID: cloneID, Root: clone, RemoteURL: "git@github.com:oci/ai-training-fed.git", FirstSeen: at("08:30:00")},
		}}
		for _, root := range []string{home, clone} {
			in.Commits = append(in.Commits, model.Commit{RepoID: model.RepoIDForRoot(root), SHA: "shared", AuthorTime: at("09:20:00")})
		}
		in.Turns = []model.Turn{stopTurn("h", "p1", home, "09:00:00", "09:15:00"), stopTurn("c", "p2", clone, "09:30:00", "09:45:00")}
		in.Interactions = promptsOf(in.Turns...)
		return in
	}
	projects := func(l model.ActivityLane) []string {
		var out []string
		for _, b := range l.Blocks {
			if !slices.Contains(out, b.Key.ProjectID) {
				out = append(out, b.Key.ProjectID)
			}
		}
		slices.Sort(out)
		return out
	}
	homeRule := rule("home", 105, model.MatchDir, home, "fed", "")
	catchAll := rule("all", 10, model.MatchDir, "/Users/me", "internal", "")

	dm := Propose(reviewDay, time.UTC, build(homeRule, catchAll), reviewSettings())
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].Key != homeID {
		t.Fatalf("want the clone folded into its home, got %+v", dm.Lanes.Agents)
	}
	if got := projects(dm.Lanes.Agents[0]); !slices.Equal(got, []string{"fed"}) {
		t.Fatalf("a catch-all rule split the folded clone off its home's project: %v", got)
	}

	// Tied catch-alls that cover the home as well do not leave the clone unmapped in the home's lane.
	dm = Propose(reviewDay, time.UTC, build(homeRule, catchAll, rule("all2", 10, model.MatchDir, "/Users/me/projects", "other", "")), reviewSettings())
	if len(dm.Lanes.Agents) != 1 || !slices.Equal(projects(dm.Lanes.Agents[0]), []string{"fed"}) {
		t.Fatalf("tied catch-alls: %+v", dm.Lanes.Agents)
	}
	// An absolute file glob on the clone's folder singles the clone out, like a directory rule.
	glob := build(homeRule, catchAll, rule("abs", 200, model.MatchPathGlob, clone+"/**", "other", ""))
	glob.Turns[1].FilePaths = []string{clone + "/x.go"}
	dm = Propose(reviewDay, time.UTC, glob, reviewSettings())
	if len(dm.Lanes.Agents) != 2 {
		t.Fatalf("absolute clone glob should split the clone off: %+v", dm.Lanes.Agents)
	}
	// A relative glob matches the same edit made in the home, so the clone maps as the home would.
	glob = build(homeRule, catchAll, rule("rel", 200, model.MatchPathGlob, "docs/**", "docs", ""))
	glob.Turns[1].FilePaths = []string{clone + "/docs/a.md"}
	dm = Propose(reviewDay, time.UTC, glob, reviewSettings())
	if len(dm.Lanes.Agents) != 1 || !slices.Equal(projects(dm.Lanes.Agents[0]), []string{"docs", "fed"}) {
		t.Fatalf("relative glob: %+v", dm.Lanes.Agents)
	}

	// An absolute glob on the home's folder maps the clone's same edit as it maps the home's.
	glob = build(homeRule, catchAll, rule("homeabs", 200, model.MatchPathGlob, home+"/docs/**", "docs", ""))
	glob.Turns[1].FilePaths = []string{clone + "/docs/a.md"}
	dm = Propose(reviewDay, time.UTC, glob, reviewSettings())
	if len(dm.Lanes.Agents) != 1 || !slices.Equal(projects(dm.Lanes.Agents[0]), []string{"docs", "fed"}) {
		t.Fatalf("absolute home glob: %+v", dm.Lanes.Agents)
	}

	// A rule for the clone alone that names the same project keeps it folded.
	dm = Propose(reviewDay, time.UTC, build(homeRule, catchAll, rule("same", 50, model.MatchDir, clone, "fed", "")), reviewSettings())
	if len(dm.Lanes.Agents) != 1 || !slices.Equal(projects(dm.Lanes.Agents[0]), []string{"fed"}) {
		t.Fatalf("same-project checkout rule: %+v", dm.Lanes.Agents)
	}

	// A rule for the clone alone that names another project gives it its own lane.
	dm = Propose(reviewDay, time.UTC, build(homeRule, catchAll, rule("other", 50, model.MatchDir, clone, "other", "")), reviewSettings())
	lanes := map[string]model.ActivityLane{}
	for _, l := range dm.Lanes.Agents {
		lanes[l.Key] = l
	}
	if len(lanes) != 2 || !slices.Equal(projects(lanes[homeID]), []string{"fed"}) || !slices.Equal(projects(lanes[cloneID]), []string{"other"}) {
		t.Fatalf("want a lane per project, got %+v", dm.Lanes.Agents)
	}
	if l := lanes[cloneID]; l.RepoRoot != clone || l.Blocks[0].CheckoutRoot != "" {
		t.Fatalf("the clone's own lane should not read as folded: %+v", l)
	}
	var markers []string
	for _, m := range dm.Lanes.Commits {
		markers = append(markers, m.RepoID)
	}
	slices.Sort(markers)
	want := []string{homeID, cloneID}
	slices.Sort(want)
	if !slices.Equal(markers, want) {
		t.Errorf("each lane keeps its own commit marker: got %v, want %v", markers, want)
	}
}

func TestAgentWorktreeOfACloneFoldsIntoTheHomeRepo(t *testing.T) {
	const clone = "/Users/me/old/acme-api"
	wt := clone + "/.claude/worktrees/agent"
	in := model.Inputs{
		Repos: []model.Repo{
			{ID: model.RepoIDForRoot(apiRoot), Root: apiRoot, RemoteURL: "git@github.com:acme/api.git", FirstSeen: at("08:00:00")},
			{ID: model.RepoIDForRoot(clone), Root: clone, RemoteURL: "git@github.com:acme/api.git", FirstSeen: at("08:30:00")},
		},
		Turns: []model.Turn{stopTurn("s", "p", wt, "09:00:00", "09:15:00")},
	}
	dm := Propose(reviewDay, time.UTC, in, reviewSettings())
	if len(dm.Lanes.Agents) != 1 || dm.Lanes.Agents[0].RepoRoot != apiRoot || dm.Lanes.Agents[0].Blocks[0].CheckoutRoot != wt {
		t.Fatalf("lanes %+v", dm.Lanes.Agents)
	}
}

func TestHomeRepoOrder(t *testing.T) {
	early, late := at("08:00:00"), at("09:00:00")
	for _, tc := range []struct {
		name string
		a, b model.Repo
	}{
		{"non-ignored linked worktree before ignored main", model.Repo{Root: "/feature", MainRoot: "/main"},
			model.Repo{Root: "/main", MainRoot: "/main", Ignored: true}},
		{"known main before unknown checkout outside agent folders", model.Repo{Root: `C:\h\.codex\worktrees\1\api`, MainRoot: "C:/h/.codex/worktrees/1/api", FirstSeen: late},
			model.Repo{Root: "C:/api", FirstSeen: early}},
		{"non-ignored agent worktree", model.Repo{ID: "z", Root: "/h/.codex/worktrees/1/api", FirstSeen: late},
			model.Repo{ID: "a", Root: "/api", FirstSeen: early, Ignored: true}},
		{"outside agent worktree", model.Repo{ID: "z", Root: "/a/very/long/path/api", FirstSeen: late},
			model.Repo{ID: "a", Root: "/h/.codex/worktrees/1/api", FirstSeen: early}},
		{"claude worktree", model.Repo{ID: "z", Root: "/x/api-long", FirstSeen: late},
			model.Repo{ID: "a", Root: "/x/api/.claude/worktrees/w", FirstSeen: early}},
		{"first seen", model.Repo{ID: "z", Root: "/a/long/api", FirstSeen: early}, model.Repo{ID: "a", Root: "/b/api", FirstSeen: late}},
		{"known first seen", model.Repo{ID: "z", Root: "/a/long/api", FirstSeen: late}, model.Repo{ID: "a", Root: "/b/api"}},
		{"shorter root", model.Repo{ID: "z", Root: "/b/api"}, model.Repo{ID: "a", Root: "/a/long/api"}},
		{"lower root", model.Repo{ID: "z", Root: "/a/api"}, model.Repo{ID: "a", Root: "/b/api"}},
		{"lower id", model.Repo{ID: "a", Root: "/a/api"}, model.Repo{ID: "b", Root: "/a/api"}},
	} {
		if !homeRepo(tc.a, tc.b, nil) || homeRepo(tc.b, tc.a, nil) {
			t.Errorf("%s: want %s before %s", tc.name, tc.a.Root, tc.b.Root)
		}
	}
}

func TestMainRootCheckoutLanes(t *testing.T) {
	const main = "/repos/project"
	const feature = "/work/feature"
	const clone = "/elsewhere/clone"
	const remote = "git@github.com:acme/api.git"
	for _, tc := range []struct {
		name  string
		repos []model.Repo
		want  string
	}{
		{"remote-less worktree seen first", []model.Repo{
			{Root: main, MainRoot: main, FirstSeen: at("08:15:00")},
			{Root: feature, MainRoot: main, FirstSeen: at("08:00:00")},
		}, main},
		{"worktree and clone connected through main", []model.Repo{
			{Root: main, MainRoot: main, RemoteURL: remote, FirstSeen: at("08:15:00")},
			{Root: feature, MainRoot: main, FirstSeen: at("08:00:00")},
			{Root: clone, MainRoot: clone, RemoteURL: remote, FirstSeen: at("08:30:00")},
		}, main},
		{"linked worktree identifies legacy main", []model.Repo{
			{Root: feature, MainRoot: main, FirstSeen: at("08:00:00")},
			{Root: main, FirstSeen: at("08:15:00")},
		}, main},
		{"unknown main falls back to first seen", []model.Repo{
			{Root: main, RemoteURL: remote, FirstSeen: at("08:15:00")},
			{Root: feature, RemoteURL: remote, FirstSeen: at("08:00:00")},
		}, feature},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := model.Inputs{Repos: tc.repos}
			for i, repo := range in.Repos {
				in.Repos[i].ID = model.RepoIDForRoot(repo.Root)
				in.Turns = append(in.Turns, stopTurn(repo.Root, "p", repo.Root, "09:00:00", "09:15:00"))
			}
			lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
			if len(lanes) != 1 || lanes[0].RepoRoot != tc.want || lanes[0].Key != model.RepoIDForRoot(tc.want) {
				t.Fatalf("want one lane under %s, got %+v", tc.want, lanes)
			}
		})
	}
}

func TestReusedMainRootKeepsSeparateLanes(t *testing.T) {
	in := model.Inputs{Repos: []model.Repo{
		{Root: "/old-feature", MainRoot: "/src/a"},
		{Root: "/src/a", MainRoot: "/src/b"},
		{Root: "/src/b", MainRoot: "/src/b"},
	}}
	for i, repo := range in.Repos {
		in.Repos[i].ID = model.RepoIDForRoot(repo.Root)
		in.Turns = append(in.Turns, stopTurn(repo.Root, "p", repo.Root, "09:00:00", "09:15:00"))
	}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
	var homes []string
	for _, lane := range lanes {
		homes = append(homes, lane.RepoRoot)
	}
	slices.Sort(homes)
	if !slices.Equal(homes, []string{"/old-feature", "/src/b"}) {
		t.Fatalf("lane homes = %v, want /old-feature and /src/b", homes)
	}
}

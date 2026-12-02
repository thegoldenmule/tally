package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

const scratchSession = "1c974be7-9c71-4c97-9ab9-7f208455a3d3"
const scratchDir = "/private/tmp/claude-501/-src-my-app/" + scratchSession + "/scratchpad/wiki"

func TestParseScratchPath(t *testing.T) {
	for _, p := range []string{
		scratchDir,
		"/claude-0/-src-my-app/" + scratchSession,
		"/var/folders/7d/xyz/T/claude-501/-src-my-app/" + scratchSession + "/backend",
		`C:\Temp\claude-12\-src-my-app\` + strings.ToUpper(scratchSession) + `\wiki`,
		`\\host\share\claude-12\-src-my-app\` + scratchSession,
	} {
		if ref, ok := parseScratchPath(p); !ok || ref.slug != "-src-my-app" || ref.session != scratchSession {
			t.Errorf("parseScratchPath(%q) = %+v, %v", p, ref, ok)
		}
	}
	for _, p := range []string{
		"tmp" + scratchDir, "." + scratchDir, "/tmp/.." + scratchDir,
		"/tmp/claude-501/-src-my-app/scratchpad/wiki",
		strings.Replace(scratchDir, "-src-my-app", "src-my-app", 1),
		strings.Replace(scratchDir, "501", "501x", 1),
		strings.Replace(scratchDir, "claude-", "myclaude-", 1),
		strings.Replace(scratchDir, scratchSession, scratchSession+"a", 1),
		strings.Replace(scratchDir, scratchSession, strings.ReplaceAll(scratchSession, "-", ""), 1),
		"//claude-501/-src-my-app/" + scratchSession + "/wiki",
	} {
		if ref, ok := parseScratchPath(p); ok {
			t.Errorf("unexpected scratch path %q: %+v", p, ref)
		}
	}
}

func scratchTurn(prompt, start, end string) model.Turn {
	t := stopTurn("codex", prompt, scratchDir, start, end)
	t.Agent = model.AgentCodex
	t.Segments[0].RepoID, t.Segments[0].RepoRoot = "", ""
	return t
}

func TestScratchpadLanes(t *testing.T) {
	const project = "/src/my.app"
	const home = "/home/app"
	const other = "/session/checkout"
	const remote = "https://example.org/team/app"
	for _, tc := range []struct {
		name, sessionRoot, wantRoot string
		catalog, clone, dirRule     bool
	}{
		{name: "session takes precedence over matching slug", sessionRoot: other, wantRoot: other, catalog: true},
		{name: "session checkout resolves to home", sessionRoot: project, wantRoot: home, catalog: true},
		{name: "absent session resolves by slug to home", wantRoot: home, catalog: true},
		{name: "scratch-only session resolves by slug to home", sessionRoot: scratchDir, wantRoot: home, catalog: true},
		{name: "scratch clone with its own remote", sessionRoot: other, wantRoot: other, clone: true},
		{name: "unknown owner keeps directory lane"},
		// A rule for the scratch folder alone that names another project keeps it out of the
		// owner's lane: a lane is one project.
		{name: "recorded directory rule wins", sessionRoot: other, dirRule: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := scratchTurn("child", "09:10:00", "09:20:00")
			in := model.Inputs{}
			seg := &child.Segments[0]
			if tc.clone {
				seg.RepoRoot, seg.Cwd = scratchDir, scratchDir+"/src"
				seg.RepoID = model.RepoIDForRoot(seg.RepoRoot)
				in.Repos = append(in.Repos, model.Repo{ID: seg.RepoID, Root: scratchDir, RemoteURL: "https://example.org/wiki"})
			}
			if tc.catalog {
				for _, root := range []string{project, home} {
					in.Repos = append(in.Repos, model.Repo{ID: model.RepoIDForRoot(root), Root: root, RemoteURL: remote, MainRoot: home})
				}
			}
			if tc.sessionRoot != "" {
				in.Turns = append(in.Turns, stopTurn(scratchSession, "owner", tc.sessionRoot, "09:00:00", "09:05:00"))
			}
			in.Turns = append(in.Turns, child)
			wantLane, checkout, wantProject := model.DirKey(scratchDir), "", ""
			if tc.wantRoot != "" {
				wantLane, checkout, wantProject = model.RepoIDForRoot(tc.wantRoot), scratchDir, "owner-project"
			}
			if tc.dirRule {
				in.Rules = []model.Rule{rule("owner", 200, model.MatchDir, tc.sessionRoot, "owner-project", ""),
					rule("scratch", 10, model.MatchDir, scratchDir, "scratch-project", "")}
				wantProject = "scratch-project"
			} else if tc.wantRoot != "" {
				in.Rules = []model.Rule{rule("owner", 200, model.MatchRepo, wantLane, "owner-project", "")}
			}
			lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
			// The owner's own turn has a lane too when the scratch folder keeps its own.
			if tc.dirRule {
				lanes = slices.DeleteFunc(lanes, func(l model.ActivityLane) bool { return l.Key == model.RepoIDForRoot(tc.sessionRoot) })
			}
			if len(lanes) != 1 || lanes[0].Key != wantLane || lanes[0].RepoRoot != tc.wantRoot {
				t.Fatalf("want lane (%q, %q), got %+v", wantLane, tc.wantRoot, lanes)
			}
			kinds := map[model.ActivityBlockKind]bool{}
			for _, b := range lanes[0].Blocks {
				if b.SessionID == child.SessionID {
					kinds[b.Kind] = true
					if b.CheckoutRoot != checkout || b.CheckoutRepoID != seg.RepoID || b.Key.ProjectID != wantProject {
						t.Errorf("child block lost its checkout or mapping: %+v", b)
					}
				}
			}
			if !kinds[model.ActivityTurn] || !kinds[model.ActivityAttention] {
				t.Errorf("missing child blocks: %v", kinds)
			}
		})
	}
}

func TestScratchOwnerFollowsSessionLocation(t *testing.T) {
	owner := stopTurn(scratchSession, "owner", "/a", "09:00:00", "10:00:00")
	owner.Segments = append(owner.Segments,
		model.TurnSegment{At: at("09:30:00"), Cwd: "/b", RepoRoot: "/b", RepoID: "b"},
		model.TurnSegment{At: at("09:35:00"), Cwd: scratchDir},
		model.TurnSegment{At: at("09:38:00"), Cwd: "/b/pkg", RepoRoot: "/b", RepoID: "b"})
	impostor := stopTurn(scratchSession, "unrelated", "/wrong", "09:36:00", "09:37:00")
	impostor.Agent = model.AgentCodex
	in := model.Inputs{Turns: []model.Turn{owner, impostor,
		scratchTurn("early", "08:30:00", "08:40:00"),
		scratchTurn("first", "09:10:00", "09:15:00"),
		scratchTurn("change", "09:30:00", "09:32:00"),
		scratchTurn("last", "09:40:00", "09:45:00")},
		Rules: []model.Rule{rule("pkg", 100, model.MatchDir, "/b/pkg", "pkg", "")}}
	want := map[string]string{"early": "/b", "first": "/a", "change": "/b", "last": "/b"}
	wantProject := map[string]string{"early": "pkg", "last": "pkg"}
	for _, lane := range Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents {
		for _, b := range lane.Blocks {
			if b.Kind == model.ActivityTurn && b.SessionID == "codex" {
				if lane.RepoRoot != want[b.PromptID] || b.CheckoutRoot != scratchDir {
					t.Errorf("prompt %s in %q with checkout %q, want %q", b.PromptID, lane.RepoRoot, b.CheckoutRoot, want[b.PromptID])
				}
				if b.Key.ProjectID != wantProject[b.PromptID] {
					t.Errorf("prompt %s mapped to %q, want %q", b.PromptID, b.Key.ProjectID, wantProject[b.PromptID])
				}
				delete(want, b.PromptID)
			}
		}
	}
	if len(want) != 0 {
		t.Errorf("missing prompts %v", want)
	}
}

func TestScratchOwnerDirectoryRule(t *testing.T) {
	const root = "/Users/jordanb/projects/oci/oci-ai-plat"
	owner := stopTurn(scratchSession, "owner", root, "09:00:00", "09:05:00")
	child := scratchTurn("child", "09:10:00", "09:15:00")
	in := model.Inputs{Turns: []model.Turn{owner, child},
		Rules: []model.Rule{rule("home", 100, model.MatchDir, "/Users/jordanb", "P", "")}}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
	if len(lanes) != 1 || lanes[0].Key != owner.Segments[0].RepoID {
		t.Fatalf("want one owner lane, got %+v", lanes)
	}
	want := model.ProjectKey{ProjectID: "P"}
	seen := map[model.Agent]bool{}
	for _, b := range lanes[0].Blocks {
		seen[b.Agent] = true
		if b.Key != want {
			t.Errorf("%s %s block has key %+v, want %+v", b.Agent, b.Kind, b.Key, want)
		}
	}
	if !seen[model.AgentClaude] || !seen[model.AgentCodex] {
		t.Errorf("missing agent blocks: %v", seen)
	}
}

func TestScratchOwnerOutsideGit(t *testing.T) {
	owner := stopTurn(scratchSession, "owner", "/notes", "09:30:00", "09:40:00")
	owner.Segments[0].RepoID, owner.Segments[0].RepoRoot = "", ""
	child := scratchTurn("early", "09:00:00", "09:10:00")
	in := model.Inputs{Turns: []model.Turn{owner, child},
		Rules: []model.Rule{rule("notes", 100, model.MatchDir, "/notes", "P", "")}}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes.Agents
	if len(lanes) != 1 || lanes[0].Key != model.DirKey("/notes") || lanes[0].Label != "/notes" || lanes[0].RepoRoot != "" ||
		lanes[0].Blocks[0].CheckoutRoot != scratchDir || lanes[0].Blocks[0].Key.ProjectID != "P" {
		t.Fatalf("want owner's directory lane, got %+v", lanes)
	}
}

func TestScratchSlugTieAndHash(t *testing.T) {
	child := scratchTurn("child", "09:10:00", "09:20:00")
	in := model.Inputs{Turns: []model.Turn{child}, Repos: []model.Repo{
		{ID: "a", Root: "/src/my.app"}, {ID: "z", Root: "/src/my_app", FirstSeen: at("08:00:00")},
	}}
	s := reviewSettings()
	dm := Propose(reviewDay, time.UTC, in, s)
	if got := dm.Lanes.Agents[0].Key; got != "z" {
		t.Fatalf("slug collision chose %s, want earliest known repo z", got)
	}
	// Hash identical inputs with and without the computed fold so the tag
	// itself (rather than the owner turn or catalogue row) accounts for the change.
	r := newRun(reviewDay, time.UTC, in, s)
	r.parents = nil
	if h := InputsHash(reviewDay, time.UTC, in, s); dm.InputsHash != h || r.inputsHash(false) == h {
		t.Errorf("day hash %s, cache hash %s, unfolded %s", dm.InputsHash, h, r.inputsHash(false))
	}
}

func TestScratchCloneCommitsAndIgnore(t *testing.T) {
	const owner = "/src/my.app"
	child := stopTurn("codex", "child", scratchDir, "09:10:00", "09:20:00")
	child.Agent = model.AgentCodex
	child.Segments[0].Cwd = "/linked/wiki" // only the recorded repo root identifies the scratchpad
	childID := child.Segments[0].RepoID
	main := commit(owner, "2026-11-03T09:10:00Z", "main observation")
	clone := main
	clone.RepoID, clone.Subject = childID, "scratch observation"
	in := model.Inputs{Turns: []model.Turn{child}, Commits: []model.Commit{main, clone},
		Repos: []model.Repo{{ID: main.RepoID, Root: owner}, {ID: childID, Root: scratchDir}}}
	lanes := Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes
	if len(lanes.Commits) != 1 || lanes.Commits[0].RepoID != main.RepoID {
		t.Fatalf("expected the parent's copy of the shared commit, got %+v", lanes.Commits)
	}
	in.Repos[0].Ignored = true
	lanes = Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes
	if len(lanes.Agents) != 1 || lanes.Agents[0].Key != main.RepoID || lanes.Agents[0].Blocks[0].CheckoutRoot != scratchDir {
		t.Fatalf("ignoring the owner hid the scratch checkout: %+v", lanes.Agents)
	}
	in.Repos[0].Ignored, in.Repos[1].Ignored = false, true
	lanes = Propose(reviewDay, time.UTC, in, reviewSettings()).Lanes
	if len(lanes.Agents) != 0 {
		t.Fatalf("ignored scratch checkout contributed activity: %+v", lanes.Agents)
	}
}

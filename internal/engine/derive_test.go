package engine

import (
	"bytes"
	"cmp"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/spool"
)

// This file is a reference implementation of the "How inputs.json is
// derived from spool/" rules in testdata/fixtures/days/README.md. The
// fixture generator uses it, and TestDeriveMatchesFixtures checks it against
// every scenario, so spool/ and inputs.json can never drift apart.

type derivePayload struct {
	SessionID        string         `json:"session_id"`
	Cwd              string         `json:"cwd"`
	HookEventName    string         `json:"hook_event_name"`
	PromptID         string         `json:"prompt_id"`
	Source           string         `json:"source"`
	Reason           string         `json:"reason"`
	NotificationType string         `json:"notification_type"`
	AgentType        *string        `json:"agent_type"`
	ToolInput        map[string]any `json:"tool_input"`
}

type derived struct {
	Turns        []model.Turn        `json:"turns"`
	Interactions []model.Interaction `json:"interactions"`
	Repos        []model.Repo        `json:"repos"`
}

func readSpool(t testing.TB, dir string) []*spool.Record {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "spool", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	var recs []*spool.Record
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r, err := spool.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		recs = append(recs, r)
	}
	return recs
}

// deriveInputs applies the README derivation rules to spool records.
func deriveInputs(t testing.TB, recs []*spool.Record) derived {
	t.Helper()
	recs = slices.Clone(recs)
	slices.SortStableFunc(recs, func(a, b *spool.Record) int {
		return cmp.Or(a.ReceivedAt.Compare(b.ReceivedAt), cmp.Compare(a.ID, b.ID))
	})
	type tkey struct{ s, p string }
	turns := map[tkey]*model.Turn{}
	var order []tkey
	files := map[tkey]map[string]bool{}
	type seen struct{ first, last time.Time }
	repos := map[string]*seen{}
	var repoOrder []string
	out := derived{Turns: []model.Turn{}, Interactions: []model.Interaction{}, Repos: []model.Repo{}}

	for _, r := range recs {
		var p derivePayload
		if err := json.Unmarshal(r.Payload, &p); err != nil {
			t.Fatal(err)
		}
		at := r.ReceivedAt.UTC()
		var repoID string
		if r.Git != nil {
			repoID = model.RepoIDForRoot(r.Git.RepoRoot)
			if s := repos[r.Git.RepoRoot]; s == nil {
				repos[r.Git.RepoRoot] = &seen{at, at}
				repoOrder = append(repoOrder, r.Git.RepoRoot)
			} else {
				s.last = at
			}
		}
		segAt := func() model.TurnSegment {
			seg := model.TurnSegment{At: at, Cwd: p.Cwd}
			if r.Git != nil {
				seg.RepoID, seg.RepoRoot, seg.Branch = repoID, r.Git.RepoRoot, r.Git.Branch
			}
			return seg
		}
		inter := func(kind model.InteractionKind, detail string) {
			out.Interactions = append(out.Interactions, model.Interaction{
				SessionID: p.SessionID, At: at, Kind: kind, Detail: detail, PromptID: p.PromptID, Cwd: p.Cwd, RepoID: repoID,
			})
		}
		k := tkey{p.SessionID, p.PromptID}
		live := func() *model.Turn { // the turn a heartbeat belongs to, if it has not ended
			if tu := turns[k]; tu != nil && tu.EndedAt == nil {
				return tu
			}
			return nil
		}
		switch p.HookEventName {
		case "UserPromptSubmit":
			inter(model.InteractionPrompt, "")
			turns[k] = &model.Turn{
				SessionID: p.SessionID, PromptID: p.PromptID, PromptAt: at, LastHeartbeatAt: at,
				Attended: r.Env["CLAUDE_CODE_SESSION_ATTENDED"] == "1", Segments: []model.TurnSegment{segAt()},
				FilePaths: []string{}, Source: "hook",
			}
			files[k] = map[string]bool{}
			order = append(order, k)
		case "SessionStart":
			inter(model.InteractionSessionStart, p.Source)
		case "SessionEnd":
			inter(model.InteractionSessionEnd, p.Reason)
		case "Notification":
			switch p.NotificationType {
			case "idle_prompt":
				inter(model.InteractionIdlePrompt, "")
			case "permission_prompt":
				inter(model.InteractionPermissionPrompt, "")
			}
		case "Stop", "StopFailure":
			if tu := live(); tu != nil {
				tu.EndedAt = &at
				tu.EndKind = model.TurnEndStop
				if p.HookEventName == "StopFailure" {
					tu.EndKind = model.TurnEndStopFailure
				}
			}
		case "PostToolUse", "PostToolUseFailure", "SubagentStart", "SubagentStop":
			if p.HookEventName == "SubagentStop" && (p.AgentType == nil || *p.AgentType == "") {
				continue // internal agent: not a heartbeat
			}
			tu := live()
			if tu == nil {
				continue
			}
			tu.LastHeartbeatAt = at
			tu.Heartbeats = append(tu.Heartbeats, at)
			if last := tu.Segments[len(tu.Segments)-1]; last.Cwd != p.Cwd {
				tu.Segments = append(tu.Segments, segAt())
			}
			switch p.HookEventName {
			case "PostToolUse", "PostToolUseFailure":
				tu.ToolCount++
				for _, key := range []string{"file_path", "path", "notebook_path"} {
					if v, ok := p.ToolInput[key].(string); ok && v != "" {
						files[k][v] = true
					}
				}
			case "SubagentStart":
				tu.SubagentCount++
			}
		}
	}
	for _, k := range order {
		tu := turns[k]
		tu.FilePaths = sortedKeys(files[k])
		out.Turns = append(out.Turns, *tu)
	}
	for _, root := range repoOrder {
		s := repos[root]
		name := path.Base(filepath.ToSlash(root))
		out.Repos = append(out.Repos, model.Repo{
			ID: model.RepoIDForRoot(root), Root: root, RemoteURL: "https://example.com/acme/" + name + ".git",
			Name: name, UserEmail: "me@example.com", FirstSeen: s.first, LastSeen: s.last,
		})
	}
	return out
}

// Match the day reader: the engine only needs activity instants of long,
// explicitly closed, attended turns.
func fixtureHeartbeats(ts []model.Turn, settings model.Settings) {
	for i := range ts {
		t := &ts[i]
		if !t.Attended || t.EndedAt == nil || t.EndedAt.Sub(t.PromptAt) <= settings.MaxUnattendedTurn.Std() {
			t.Heartbeats = nil
		}
	}
}

// TestDeriveMatchesFixtures checks that every scenario's inputs.json turns,
// interactions and repos follow from its spool records and Codex lines by
// the README rules.
func TestDeriveMatchesFixtures(t *testing.T) {
	for _, l := range loadScenarios(t) {
		t.Run(l.sc.Name, func(t *testing.T) {
			codex := readCodex(t, l.dir)
			got := mergeDerived(deriveInputs(t, readSpool(t, l.dir)), deriveCodex(t, codex), len(codex) > 0)
			fixtureHeartbeats(got.Turns, l.settings)
			want := derived{Turns: l.in.Turns, Interactions: l.in.Interactions, Repos: l.in.Repos}
			for name, pair := range map[string][2]any{
				"turns": {got.Turns, want.Turns}, "interactions": {got.Interactions, want.Interactions}, "repos": {got.Repos, want.Repos},
			} {
				a, _ := json.Marshal(pair[0])
				b, _ := json.Marshal(pair[1])
				if !bytes.Equal(a, b) {
					t.Errorf("%s differ:\n got %s\nwant %s", name, a, b)
				}
			}
		})
	}
}

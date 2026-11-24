package engine

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Codex lines of the day scenarios (wp/codex-projections). A scenario may
// have codex/NNN.json files besides spool/: each is one codex.rollout_seen
// event as the session-file reader appends it (codexRecord). The generator
// builds them from builder.codex* calls, and deriveCodex is the reference
// implementation of the turns projection's Codex rules for them (the
// README's "How inputs.json is derived from codex/").

// codexRecord is one codex/NNN.json file.
type codexRecord struct {
	ID         string                    `json:"id"`
	OccurredAt time.Time                 `json:"occurred_at"`
	Source     events.Source             `json:"source"`
	Data       events.CodexRolloutSeenV1 `json:"data"`
}

// genCodex is one Codex thread of a generated scenario: a root thread (a
// Codex session) or a helper thread working for its parent's open turn.
type genCodex struct {
	alias        string
	root, thread string
	parentThread string
	parentTurn   string // helpers: the root turn they work for
	originator   string
	startDir     string
	cwd          string
	turn         string
	nTurns       int
}

type genCodexEvent struct {
	at      time.Time
	c       *genCodex
	kind    events.CodexRolloutKind
	cwd     string
	turn    string
	trigger string
}

// codexIDOf returns a deterministic id shaped like a UUIDv7 (Codex's ids).
func codexIDOf(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(append([]string{"codex"}, parts...), "\x00")))
	h := hex.EncodeToString(sum[:16])
	return "019a" + h[4:8] + "-" + h[8:12] + "-7" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// codexSession starts a root thread (the line is written by codexStart).
func (b *builder) codexSession(alias, dir, originator string) *genCodex {
	id := codexIDOf(b.name, alias)
	return &genCodex{alias: alias, root: id, thread: id, originator: originator, startDir: dir, cwd: dir}
}

// codexHelper starts a helper thread for parent's open turn.
func (b *builder) codexHelper(parent *genCodex, alias string) *genCodex {
	return &genCodex{alias: alias, root: parent.root, thread: codexIDOf(b.name, alias), parentThread: parent.thread,
		parentTurn: parent.turn, originator: parent.originator, startDir: parent.cwd, cwd: parent.cwd}
}

func (b *builder) codexAdd(c *genCodex, kind events.CodexRolloutKind, mod func(*genCodexEvent)) *builder {
	e := genCodexEvent{at: b.now, c: c, kind: kind, turn: c.turn}
	if mod != nil {
		mod(&e)
	}
	b.codex = append(b.codex, e)
	return b
}

// codexStart writes the thread's session line.
func (b *builder) codexStart(c *genCodex) *builder {
	return b.codexAdd(c, events.CodexKindSession, func(e *genCodexEvent) { e.cwd, e.turn = c.cwd, "" })
}

// codexTurn starts a turn: a user's on a root thread, the parent's on a helper.
func (b *builder) codexTurn(c *genCodex) *builder {
	c.nTurns++
	c.turn = codexIDOf(b.name, c.alias, "turn", fmt.Sprint(c.nTurns))
	trigger := "user"
	if c.parentThread != "" {
		trigger = "subagent"
	}
	return b.codexAdd(c, events.CodexKindTurnStarted, func(e *genCodexEvent) { e.trigger, e.cwd = trigger, c.cwd })
}

func (b *builder) codexPrompt(c *genCodex) *builder {
	return b.codexAdd(c, events.CodexKindPrompt, nil)
}

// codexCmd records a CommandExecution in dir (a command: it carries a cwd).
func (b *builder) codexCmd(c *genCodex, dir string) *builder {
	return b.codexAdd(c, events.CodexKindActivity, func(e *genCodexEvent) { e.cwd = dir })
}

// codexThink records an item without a cwd (reasoning, a message).
func (b *builder) codexThink(c *genCodex) *builder {
	return b.codexAdd(c, events.CodexKindActivity, nil)
}

// codexCd records a turn_context whose cwd differs from the previous one.
func (b *builder) codexCd(c *genCodex, dir string) *builder {
	c.cwd = dir
	return b.codexAdd(c, events.CodexKindCwd, func(e *genCodexEvent) { e.cwd = dir })
}

// codexDone and codexAbort end the turn; like its start, the end carries
// the thread's current cwd.
func (b *builder) codexDone(c *genCodex) *builder {
	return b.codexAdd(c, events.CodexKindTurnCompleted, func(e *genCodexEvent) { e.cwd = c.cwd })
}

func (b *builder) codexAbort(c *genCodex) *builder {
	return b.codexAdd(c, events.CodexKindTurnAborted, func(e *genCodexEvent) { e.cwd = c.cwd })
}

// codexRecord renders codex event i of a scenario.
func (b *builder) codexRecord(i int, e genCodexEvent) codexRecord {
	c := e.c
	// The reader's shapes: provenance on
	// every line; a helper's ParentTurnID only on its turn_started.
	v := events.CodexRolloutSeenV1{Kind: e.kind, ThreadID: c.thread, RootThreadID: c.root, TurnID: e.turn, At: e.at,
		Cwd: e.cwd, Trigger: e.trigger, Originator: c.originator, ThreadSource: "user", CLIVersion: "0.169.0",
		RolloutPath: "/Users/me/.codex/sessions/" + e.at.Format("2006/01/02") + "/rollout-" + e.at.Format("2006-01-02T15-04-05") + "-" + c.thread + ".jsonl"}
	if c.parentThread != "" {
		v.ParentThreadID, v.ThreadSource = c.parentThread, "subagent"
		if e.kind == events.CodexKindTurnStarted {
			v.ParentTurnID = c.parentTurn
		}
	}
	if g := gitFor(e.cwd); g != nil {
		v.RepoRoot, v.RepoID, v.Branch = g.RepoRoot, model.RepoIDForRoot(g.RepoRoot), g.Branch
	}
	return codexRecord{ID: ulidAt(e.at, "codex", b.name, fmt.Sprint(i)), OccurredAt: e.at, Source: events.SourceRollout, Data: v}
}

func readCodex(t testing.TB, dir string) []codexRecord {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "codex", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	var out []codexRecord
	for _, f := range files {
		var r codexRecord
		readJSON(t, f, &r)
		out = append(out, r)
	}
	return out
}

func codexIsHelperLine(c events.CodexRolloutSeenV1) bool {
	return c.ParentThreadID != "" || c.ThreadSource == "subagent" || (c.ThreadID != "" && c.ThreadID != c.RootThreadID)
}

// deriveCodex applies the README's Codex rules to the records, which come
// from the reader in file order: well-formed turns, one prompt per turn,
// helper lines carrying their ParentTurnID.
func deriveCodex(t testing.TB, recs []codexRecord) derived {
	t.Helper()
	recs = slices.Clone(recs)
	slices.SortStableFunc(recs, func(a, b codexRecord) int {
		return cmp.Or(a.Data.At.Compare(b.Data.At), cmp.Compare(a.ID, b.ID))
	})
	type change struct {
		at  time.Time
		seg model.TurnSegment
		own bool // a cwd line, not a command
	}
	type turn struct {
		t         *model.Turn
		start     time.Time
		prompted  bool
		inherited model.TurnSegment
		changes   []change
		firstAct  *time.Time
		hb        time.Time
	}
	out := derived{Turns: []model.Turn{}, Interactions: []model.Interaction{}, Repos: []model.Repo{}}
	segOf := func(c events.CodexRolloutSeenV1) model.TurnSegment {
		return model.TurnSegment{At: c.At, Cwd: c.Cwd, RepoID: c.RepoID, RepoRoot: c.RepoRoot, Branch: c.Branch}
	}
	ctx := map[string]model.TurnSegment{}
	attended := map[string]bool{}
	turns := map[string]*turn{}
	current := map[string]string{} // root thread → key of its latest user turn
	var order []string
	type seen struct{ first, last time.Time }
	repos := map[string]*seen{}
	var repoOrder []string
	for _, r := range recs {
		c := r.Data
		if c.RepoRoot != "" {
			if s := repos[c.RepoRoot]; s == nil {
				repos[c.RepoRoot] = &seen{c.At, c.At}
				repoOrder = append(repoOrder, c.RepoRoot)
			} else {
				s.last = c.At
			}
		}
		helper := codexIsHelperLine(c)
		key := c.RootThreadID + "/" + c.TurnID
		byTime := helper && c.ParentTurnID == ""
		if helper {
			key = c.RootThreadID + "/" + c.ParentTurnID
			if byTime {
				key = current[c.RootThreadID] // the root turn open at this time
			}
		}
		tu := turns[key]
		live := tu != nil && tu.t.EndedAt == nil && (!byTime || !c.At.Before(tu.t.PromptAt))
		heartbeat := func() {
			if live && c.At.After(tu.hb) {
				tu.hb = c.At
				tu.t.Heartbeats = append(tu.t.Heartbeats, c.At)
			}
		}
		switch {
		case c.Kind == events.CodexKindSession && !helper:
			ctx[c.RootThreadID] = segOf(c)
			attended[c.RootThreadID] = !strings.Contains(strings.ToLower(c.Originator), "exec")
			out.Interactions = append(out.Interactions, model.Interaction{SessionID: c.RootThreadID, At: c.At,
				Kind: model.InteractionSessionStart, Detail: "startup", Cwd: c.Cwd, RepoID: c.RepoID, Agent: model.AgentCodex})
		case c.Kind == events.CodexKindTurnStarted && !helper:
			if c.Trigger != "" && c.Trigger != "user" {
				continue
			}
			att, ok := attended[c.RootThreadID]
			turns[key] = &turn{start: c.At, inherited: ctx[c.RootThreadID], hb: c.At, t: &model.Turn{
				SessionID: c.RootThreadID, PromptID: c.TurnID, PromptAt: c.At, Attended: att || !ok, FilePaths: []string{},
				Source: model.TurnSourceRollout, Agent: model.AgentCodex}}
			order = append(order, key)
			current[c.RootThreadID] = key
		case c.Kind == events.CodexKindCwd && !helper:
			ctx[c.RootThreadID] = segOf(c)
			if live {
				tu.changes = append(tu.changes, change{c.At, segOf(c), true})
			}
		case c.Kind == events.CodexKindPrompt && !helper && live && !tu.prompted:
			tu.prompted, tu.t.PromptAt = true, c.At
		case (c.Kind == events.CodexKindTurnCompleted || c.Kind == events.CodexKindTurnAborted) && !helper:
			if live {
				at := c.At
				tu.t.EndedAt, tu.t.EndKind = &at, model.TurnEndStop
				if c.Kind == events.CodexKindTurnAborted {
					tu.t.EndKind = model.TurnEndInterrupted
				}
			}
		case c.Kind == events.CodexKindActivity:
			if !live {
				continue
			}
			heartbeat()
			if c.Cwd != "" {
				tu.t.ToolCount++
			}
			if !helper {
				if tu.firstAct == nil {
					at := c.At
					tu.firstAct = &at
				}
				if c.Cwd != "" {
					tu.changes = append(tu.changes, change{c.At, segOf(c), false})
				}
			}
		default: // other helper lines, mid-turn prompts
			heartbeat()
			if c.Kind == events.CodexKindSession && live {
				tu.t.SubagentCount++ // one per helper thread
			}
		}
	}
	for _, k := range order {
		tu := turns[k]
		t := tu.t
		t.LastHeartbeatAt = t.PromptAt
		if tu.hb.After(t.PromptAt) {
			t.LastHeartbeatAt = tu.hb
		}
		first, changes := tu.inherited, tu.changes
		if len(changes) > 0 && changes[0].own && (tu.firstAct == nil || !tu.firstAct.Before(changes[0].at)) {
			first, changes = changes[0].seg, changes[1:]
		} else if first.Cwd == "" && len(changes) > 0 {
			first, changes = changes[0].seg, changes[1:]
		}
		first.At = t.PromptAt
		t.Segments = []model.TurnSegment{first}
		for _, ch := range changes {
			if ch.seg.Cwd == t.Segments[len(t.Segments)-1].Cwd {
				continue
			}
			if !ch.at.After(t.PromptAt) {
				ch.seg.At = t.Segments[len(t.Segments)-1].At
				t.Segments[len(t.Segments)-1] = ch.seg
				continue
			}
			t.Segments = append(t.Segments, ch.seg)
		}
		seg0 := t.Segments[0]
		out.Interactions = append(out.Interactions, model.Interaction{SessionID: t.SessionID, At: t.PromptAt,
			Kind: model.InteractionPrompt, PromptID: t.PromptID, Cwd: seg0.Cwd, RepoID: seg0.RepoID, Agent: model.AgentCodex})
		out.Turns = append(out.Turns, *t)
	}
	for _, root := range repoOrder {
		s := repos[root]
		name := filepath.Base(root)
		out.Repos = append(out.Repos, model.Repo{ID: model.RepoIDForRoot(root), Root: root, RemoteURL: "https://example.com/acme/" + name + ".git",
			Name: name, UserEmail: "me@example.com", FirstSeen: s.first, LastSeen: s.last})
	}
	return out
}

// mergeDerived adds the Codex derivation to the spool one: turns by prompt
// time, interactions by time, repos widened to every line in them. Without
// Codex records the spool derivation is returned unchanged.
func mergeDerived(spoolD, codexD derived, hasCodex bool) derived {
	if !hasCodex {
		return spoolD
	}
	out := derived{
		Turns:        append(slices.Clone(spoolD.Turns), codexD.Turns...),
		Interactions: append(slices.Clone(spoolD.Interactions), codexD.Interactions...),
		Repos:        slices.Clone(spoolD.Repos),
	}
	slices.SortStableFunc(out.Turns, func(a, b model.Turn) int {
		return cmp.Or(a.PromptAt.Compare(b.PromptAt), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.PromptID, b.PromptID))
	})
	slices.SortStableFunc(out.Interactions, func(a, b model.Interaction) int { return a.At.Compare(b.At) })
	for _, r := range codexD.Repos {
		i := slices.IndexFunc(out.Repos, func(x model.Repo) bool { return x.Root == r.Root })
		if i < 0 {
			out.Repos = append(out.Repos, r)
			continue
		}
		if r.FirstSeen.Before(out.Repos[i].FirstSeen) {
			out.Repos[i].FirstSeen = r.FirstSeen
		}
		if r.LastSeen.After(out.Repos[i].LastSeen) {
			out.Repos[i].LastSeen = r.LastSeen
		}
	}
	slices.SortStableFunc(out.Repos, func(a, b model.Repo) int { return a.FirstSeen.Compare(b.FirstSeen) })
	return out
}

// writeCodex replaces a scenario's codex/ files.
func writeCodex(t testing.TB, dir string, recs []codexRecord) {
	t.Helper()
	old, _ := filepath.Glob(filepath.Join(dir, "codex", "*.json"))
	for _, f := range old {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	for i, r := range recs {
		writeJSON(t, filepath.Join(dir, "codex", fmt.Sprintf("%03d.json", i+1)), r)
	}
}

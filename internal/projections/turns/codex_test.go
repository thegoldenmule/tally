package turns

import (
	"context"
	"database/sql"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

const (
	codexRoot     = "019a2b3c-0000-7000-8000-000000000001"
	codexHelperID = "019a2b3c-0000-7000-8000-000000000002"
)

var codexT0 = time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)

// codexLine builds a codex.rollout_seen draft of the root thread at t0 + d.
func codexLine(t *testing.T, d time.Duration, kind events.CodexRolloutKind, set func(*events.CodexRolloutSeenV1)) events.Draft {
	t.Helper()
	v := events.CodexRolloutSeenV1{Kind: kind, ThreadID: codexRoot, RootThreadID: codexRoot, At: codexT0.Add(d),
		RolloutPath: "/Users/me/.codex/sessions/2026/11/02/rollout-" + codexRoot + ".jsonl"}
	if set != nil {
		set(&v)
	}
	dr, err := events.NewDraft(events.CodexStream(v.RootThreadID), v, events.Meta{Source: events.SourceRollout, OccurredAt: v.At})
	if err != nil {
		t.Fatal(err)
	}
	return dr
}

func inRepo(cwd, root string) func(*events.CodexRolloutSeenV1) {
	return func(v *events.CodexRolloutSeenV1) {
		v.Cwd, v.RepoRoot, v.RepoID, v.Branch = cwd, root, model.RepoIDForRoot(root), "main"
	}
}

func helperOf(turn string, more ...func(*events.CodexRolloutSeenV1)) func(*events.CodexRolloutSeenV1) {
	return func(v *events.CodexRolloutSeenV1) {
		v.ThreadID, v.ParentThreadID, v.ThreadSource, v.ParentTurnID = codexHelperID, codexRoot, "subagent", turn
		v.RolloutPath = "/Users/me/.codex/sessions/2026/11/02/rollout-" + codexHelperID + ".jsonl"
		for _, m := range more {
			m(v)
		}
	}
}

func turnID(id string, more ...func(*events.CodexRolloutSeenV1)) func(*events.CodexRolloutSeenV1) {
	return func(v *events.CodexRolloutSeenV1) {
		v.TurnID = id
		for _, m := range more {
			m(v)
		}
	}
}

// codexFixture is one Codex session: a session line, a user turn with a
// helper thread (mapped by ParentTurnID and, for one line, by time), a
// command in a subdirectory, a turn no user started (not a turn), and an
// interrupted turn that opens in another repo through its own cwd line.
func codexFixture(t *testing.T) []events.Draft {
	s := time.Second
	m := time.Minute
	user := func(v *events.CodexRolloutSeenV1) { v.Trigger = "user" }
	return []events.Draft{
		codexLine(t, 0, events.CodexKindSession, func(v *events.CodexRolloutSeenV1) {
			inRepo("/r", "/r")(v)
			v.Originator, v.ThreadSource, v.CLIVersion = "codex-tui", "user", "0.169.0"
		}),
		codexLine(t, 10*s, events.CodexKindTurnStarted, turnID("t1", user)),
		codexLine(t, 11*s, events.CodexKindPrompt, turnID("t1", func(v *events.CodexRolloutSeenV1) { v.PromptBlob = "b-p1" })),
		codexLine(t, m, events.CodexKindActivity, turnID("t1")),
		codexLine(t, 2*m, events.CodexKindActivity, turnID("t1", inRepo("/r/sub", "/r"), func(v *events.CodexRolloutSeenV1) { v.CommandBlob = "b-c1" })),
		codexLine(t, 2*m+30*s, events.CodexKindSession, helperOf("", inRepo("/r", "/r"))),
		codexLine(t, 2*m+31*s, events.CodexKindTurnStarted, helperOf("t1", turnID("h1", func(v *events.CodexRolloutSeenV1) { v.Trigger = "subagent" }))),
		codexLine(t, 3*m, events.CodexKindActivity, helperOf("t1", turnID("h1", inRepo("/r/other", "/r")))),
		codexLine(t, 3*m+30*s, events.CodexKindActivity, helperOf("", turnID("h1"))), // no ParentTurnID: by time
		codexLine(t, 3*m+40*s, events.CodexKindTurnCompleted, helperOf("t1", turnID("h1"))),
		codexLine(t, 4*m, events.CodexKindTurnCompleted, turnID("t1", func(v *events.CodexRolloutSeenV1) { v.AssistantBlob = "b-a1" })),
		codexLine(t, 5*m, events.CodexKindTurnStarted, turnID("t2", func(v *events.CodexRolloutSeenV1) { v.Trigger = "subagent_done" })),
		codexLine(t, 5*m+10*s, events.CodexKindActivity, turnID("t2")),
		codexLine(t, 5*m+20*s, events.CodexKindTurnCompleted, turnID("t2")),
		codexLine(t, 10*m, events.CodexKindTurnStarted, turnID("t3")), // older file: no attribution
		codexLine(t, 10*m+200*time.Millisecond, events.CodexKindCwd, turnID("t3", inRepo("/r2", "/r2"))),
		codexLine(t, 10*m+500*time.Millisecond, events.CodexKindPrompt, turnID("t3")),
		codexLine(t, 11*m, events.CodexKindActivity, turnID("t3", inRepo("/r2/x", "/r2"))),
		codexLine(t, 12*m, events.CodexKindTurnAborted, turnID("t3")),
		codexLine(t, 13*m, events.CodexKindActivity, turnID("t3")), // after the abort: not a heartbeat
	}
}

func applyAll(t *testing.T, conn *sql.DB, p Projector, envs []events.Envelope) {
	t.Helper()
	ctx := context.Background()
	reg := projections.NewRegistry()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := projections.Reset(ctx, tx, p); err != nil {
		t.Fatal(err)
	}
	for i, env := range envs {
		env.Seq = int64(i + 1)
		if err := reg.Apply(ctx, tx, env, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func appendDrafts(t *testing.T, drafts []events.Draft) []events.Envelope {
	t.Helper()
	envs, err := storetest.NewMemory().Append(context.Background(), drafts)
	if err != nil {
		t.Fatal(err)
	}
	return envs
}

func TestCodexTurns(t *testing.T) {
	ctx := context.Background()
	conn := storetest.OpenSQLite(t)
	applyAll(t, conn, New(), appendDrafts(t, codexFixture(t)))
	ts, err := List(ctx, conn, codexT0, codexT0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	at := func(d time.Duration) time.Time { return codexT0.Add(d) }
	ptr := func(d time.Duration) *time.Time { x := at(d); return &x }
	seg := func(d time.Duration, cwd, root string) model.TurnSegment {
		return model.TurnSegment{At: at(d), Cwd: cwd, RepoID: model.RepoIDForRoot(root), RepoRoot: root, Branch: "main"}
	}
	want := []model.Turn{
		{SessionID: codexRoot, PromptID: "t1", PromptAt: at(11 * time.Second), EndedAt: ptr(4 * time.Minute), EndKind: model.TurnEndStop,
			LastHeartbeatAt: at(3*time.Minute + 40*time.Second), Attended: true, ToolCount: 2, SubagentCount: 1,
			Segments:  []model.TurnSegment{seg(11*time.Second, "/r", "/r"), seg(2*time.Minute, "/r/sub", "/r")},
			FilePaths: []string{}, Source: SourceRollout, Agent: model.AgentCodex},
		{SessionID: codexRoot, PromptID: "t3", PromptAt: at(10*time.Minute + 500*time.Millisecond), EndedAt: ptr(12 * time.Minute),
			EndKind: model.TurnEndInterrupted, LastHeartbeatAt: at(11 * time.Minute), Attended: true, ToolCount: 1,
			Segments:  []model.TurnSegment{seg(10*time.Minute+500*time.Millisecond, "/r2", "/r2"), seg(11*time.Minute, "/r2/x", "/r2")},
			FilePaths: []string{}, Source: SourceRollout, Agent: model.AgentCodex},
	}
	if !reflect.DeepEqual(ts, want) {
		t.Fatalf("turns\n got %+v\nwant %+v", ts, want)
	}
	is, err := Interactions(ctx, conn, codexT0, codexT0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	wantI := []model.Interaction{
		{SessionID: codexRoot, At: at(0), Kind: model.InteractionSessionStart, Detail: "startup", Cwd: "/r", RepoID: model.RepoIDForRoot("/r"), Agent: model.AgentCodex},
		{SessionID: codexRoot, At: at(11 * time.Second), Kind: model.InteractionPrompt, PromptID: "t1", Cwd: "/r", RepoID: model.RepoIDForRoot("/r"), Agent: model.AgentCodex},
		{SessionID: codexRoot, At: at(10*time.Minute + 500*time.Millisecond), Kind: model.InteractionPrompt, PromptID: "t3", Cwd: "/r2", RepoID: model.RepoIDForRoot("/r2"), Agent: model.AgentCodex},
	}
	if !reflect.DeepEqual(is, wantI) {
		t.Fatalf("interactions\n got %+v\nwant %+v", is, wantI)
	}
}

// The same Codex lines in any order give the same rows, and the
// incremental paths give the rows of the full recompute.
func TestCodexIndependentOfIngestOrder(t *testing.T) {
	drafts := codexFixture(t)
	envs := appendDrafts(t, drafts)
	conn := storetest.OpenSQLite(t)
	applyAll(t, conn, New(), envs)
	want := dumpTables(t, conn)
	conn2 := storetest.OpenSQLite(t)
	applyAll(t, conn2, Projector{recomputeOnly: true}, envs)
	if got := dumpTables(t, conn2); !reflect.DeepEqual(got, want) {
		t.Fatalf("recompute-only rows differ\n got %v\nwant %v", got, want)
	}
	for seed := uint64(1); seed <= 150; seed++ {
		r := rand.New(rand.NewPCG(seed, 5))
		order := append([]events.Envelope(nil), envs...)
		r.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		c := storetest.OpenSQLite(t)
		applyAll(t, c, Projector{recomputeOnly: seed%2 == 0}, order)
		if got := dumpTables(t, c); !reflect.DeepEqual(got, want) {
			ids := make([]string, len(order))
			for i, e := range order {
				ids[i] = e.ID
			}
			t.Fatalf("seed %d gives different rows\n got %v\nwant %v", seed, got, want)
		}
	}
}

// Random Codex sessions: the incremental paths equal the full recompute,
// in order and with neighbours swapped.
func TestCodexIncrementalEqualsRecompute(t *testing.T) {
	kinds := []events.CodexRolloutKind{events.CodexKindActivity, events.CodexKindActivity, events.CodexKindActivity,
		events.CodexKindPrompt, events.CodexKindCwd, events.CodexKindTurnCompleted, events.CodexKindTurnAborted}
	cwds := []string{"", "", "/r", "/r/sub", "/q"}
	for seed := uint64(1); seed <= 40; seed++ {
		r := rand.New(rand.NewPCG(seed, 11))
		var drafts []events.Draft
		d := time.Duration(0)
		add := func(kind events.CodexRolloutKind, set func(*events.CodexRolloutSeenV1)) {
			drafts = append(drafts, codexLine(t, d, kind, set))
		}
		add(events.CodexKindSession, func(v *events.CodexRolloutSeenV1) {
			v.Cwd = cwds[r.IntN(len(cwds))]
			v.Originator = []string{"codex-tui", "codex_exec", ""}[r.IntN(3)]
		})
		for k := 0; k < 5; k++ {
			tid := []string{"a", "b", "c", "d", "e"}[k]
			trig := []string{"user", "", "user", "auto"}[r.IntN(4)]
			d += time.Duration(r.IntN(3)) * time.Second
			add(events.CodexKindTurnStarted, turnID(tid, func(v *events.CodexRolloutSeenV1) { v.Trigger = trig }))
			for n, i := 3+r.IntN(10), 0; i < n; i++ {
				d += time.Duration(r.IntN(3)) * time.Second
				kind := kinds[r.IntN(len(kinds))]
				cwd := cwds[r.IntN(len(cwds))]
				switch r.IntN(4) {
				case 0: // helper line, mapped by parent turn or by time
					parent := []string{tid, "", "a"}[r.IntN(3)]
					hk := []events.CodexRolloutKind{events.CodexKindTurnStarted, events.CodexKindActivity, events.CodexKindTurnCompleted}[r.IntN(3)]
					add(hk, helperOf(parent, turnID("h"+tid), func(v *events.CodexRolloutSeenV1) { v.Cwd = cwd }))
				default:
					add(kind, turnID(tid, func(v *events.CodexRolloutSeenV1) { v.Cwd = cwd }))
				}
			}
			d += time.Minute
		}
		envs := appendDrafts(t, drafts)
		for i := 1; i < len(envs); i++ {
			if r.IntN(8) == 0 {
				envs[i-1], envs[i] = envs[i], envs[i-1]
			}
		}
		dump := func(recomputeOnly bool, envs []events.Envelope) [][]string {
			c := storetest.OpenSQLite(t)
			applyAll(t, c, Projector{recomputeOnly: recomputeOnly}, envs)
			return dumpTables(t, c)
		}
		want := dump(true, envs)
		if got := dump(false, envs); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: incremental rows differ\n got %v\nwant %v", seed, got, want)
		}
		rev := append([]events.Envelope(nil), envs...)
		for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
			rev[i], rev[j] = rev[j], rev[i]
		}
		if got := dump(false, rev); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: reverse order differs\n got %v\nwant %v", seed, got, want)
		}
	}
}

// codex exec sessions are unattended; the turn_started's own originator
// wins over the session line's.
func TestCodexAttended(t *testing.T) {
	ctx := context.Background()
	exec := func(v *events.CodexRolloutSeenV1) { v.Originator = "codex_exec" }
	conn := storetest.OpenSQLite(t)
	applyAll(t, conn, New(), appendDrafts(t, []events.Draft{
		codexLine(t, 0, events.CodexKindSession, exec),
		codexLine(t, time.Second, events.CodexKindTurnStarted, turnID("x")),
		codexLine(t, time.Minute, events.CodexKindTurnStarted, turnID("y", func(v *events.CodexRolloutSeenV1) { v.Originator = "codex-tui" })),
	}))
	ts, err := List(ctx, conn, codexT0, codexT0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 || ts[0].Attended || !ts[1].Attended {
		t.Fatalf("turns %+v", ts)
	}
	// Only Codex rows are touched: the Claude path still writes claude.
	if ts[0].Agent != model.AgentCodex || ts[0].Source != SourceRollout || ts[0].EndKind != model.TurnEndNone {
		t.Fatalf("turn %+v", ts[0])
	}
}

func TestCodexOverlappingTurnEvidence(t *testing.T) {
	conn := storetest.OpenSQLite(t)
	m := time.Minute
	drafts := []events.Draft{
		codexLine(t, 0, events.CodexKindTurnStarted, turnID("first")),
		codexLine(t, 10*m, events.CodexKindTurnStarted, turnID("second")),
	}
	for offset := 5 * m; offset <= 45*m; offset += 5 * m {
		drafts = append(drafts, codexLine(t, offset, events.CodexKindActivity, helperOf("")))
	}
	drafts = append(drafts, codexLine(t, 45*m, events.CodexKindTurnCompleted, turnID("first")),
		codexLine(t, 50*m, events.CodexKindTurnCompleted, turnID("second")))
	applyAll(t, conn, New(), appendDrafts(t, drafts))
	ts, err := ForDay(t.Context(), conn, codexT0, codexT0.Add(time.Hour), model.DefaultSettings("off"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 2 {
		t.Fatalf("got %d turns, want 2", len(ts))
	}
	if !slices.Equal(ts[0].Heartbeats, []time.Time{codexT0.Add(5 * m)}) {
		t.Errorf("first turn borrowed a later heartbeat: %v", ts[0].Heartbeats)
	}
	var want []time.Time
	for offset := 15 * m; offset <= 45*m; offset += 5 * m {
		want = append(want, codexT0.Add(offset))
	}
	if !slices.Equal(ts[1].Heartbeats, want) {
		t.Errorf("second turn heartbeats = %v, want %v", ts[1].Heartbeats, want)
	}
}

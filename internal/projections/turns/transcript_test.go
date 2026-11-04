package turns

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections"
	"tally/internal/store/storetest"
)

var tt0 = time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)

type evs struct {
	t      *testing.T
	drafts []events.Draft
}

func (e *evs) hook(at time.Duration, ev, prompt string) {
	e.t.Helper()
	d, err := events.NewDraft(events.SessionStream("s"), events.ClaudeHookV1{HookEvent: ev, SessionID: "s", PromptID: prompt, Cwd: "/r", RepoRoot: "/r", RepoID: "rid", Branch: "main"},
		events.Meta{Source: events.SourceHook, OccurredAt: tt0.Add(at)})
	if err != nil {
		e.t.Fatal(err)
	}
	e.drafts = append(e.drafts, d)
}

func (e *evs) line(at time.Duration, uuid, typ, prompt, source string) {
	e.t.Helper()
	tr := events.ClaudeTranscriptSeenV1{SessionID: "s", UUID: uuid, Timestamp: tt0.Add(at), LineType: typ, PromptID: prompt,
		PromptSource: source, Cwd: "/r/t", GitBranch: "feat", TranscriptPath: "/p/s.jsonl"}
	d, err := events.NewDraft(events.SessionStream("s"), tr, events.Meta{ID: "transcript:" + uuid, Source: events.SourceBackfill, OccurredAt: tt0.Add(at)})
	if err != nil {
		e.t.Fatal(err)
	}
	e.drafts = append(e.drafts, d)
}

// applyAll projects the drafts in every order and checks the rows do not
// depend on it; it returns the turns and interactions of the first order.
func (e *evs) applyAll() ([]model.Turn, []model.Interaction) {
	t := e.t
	t.Helper()
	ctx := context.Background()
	envs, err := storetest.NewMemory().Append(ctx, e.drafts)
	if err != nil {
		t.Fatal(err)
	}
	conn := storetest.OpenSQLite(t)
	reg := projections.NewRegistry()
	p := New()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	var want [][]string
	var turns []model.Turn
	var inter []model.Interaction
	permutations(len(envs), func(order []int) {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := projections.Reset(ctx, tx, p); err != nil {
			t.Fatal(err)
		}
		for i, idx := range order {
			env := envs[idx]
			env.Seq = int64(i + 1)
			if err := reg.Apply(ctx, tx, env, nil); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		got := dumpTables(t, conn)
		if want == nil {
			want = got
			turns, inter = read(t, conn)
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("order %v gives other rows:\n%v\nwant\n%v", order, got, want)
		}
	})
	return turns, inter
}

func read(t *testing.T, conn *sql.DB) ([]model.Turn, []model.Interaction) {
	t.Helper()
	ctx := context.Background()
	turns, err := List(ctx, conn, tt0.Add(-time.Hour), tt0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	inter, err := Interactions(ctx, conn, tt0.Add(-time.Hour), tt0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return turns, inter
}

func TestTranscriptOnlyTurn(t *testing.T) {
	e := &evs{t: t}
	e.line(0, "u1", "user", "p1", "typed")
	e.line(time.Minute, "a1", "assistant", "p1", "")
	e.line(3*time.Minute, "u2", "user", "p1", "") // tool result: a heartbeat
	turns, inter := e.applyAll()
	if len(turns) != 1 {
		t.Fatalf("turns %+v", turns)
	}
	tr := turns[0]
	if tr.Source != SourceBackfill || tr.PromptID != "p1" || !tr.PromptAt.Equal(tt0) || !tr.LastHeartbeatAt.Equal(tt0.Add(3*time.Minute)) ||
		tr.EndedAt != nil || !tr.Attended || tr.Segments[0].Cwd != "/r/t" || tr.Segments[0].Branch != "feat" {
		t.Fatalf("turn %+v", tr)
	}
	if len(inter) != 1 || inter[0].Kind != model.InteractionPrompt || inter[0].PromptID != "p1" || !inter[0].At.Equal(tt0) {
		t.Fatalf("interactions %+v", inter)
	}
}

// A hook turn ignores the transcript lines of the same promptId, whatever
// arrived first.
func TestTranscriptDedupedByPromptID(t *testing.T) {
	e := &evs{t: t}
	e.hook(500*time.Millisecond, "UserPromptSubmit", "p1")
	e.hook(2*time.Minute, "Stop", "p1")
	e.line(0, "u1", "user", "p1", "typed")
	e.line(5*time.Minute, "a1", "assistant", "p1", "") // would extend the turn
	turns, inter := e.applyAll()
	if len(turns) != 1 || turns[0].Source != SourceHook || !turns[0].PromptAt.Equal(tt0.Add(500*time.Millisecond)) ||
		!turns[0].LastHeartbeatAt.Equal(turns[0].PromptAt) {
		t.Fatalf("turns %+v", turns)
	}
	if len(inter) != 1 {
		t.Fatalf("interactions %+v, want only the hook prompt", inter)
	}
}

// Transcripts fill holes: the hook prompt was lost (async hook killed at
// exit), but its Stop arrived.
func TestTranscriptFillsMissingHookPrompt(t *testing.T) {
	e := &evs{t: t}
	e.line(0, "u1", "user", "p1", "sdk")
	e.line(time.Minute, "a1", "assistant", "p1", "")
	e.hook(2*time.Minute, "Stop", "p1")
	turns, _ := e.applyAll()
	if len(turns) != 1 || turns[0].Source != SourceBackfill || turns[0].EndedAt == nil || !turns[0].EndedAt.Equal(tt0.Add(2*time.Minute)) ||
		turns[0].EndKind != model.TurnEndStop || turns[0].Attended {
		t.Fatalf("turns %+v", turns)
	}
}

// Without a promptId the join is ±2 s on the session.
func TestTranscriptDedupedByTolerance(t *testing.T) {
	e := &evs{t: t}
	e.hook(1500*time.Millisecond, "UserPromptSubmit", "")
	e.line(0, "u1", "user", "", "typed")              // 1.5 s before the hook: duplicate
	e.line(10*time.Second, "u2", "user", "", "typed") // 8.5 s after: a turn of its own
	turns, inter := e.applyAll()
	if len(turns) != 2 || len(inter) != 2 {
		t.Fatalf("turns %+v interactions %+v", turns, inter)
	}
	if turns[0].Source != SourceHook || turns[1].Source != SourceBackfill || turns[1].PromptID != "transcript:u2" {
		t.Fatalf("turns %+v", turns)
	}
}

func TestNonPromptUserLinesAreNotTurns(t *testing.T) {
	e := &evs{t: t}
	e.line(0, "u1", "user", "p9", "") // slash command: no promptSource
	e.line(time.Second, "a1", "assistant", "p9", "")
	turns, inter := e.applyAll()
	if len(turns) != 0 || len(inter) != 0 {
		t.Fatalf("turns %+v interactions %+v", turns, inter)
	}
}

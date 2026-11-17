package builtin

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
	"github.com/thegoldenmule/tally/internal/projections/sessions"
	"github.com/thegoldenmule/tally/internal/projections/turns"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// TestCodexOffsetsSurviveRebuild: codex_offsets (CCR CODEX-1) is reader
// bookkeeping, not a projection, so no projector owns it and a rebuild
// keeps its rows, like backfill_offsets.
func TestCodexOffsetsSurviveRebuild(t *testing.T) {
	ctx := context.Background()
	ps := Projectors()
	for _, p := range ps {
		if slices.Contains(p.Tables(), "codex_offsets") {
			t.Fatalf("projector %s owns codex_offsets; a rebuild would clear the reader's cursors", p.Name())
		}
	}
	h := projtest.New(t, ps...)
	q := db.New(h.DB)
	want := db.UpsertCodexOffsetParams{
		ThreadID: "019a0000-0000-7000-8000-000000000001", Path: "/home/me/.codex/sessions/2026/11/02/rollout-x.jsonl",
		Offset: 4096, LastOrdinal: 17, Size: 8192, Mtime: "2026-11-02T15:00:00.000Z", HeadHash: "abc",
		OpenTurnID: "turn-1", ScannedAt: "2026-11-02T15:01:00.000Z",
	}
	if err := q.UpsertCodexOffset(ctx, want); err != nil {
		t.Fatal(err)
	}
	h.Rebuild()
	got, err := q.GetCodexOffset(ctx, want.ThreadID)
	if err != nil {
		t.Fatalf("codex_offsets row gone after a rebuild: %v", err)
	}
	if db.UpsertCodexOffsetParams(got) != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if n, err := q.CountCodexThreads(ctx); err != nil || n != 1 {
		t.Fatalf("count %d, %v", n, err)
	}
}

// TestClaudeRowsAreClaude: rows made from claude.* events carry agent
// claude in every projection table that has the column, and the readers
// return it (an empty agent would mean claude too, model.Agent.OrClaude).
func TestClaudeRowsAreClaude(t *testing.T) {
	ctx := context.Background()
	h := projtest.New(t, Projectors()...)
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	yes := true
	hook := func(ev string, at time.Time) events.Draft {
		v := events.ClaudeHookV1{HookEvent: ev, SessionID: "s1", PromptID: "p1", Cwd: "/src/api", Attended: &yes}
		d, err := events.NewDraft(events.SessionStream("s1"), v, events.Meta{Source: events.SourceHook, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h.Append(hook("SessionStart", t0), hook("UserPromptSubmit", t0.Add(time.Minute)),
		hook("PostToolUse", t0.Add(2*time.Minute)), hook("Stop", t0.Add(3*time.Minute)))

	for _, tbl := range []string{"turns", "turn_facts", "interactions", "sessions"} {
		var n int
		if err := h.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM "`+tbl+`" WHERE agent <> 'claude'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s: %d rows with an agent other than claude", tbl, n)
		}
	}
	ts, err := turns.List(ctx, h.DB, t0, t0.Add(time.Hour))
	if err != nil || len(ts) != 1 || ts[0].Agent != model.AgentClaude {
		t.Fatalf("turns %+v %v", ts, err)
	}
	xs, err := turns.Interactions(ctx, h.DB, t0, t0.Add(time.Hour))
	if err != nil || len(xs) != 2 {
		t.Fatalf("interactions %+v %v", xs, err)
	}
	for _, x := range xs {
		if x.Agent != model.AgentClaude {
			t.Errorf("interaction %+v", x)
		}
	}
	ss, err := sessions.SeenSince(ctx, h.DB, t0)
	if err != nil || len(ss) != 1 || ss[0].Agent != model.AgentClaude {
		t.Fatalf("sessions %+v %v", ss, err)
	}

	// A row written before the column existed reads back as claude: the
	// migration's default fills it.
	if _, err := h.DB.ExecContext(ctx, `INSERT INTO turns (session_id, prompt_id, started_at, last_heartbeat_at)
		VALUES ('old', 'p0', '2026-11-02T15:30:00.000Z', '2026-11-02T15:30:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	ts, err = turns.List(ctx, h.DB, t0, t0.Add(time.Hour))
	if err != nil || len(ts) != 2 || ts[1].SessionID != "old" || ts[1].Agent != model.AgentClaude {
		t.Fatalf("turns %+v %v", ts, err)
	}
}

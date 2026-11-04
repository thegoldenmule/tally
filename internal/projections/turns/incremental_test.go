package turns

import (
	"context"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// The incremental path (appended) gives exactly the rows of the full
// recompute, for random sessions with mostly in-order but partly shuffled
// ingest, equal timestamps, cwd changes, subagents, events after the
// Stop, a second Stop and stray facts before their prompt.
func TestIncrementalEqualsRecompute(t *testing.T) {
	ctx := context.Background()
	hooks := []string{"PostToolUse", "PostToolUse", "PostToolUse", "PostToolUseFailure", "SubagentStart", "SubagentStop", "Stop", "StopFailure"}
	cwds := []string{"/r", "/r", "/r/sub", "/r/other", ""}
	for seed := uint64(1); seed <= 40; seed++ {
		r := rand.New(rand.NewPCG(seed, 99))
		t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
		mem := storetest.NewMemory()
		var drafts []events.Draft
		for s := 0; s < 3; s++ {
			sid := fmt.Sprintf("s%d", s)
			at := t0
			for p := 0; p < 4; p++ {
				pid := fmt.Sprintf("%s-p%d", sid, p)
				add := func(ev string, at time.Time) {
					v := events.ClaudeHookV1{HookEvent: ev, SessionID: sid, PromptID: pid, Cwd: cwds[r.IntN(len(cwds))], RepoRoot: "/r", RepoID: "rid", Branch: "main"}
					if ev == "SubagentStart" || ev == "SubagentStop" {
						v.AgentType = "Explore"
					}
					if r.IntN(3) == 0 {
						v.FilePaths = []string{fmt.Sprintf("/r/f%d.go", r.IntN(4)), ""}
					}
					d, err := events.NewDraft(events.SessionStream(sid), v, events.Meta{Source: events.SourceHook, OccurredAt: at})
					if err != nil {
						t.Fatal(err)
					}
					drafts = append(drafts, d)
				}
				if r.IntN(5) == 0 {
					add("PostToolUse", at.Add(-time.Second)) // before its prompt
				}
				add("UserPromptSubmit", at)
				for k, n := 0, 3+r.IntN(12); k < n; k++ {
					at = at.Add(time.Duration(r.IntN(3)) * time.Second) // equal times happen
					add(hooks[r.IntN(len(hooks))], at)
				}
				at = at.Add(time.Minute)
			}
		}
		envs, err := mem.Append(ctx, drafts)
		if err != nil {
			t.Fatal(err)
		}
		// Mostly in order; a few neighbours swapped (async hooks).
		for i := 1; i < len(envs); i++ {
			if r.IntN(10) == 0 {
				envs[i-1], envs[i] = envs[i], envs[i-1]
			}
		}
		dump := func(recomputeOnly bool) [][]string {
			conn := storetest.OpenSQLite(t)
			reg := projections.NewRegistry()
			if err := reg.Register(Projector{recomputeOnly: recomputeOnly}); err != nil {
				t.Fatal(err)
			}
			tx, err := conn.BeginTx(ctx, nil)
			if err != nil {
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
			return dumpTables(t, conn)
		}
		if got, want := dump(false), dump(true); !reflect.DeepEqual(got, want) {
			t.Fatalf("seed %d: incremental rows differ\n got %v\nwant %v", seed, got, want)
		}
	}
}

package turns

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// permutations calls f with every permutation of n indexes (Heap's algorithm).
func permutations(n int, f func([]int)) {
	a := make([]int, n)
	for i := range a {
		a[i] = i
	}
	var gen func(k int)
	gen = func(k int) {
		if k == 1 {
			f(a)
			return
		}
		for i := 0; i < k; i++ {
			gen(k - 1)
			if k%2 == 0 {
				a[i], a[k-1] = a[k-1], a[i]
			} else {
				a[0], a[k-1] = a[k-1], a[0]
			}
		}
	}
	gen(n)
}

func dumpTables(t *testing.T, conn *sql.DB) [][]string {
	t.Helper()
	var out [][]string
	for _, tbl := range New().Tables() {
		rows, err := conn.Query(fmt.Sprintf("SELECT * FROM %q", tbl))
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			row := []string{tbl}
			for _, v := range vals {
				row = append(row, fmt.Sprint(v.Valid, v.String))
			}
			out = append(out, row)
		}
		_ = rows.Close()
	}
	slices.SortFunc(out, slices.Compare)
	return out
}

// The same events ingested in any order give identical rows: hooks are
// async, so a Stop or tool event can be ingested before its prompt.
func TestTurnRowsIndependentOfIngestOrder(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	mem := storetest.NewMemory()
	var drafts []events.Draft
	add := func(min int, ev string, set func(*events.ClaudeHookV1)) {
		v := events.ClaudeHookV1{HookEvent: ev, SessionID: "s", PromptID: "p1", Cwd: "/r", RepoRoot: "/r", RepoID: "rid", Branch: "main"}
		if set != nil {
			set(&v)
		}
		d, err := events.NewDraft(events.SessionStream("s"), v, events.Meta{Source: events.SourceHook, OccurredAt: t0.Add(time.Duration(min) * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		drafts = append(drafts, d)
	}
	yes := true
	add(0, "UserPromptSubmit", func(v *events.ClaudeHookV1) { v.Attended = &yes })
	add(1, "PostToolUse", func(v *events.ClaudeHookV1) { v.FilePaths = []string{"/r/b.go"} })
	add(2, "PostToolUse", func(v *events.ClaudeHookV1) { v.Cwd = "/r/sub"; v.FilePaths = []string{"/r/a.go"} })
	add(3, "SubagentStart", func(v *events.ClaudeHookV1) { v.AgentType = "Explore" })
	add(4, "Stop", nil)
	add(5, "PostToolUseFailure", nil) // after the end: not part of the turn
	envs, err := mem.Append(ctx, drafts)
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
	n := 0
	permutations(len(envs), func(order []int) {
		n++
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
			turns, err := List(ctx, conn, t0, t0.Add(time.Hour))
			if err != nil || len(turns) != 1 {
				t.Fatalf("turns %+v %v", turns, err)
			}
			tr := turns[0]
			if tr.EndedAt == nil || tr.ToolCount != 2 || tr.SubagentCount != 1 || len(tr.Segments) != 3 ||
				!slices.Equal(tr.FilePaths, []string{"/r/a.go", "/r/b.go"}) || !tr.LastHeartbeatAt.Equal(t0.Add(3*time.Minute)) || !tr.Attended {
				t.Fatalf("turn %+v", tr)
			}
			return
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("order %v gives different rows\n got %v\nwant %v", order, got, want)
		}
	})
	if n != 720 {
		t.Fatalf("%d permutations", n)
	}
}

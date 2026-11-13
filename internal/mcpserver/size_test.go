package mcpserver

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/app/perf"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

// summaryBudget is get_day's summary-mode budget on a heavy day: about 6k
// tokens, measured as bytes/4 (docs/MCP-PLAN.md §5.1 "Output budget").
const summaryBudget = 24 << 10

// TestGetDayHeavyDaySize generates the P5-perf crunch day (the busiest
// day of the synthetic year: four parallel sessions 07:00–21:30, about
// 9,500 hook events, meetings and commits; internal/app/perf) and checks
// that get_day in summary mode stays under the budget. Full mode is
// logged, not limited (it is capped at 200 lane items instead).
func TestGetDayHeavyDaySize(t *testing.T) {
	if testing.Short() {
		t.Skip("generates a heavy day")
	}
	t.Parallel()
	crunch := model.MustParseLocalDate("2026-10-14") // a Wednesday: with Days 1 it is the crunch day
	p := runtime.NewPaths(t.TempDir(), "")
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	g, err := perf.New(perf.Options{From: crunch, Days: 1})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := store.Open(ctx, p.DB, g.StoreOptions(store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler), UnsafeFastTestIO: true}))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := g.Run(ctx, db)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if rep.Busiest != crunch || rep.HookEvents[crunch] < 5000 {
		t.Fatalf("not the heavy day: busiest %s, %d hook events", rep.Busiest, rep.HookEvents[crunch])
	}
	now := crunch.AddDays(1).Start(time.UTC).Add(12 * time.Hour)
	d := composetest.Start(t, p, func() time.Time { return now })
	cs := session(t, New(Options{Paths: p, Now: func() time.Time { return now }}))
	measure(t, cs, crunch, rep, "as generated (reviewed)")

	// The worst case is the same day before review: every minute is a
	// suggestion with its evidence. Reopen it and delete its entries.
	var dm model.DayModel
	if err := d.Client.Do(ctx, http.MethodGet, "/api/days/"+crunch.String(), &dm); err != nil {
		t.Fatal(err)
	}
	if dm.Status == model.DayApproved {
		if err := d.Client.Do(ctx, http.MethodPost, "/api/days/"+crunch.String()+"/reopen", nil); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	versions := map[string]int64{}
	for _, e := range dm.Entries {
		ids = append(ids, e.ID)
		versions[e.ID] = e.Version
	}
	if len(ids) > 0 {
		if err := d.Client.DoJSON(ctx, http.MethodPost, "/api/entries/delete", map[string]any{"entry_ids": ids, "expected_versions": versions}, nil); err != nil {
			t.Fatal(err)
		}
	}
	measure(t, cs, crunch, rep, "unreviewed")
}

func measure(t *testing.T, cs *mcp.ClientSession, crunch model.LocalDate, rep perf.Report, label string) {
	t.Helper()
	for _, detail := range []string{"summary", "full"} {
		res := call(t, cs, "get_day", map[string]any{"date": crunch.String(), "detail": detail})
		txt := text(t, res)
		if res.IsError {
			t.Fatalf("%s: %s", detail, txt)
		}
		day := ok[dayOut](t, cs, "get_day", map[string]any{"date": crunch.String(), "detail": detail})
		t.Logf("get_day %s, heavy day %s (%d hook events): %d bytes (~%d tokens); %d entries, %d suggestions, %d gaps, %d conflicts, %d meetings, %d claude rows, %d commits, truncated %v",
			detail, label, rep.HookEvents[crunch], len(txt), len(txt)/4, len(day.Entries), len(day.Suggestions), len(day.Gaps), len(day.Conflicts),
			len(day.Meetings), len(day.Claude), len(day.Commits), day.Truncated)
		if detail == "summary" && len(txt) >= summaryBudget {
			t.Fatalf("summary is %d bytes, over the %d-byte budget", len(txt), summaryBudget)
		}
	}
}

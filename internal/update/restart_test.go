package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
)

func TestStartupCountsAttemptsThenRollsBack(t *testing.T) {
	ctx := context.Background()
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("new"))
	writeFile(t, p.BinPrev, []byte("old"))
	start := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", StartedAt: start}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= MaxAttempts; i++ {
		res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"})
		if err != nil || res.Decision != Run || res.State.Attempts != i {
			t.Fatalf("start %d: %+v %v", i, res, err)
		}
		if (res.Updated != nil) != (i == 1) {
			t.Fatalf("start %d: Updated = %+v", i, res.Updated)
		}
		if i == 1 && *res.Updated != (events.SystemUpdatedV1{From: "1.0.0", To: "1.1.0"}) {
			t.Fatalf("%+v", res.Updated)
		}
	}
	res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"})
	if err != nil || res.Decision != Restart || res.Rollback == nil {
		t.Fatalf("start %d: %+v %v", MaxAttempts+1, res, err)
	}
	if string(readFile(t, p.Bin)) != "old" {
		t.Fatal("previous binary not restored")
	}
	if string(readFile(t, p.Bin+".failed")) != "new" {
		t.Fatal("failed binary not kept")
	}
	st := mustState(t, p)
	if !st.RolledBack || !st.Skipped("1.1.0") || st.Pending() {
		t.Fatalf("%+v", st)
	}
	// The restored binary starts normally.
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.0.0"}); err != nil || res.Decision != Run {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestStartupCases(t *testing.T) {
	ctx := context.Background()
	p := newPaths(t)
	// No state file.
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.0.0"}); err != nil || res.Decision != Run {
		t.Fatal(res, err)
	}
	// Pending for another version (e.g. the old binary still running).
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0"}); err != nil {
		t.Fatal(err)
	}
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.0.0"}); err != nil || res.Decision != Run || res.State.Attempts != 0 {
		t.Fatal(res, err)
	}
	// update-ok: nothing to count.
	if _, err := MarkOK(p.UpdateState, "v1.1.0", time.Now()); err != nil {
		t.Fatal(err)
	}
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"}); err != nil || res.Decision != Run || res.State.Attempts != 0 {
		t.Fatal(res, err)
	}
	// Rollback requested by the API: the next start rolls back even after update-ok.
	writeFile(t, p.Bin, []byte("new"))
	writeFile(t, p.BinPrev, []byte("old"))
	if err := RequestRollback(p.UpdateState); err != nil {
		t.Fatal(err)
	}
	res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"})
	if err != nil || res.Decision != Restart || string(readFile(t, p.Bin)) != "old" {
		t.Fatal(res, err)
	}
	// A request that cannot be honoured (no tally.prev any more) touches
	// nothing: the daemon runs, reports the error, and the request is cleared.
	if err := RequestRollback(p.UpdateState); err != nil {
		t.Fatal(err)
	}
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.0.0"}); !errors.Is(err, ErrNoPrevious) || res.Decision != Run || res.State.RollbackRequested {
		t.Fatal(res, err)
	}
	if mustState(t, p).RollbackRequested {
		t.Fatal("request not cleared")
	}
	// A rollback that cannot happen (no tally.prev) reports the error and runs.
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", Attempts: MaxAttempts}); err != nil {
		t.Fatal(err)
	}
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"}); !errors.Is(err, ErrNoPrevious) || res.Decision != Run {
		t.Fatal(res, err)
	}
}

func TestWatchHealthAndState(t *testing.T) {
	p := newPaths(t)
	ctx := context.Background()
	if marked, err := WatchHealth(ctx, p.UpdateState, "1.1.0", time.Millisecond, nil); err != nil || marked {
		t.Fatal("nothing pending", marked, err)
	}
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0"}); err != nil {
		t.Fatal(err)
	}
	unhealthy := func(context.Context) error { return errors.New("db closed") }
	if marked, err := WatchHealth(ctx, p.UpdateState, "1.1.0", time.Millisecond, unhealthy); err == nil || marked {
		t.Fatal("unhealthy must not mark", marked, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := WatchHealth(cctx, p.UpdateState, "1.1.0", time.Hour, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if marked, err := WatchHealth(ctx, p.UpdateState, "1.1.0", time.Millisecond, nil); err != nil || !marked {
		t.Fatal(marked, err)
	}
	st := mustState(t, p)
	if !st.UpdateOK || st.OKAt == nil || st.Pending() {
		t.Fatalf("%+v", st)
	}
	if err := RecordPreMigrateBackup(p.UpdateState, "x"); err != nil || mustState(t, p).PreMigrateBackup != "" {
		t.Fatal("not pending: nothing recorded")
	}
	info, err := os.Stat(p.UpdateState)
	if err != nil {
		t.Fatal(err)
	}
	if goruntime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v", info.Mode())
	}
	if ents, _ := os.ReadDir(filepath.Dir(p.UpdateState)); len(ents) > 3 {
		t.Fatalf("temp files left behind: %v", ents)
	}
}

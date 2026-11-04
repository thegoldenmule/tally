package update

// Tests for the security review of PR #8 (H1-H2, M3-M5, L6-L10, L13). Each
// turns one of the reviewer's scenarios into a test.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

// H1: an old, validly signed release served as "latest" is refused.
func TestH1ReplayedReleaseRefused(t *testing.T) {
	k := updatetest.NewKey(t)
	cases := []struct {
		name string
		rel  updatetest.Release
		want error
	}{
		// The v1.0.5 files, unchanged, under a v9.9.9 tag.
		{"old files under a new tag", updatetest.Release{Tag: "v9.9.9", ArchiveVersion: "1.0.5", Comment: "tally 1.0.5"}, ErrWrongAsset},
		// Archive renamed to the new version; the signature still says 1.0.5.
		{"relabelled archive", updatetest.Release{Tag: "v9.9.9", Comment: "tally 1.0.5"}, ErrVersionMismatch},
		// A signature without a version in its trusted comment.
		{"unversioned signature", updatetest.Release{Tag: "v9.9.9", Comment: "timestamp:1793700000"}, ErrVersionMismatch},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.rel.Binary, c.rel.Key = []byte("old but signed"), &k
			updatetest.Write(t, dir, c.rel)
			p := newPaths(t)
			writeFile(t, p.Bin, []byte("current"))
			u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.1.0", Keys: keys(k)}, dir)
			if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, c.want) || !errors.Is(err, ErrVerification) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if string(readFile(t, p.Bin)) != "current" || exists(p.BinPrev) || exists(p.UpdateState) {
				t.Fatal("a refused release changed something")
			}
		})
	}

	// Served honestly, the old release is not newer: refused as a downgrade.
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.0.5", Binary: []byte("old"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("current"))
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.1.0", Keys: keys(k)}, dir)
	if res, err := u.Check(context.Background()); err != nil || res.Available {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrDowngrade) {
		t.Fatal(err)
	}
}

// H1: every rolled-back version stays refused, not just the last one.
func TestH1RolledBackVersionsNeverOffered(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.2.0", Binary: []byte("bad"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("cur"))
	if err := WriteState(p.UpdateState, State{From: "1.1.0", To: "1.3.0", RolledBack: true, SkipVersions: []string{"1.2.0", "1.3.0"}}); err != nil {
		t.Fatal(err)
	}
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.1.0", Keys: keys(k)}, dir)
	res, err := u.Check(context.Background())
	if err != nil || res.Available || !res.Skipped {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrNoUpdate) {
		t.Fatal(err)
	}
}

// M3: the stable channel skips any semver pre-release, even one the source
// does not flag.
func TestM3StableSkipsUnflaggedPrerelease(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("a"), Key: &k})
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.2.0-rc.1", Binary: []byte("b"), Key: &k})
	idx, err := ScanDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := range idx.Releases {
		idx.Releases[i].Prerelease = false // the source "forgets" the flag
	}
	b, _ := json.Marshal(idx)
	writeFile(t, filepath.Join(dir, IndexFile), b)
	p := newPaths(t)
	for ch, want := range map[model.UpdateChannel]string{model.ChannelStable: "1.1.0", model.ChannelBeta: "1.2.0-rc.1"} {
		u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k), Channel: ch}, dir)
		res, err := u.Check(context.Background())
		if err != nil || res.Latest == nil || res.Latest.Version != want {
			t.Fatalf("%s: %+v %v", ch, res, err)
		}
	}
}

// M5: Apply refuses while another update or rollback is under way.
func TestM5ApplyBusy(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("new"), Key: &k})
	for name, setup := range map[string]func(p runtime.Paths) func(){
		"update.lock held": func(p runtime.Paths) func() {
			unlock, ok, err := tryFlock(updateLockPath(p))
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			return unlock
		},
		"rollback requested": func(p runtime.Paths) func() {
			if err := WriteState(p.UpdateState, State{From: "0.9.0", To: "1.0.0", UpdateOK: true, RollbackRequested: true}); err != nil {
				t.Fatal(err)
			}
			return func() {}
		},
		"rollback in progress": func(p runtime.Paths) func() {
			if err := WriteState(p.UpdateState, State{From: "0.9.0", To: "1.0.0", Rollback: &RollbackProgress{Phase: PhaseExported}}); err != nil {
				t.Fatal(err)
			}
			return func() {}
		},
		"staged": func(p runtime.Paths) func() {
			if err := WriteState(p.UpdateState, State{From: "0.9.0", To: "1.0.0", Staged: true}); err != nil {
				t.Fatal(err)
			}
			return func() {}
		},
		"pending": func(p runtime.Paths) func() {
			if err := WriteState(p.UpdateState, State{From: "0.9.0", To: "1.0.0", Attempts: 1}); err != nil {
				t.Fatal(err)
			}
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPaths(t)
			writeFile(t, p.Bin, []byte("cur"))
			done := setup(p)
			defer done()
			u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, dir)
			if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrBusy) {
				t.Fatalf("got %v", err)
			}
			if string(readFile(t, p.Bin)) != "cur" {
				t.Fatal("binary changed")
			}
		})
	}
}

// L9: Apply writes a staged state before the rename; Startup resolves an
// interrupted one by the running version. A failed install restores the
// previous state.
func TestL9StagedState(t *testing.T) {
	ctx := context.Background()
	p := newPaths(t)
	staged := State{From: "1.0.0", To: "1.1.0", Staged: true, SkipVersions: []string{"0.9.0"}}

	// The rename happened (the new binary runs): the switch is pending.
	if err := WriteState(p.UpdateState, staged); err != nil {
		t.Fatal(err)
	}
	res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"})
	if err != nil || res.Decision != Run || res.State.Staged || res.State.Attempts != 1 || res.Updated == nil {
		t.Fatalf("%+v %v", res, err)
	}

	// It did not (the old binary runs): the staged switch is forgotten.
	if err := WriteState(p.UpdateState, staged); err != nil {
		t.Fatal(err)
	}
	res, err = Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.0.0"})
	if err != nil || res.Decision != Run || res.State.To != "" || !res.State.Skipped("0.9.0") {
		t.Fatalf("%+v %v", res, err)
	}

	// A failed install puts the previous state back.
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("x"), Key: &k, TamperArchive: true})
	prev := State{From: "0.9.0", To: "1.0.0", UpdateOK: true, SkipVersions: []string{"0.9.5"}}
	if err := WriteState(p.UpdateState, prev); err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.Bin, []byte("cur"))
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, dir)
	if _, err := u.Apply(ctx, ApplyOptions{}); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatal(err)
	}
	got := mustState(t, p)
	if got.Staged || got.To != "1.0.0" || !got.UpdateOK || !got.Skipped("0.9.5") {
		t.Fatalf("%+v", got)
	}
}

// rollbackFixture is an applied update 1.0.0 -> 1.1.0 whose first start
// took a pre-migrate backup and then wrote events, with MaxAttempts failed
// starts behind it.
type rollbackFixture struct {
	p    runtime.Paths
	want []dbEvent // events before the rollback
}

func newRollbackFixture(t *testing.T) rollbackFixture {
	t.Helper()
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("new"))
	writeFile(t, p.BinPrev, []byte("old"))
	newDB(t, p.DB, 4)
	backup := filepath.Join(p.Backups, "pre-migrate-1-2.db")
	vacuumInto(t, p.DB, backup)
	addEvents(t, p.DB, "while-new-1", "while-new-2")
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", Attempts: MaxAttempts, StartedAt: time.Now().Add(-time.Minute), PreMigrateBackup: backup}); err != nil {
		t.Fatal(err)
	}
	return rollbackFixture{p: p, want: dbEvents(t, p.DB)}
}

// check asserts the finished rollback.
func (f rollbackFixture) check(t *testing.T) {
	t.Helper()
	p := f.p
	if string(readFile(t, p.Bin)) != "old" || exists(p.BinPrev) || string(readFile(t, p.Bin+".failed")) != "new" {
		t.Fatal("binaries not swapped")
	}
	got := dbEvents(t, p.DB)
	if len(got) != len(f.want)+1 {
		t.Fatalf("%d events, want %d + system.updated", len(got), len(f.want))
	}
	for i := range f.want {
		if got[i] != f.want[i] {
			t.Fatalf("event %d %+v, want %+v", i, got[i], f.want[i])
		}
	}
	last := got[len(got)-1]
	if last.Type != events.TypeSystemUpdated || !strings.Contains(last.Data, `"rolled_back":true`) {
		t.Fatalf("%+v", last)
	}
	if !hasBlob(t, p.DB, "blob-while-new-1") {
		t.Fatal("blob lost")
	}
	st := mustState(t, p)
	if !st.RolledBack || !st.Skipped("1.1.0") || st.RollbackInProgress() || st.Rollback.Phase != PhaseDone {
		t.Fatalf("%+v %+v", st, st.Rollback)
	}
}

// H2: a crash at any step of a rollback is resumed by the next start, which
// never runs the daemon in between, and the result equals an uninterrupted
// rollback (no lost or duplicated events, one system.updated).
func TestH2RollbackCrashWindows(t *testing.T) {
	errCrash := errors.New("simulated crash")
	for _, step := range []string{PhasePlanned, PhaseExported, "moved-aside", PhaseRestored, "bin-aside"} {
		t.Run(step, func(t *testing.T) {
			f := newRollbackFixture(t)
			crashed := false
			testHook = func(s string) error {
				if s == step && !crashed {
					crashed = true
					return errCrash
				}
				return nil
			}
			t.Cleanup(func() { testHook = nil })

			res, err := Startup(context.Background(), StartupOptions{Paths: f.p, CurrentVersion: "1.1.0"})
			if !errors.Is(err, errCrash) || res.Decision != Restart {
				t.Fatalf("crash at %s: decision %v, err %v", step, res.Decision, err)
			}
			if !mustState(t, f.p).RollbackInProgress() {
				t.Fatal("no rollback recorded after the crash")
			}
			// The next start (whichever binary the service manager runs)
			// resumes and finishes it.
			res, err = Startup(context.Background(), StartupOptions{Paths: f.p, CurrentVersion: "1.1.0"})
			if err != nil || res.Decision != Restart {
				t.Fatalf("resume: %v %v", res.Decision, err)
			}
			f.check(t)
			// And the restored binary then runs normally.
			if res, err := Startup(context.Background(), StartupOptions{Paths: f.p, CurrentVersion: "1.0.0"}); err != nil || res.Decision != Run {
				t.Fatalf("%+v %v", res, err)
			}
		})
	}
}

// H2: a rollback whose database step fails keeps the new binary in place
// (it matches the untouched database), records the phase, and Startup does
// not run the daemon until it can finish.
func TestH2FailedDBStepNeverRuns(t *testing.T) {
	f := newRollbackFixture(t)
	st := mustState(t, f.p)
	st.PreMigrateBackup = filepath.Join(f.p.Backups, "pre-migrate-1-2.db")
	// The backup goes missing after planning (e.g. a disk error).
	testHook = func(s string) error {
		if s == PhaseExported {
			return os.Rename(st.PreMigrateBackup, st.PreMigrateBackup+".gone")
		}
		return nil
	}
	t.Cleanup(func() { testHook = nil })
	res, err := Startup(context.Background(), StartupOptions{Paths: f.p, CurrentVersion: "1.1.0"})
	if err == nil || res.Decision != Restart {
		t.Fatalf("decision %v, err %v", res.Decision, err)
	}
	if string(readFile(t, f.p.Bin)) != "new" || !exists(f.p.BinPrev) {
		t.Fatal("binary swapped although the database step failed")
	}
	testHook = nil
	if err := os.Rename(st.PreMigrateBackup+".gone", st.PreMigrateBackup); err != nil {
		t.Fatal(err)
	}
	if res, err := Startup(context.Background(), StartupOptions{Paths: f.p, CurrentVersion: "1.1.0"}); err != nil || res.Decision != Restart {
		t.Fatalf("resume: %v %v", res.Decision, err)
	}
	f.check(t)
}

// L6: without a recorded backup, the OLDEST pre-migrate backup since the
// switch is restored (the one taken from the old binary's schema).
func TestL6OldestBackupSinceSwitch(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC)
	for name, at := range map[string]time.Time{
		"pre-migrate-1-2.db":   start.Add(-time.Hour), // before the switch
		"pre-migrate-2-3.db":   start.Add(time.Minute),
		"pre-migrate-3-4.db":   start.Add(2 * time.Minute),
		"pre-migrate-3-4-2.db": start.Add(3 * time.Minute),
	} {
		writeFile(t, filepath.Join(dir, name), nil)
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := pickBackup("", State{StartedAt: start}, dir)
	if err != nil || filepath.Base(got) != "pre-migrate-2-3.db" {
		t.Fatalf("%q %v", got, err)
	}
	bks, _ := PreMigrateBackups(dir)
	if len(bks) != 4 {
		t.Fatalf("store.Open's -2 suffix not recognised: %+v", bks)
	}
}

// L7: a binary-only rollback (no pre-migrate backup) is refused once the
// database schema is newer than the old binary ran on.
func TestL7BinaryOnlyRollbackChecksSchema(t *testing.T) {
	ctx := context.Background()
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("new"))
	writeFile(t, p.BinPrev, []byte("old"))
	newDB(t, p.DB, 2)
	from, _, err := SchemaVersions(ctx, p.DB, newerMigrations(t))
	if err != nil {
		t.Fatal(err)
	}
	d, err := sql.Open("sqlite", store.DSN(p.DB))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Migrate(ctx, d, newerMigrations(t)); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", FromSchema: from}); err != nil {
		t.Fatal(err)
	}
	_, err = Rollback(ctx, RollbackOptions{Paths: p})
	if !errors.Is(err, store.ErrSchemaNewer) {
		t.Fatalf("got %v", err)
	}
	if string(readFile(t, p.Bin)) != "new" || mustState(t, p).Rollback != nil {
		t.Fatal("a refused rollback touched something")
	}

	// Same schema as at the switch: the binary-only rollback goes ahead.
	cur, _, _ := SchemaVersions(ctx, p.DB, newerMigrations(t))
	if err := WriteState(p.UpdateState, State{From: "1.0.0", To: "1.1.0", FromSchema: cur}); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(ctx, RollbackOptions{Paths: p}); err != nil {
		t.Fatal(err)
	}
	if string(readFile(t, p.Bin)) != "old" {
		t.Fatal("not rolled back")
	}
}

// Apply records the database schema version it switched from (L7).
func TestL7ApplyRecordsSchema(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("new"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("cur"))
	newDB(t, p.DB, 1)
	want, _, err := SchemaVersions(context.Background(), p.DB, newerMigrations(t))
	if err != nil {
		t.Fatal(err)
	}
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, dir)
	st, err := u.Apply(context.Background(), ApplyOptions{})
	if err != nil || st.FromSchema != want || want == 0 {
		t.Fatalf("%+v %v (want schema %d)", st, err, want)
	}
}

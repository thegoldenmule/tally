package update

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tally/internal/events"
	"tally/internal/runtime"
	"tally/internal/update/updatetest"
)

// These tests install the stub daemon (testdata/stubdaemon, a test main
// that runs the real Startup step and then writes update-ok, crashes or
// hangs on demand) as <data>/bin/tally, publish a newer stub as a signed
// release in a file:// source, and drive the whole update: apply, restart
// (supervised and takeover), update-ok and rollback.

// installRelease installs stub 1.0.0 and publishes stub 1.1.0 in a signed
// file:// release, then applies it. How 1.1.0 behaves is up to stubEnv.
func installRelease(t *testing.T) runtime.Paths {
	t.Helper()
	k := updatetest.NewKey(t)
	rels := t.TempDir()
	updatetest.Write(t, rels, updatetest.Release{Tag: "v1.1.0", Binary: stubBinary(t, "1.1.0"), Key: &k})
	p := newPaths(t)
	writeFile(t, p.Bin, stubBinary(t, "1.0.0"))
	u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, rels)
	if _, err := u.Apply(context.Background(), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if v := binVersion(t, p.Bin); v != "1.1.0" {
		t.Fatalf("installed %s", v)
	}
	if v := binVersion(t, p.BinPrev); v != "1.0.0" {
		t.Fatalf("prev %s", v)
	}
	return p
}

func stubLog(t *testing.T, p runtime.Paths) string {
	b, _ := os.ReadFile(filepath.Join(p.DataDir, "stub.log"))
	return string(b)
}

func TestIntegrationSupervisedHealthyUpdate(t *testing.T) {
	t.Parallel()
	p := installRelease(t)
	if code := runDaemon(t, p, stubEnv("ok")); code != 0 {
		t.Fatalf("exit %d\n%s", code, stubLog(t, p))
	}
	st := mustState(t, p)
	if !st.UpdateOK || st.Attempts != 1 || st.From != "1.0.0" || st.To != "1.1.0" {
		t.Fatalf("%+v\n%s", st, stubLog(t, p))
	}
	if !strings.Contains(stubLog(t, p), "updated from=1.0.0 to=1.1.0") {
		t.Fatal(stubLog(t, p))
	}
}

// A new binary that crashes on every start is rolled back by its fourth
// start, which exits 75 so the service manager starts the restored binary.
// The database is restored from the pre-migrate backup and the events
// written after it survive.
func TestIntegrationSupervisedCrashRollsBack(t *testing.T) {
	t.Parallel()
	p := installRelease(t)
	newDB(t, p.DB, 4)
	// The first start of 1.1.0 backed up and migrated, then wrote events.
	backup := filepath.Join(p.Backups, "pre-migrate-1-2.db")
	vacuumInto(t, p.DB, backup)
	if err := RecordPreMigrateBackup(p.UpdateState, backup); err != nil {
		t.Fatal(err)
	}
	addEvents(t, p.DB, "while-new-1", "while-new-2")
	want := dbEvents(t, p.DB)

	var codes []int
	for i := 0; i < 8; i++ { // the service manager
		code := runDaemon(t, p, stubEnv("crash"))
		codes = append(codes, code)
		if code == 0 {
			break
		}
	}
	if got, wantCodes := codes, []int{3, 3, 3, ExitRestart, 0}; !slices.Equal(got, wantCodes) {
		t.Fatalf("exit codes %v, want %v\n%s", got, wantCodes, stubLog(t, p))
	}
	if v := binVersion(t, p.Bin); v != "1.0.0" {
		t.Fatalf("bin/tally is %s after rollback", v)
	}
	st := mustState(t, p)
	if !st.RolledBack || st.SkipVersion != "1.1.0" || st.Attempts != MaxAttempts {
		t.Fatalf("%+v", st)
	}
	got := dbEvents(t, p.DB)
	if len(got) != len(want)+1 {
		t.Fatalf("%d events, want %d + system.updated", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event %d %+v, want %+v", i, got[i], want[i])
		}
	}
	last := got[len(got)-1]
	if last.Type != events.TypeSystemUpdated || last.Stream != events.SystemStream ||
		!strings.Contains(last.Data, `"rolled_back":true`) || !strings.Contains(last.Data, `"from":"1.1.0"`) {
		t.Fatalf("%+v", last)
	}
	if !hasBlob(t, p.DB, "blob-while-new-1") {
		t.Fatal("blob lost")
	}
	matches, _ := filepath.Glob(filepath.Join(p.Backups, "rollback-*Z.jsonl"))
	if len(matches) != 1 {
		t.Fatalf("rollback export: %v", matches)
	}
}

// spawnChild starts a child we can Wait on (runtime.SpawnDetached in the
// daemon; a plain child in tests).
func spawnChild(t *testing.T) func(runtime.SpawnOptions) (int, error) {
	return func(o runtime.SpawnOptions) (int, error) {
		cmd := exec.Command(o.Exe, o.Args...)
		cmd.Dir, cmd.Env = o.Dir, o.Env
		if err := cmd.Start(); err != nil {
			return 0, err
		}
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd.Process.Pid, nil
	}
}

func TestIntegrationTakeover(t *testing.T) {
	t.Parallel()
	cases := []struct {
		mode    string
		timeout time.Duration
		ok      bool
		reason  string
	}{
		{"ok", 30 * time.Second, true, ""},
		{"crash", 30 * time.Second, false, "exited before update-ok"},
		{"hang", 300 * time.Millisecond, false, "no update-ok"},
	}
	for _, c := range cases {
		t.Run(c.mode, func(t *testing.T) {
			t.Parallel()
			p := installRelease(t)
			released := 0
			var args []string
			spawn := spawnChild(t)
			err := Takeover(context.Background(), TakeoverOptions{
				Paths:       p,
				ReleaseLock: func() error { released++; return nil },
				Spawn: func(o runtime.SpawnOptions) (int, error) {
					args = o.Args
					return spawn(o)
				},
				Env:     stubEnv(c.mode),
				Timeout: c.timeout,
				Poll:    10 * time.Millisecond,
			})
			if released != 1 {
				t.Fatalf("lock released %d times", released)
			}
			if len(args) != 5 || args[0] != "daemon" || args[3] != "--takeover" || args[4] != strconv.Itoa(os.Getpid()) {
				t.Fatalf("args %v", args)
			}
			st := mustState(t, p)
			if c.ok {
				if err != nil || !st.UpdateOK {
					t.Fatalf("%v %+v\n%s", err, st, stubLog(t, p))
				}
				if v := binVersion(t, p.Bin); v != "1.1.0" {
					t.Fatal(v)
				}
				return
			}
			if !errors.Is(err, ErrTakeoverFailed) || !strings.Contains(err.Error(), c.reason) {
				t.Fatalf("got %v\n%s", err, stubLog(t, p))
			}
			if v := binVersion(t, p.Bin); v != "1.0.0" {
				t.Fatalf("bin/tally is %s after a failed takeover", v)
			}
			if !st.RolledBack || st.UpdateOK {
				t.Fatalf("%+v", st)
			}
		})
	}
}

func TestIntegrationRefusesUnsignedAndMismatched(t *testing.T) {
	t.Parallel()
	k := updatetest.NewKey(t)
	for name, rel := range map[string]updatetest.Release{
		"unsigned":   {},
		"mismatched": {Key: &k, TamperArchive: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rels := t.TempDir()
			rel.Tag, rel.Binary = "v1.1.0", stubBinary(t, "1.1.0")
			updatetest.Write(t, rels, rel)
			p := newPaths(t)
			writeFile(t, p.Bin, stubBinary(t, "1.0.0"))
			u := fileUpdater(t, Options{Paths: p, CurrentVersion: "1.0.0", Keys: keys(k)}, rels)
			if _, err := u.Apply(context.Background(), ApplyOptions{}); !errors.Is(err, ErrVerification) {
				t.Fatalf("got %v", err)
			}
			if v := binVersion(t, p.Bin); v != "1.0.0" {
				t.Fatal(v)
			}
			if code := runDaemon(t, p, stubEnv("ok")); code != 0 {
				t.Fatalf("installed binary no longer starts: %d", code)
			}
		})
	}
}

package codex

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
)

var (
	fileB = "sessions/2026/11/16/rollout-2026-11-16T10-00-00-" + threadB + ".jsonl"
	fileC = "sessions/2026/11/16/rollout-2026-11-16T12-00-00-" + threadC + ".jsonl"
	fileN = "sessions/2026/11/16/rollout-2026-11-16T13-00-00-" + threadN + ".jsonl"
)

func sourcesOf(evs []seen) map[events.Source]int {
	out := map[events.Source]int{}
	for _, e := range evs {
		out[e.Env.Source]++
	}
	return out
}

// The first full pass of a home is history (backfill); a file that appears
// after it is being written now, so its first read is live (rollout), by
// rescan or by the watcher. A restart's or a new home's first pass is
// history again.
func TestNewFileAfterFirstPassIsLive(t *testing.T) {
	d := openStore(t)
	home := t.TempDir()
	copyFile(t, filepath.Join(fixtureHome, fileB), filepath.Join(home, fileB))
	cur := home
	r := New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Home: func(context.Context) string { return cur },
		FindGit: fakeGit, GitInfo: fakeGitInfo, Now: func() time.Time { return testNow }})
	pass(t, r)
	if got := sourcesOf(codexEvents(t, d)); got[events.SourceRollout] != 0 {
		t.Fatalf("first pass sources %v", got)
	}

	copyFile(t, filepath.Join(fixtureHome, fileA), filepath.Join(home, fileA))
	pass(t, r)
	a := ofThread(codexEvents(t, d), threadA)
	if got := sourcesOf(a); len(a) == 0 || got[events.SourceRollout] != len(a) {
		t.Fatalf("new file after the first pass: sources %v", got)
	}
	// Live lines take FindGit's current branch, not session_meta's.
	for _, e := range a {
		if e.RepoRoot != "" && e.Branch != "main" {
			t.Fatalf("live line branch %q: %+v", e.Branch, e)
		}
	}

	pc := filepath.Join(home, fileC)
	copyFile(t, filepath.Join(fixtureHome, fileC), pc)
	if err := r.ReadFiles(context.Background(), []string{pc}); err != nil {
		t.Fatal(err)
	}
	if c := ofThread(codexEvents(t, d), threadC); len(c) == 0 || sourcesOf(c)[events.SourceRollout] != len(c) {
		t.Fatalf("watched new file: sources %v", sourcesOf(c))
	}

	// A restart: its first pass is history.
	copyFile(t, filepath.Join(fixtureHome, fileN), filepath.Join(home, fileN))
	pass(t, newReader(d, home, -1))
	if n := ofThread(codexEvents(t, d), threadN); len(n) == 0 || sourcesOf(n)[events.SourceBackfill] != len(n) {
		t.Fatalf("after a restart: sources %v", sourcesOf(n))
	}

	// Another home: its first pass is history.
	cur = t.TempDir()
	copyFile(t, filepath.Join(fixtureHome, fileR), filepath.Join(cur, fileR))
	pass(t, r)
	if rr := ofThread(codexEvents(t, d), threadR); len(rr) == 0 || sourcesOf(rr)[events.SourceBackfill] != len(rr) {
		t.Fatalf("new home: sources %v", sourcesOf(rr))
	}
}

// A file whose content fails to read is not read again until its size or
// mtime changes: the error is counted once.
func TestFailedFileRetriedOnlyWhenChanged(t *testing.T) {
	d := openStore(t)
	home := t.TempDir()
	p := filepath.Join(home, "sessions/2026/11/16/"+filepath.Base(fileZ))
	writeFile(t, p, "not zstd at all")
	r := newReader(d, home, -1)
	ctx := context.Background()
	for i, want := range []int{1, 0, 0} {
		st, err := r.Pass(ctx)
		if err != nil || st.Errors != want {
			t.Fatalf("pass %d: %+v %v", i, st, err)
		}
	}
	if tot := r.Totals(); tot.Errors != 1 || tot.LastError == "" {
		t.Fatalf("totals %+v", tot)
	}
	// Changed (still broken): read and counted again.
	writeFile(t, p, "still not zstd")
	if st, err := r.Pass(ctx); err != nil || st.Errors != 1 {
		t.Fatalf("changed file: %+v %v", st, err)
	}
	// Repaired: imported.
	copyFile(t, fileZ, p)
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	if st := pass(t, r); st.Events == 0 {
		t.Fatalf("repaired file: %+v", st)
	}
}

// Turning codex.enabled off in the running daemon resets the first pass:
// files written meanwhile are imported as history when it is back on.
func TestOffOnInRunLoopResetsFirstPass(t *testing.T) {
	d := openStore(t)
	home := t.TempDir()
	copyFile(t, filepath.Join(fixtureHome, fileB), filepath.Join(home, fileB))
	var on atomic.Bool
	on.Store(true)
	r := New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Home: func(context.Context) string { return home },
		Enabled: func(context.Context) bool { return on.Load() }, Interval: 20 * time.Millisecond,
		FindGit: fakeGit, GitInfo: fakeGitInfo, Now: func() time.Time { return testNow }})
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer r.Stop(context.Background())
	wait := func(n int) {
		for dl := time.Now().Add(5 * time.Second); r.Totals().Passes < n; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(dl) {
				t.Fatalf("no pass %d", n)
			}
		}
	}
	wait(1)
	on.Store(false)
	time.Sleep(200 * time.Millisecond) // several disabled rescans
	copyFile(t, filepath.Join(fixtureHome, fileA), filepath.Join(home, fileA))
	p := r.Totals().Passes
	on.Store(true)
	wait(p + 1)
	a := ofThread(codexEvents(t, d), threadA)
	if len(a) == 0 || sourcesOf(a)[events.SourceRollout] != 0 {
		t.Fatalf("after off and on: %d events, sources %v; want all backfill", len(a), sourcesOf(a))
	}
}

// A file system error (here permissions) may pass, so the file is retried
// on the next pass even though its size and mtime did not change.
func TestFileSystemFailureRetried(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions that apply to this user")
	}
	d := openStore(t)
	home := t.TempDir()
	p := filepath.Join(home, fileA)
	copyFile(t, filepath.Join(fixtureHome, fileA), p)
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	r := newReader(d, home, -1)
	if st, _ := r.Pass(context.Background()); st.Errors != 1 {
		t.Fatalf("unreadable file: %+v", st)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	pass(t, r)
	if n := len(ofThread(codexEvents(t, d), threadA)); n == 0 {
		t.Fatal("file never retried after a permissions error")
	}
}

package claude

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

// TestIngestGitInfoHangs (M1): a repository whose details lookup never
// returns delays the pass by the timeout at most; its records still ingest.
func TestIngestGitInfoHangs(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	hang := func(context.Context, string) GitInfo { <-block; return GitInfo{RemoteURL: "x", UserEmail: "y"} }
	ing := New(Options{Store: d, Spool: sp, GitInfo: hang})
	ing.opts.gitInfoTimeout = 50 * time.Millisecond
	done := make(chan Stats, 1)
	go func() {
		st, err := ing.IngestOnce(ctx)
		if err != nil {
			t.Error(err)
		}
		done <- st
	}()
	select {
	case st := <-done:
		if st.Ingested != len(names) {
			t.Fatalf("stats %+v for %d files", st, len(names))
		}
	case <-time.After(30 * time.Second):
		t.Fatal("ingest blocked on the repo details lookup")
	}
}

// TestIngestGitInfoPassBudget (review of M1): several hanging repos cost a
// pass the lookup budget, not one timeout each; their repo.discovered is
// deferred and every record still ingests.
func TestIngestGitInfoPassBudget(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "fragmented-cell") // three repos
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	hang := func(context.Context, string) GitInfo { <-block; return GitInfo{RemoteURL: "x", UserEmail: "y"} }
	ing := New(Options{Store: d, Spool: sp, GitInfo: hang})
	ing.opts.gitInfoTimeout = time.Minute
	ing.opts.gitInfoBudget = 200 * time.Millisecond
	start := time.Now()
	st, err := ing.IngestOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("pass took %v", took)
	}
	if st.Ingested != len(names) || st.Repos != 0 {
		t.Fatalf("stats %+v for %d files", st, len(names))
	}
	if n := len(ing.known); n != 0 {
		t.Fatalf("deferred repos marked known: %d", n)
	}
}

// TestIngestGitInfoPanics (M2): a lookup that panics counts as unknown.
func TestIngestGitInfoPanics(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	boom := func(context.Context, string) GitInfo { panic("remote https://user:secret@x") }
	st, err := New(Options{Store: d, Spool: sp, GitInfo: boom}).IngestOnce(ctx)
	if err != nil || st.Ingested != len(names) {
		t.Fatalf("stats %+v, %v", st, err)
	}
}

// panicStore panics inside the store command whenever the batch holds the
// poison record, like a projector or normalization bug tripped by one
// input would.
type panicStore struct {
	store.Store
	poison string
}

func (p panicStore) Command(ctx context.Context, fn func(context.Context, store.Tx) ([]events.Draft, error)) ([]events.Envelope, error) {
	return p.Store.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		drafts, err := fn(ctx, tx)
		for _, d := range drafts {
			if d.ID == p.poison {
				panic("prompt text of " + d.ID)
			}
		}
		return drafts, err
	})
}

// TestIngestPoisonRecord (M2): a record whose ingestion panics is
// quarantined on the first pass, the others ingest, and the next pass is
// clean (no crash loop, no stuck store transaction).
func TestIngestPoisonRecord(t *testing.T) {
	d := openStore(t)
	sp, names := stage(t, "single-repo")
	poison := strings.TrimSuffix(names[len(names)/2], spool.FileExt)
	var logs bytes.Buffer
	ing := New(Options{Store: panicStore{Store: d, poison: poison}, Spool: sp, GitInfo: fixtureGit, Logger: newTestLogger(&logs)})
	st, err := ing.IngestOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Quarantined != 1 || st.Ingested != len(names)-1 {
		t.Fatalf("stats %+v for %d files", st, len(names))
	}
	q := filepath.Join(sp, spool.QuarantineDir, poison+spool.FileExt)
	if _, err := os.Stat(q); err != nil {
		t.Fatalf("poison record not quarantined: %v", err)
	}
	if strings.Contains(logs.String(), "prompt text") {
		t.Fatalf("panic value logged: %s", logs.String())
	}
	if reason, _ := os.ReadFile(q + ".error.txt"); strings.Contains(string(reason), "prompt text") || !strings.Contains(string(reason), "panic") {
		t.Fatalf("quarantine reason %q", reason)
	}
	st, err = ing.IngestOnce(ctx)
	if err != nil || st != (Stats{}) {
		t.Fatalf("second pass %+v, %v", st, err)
	}
	// The store is still writable.
	if _, err := d.Command(ctx, func(context.Context, store.Tx) ([]events.Draft, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
}

// TestRemoteURLCraftedRepos (M1): a FIFO-free set of hostile git files
// (config symlinked to /dev/zero or a huge config) is refused or capped at
// once.
func TestRemoteURLCraftedRepos(t *testing.T) {
	big := t.TempDir()
	var cfgText strings.Builder
	cfgText.WriteString("[remote \"origin\"]\n\turl = https://example.com/a.git\n")
	for cfgText.Len() < 2*gitsrc.ConfigLimit {
		cfgText.WriteString("[branch \"b\"]\n\tremote = origin\n")
	}
	cfgText.WriteString("[remote \"late\"]\n\turl = https://example.com/late.git\n")
	write(t, filepath.Join(big, ".git", "config"), cfgText.String())
	if got := RemoteURL(big); got != "https://example.com/a.git" {
		t.Fatalf("oversized config: %q", got)
	}
	if !symlinkOK(t) {
		return
	}
	link := t.TempDir()
	target := filepath.Join(t.TempDir(), "config")
	write(t, target, cfg)
	if err := os.MkdirAll(filepath.Join(link, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(link, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	if got := RemoteURL(link); got != "" {
		t.Fatalf("symlinked config followed: %q", got)
	}
}

func newTestLogger(w *bytes.Buffer) *slog.Logger { return slog.New(slog.NewJSONHandler(w, nil)) }

func symlinkOK(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(dir, "l")); err != nil {
		t.Logf("symlinks unavailable: %v", err)
		return false
	}
	return true
}

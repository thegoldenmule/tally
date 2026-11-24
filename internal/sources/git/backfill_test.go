package git_test

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/sources/git"
)

func TestBackfillMainRoots(t *testing.T) {
	d := openStore(t)
	main, linked, missing := t.TempDir(), t.TempDir(), t.TempDir()
	gitdir := filepath.Join(main, ".git", "worktrees", "linked")
	writePointer(t, filepath.Join(gitdir, "commondir"), "../..")
	writePointer(t, filepath.Join(linked, ".git"), "gitdir: "+gitdir)
	seen := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	meta := events.Meta{OccurredAt: seen, Source: events.SourceHook}
	for _, root := range []string{main, linked, missing, "//server/share/repo"} {
		payload := events.RepoDiscoveredV1{Root: root}
		if root == main {
			payload.MainRoot = main // already recorded at discovery
		}
		stream := events.RepoStream(model.RepoIDForRoot(root))
		if _, err := d.Append(ctx, []events.Draft{mustDraft(t, stream, payload, meta)}); err != nil {
			t.Fatal(err)
		}
	}
	backfill := git.NewMainRootBackfill(d, seen.Add(time.Hour), slog.Default())
	for pass := range 3 {
		if pass == 1 {
			writePointer(t, filepath.Join(missing, ".git", "config"), "")
		}
		if err := backfill.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		listed, err := repos.List(ctx, d.ReadDB())
		if err != nil || len(listed) != 4 {
			t.Fatalf("pass %d: repos = %+v, err = %v", pass, listed, err)
		}
		for _, repo := range listed {
			want, count := "", 1
			switch repo.Root {
			case main:
				want = main
			case linked:
				want, count = main, 2
			case missing:
				if pass >= 1 {
					want, count = missing, 2
				}
			}
			if repo.MainRoot != want || !repo.FirstSeen.Equal(seen) || !repo.LastSeen.Equal(seen) {
				t.Errorf("pass %d: repo %+v, want main root %q and activity at %v", pass, repo, want, seen)
			}
			envs, err := d.ReadStream(ctx, events.RepoStream(repo.ID), 0)
			if err != nil || len(envs) != count || (count == 2 && envs[1].Type != events.TypeRepoMainRootResolved) {
				t.Errorf("pass %d: stream for %s = %+v, err = %v", pass, repo.Root, envs, err)
			}
		}
	}
}

func TestMainRootBackfillSkipsStalledLookup(t *testing.T) {
	d := openStore(t)
	// ReposWithoutMainRoot orders by id. Stall the first and resolve the next.
	stalled, next := "/first", "/next"
	if model.RepoIDForRoot(stalled) > model.RepoIDForRoot(next) {
		stalled, next = next, stalled
	}
	discover(t, d, stalled, "", false)
	discover(t, d, next, "", false)
	release := make(chan struct{})
	defer close(release)
	backfill := git.NewMainRootBackfill(d, time.Now(), slog.Default())
	backfill.SetLookup(func(root string) string {
		if root == stalled {
			<-release
		}
		return root
	}, 50*time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- backfill.RunOnce(ctx) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("backfill blocked on the stalled checkout")
	}
	listed, err := repos.List(ctx, d.ReadDB())
	if err != nil || len(listed) != 2 {
		t.Fatalf("repos = %+v, err = %v", listed, err)
	}
	for _, repo := range listed {
		if (repo.Root == stalled && repo.MainRoot != "") || (repo.Root == next && repo.MainRoot != next) {
			t.Errorf("unexpected main root for %s: %q", repo.Root, repo.MainRoot)
		}
	}
}

func TestMainRootBackfillStartAndStopDuringLookup(t *testing.T) {
	d := openStore(t)
	id := discover(t, d, "/stalled", "", false)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	backfill := git.NewMainRootBackfill(d, time.Now(), slog.Default())
	backfill.SetLookup(func(root string) string {
		close(entered)
		<-release
		return root
	}, time.Hour)
	deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- backfill.Start(t.Context()) }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-deadline.Done():
		t.Fatal("startup waited for the backfill")
	}
	select {
	case <-entered:
	case <-deadline.Done():
		t.Fatal("backfill did not start")
	}
	if err := backfill.Stop(deadline); err != nil {
		t.Fatalf("stop waited for the filesystem lookup: %v", err)
	}
	stream, err := d.ReadStream(ctx, events.RepoStream(id), 0)
	if err != nil || len(stream) != 1 {
		t.Fatalf("expected only the discovery event, got %+v, err = %v", stream, err)
	}
}

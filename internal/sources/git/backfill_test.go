package git_test

import (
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
	for pass := range 3 {
		if pass == 1 {
			writePointer(t, filepath.Join(missing, ".git", "config"), "")
		}
		if err := git.BackfillMainRoots(ctx, d, seen.Add(time.Hour)); err != nil {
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

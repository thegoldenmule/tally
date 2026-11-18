package git_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/sources/git"
)

func physical(t *testing.T, p string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestScannerWorktreeLifecycle(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	main := newRepo(t, "me@example.com")
	main.root = physical(t, main.root)
	yesterday := time.Now().AddDate(0, 0, -1)
	at := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 12, 0, 0, 0, time.Local).UTC()
	start := at
	sha := main.commit("me@example.com", "a", "one", at.Add(-time.Hour))
	checkout := filepath.Join(main.root, ".claude", "worktrees", "feature")
	external := filepath.Join(physical(t, t.TempDir()), "external")
	main.git(nil, "worktree", "add", "-q", "-b", "feature", checkout)
	main.git(nil, "worktree", "add", "-q", "--detach", external)
	id := discover(t, d, checkout, "", false)
	ext := discover(t, d, external, "", false)
	parent := model.RepoIDForRoot(main.root)
	scan := func() {
		t.Helper()
		// Restart for every scan: persisted facts deduplicate both links and commits.
		s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Now: func() time.Time { return at }})
		if err := s.ScanAll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	scan()
	if cs := commits(t, d); len(cs) != 1 || cs[0].SHA != sha || cs[0].RepoID != parent {
		t.Fatalf("shared commits: %+v", cs)
	}
	var observations int
	if err := d.ReadDB().QueryRow("SELECT COUNT(*) FROM events WHERE type = ?", events.TypeGitCommitSeen).Scan(&observations); err != nil || observations != 1 {
		t.Fatalf("shared commit observations: %d, %v", observations, err)
	}
	history := func() []model.WorktreeLink {
		t.Helper()
		links, err := repos.LinksBetween(ctx, d.ReadDB(), start.Add(-time.Hour), at.Add(2*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return links
	}
	if links := history(); len(links) != 2 {
		t.Fatalf("duplicate/missing discoveries: %+v", links)
	}
	at = at.Add(time.Minute)
	main.git(nil, "worktree", "remove", checkout)
	main.git(nil, "clone", "-q", main.root, checkout)
	replacement := repo{t: t, root: checkout}
	replacement.git(nil, "config", "user.email", "me@example.com")
	replacementSHA := replacement.commit("me@example.com", "replacement", "independent", at)
	// A symlink to a different valid worktree fails reciprocal verification.
	main.git(nil, "worktree", "move", external, external+"-moved")
	if err := os.Symlink(external+"-moved", external); err != nil {
		t.Skip(err)
	}
	scan()
	scan()
	if !slices.ContainsFunc(commits(t, d), func(c model.Commit) bool { return c.SHA == replacementSHA && c.RepoID == id }) {
		t.Fatal("missing replacement clone commit")
	}
	// Retarget the same symlink to the replacement clone. Its commits must
	// never acquire the previous parent's ID, even after another restart.
	if err := os.Remove(external); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(checkout, external); err != nil {
		t.Fatal(err)
	}
	scan()
	for _, c := range commits(t, d) {
		if c.SHA == replacementSHA && c.RepoID == parent {
			t.Fatalf("retargeted symlink attributed clone to %s", parent)
		}
	}
	before := history()
	if len(before) != 2 {
		t.Fatalf("link history: %+v", before)
	}
	for _, l := range before {
		if (l.WorktreeRepoID != id && l.WorktreeRepoID != ext) || l.MainRepoID != parent || !l.From.Equal(start) || l.Until == nil || !l.Until.Equal(at) {
			t.Fatalf("interval: %+v", l)
		}
	}
	// Backfilled activity on either side of the unlink uses its own timestamp.
	for i, when := range []time.Time{start.Add(10 * time.Second), at.Add(10 * time.Second)} {
		session := []string{"linked", "replacement"}[i]
		for _, x := range []struct {
			kind string
			when time.Time
		}{{"UserPromptSubmit", when}, {"Stop", when.Add(5 * time.Second)}} {
			h := events.ClaudeHookV1{HookEvent: x.kind, SessionID: session, PromptID: "p", Cwd: checkout, RepoRoot: checkout, RepoID: id, Branch: session}
			if _, err := d.Append(ctx, []events.Draft{mustDraft(t, events.SessionStream(session), h, events.Meta{Source: events.SourceHook, OccurredAt: x.when})}); err != nil {
				t.Fatal(err)
			}
		}
	}
	b := daymodel.Builder{DB: d.ReadDB()}
	day := func() model.DayModel {
		t.Helper()
		settings, err := b.Settings(ctx)
		if err != nil {
			t.Fatal(err)
		}
		loc, err := daymodel.Zone(settings)
		if err != nil {
			t.Fatal(err)
		}
		date := model.MustParseLocalDate(start.In(loc).Format("2006-01-02"))
		snap, err := b.Snapshot(ctx, date)
		if err != nil {
			t.Fatal(err)
		}
		return engine.Propose(date, loc, snap.Inputs, snap.Settings)
	}
	dm := day()
	for i, when := range []time.Time{start.Add(11 * time.Second), at.Add(11 * time.Second)} {
		found := false
		for _, l := range dm.Lanes.Agents {
			for _, block := range l.Blocks {
				if block.SessionID == []string{"linked", "replacement"}[i] && !when.Before(block.Start) && when.Before(block.End) {
					found = true
					if l.Key != []string{parent, id}[i] {
						t.Fatalf("activity at %s in lane %q", when, l.Key)
					}
				}
			}
		}
		if !found {
			t.Fatalf("missing activity at %s", when)
		}
	}
	if _, err := d.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, history()) || !reflect.DeepEqual(dm, day()) {
		t.Fatal("replay changed intervals or day model")
	}
}

func TestBareWorktreeCommonOwnsItsID(t *testing.T) {
	isolateGit(t)
	for _, name := range []string{"repo.git", ".git"} {
		t.Run(name, func(t *testing.T) {
			d := openStore(t)
			seed := newRepo(t, "me@example.com")
			seed.commit("me@example.com", "a", "bare commit", time.Now().Add(-time.Minute))
			base := physical(t, t.TempDir())
			common := filepath.Join(base, name)
			seed.git(nil, "clone", "--bare", "-q", seed.root, common)
			wt := filepath.Join(base, "checkout")
			seed.git(nil, "--git-dir", common, "worktree", "add", "-q", "--detach", wt)
			if name == ".git" {
				// With worktreeConfig enabled Git permits core.bare to live
				// exclusively in the main checkout's own config.
				seed.git(nil, "--git-dir", common, "config", "extensions.worktreeConfig", "true")
				seed.git(nil, "config", "--file", filepath.Join(common, "config.worktree"), "core.bare", "true")
				seed.git(nil, "config", "--file", filepath.Join(common, "config"), "--unset", "core.bare")
			}
			discover(t, d, wt, "", false)
			s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Emails: func() []string { return []string{"me@example.com"} }})
			if err := s.ScanAll(ctx); err != nil {
				t.Fatal(err)
			}
			cs := commits(t, d)
			if len(cs) != 1 || cs[0].RepoID != model.RepoIDForRoot(common) {
				t.Fatalf("bare common %s: %+v", common, cs)
			}
		})
	}
}

func TestRemovedCheckoutDoesNotScanEnclosingRepo(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	main := newRepo(t, "me@example.com")
	main.root = physical(t, main.root)
	at := time.Now()
	main.commit("me@example.com", "a", "one", at.Add(-time.Hour))
	checkout := filepath.Join(main.root, ".claude", "worktrees", "wt")
	main.git(nil, "worktree", "add", "--detach", checkout)
	id := discover(t, d, checkout, "me@example.com", false)
	scan := git.New(git.Options{Appender: d, Read: d.ReadDB(), Now: func() time.Time { return at }})
	run := func() {
		t.Helper()
		if err := scan.ScanRepos(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	run()
	main.git(nil, "worktree", "remove", checkout)
	if err := os.MkdirAll(checkout, 0o700); err != nil {
		t.Fatal(err)
	}
	at = at.Add(time.Minute)
	run()
	if got := scan.Report().Repos[0].Skipped; got != git.SkipMissing {
		t.Fatalf("removed checkout: %q", got)
	}
	// A later clone has an older commit outside the incremental scan overlap.
	main.git(nil, "clone", "-q", main.root, checkout)
	clone := repo{t: t, root: checkout}
	older := clone.commit("me@example.com", "older", "independent history", at.Add(-48*time.Hour))
	run()
	if !slices.ContainsFunc(commits(t, d), func(c model.Commit) bool { return c.RepoID == id && c.SHA == older }) {
		t.Fatal("reused checkout retained the linked scanner's watermark")
	}
}

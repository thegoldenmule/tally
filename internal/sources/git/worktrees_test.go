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
	identity := filepath.Join(t.TempDir(), "identity")
	if err := os.WriteFile(identity, []byte("[user]\n email = me@example.com\n"), 0600); err != nil {
		t.Fatal(err)
	}
	main.git(nil, "config", "include.path", identity)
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
	cs := commits(t, d)
	for _, want := range []string{id, ext} {
		if !slices.ContainsFunc(cs, func(c model.Commit) bool { return c.SHA == sha && c.RepoID == want }) {
			t.Fatalf("missing checkout commit %s: %+v", want, cs)
		}
	}
	if rs, err := repos.List(ctx, d.ReadDB()); err != nil || len(rs) != 2 {
		t.Fatalf("link discovery changed scan targets: %+v, %v", rs, err)
	}
	var observations int
	if err := d.ReadDB().QueryRow("SELECT COUNT(*) FROM events WHERE type = ?", events.TypeGitCommitSeen).Scan(&observations); err != nil || observations != 2 {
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
		if (l.WorktreeRepoID != id && l.WorktreeRepoID != ext) || l.MainRepoID != parent || l.MainRoot != main.root || !l.From.Equal(start) || l.Until == nil || !l.Until.Equal(at) {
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

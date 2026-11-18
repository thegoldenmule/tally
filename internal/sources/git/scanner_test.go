package git_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/hook"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/sources/git"
	"github.com/thegoldenmule/tally/internal/sources/git/projector"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

var ctx = context.Background()

// isolateGit keeps the developer's and the machine's git config out of the
// tests: no global or system config, a scratch HOME.
func isolateGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	home := t.TempDir()
	empty := filepath.Join(home, "empty.gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", empty)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}

// repo is a temp git repository.
type repo struct {
	t    *testing.T
	root string
}

func newRepo(t *testing.T, email string) *repo {
	t.Helper()
	r := &repo{t: t, root: gitmeta.CanonicalRoot(t.TempDir())}
	r.git(nil, "init", "-q", "-b", "main")
	if email != "" {
		r.git(nil, "config", "user.email", email)
	}
	return r
}

func (r *repo) git(env []string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.root}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes file and commits it as author email at when.
func (r *repo) commit(email, file, subject string, when time.Time) string {
	r.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(r.root, file)), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.root, file), []byte(subject), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.git(nil, "add", file)
	date := when.Format(time.RFC3339)
	r.git([]string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date, "GIT_AUTHOR_NAME=A", "GIT_COMMITTER_NAME=A",
		"GIT_AUTHOR_EMAIL=" + email, "GIT_COMMITTER_EMAIL=" + email}, "commit", "-q", "--no-gpg-sign", "-m", subject)
	return r.git(nil, "rev-parse", "HEAD")
}

func openStore(t *testing.T) *store.DB {
	t.Helper()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func discover(t *testing.T, d *store.DB, root, email string, ignored bool) string {
	t.Helper()
	id := model.RepoIDForRoot(root)
	m := events.Meta{Source: events.SourceHook, OccurredAt: time.Now()}
	drafts := []events.Draft{mustDraft(t, events.RepoStream(id), events.RepoDiscoveredV1{Root: root, Name: filepath.Base(root), UserEmail: email}, m)}
	if ignored {
		drafts = append(drafts, mustDraft(t, events.RepoStream(id), events.RepoUpdatedV1{Ignored: true}, m))
	}
	if _, err := d.Append(ctx, drafts); err != nil {
		t.Fatal(err)
	}
	return id
}

func mustDraft(t *testing.T, stream string, v any, m events.Meta) events.Draft {
	t.Helper()
	d, err := events.NewDraft(stream, v, m)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func commits(t *testing.T, d *store.DB) []model.Commit {
	t.Helper()
	cs, err := projector.List(ctx, d.ReadDB(), time.Now().Add(-365*24*time.Hour), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func subjects(cs []model.Commit) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Subject)
	}
	slices.Sort(out)
	return out
}

func TestScannerFindsOnlyTheUsersCommits(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	now := time.Now().Truncate(time.Second)
	a := newRepo(t, "me@example.com")
	a.commit("me@example.com", "a.go", "mine on main", now.Add(-3*time.Hour))
	a.commit("other@example.com", "b.go", "someone else", now.Add(-2*time.Hour))
	a.commit("Me.Work@Corp.example", "c/d.go", "work identity", now.Add(-90*time.Minute))
	a.git(nil, "checkout", "-q", "-b", "side")
	sideSHA := a.commit("me@example.com", "side.go", "mine on a side branch", now.Add(-time.Hour))
	a.git(nil, "checkout", "-q", "main")
	a.commit("me+tag@example.com", "e.go", "plus address is another identity", now.Add(-30*time.Minute))
	a.commit("me@example.com", "old.go", "too old", now.Add(-60*24*time.Hour))
	idA := discover(t, d, a.root, "me@example.com", false)

	noEmail := newRepo(t, "")
	noEmail.commit("x@example.com", "x.go", "anyone", now.Add(-time.Hour))
	idNo := discover(t, d, noEmail.root, "", false)

	ign := newRepo(t, "me@example.com")
	ign.commit("me@example.com", "i.go", "ignored repo", now.Add(-time.Hour))
	idIgn := discover(t, d, ign.root, "me@example.com", true)

	idGone := discover(t, d, filepath.Join(t.TempDir(), "gone"), "me@example.com", false)

	s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Emails: func() []string { return []string{"me.work@corp.example"} }})
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	got := subjects(commits(t, d))
	want := []string{"mine on a side branch", "mine on main", "work identity"}
	if !slices.Equal(got, want) {
		t.Fatalf("commits %v, want %v", got, want)
	}
	for _, c := range commits(t, d) {
		if c.RepoID != idA {
			t.Fatalf("commit in repo %s", c.RepoID)
		}
		if c.SHA == sideSHA && !slices.Equal(c.FilesChanged, []string{"side.go"}) {
			t.Fatalf("side commit files %v", c.FilesChanged)
		}
		if c.Subject == "work identity" && (c.AuthorEmail != "me.work@corp.example" || !slices.Equal(c.FilesChanged, []string{"c/d.go"})) {
			t.Fatalf("work commit %+v", c)
		}
	}
	rep := s.Report()
	byID := map[string]git.RepoStatus{}
	for _, r := range rep.Repos {
		byID[r.RepoID] = r
	}
	if st := byID[idA]; st.Skipped != "" || st.Error != "" || st.Commits != 3 || st.LastScan == nil ||
		!slices.Equal(st.Emails, []string{"me.work@corp.example", "me@example.com"}) {
		t.Fatalf("repo a status %+v", st)
	}
	if byID[idIgn].Skipped != git.SkipIgnored || byID[idGone].Skipped != git.SkipMissing {
		t.Fatalf("skips %+v", rep.Repos)
	}

	// A rescan appends nothing new; a new commit is picked up.
	var before int
	_ = d.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE type = 'git.commit_seen'`).Scan(&before)
	a.commit("me@example.com", "f.go", "later", now.Add(-time.Minute))
	if err := s.ScanRepos(ctx, idA); err != nil {
		t.Fatal(err)
	}
	var after int
	_ = d.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE type = 'git.commit_seen'`).Scan(&after)
	if before != 3 || after != 4 || len(commits(t, d)) != 4 {
		t.Fatalf("events %d then %d", before, after)
	}

	// Without identity emails a repo with no user.email is skipped, and
	// git never runs for it.
	s0 := git.New(git.Options{Appender: d, Read: d.ReadDB(), Git: "/nonexistent/git"})
	if err := s0.ScanRepos(ctx, idNo); err != nil {
		t.Fatal(err)
	}
	if r := s0.Report().Repos; len(r) != 1 || r[0].Skipped != git.SkipNoEmail || !strings.Contains(r[0].Skipped, "Settings → Sources") {
		t.Fatalf("no-email repo %+v", r)
	}

	// Identity emails added later reach a repo without an email.
	s2 := git.New(git.Options{Appender: d, Read: d.ReadDB(), Emails: func() []string { return []string{"x@example.com"} }})
	if err := s2.ScanRepos(ctx, idNo); err != nil {
		t.Fatal(err)
	}
	if got := subjects(commits(t, d)); !slices.Contains(got, "anyone") {
		t.Fatalf("commits %v", got)
	}
}

func TestScannerFoldsLinkedCheckouts(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	now := time.Now().Truncate(time.Second)
	main := newRepo(t, "me@example.com")
	// Git writes its physical path into .git pointers.
	main.root = main.git(nil, "rev-parse", "--show-toplevel")
	main.git(nil, "remote", "add", "origin", "https://example.com/tally.git")
	shared := main.commit("me@example.com", "main.go", "shared", now.Add(-time.Hour))
	nested := filepath.Join(main.root, ".claude", "worktrees", "agent")
	external := filepath.Join(t.TempDir(), "feature")
	clone := filepath.Join(main.root, ".claude", "worktrees", "clone")
	main.git(nil, "worktree", "add", "-q", "-b", "ui/worktree", nested)
	main.git(nil, "worktree", "add", "-q", "--detach", external)
	main.git(nil, "clone", "-q", main.root, clone)
	(&repo{t: t, root: clone}).git(nil, "remote", "set-url", "origin", "https://example.com/tally.git")
	detached := (&repo{t: t, root: external}).commit("me@example.com", "detached.go", "detached", now.Add(-time.Minute))

	if g := hook.FindGit(nested); g == nil || g.RepoRoot != nested || g.CommonRoot != main.root || g.Branch != "ui/worktree" {
		t.Fatalf("nested worktree evidence %+v", g)
	}
	extPhysical := (&repo{t: t, root: external}).git(nil, "rev-parse", "--show-toplevel")
	if g := hook.FindGit(extPhysical); g == nil || g.RepoRoot != extPhysical || g.CommonRoot != main.root || !g.Detached {
		t.Fatalf("external worktree evidence %+v", g)
	}
	if g := hook.FindGit(clone); g == nil || g.RepoRoot != clone || g.CommonRoot != "" {
		t.Fatalf("separate clone %+v", g)
	}

	// These are the checkout IDs an older daemon would have stored.
	id := discover(t, d, main.root, "me@example.com", false)
	nestedID := discover(t, d, nested, "me@example.com", false)
	extID := model.RepoIDForRoot(extPhysical)
	cloneID := discover(t, d, clone, "me@example.com", false)

	observe := func(root string) {
		t.Helper()
		g := hook.FindGit(root)
		if g == nil {
			t.Fatalf("hook did not find %q", root)
		}
		h := events.ClaudeHookV1{HookEvent: "SessionStart", SessionID: "s", Cwd: root, RepoRoot: g.RepoRoot,
			RepoID: g.RepoID, CommonRoot: g.CommonRoot, CheckoutID: g.CheckoutID, Branch: g.Branch}
		draft := mustDraft(t, events.SessionStream("s"), h, events.Meta{OccurredAt: now, Source: events.SourceHook})
		if _, err := d.Append(ctx, []events.Draft{draft}); err != nil {
			t.Fatal(err)
		}
	}
	observe(extPhysical)

	s := git.New(git.Options{Appender: d, Read: d.ReadDB()})
	// A scan requested for a legacy checkout scans the main repository.
	if err := s.ScanRepos(ctx, nestedID); err != nil {
		t.Fatal(err)
	}
	r := s.Report()
	if len(r.Repos) != 1 || r.Repos[0].RepoID != id || r.Repos[0].Commits != 2 {
		t.Fatalf("worktree scan %+v", r)
	}
	var checkout, branch string
	if err := d.ReadDB().QueryRow(`SELECT json_extract(data, '$.checkout_root'), json_extract(data, '$.branch') FROM events WHERE id = ?`,
		git.CommitEventID(id, shared)).Scan(&checkout, &branch); err != nil || checkout != nested || branch != "ui/worktree" {
		t.Fatalf("captured checkout %q, branch %q: %v", checkout, branch, err)
	}
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	cs := commits(t, d)
	if len(cs) != 3 {
		t.Fatalf("commits %+v", cs)
	}
	got := map[[2]string]bool{}
	for _, c := range cs {
		got[[2]string{c.RepoID, c.SHA}] = true
	}
	for _, want := range [][2]string{{id, shared}, {id, detached}, {cloneID, shared}} {
		if !got[want] {
			t.Errorf("missing %v in %v", want, got)
		}
	}
	var count int
	err := d.ReadDB().QueryRow(`SELECT COUNT(*) FROM events WHERE type = 'git.commit_seen'`).Scan(&count)
	if err != nil || count != 3 {
		t.Fatalf("commit event count %d: %v", count, err)
	}
	// Reuse the deleted checkout's path for an independent clone after the
	// linked scan has already emitted the main repo identity.
	main.git(nil, "worktree", "remove", external)
	main.git(nil, "clone", "-q", main.root, external)
	replacement := &repo{t: t, root: external}
	replacement.git(nil, "config", "user.email", "me@example.com")
	independent := replacement.commit("me@example.com", "own.go", "independent", now)
	observe(extPhysical)
	if err := s.ScanRepos(ctx, extID); err != nil {
		t.Fatal(err)
	}
	list, err := repos.List(ctx, d.ReadDB())
	if err != nil || !slices.ContainsFunc(list, func(r model.Repo) bool { return r.ID == extID && r.Root == extPhysical }) {
		t.Fatalf("replacement clone missing from catalog: %+v, %v", list, err)
	}
	if !slices.ContainsFunc(commits(t, d), func(c model.Commit) bool { return c.RepoID == extID && c.SHA == independent }) {
		t.Fatal("scanner failed to record replacement clone's commit under its own ID")
	}

}

// A Claude Stop in a known repo schedules a scan of that repo.
func TestScannerScansOnStop(t *testing.T) {
	scanOnTurnEnd(t, func(root, id string) []events.Draft {
		h := events.ClaudeHookV1{HookEvent: "Stop", SessionID: "s", PromptID: "p", RepoRoot: root, RepoID: id, Cwd: root}
		return []events.Draft{mustDraft(t, events.SessionStream("s"), h, events.Meta{Source: events.SourceHook, OccurredAt: time.Now()})}
	})
}

// A Codex turn end read live in a known repo schedules a scan too (the
// repo id may be left to the root); the first import of a file does not.
// The reader stamps the thread's cwd and repo on turn ends
// (internal/sources/codex TestTurnLinesCarryRepo), as these lines have.
func TestScannerScansOnCodexTurnEnd(t *testing.T) {
	for _, kind := range []events.CodexRolloutKind{events.CodexKindTurnCompleted, events.CodexKindTurnAborted} {
		t.Run(string(kind), func(t *testing.T) {
			scanOnTurnEnd(t, func(root, _ string) []events.Draft {
				line := func(k events.CodexRolloutKind, src events.Source) events.Draft {
					c := events.CodexRolloutSeenV1{Kind: k, ThreadID: "r", RootThreadID: "r", TurnID: "t", At: time.Now(),
						Cwd: root, RepoRoot: root, RolloutPath: "/x.jsonl"}
					return mustDraft(t, events.CodexStream("r"), c, events.Meta{Source: src, OccurredAt: time.Now()})
				}
				return []events.Draft{line(kind, events.SourceBackfill), line(events.CodexKindActivity, events.SourceRollout),
					line(kind, events.SourceRollout)}
			})
		})
	}
}

// debounceForTest is the scanner's nudge debounce (scanner.go).
const debounceForTest = 2 * time.Second

// scanOnTurnEnd checks that appending the turn-end drafts (one batch per
// draft) makes the scanner pick up a commit made after its first scan, and
// that no draft before the last one did.
func scanOnTurnEnd(t *testing.T, ends func(root, id string) []events.Draft) {
	isolateGit(t)
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	var s *git.Scanner
	d, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true,
		OnAppend: func(envs []events.Envelope) {
			if s != nil {
				s.Observe(envs)
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	a := newRepo(t, "me@example.com")
	id := discover(t, d, a.root, "", false)
	s = git.New(git.Options{Appender: d, Read: d.ReadDB(), Interval: func() time.Duration { return time.Hour }})
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Stop(ctx)
	waitFor(t, func() bool { return s.Report().Scans >= 1 })
	a.commit("me@example.com", "a.go", "after the first scan", time.Now().Add(-time.Minute))
	drafts := ends(a.root, id)
	for _, dr := range drafts[:len(drafts)-1] {
		if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
			t.Fatal(err)
		}
	}
	if len(drafts) > 1 {
		time.Sleep(debounceForTest + 300*time.Millisecond) // a nudge would have scanned by now
		if n := len(commits(t, d)); n != 0 || s.Report().Scans != 1 {
			t.Fatalf("scanned before the turn end: %d commits, %d scans", n, s.Report().Scans)
		}
	}
	if _, err := d.Append(ctx, drafts[len(drafts)-1:]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(commits(t, d)) == 1 })
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestArgsNeverWithoutAuthor(t *testing.T) {
	if _, err := git.Args("/r", time.Now(), nil); err == nil {
		t.Fatal("no emails must be refused")
	}
	if _, err := git.Args("/r", time.Now(), []string{""}); err == nil {
		t.Fatal("an empty email must be refused")
	}
	args, err := git.Args("/r", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), []string{"a@x.com", "b@y.com"})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"-C /r log --exclude=refs/stash --exclude=refs/notes/* --exclude=refs/prefetch/* --all", " -z ", "--since=2026-11-01T00:00:00Z", "--author=<a@x.com>", "--author=<b@y.com>", "--fixed-strings"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args %q lack %q", joined, want)
		}
	}
}

func TestEmails(t *testing.T) {
	got := git.Emails([]string{" Me@X.com ", "", "not-an-email", "b@y.com"}, "me@x.com")
	if !slices.Equal(got, []string{"b@y.com", "me@x.com"}) {
		t.Fatal(got)
	}
}

const (
	sha1 = "0123456789abcdef0123456789abcdef01234567"
	sha2 = "89abcdef0123456789abcdef0123456789abcdef"
	sha3 = "fedcba9876543210fedcba9876543210fedcba98"
)

// record is one commit as git log -z prints it with logFormat and
// --name-only: the header, then "\n" and the NUL-terminated files.
func record(sha, at, ct, email, subject string, files ...string) string {
	s := "/tally-commit\x00" + sha + "\x00" + at + "\x00" + ct + "\x00" + email + "\x00" + subject + "\x00"
	if len(files) > 0 {
		s += "\x00\n" + strings.Join(files, "\x00") + "\x00"
	}
	return s + "\x00"
}

func TestParseLog(t *testing.T) {
	out := record(sha1, "2026-11-02T10:00:00+01:00", "2026-11-02T10:05:00+01:00", "Me@X.com",
		"fix: a | b \x1e with\nnewline and /tally-commit", "src/a.go", "src/b c.go", "src/new\nline.go") +
		record(sha2, "2026-11-02T11:00:00Z", "2026-11-02T11:00:00Z", "me@x.com", "merge") +
		record("not-a-sha", "2026-11-02T11:00:00Z", "2026-11-02T11:00:00Z", "me@x.com", "SECRET subject") +
		record(sha3, "yesterday", "2026-11-02T11:00:00Z", "me@x.com", "bad date")
	cs, malformed := git.ParseLog("r1", []byte(out))
	if malformed != 2 || len(cs) != 2 {
		t.Fatalf("%d malformed, %+v", malformed, cs)
	}
	if cs[0].SHA != sha1 || !cs[0].AuthorTime.Equal(time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)) ||
		cs[0].AuthorTime.Location() != time.UTC || cs[0].Subject != "fix: a | b \x1e with\nnewline and /tally-commit" || cs[0].AuthorEmail != "me@x.com" ||
		!slices.Equal(cs[0].FilesChanged, []string{"src/a.go", "src/b c.go", "src/new\nline.go"}) || len(cs[1].FilesChanged) != 0 || cs[1].FilesChanged == nil {
		t.Fatalf("%+v", cs)
	}
	if cs, n := git.ParseLog("r1", []byte("/tally-commit\x00truncated")); len(cs) != 0 || n != 1 {
		t.Fatalf("truncated: %v %d", cs, n)
	}
}

// Real git output with a subject full of separators and control
// characters parses, and stash commits are not the user's commits.
func TestScannerHandlesOddSubjectsAndStash(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	now := time.Now().Truncate(time.Second)
	a := newRepo(t, "me@example.com")
	a.commit("me@example.com", "a.go", "odd \x1e subject\x1f with separators", now.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(a.root, "a.go"), []byte("work in progress"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.git([]string{"GIT_AUTHOR_EMAIL=me@example.com", "GIT_COMMITTER_EMAIL=me@example.com", "GIT_AUTHOR_NAME=A", "GIT_COMMITTER_NAME=A"}, "stash", "-q")
	if a.git(nil, "stash", "list") == "" {
		t.Fatal("no stash made")
	}
	discover(t, d, a.root, "me@example.com", false)
	s := git.New(git.Options{Appender: d, Read: d.ReadDB()})
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	got := commits(t, d)
	if len(got) != 1 || got[0].Subject != "odd \x1e subject\x1f with separators" {
		t.Fatalf("commits %+v", got)
	}
	if st := s.Report().Repos[0]; st.Malformed != 0 || st.Error != "" {
		t.Fatalf("status %+v", st)
	}
}

// When a repo's email set grows, the next scan looks back the whole window
// again: the new identity's older commits are found.
func TestScannerRescansWhenEmailsGrow(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	now := time.Now().Truncate(time.Second)
	a := newRepo(t, "me@example.com")
	a.commit("work@corp.example", "w.go", "older work commit", now.Add(-10*24*time.Hour))
	a.commit("me@example.com", "m.go", "mine", now.Add(-time.Hour))
	id := discover(t, d, a.root, "me@example.com", false)
	var identity []string
	s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Emails: func() []string { return identity }})
	if err := s.ScanRepos(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := subjects(commits(t, d)); !slices.Equal(got, []string{"mine"}) {
		t.Fatalf("first scan %v", got)
	}
	identity = []string{"work@corp.example"}
	if err := s.ScanRepos(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := subjects(commits(t, d)); !slices.Equal(got, []string{"mine", "older work commit"}) {
		t.Fatalf("after adding an email %v", got)
	}
}

func TestScannerCarriesLegacyWorktreeIgnore(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	today := time.Now()
	now := time.Date(today.Year(), today.Month(), today.Day(), 12, 0, 0, 0, time.Local)
	main := newRepo(t, "me@example.com")
	sha := main.commit("me@example.com", "seen.go", "hidden", now.Add(-time.Minute))
	wt := filepath.Join(gitmeta.CanonicalRoot(t.TempDir()), "wt")
	main.git(nil, "worktree", "add", "-q", "-b", "ignored", wt)
	legacy := discover(t, d, wt, "me@example.com", true)
	mainID := model.RepoIDForRoot(main.root)
	legacyCommit := events.GitCommitSeenV1{Commit: model.Commit{RepoID: legacy, SHA: sha, AuthorTime: now.Add(-time.Minute), CommitterTime: now.Add(-time.Minute)}}
	if _, err := d.Append(ctx, []events.Draft{mustDraft(t, events.RepoStream(legacy), legacyCommit, events.Meta{OccurredAt: now, Source: events.SourceGit})}); err != nil {
		t.Fatal(err)
	}

	s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Now: func() time.Time { return now }})
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	report := s.Report()
	if len(report.Repos) != 1 || report.Repos[0].RepoID != mainID || report.Repos[0].Skipped != git.SkipIgnored {
		t.Fatalf("scanner resumed on ignored worktree: %+v", report)
	}
	if got := commits(t, d); len(got) != 1 || got[0].RepoID != legacy {
		t.Fatalf("ignored scan appended commits or rewrote legacy evidence: %+v", got)
	}

	g := hook.FindGit(wt)
	h := events.ClaudeHookV1{SessionID: "ignored", PromptID: "p", HookEvent: "UserPromptSubmit", Cwd: wt,
		RepoRoot: g.RepoRoot, RepoID: g.RepoID, CommonRoot: g.CommonRoot, CheckoutID: g.CheckoutID, Branch: g.Branch}
	prompt := mustDraft(t, events.SessionStream(h.SessionID), h, events.Meta{OccurredAt: now.Add(-30 * time.Second), Source: events.SourceHook})
	if _, err := d.Append(ctx, []events.Draft{prompt}); err != nil {
		t.Fatal(err)
	}
	b := daymodel.Builder{DB: d.ReadDB()}
	date := model.MustParseLocalDate(now.Format("2006-01-02"))
	for range 2 {
		day, err := b.Day(ctx, date)
		if err != nil || len(day.Lanes.Agents) != 0 || len(day.Lanes.Commits) != 0 {
			t.Fatalf("ignored worktree evidence reappeared: %+v, %v", day.Lanes, err)
		}
		if _, err := d.Rebuild(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBareRepositoryWorktreeFoldsAndScans(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	source := newRepo(t, "me@example.com")
	sha := source.commit("me@example.com", "bare.go", "bare", time.Now().Add(-time.Minute))
	base := gitmeta.CanonicalRoot(t.TempDir())
	bare, wt := filepath.Join(base, "repo.git"), filepath.Join(base, "wt")
	source.git(nil, "clone", "--bare", "-q", source.root, bare)
	(&repo{t: t, root: bare}).git(nil, "worktree", "add", "-q", "-b", "from-bare", wt)
	g := hook.FindGit(wt)
	id := model.RepoIDForRoot(bare)
	if g == nil || g.CommonRoot != bare || g.RepoID != id || g.CheckoutID != model.RepoIDForRoot(wt) || g.Branch != "from-bare" {
		t.Fatalf("bare repository worktree: %+v", g)
	}
	discover(t, d, wt, "me@example.com", false)
	if err := git.New(git.Options{Appender: d, Read: d.ReadDB()}).ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := commits(t, d); len(got) != 1 || got[0].RepoID != id || got[0].SHA != sha {
		t.Fatalf("bare repository commits: %+v", got)
	}
}

// A periodic scan can run before the first hook or rollout after upgrade.
func TestScannerKeepsLegacySymlinkIDOnFirstScan(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	main := newRepo(t, "me@example.com")
	sha := main.commit("me@example.com", "file.go", "from the physical checkout", time.Now().Add(-time.Minute))
	alias := filepath.Join(t.TempDir(), "repo")
	if err := os.Symlink(main.root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	id := discover(t, d, alias, "me@example.com", false)
	if err := git.New(git.Options{Appender: d, Read: d.ReadDB()}).ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if got := commits(t, d); len(got) != 1 || got[0].RepoID != id || got[0].SHA != sha {
		t.Fatalf("scanner commit %+v", got)
	}
	catalog, err := repos.List(ctx, d.ReadDB())
	if err != nil || len(catalog) != 1 || catalog[0].ID != id || catalog[0].Root != main.root {
		t.Fatalf("catalog after scan %+v: %v", catalog, err)
	}
}

func TestSymlinkUpgradeKeepsRepoHistoryRulesAndIgnore(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	main := newRepo(t, "me@example.com")
	alias := filepath.Join(t.TempDir(), "repo")
	if err := os.Symlink(main.root, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	id := discover(t, d, alias, "me@example.com", true)
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local)
	user := events.Meta{Source: events.SourceUser, Actor: events.ActorUser, OccurredAt: at}
	rule := model.Rule{ID: "old-rule", Enabled: true, Match: model.RuleMatch{Kind: model.MatchRepo, Value: id}, Then: model.RuleThen{ProjectID: "project"}}
	old := events.ClaudeHookV1{HookEvent: "UserPromptSubmit", SessionID: "old", PromptID: "p1", Cwd: alias, RepoID: id, RepoRoot: alias}
	if _, err := d.Append(ctx, []events.Draft{
		mustDraft(t, events.SessionStream("old"), old, events.Meta{Source: events.SourceHook, OccurredAt: at}),
		mustDraft(t, events.RuleStream(rule.ID), events.RuleCreatedV1{Rule: rule}, user),
	}); err != nil {
		t.Fatal(err)
	}

	// Remove the symlink between hook capture and daemon ingestion. The spool
	// carries the verified spelling, and the event must carry the chosen ID.
	g := hook.FindGit(alias)
	if g == nil || g.RepoRoot != main.root || g.RepoID != model.RepoIDForRoot(main.root) {
		t.Fatalf("capture did not find physical repo: %+v", g)
	}
	const eventID = "01K00000000000000000000001"
	spoolDir := t.TempDir()
	queue := func(eventID, session, cwd string, at time.Time, g *spool.Git) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"hook_event_name": "UserPromptSubmit", "session_id": session, "prompt_id": "p2",
			"cwd": cwd, "transcript_path": filepath.Join(main.root, "session.jsonl")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := spool.Write(spoolDir, &spool.Record{SpoolV: spool.Version, ID: eventID, Git: g,
			ReceivedAt: at.UTC(), OS: "darwin", Env: map[string]string{}, Payload: payload}); err != nil {
			t.Fatal(err)
		}
	}
	queue(eventID, "new", alias, at.Add(time.Hour), g)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	queue("01K00000000000000000000002", "physical", main.root, at.Add(2*time.Hour), hook.FindGit(main.root))
	ingester := claude.New(claude.Options{Store: d, Spool: spoolDir, Settle: -1})
	if stats, err := ingester.IngestOnce(ctx); err != nil || stats.Ingested != 2 {
		t.Fatalf("ingest %+v: %v", stats, err)
	}
	env, err := d.EventByID(ctx, eventID)
	if err != nil {
		t.Fatal(err)
	}
	h, err := events.DecodeAs[events.ClaudeHookV1](events.Default, env)
	if err != nil || h.RepoID != id || h.RepoRoot != main.root {
		t.Fatalf("recorded identity %+v: %v", h, err)
	}
	scanner := git.New(git.Options{Appender: d, Read: d.ReadDB()})
	if err := scanner.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	if scans := scanner.Report().Repos; len(scans) != 1 || scans[0].RepoID != id || scans[0].Skipped != git.SkipIgnored {
		t.Fatalf("scanner lost ignore: %+v", scans)
	}
	for _, ignored := range []bool{true, false} {
		if !ignored {
			if _, err := d.Append(ctx, []events.Draft{mustDraft(t, events.RepoStream(id), events.RepoUpdatedV1{}, user)}); err != nil {
				t.Fatal(err)
			}
		}
		for _, rebuild := range []bool{false, true} {
			if rebuild {
				if _, err := d.Rebuild(ctx); err != nil {
					t.Fatal(err)
				}
			}
			catalog, err := repos.List(ctx, d.ReadDB())
			if err != nil || len(catalog) != 1 || catalog[0].ID != id || catalog[0].Root != main.root || catalog[0].Ignored != ignored {
				t.Fatalf("catalog %+v: %v", catalog, err)
			}
			b := daymodel.Builder{DB: d.ReadDB()}
			day, err := b.Day(ctx, model.DateOf(at))
			if err != nil {
				t.Fatal(err)
			}
			lanes := day.Lanes.Agents
			if ignored {
				if len(lanes) != 0 {
					t.Fatalf("ignored lanes %+v", lanes)
				}
				continue
			}
			if len(lanes) != 1 || lanes[0].Key != id {
				t.Fatalf("lanes %+v", lanes)
			}
			var sessions []string
			for _, block := range lanes[0].Blocks {
				if block.Kind == model.ActivityTurn {
					if block.RuleID != rule.ID || block.Key.ProjectID != rule.Then.ProjectID {
						t.Fatalf("rule lost on %+v", block)
					}
					sessions = append(sessions, block.SessionID)
				}
			}
			if !slices.Equal(sessions, []string{"old", "new", "physical"}) {
				t.Fatalf("turns in legacy repo lane: %v", sessions)
			}
		}
	}
}

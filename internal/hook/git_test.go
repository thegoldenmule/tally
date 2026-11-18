package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/spool"
)

func write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindGit(t *testing.T) {
	root := gitmeta.CanonicalRoot(t.TempDir())
	repo := filepath.Join(root, "repo")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/feature/ABC-123\n")
	deep := filepath.Join(repo, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	// Worktree: .git is a file with an absolute gitdir; HEAD there is detached.
	wt := filepath.Join(root, "wt")
	wtGit := filepath.Join(repo, ".git", "worktrees", "wt")
	write(t, filepath.Join(wtGit, "commondir"), "../..\n")
	write(t, filepath.Join(wtGit, "gitdir"), filepath.Join(wt, ".git")+"\n")
	write(t, filepath.Join(wtGit, "HEAD"), "4b825dc642cb6eb9a060e54bf8d69288fbee4904\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+wtGit+"\n")

	// Submodule: relative gitdir, CRLF line endings.
	sub := filepath.Join(repo, "vendor", "sub")
	write(t, filepath.Join(repo, ".git", "modules", "sub", "HEAD"), "ref: refs/heads/main\r\n")
	write(t, filepath.Join(sub, ".git"), "gitdir: ../../.git/modules/sub\r\n")

	// A HEAD pointing at a non-branch ref is detached.
	tag := filepath.Join(root, "tagged")
	write(t, filepath.Join(tag, ".git", "HEAD"), "ref: refs/tags/v1\n")

	// Broken .git file and unreadable HEAD: root known, branch unknown.
	broken := filepath.Join(root, "broken")
	write(t, filepath.Join(broken, ".git"), "nonsense\n")
	nohead := filepath.Join(root, "nohead")
	if err := os.MkdirAll(filepath.Join(nohead, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		cwd  string
		want *spool.Git
	}{
		{repo, &spool.Git{RepoRoot: repo, Branch: "feature/ABC-123"}},
		{deep, &spool.Git{RepoRoot: repo, Branch: "feature/ABC-123"}},
		{wt, &spool.Git{RepoRoot: wt, CommonRoot: repo, Detached: true}},
		{sub, &spool.Git{RepoRoot: sub, Branch: "main"}},
		{tag, &spool.Git{RepoRoot: tag, Detached: true}},
		{broken, &spool.Git{RepoRoot: broken}},
		{nohead, &spool.Git{RepoRoot: nohead}},
		{filepath.Join(root, "missing", "dir"), nil}, // walks up past missing dirs to none
		{"relative/path", nil},
		{"", nil},
	}
	for _, c := range cases {
		if c.want != nil {
			c.want.RepoID = gitmeta.RepoIDForRoot(c.want.RepoRoot)
			if c.want.CommonRoot != "" {
				c.want.CheckoutID, c.want.RepoID = c.want.RepoID, gitmeta.RepoIDForRoot(c.want.CommonRoot)
			}
		}
		got := FindGit(c.cwd)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("FindGit(%s) = %+v, want %+v", c.cwd, got, c.want)
		}
	}
}

func TestFindGitDepthLimit(t *testing.T) {
	root := gitmeta.CanonicalRoot(t.TempDir())
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	near := filepath.Join(append([]string{root}, strings.Split(strings.Repeat("d/", MaxGitDepth-1), "/")...)...)
	far := filepath.Join(near, "e", "f")
	if g := FindGit(near); g == nil || g.RepoRoot != root {
		t.Errorf("within limit: %+v", g)
	}
	if g := FindGit(far); g != nil {
		t.Errorf("beyond limit: %+v", g)
	}
}

func TestFindGitCanonicalizesSymlinkedCwd(t *testing.T) {
	base := gitmeta.CanonicalRoot(t.TempDir())
	repo := filepath.Join(base, "real", "repo")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	sub := filepath.Join(repo, "src")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(filepath.Dir(repo), alias); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	toSub := filepath.Join(base, "sub")
	if err := os.Symlink(sub, toSub); err != nil {
		t.Fatal(err)
	}
	want := FindGit(repo)
	if want == nil {
		t.Fatal("missing physical checkout")
	}
	for cwd, reported := range map[string]string{filepath.Join(alias, "repo", "src"): filepath.Join(alias, "repo"), toSub: ""} {
		want.ReportedRoot = reported
		got := FindGit(cwd)
		if got == nil || *got != *want || got.RepoRoot != repo || got.RepoID != gitmeta.RepoIDForRoot(repo) {
			t.Errorf("FindGit(%q) = %+v, physical checkout %+v", cwd, got, want)
		}
	}
}

func TestWorktreeCacheChecksGitfileAndExpires(t *testing.T) {
	base := gitmeta.CanonicalRoot(t.TempDir())
	root := filepath.Join(base, "wt")
	entry := filepath.Join(base, "main", ".git", "worktrees", "wt")
	dot, head := filepath.Join(root, ".git"), filepath.Join(entry, "HEAD")
	write(t, dot, "gitdir: "+entry+"\n")
	write(t, filepath.Join(entry, "commondir"), "../..\n")
	write(t, filepath.Join(entry, "gitdir"), dot+"\n")
	write(t, head, "ref: refs/heads/one\n")
	meta := func(now time.Time) gitmeta.Metadata {
		t.Helper()
		fi, err := os.Lstat(dot)
		if err != nil {
			t.Fatal(err)
		}
		return checkoutMetadata(root, fi, now)
	}
	now := time.Now()
	if got := meta(now); got.CommonRoot == "" || got.Branch != "one" {
		t.Fatalf("cold: %+v", got)
	}
	write(t, head, "ref: refs/heads/two\n")
	if got := meta(now.Add(worktreeTTL / 2)); got.Branch != "one" {
		t.Fatalf("cached: %+v", got)
	}
	if got := meta(now.Add(worktreeTTL)); got.Branch != "two" {
		t.Fatalf("expired: %+v", got)
	}
	write(t, dot, "gitdir: "+entry[:len(entry)-1]+"z\n")
	changed := now.Add(2 * time.Second)
	if err := os.Chtimes(dot, changed, changed); err != nil {
		t.Fatal(err)
	}
	if got := meta(now.Add(worktreeTTL + time.Millisecond)); got.CommonRoot != "" || got.Branch != "" {
		t.Fatalf("changed gitfile: %+v", got)
	}
}

func BenchmarkFindGitWorktree(b *testing.B) {
	base := gitmeta.CanonicalRoot(b.TempDir())
	root := filepath.Join(base, "wt")
	entry := filepath.Join(base, "main", ".git", "worktrees", "wt")
	dot := filepath.Join(root, ".git")
	write(b, dot, "gitdir: "+entry+"\n")
	write(b, filepath.Join(entry, "commondir"), "../..\n")
	write(b, filepath.Join(entry, "gitdir"), dot+"\n")
	write(b, filepath.Join(entry, "HEAD"), "ref: refs/heads/main\n")
	for _, kind := range []string{"cold", "cached"} {
		b.Run(kind, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if kind == "cold" {
					worktreeCache.Lock()
					delete(worktreeCache.entries, root)
					worktreeCache.Unlock()
				}
				if g := FindGit(root); g == nil || g.CommonRoot == "" {
					b.Fatal("lost worktree identity")
				}
			}
		})
	}
}

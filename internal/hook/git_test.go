package hook

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/spool"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFindGit(t *testing.T) {
	root := t.TempDir()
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
		got := FindGit(c.cwd)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("FindGit(%s) = %+v, want %+v", c.cwd, got, c.want)
		}
	}
}

func TestFindGitDepthLimit(t *testing.T) {
	root := t.TempDir()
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

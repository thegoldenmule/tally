//go:build unix

package hook

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/spool"
)

// TestFindGitFIFO: a FIFO named .git or HEAD must not block the hook.
func TestFindGitFIFO(t *testing.T) {
	root := gitmeta.CanonicalRoot(t.TempDir())
	fifoGit := filepath.Join(root, "fifo-git")
	fifoHead := filepath.Join(root, "fifo-head")
	if err := os.MkdirAll(fifoGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(fifoHead, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(fifoGit, ".git"), filepath.Join(fifoHead, ".git", "HEAD")} {
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Skipf("mkfifo: %v", err)
		}
	}
	zeroGit := filepath.Join(root, "zero-git")
	if err := os.MkdirAll(zeroGit, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(zeroGit, ".git")); err != nil {
		t.Fatal(err)
	}
	// A FIFO or device .git is not a repository (nil); a FIFO HEAD keeps the
	// root, without a branch.
	want := map[string]*spool.Git{fifoGit: nil, zeroGit: nil, fifoHead: {RepoRoot: fifoHead, RepoID: gitmeta.RepoIDForRoot(fifoHead)}}
	for dir, w := range want {
		done := make(chan *spool.Git, 1)
		go func() { done <- FindGit(dir) }()
		select {
		case g := <-done:
			if (g == nil) != (w == nil) || (g != nil && *g != *w) {
				t.Errorf("FindGit(%s) = %+v, want %+v", dir, g, w)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("FindGit(%s) blocked on a FIFO", dir)
		}
	}
}

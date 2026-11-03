//go:build unix

package hook

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"tally/internal/spool"
)

// TestFindGitFIFO: a FIFO named .git or HEAD must not block the hook.
func TestFindGitFIFO(t *testing.T) {
	root := t.TempDir()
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
	for _, dir := range []string{fifoGit, fifoHead} {
		done := make(chan *spool.Git, 1)
		go func() { done <- FindGit(dir) }()
		select {
		case g := <-done:
			if g == nil || g.RepoRoot != dir || g.Branch != "" || g.Detached {
				t.Errorf("FindGit(%s) = %+v", dir, g)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("FindGit(%s) blocked on a FIFO", dir)
		}
	}
}

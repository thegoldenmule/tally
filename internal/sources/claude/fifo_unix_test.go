//go:build !windows

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestRemoteURLFIFOAndDevice (M1): a FIFO .git, a FIFO commondir and a
// config symlinked to /dev/zero yield "" at once.
func TestRemoteURLFIFOAndDevice(t *testing.T) {
	fifoGit := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(fifoGit, ".git"), 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	zero := t.TempDir()
	if err := os.MkdirAll(filepath.Join(zero, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/dev/zero", filepath.Join(zero, ".git", "config")); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	gd := filepath.Join(t.TempDir(), "gd")
	if err := os.MkdirAll(gd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(gd, "commondir"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(wt, ".git"), "gitdir: "+gd+"\n")
	for _, root := range []string{fifoGit, zero, wt} {
		done := make(chan string, 1)
		go func() { done <- RemoteURL(root) }()
		select {
		case got := <-done:
			if got != "" {
				t.Errorf("RemoteURL(%s) = %q", root, got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("RemoteURL(%s) blocked", root)
		}
	}
}

// A FIFO named like a transcript is never opened (opening one blocks).
func TestBackfillSkipsFIFOs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "-r"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "-r", "s1.jsonl"), 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	if files := transcriptFiles(root); len(files) != 0 {
		t.Fatalf("files %v", files)
	}
}

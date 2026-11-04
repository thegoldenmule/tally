//go:build !windows

package claude

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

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

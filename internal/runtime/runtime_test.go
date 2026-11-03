package runtime

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestNewPaths(t *testing.T) {
	p := NewPaths(filepath.Join("data", "tally"), ".exe")
	if p.Bin != filepath.Join("data", "tally", "bin", "tally.exe") || p.SpoolIncoming != filepath.Join("data", "tally", "spool", "incoming") {
		t.Fatalf("%+v", p)
	}
	if p.DaemonJSON == p.DaemonLock {
		t.Fatal("daemon.json must be separate from the lock (Windows locks are mandatory)")
	}
}

func TestChildEnv(t *testing.T) {
	in := []string{"HOME=/Users/me", "CLAUDECODE=1", "CLAUDE_PID=1", "CLAUDE_CODE_MESSAGING_TOKEN=x", "TALLY_CHILD=1", "TALLY_DATA_DIR=/d", "CLAUDEX=keep", "PATH=/bin"}
	want := []string{"HOME=/Users/me", "TALLY_DATA_DIR=/d", "CLAUDEX=keep", "PATH=/bin"}
	if got := ChildEnv(in); !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

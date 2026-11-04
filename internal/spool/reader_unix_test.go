//go:build unix

package spool

import (
	"errors"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

// TestReadFIFO (L6): a FIFO named like a record is never opened (opening
// one blocks); it is returned as bad.
func TestReadFIFO(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), Dir))
	if err := r.Ensure(); err != nil {
		t.Fatal(err)
	}
	name := "01DDDDDDDDDDDDDDDDDDDDDDDD.json"
	if err := syscall.Mkfifo(filepath.Join(r.Incoming, name), 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan []*ParseError, 1)
	go func() {
		_, bad, _ := r.Read([]string{name})
		done <- bad
	}()
	select {
	case bad := <-done:
		if len(bad) != 1 || !errors.Is(bad[0].Err, safefile.ErrNotRegular) {
			t.Fatalf("bad %+v", bad)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Read blocked on a FIFO")
	}
}

package spool

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

// TestReadRefusesOddFiles (L6): a symlink or an oversized file in
// incoming is never followed or read whole; it is returned as bad, for the
// ingester to quarantine.
func TestReadRefusesOddFiles(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), Dir))
	if err := r.Ensure(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(r.Incoming, "01AAAAAAAAAAAAAAAAAAAAAAAA.json")); err != nil {
		t.Skipf("symlink: %v", err)
	}
	big := bytes.Repeat([]byte(" "), MaxRecordFileBytes+1)
	if err := os.WriteFile(filepath.Join(r.Incoming, "01BBBBBBBBBBBBBBBBBBBBBBBB.json"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	names, err := r.Pending()
	if err != nil || len(names) != 2 {
		t.Fatalf("pending %v %v", names, err)
	}
	items, bad, unreadable := r.Read(names)
	if len(items) != 0 || len(unreadable) != 0 || len(bad) != 2 {
		t.Fatalf("items %d bad %d unreadable %d", len(items), len(bad), len(unreadable))
	}
	if !errors.Is(bad[0].Err, safefile.ErrNotRegular) || !errors.Is(bad[1].Err, safefile.ErrTooLarge) {
		t.Fatalf("bad %v / %v", bad[0].Err, bad[1].Err)
	}
	for _, b := range bad {
		if _, err := r.QuarantineFile(b.Name, b.Err); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := r.QuarantineCount(); n != 2 {
		t.Fatalf("quarantined %d", n)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("the symlink target must stay untouched: %v", err)
	}
}

// TestReadParsePanic (M2): a record whose parsing panics is returned as
// bad, with only the panic's type in the error.
func TestReadParsePanic(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), Dir))
	if err := r.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Incoming, "01CCCCCCCCCCCCCCCCCCCCCCCC.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	parse = func([]byte) (*Record, error) { panic("record text") }
	t.Cleanup(func() { parse = Parse })
	_, bad, _ := r.Read([]string{"01CCCCCCCCCCCCCCCCCCCCCCCC.json"})
	if len(bad) != 1 || !strings.Contains(bad[0].Err.Error(), "panicked (string)") || strings.Contains(bad[0].Err.Error(), "record text") {
		t.Fatalf("bad %+v", bad)
	}
}

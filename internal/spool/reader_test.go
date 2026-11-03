package spool

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReader(t *testing.T) {
	r := NewReader(filepath.Join(t.TempDir(), Dir))
	if names, err := r.Pending(); err != nil || names != nil {
		t.Fatalf("missing dir: %v %v", names, err)
	}
	if err := r.Ensure(); err != nil {
		t.Fatal(err)
	}
	refs, err := filepath.Glob("../../testdata/fixtures/hooks/spool/*.json")
	if err != nil || len(refs) < 3 {
		t.Fatalf("fixtures %d %v", len(refs), err)
	}
	var ids []string
	for _, f := range refs[:3] {
		b, _ := os.ReadFile(f)
		rec, err := Parse(b)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, rec.ID)
		if err := os.WriteFile(filepath.Join(r.Incoming, Filename(rec.ID)), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for n, c := range map[string]string{"01ZZZZZZZZZZZZZZZZZZZZZZZZ.json": "{", ".hidden.json": "{}", "notes.txt": "x"} {
		_ = os.WriteFile(filepath.Join(r.Incoming, n), []byte(c), 0o600)
	}
	_ = os.Mkdir(filepath.Join(r.Incoming, "sub.json"), 0o700)
	names, err := r.Pending()
	if err != nil || len(names) != 4 || !slices.IsSorted(names) {
		t.Fatalf("pending %v %v", names, err)
	}
	items, bad, unreadable := r.Read(append(names, "vanished.json"))
	if len(items) != 3 || len(bad) != 1 || len(unreadable) != 0 || bad[0].Name != "01ZZZZZZZZZZZZZZZZZZZZZZZZ.json" {
		t.Fatalf("items %d bad %+v", len(items), bad)
	}
	for i := 1; i < len(items); i++ {
		a, b := items[i-1].Record, items[i].Record
		if a.ReceivedAt.After(b.ReceivedAt) {
			t.Fatal("items not in received_at order")
		}
	}
	var pe *ParseError
	if !errors.As(error(bad[0]), &pe) || !strings.Contains(pe.Error(), bad[0].Name) || pe.Unwrap() == nil {
		t.Fatalf("parse error %v", pe)
	}
	// Quarantine twice under the same name: the second gets a suffix.
	dst, err := r.QuarantineFile(bad[0].Name, bad[0].Err)
	if err != nil || filepath.Base(dst) != bad[0].Name {
		t.Fatalf("quarantine %q %v", dst, err)
	}
	_ = os.WriteFile(filepath.Join(r.Incoming, bad[0].Name), []byte("{"), 0o600)
	dst2, err := r.QuarantineFile(bad[0].Name, nil)
	if err != nil || filepath.Base(dst2) != "01ZZZZZZZZZZZZZZZZZZZZZZZZ-2.json" {
		t.Fatalf("second quarantine %q %v", dst2, err)
	}
	if n, err := r.QuarantineCount(); err != nil || n != 2 {
		t.Fatalf("quarantine count %d %v", n, err)
	}
	if _, err := os.Stat(dst + ".error.txt"); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err := r.Remove(Filename(id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Remove(Filename(ids[0])); err != nil {
		t.Fatalf("removing a missing file: %v", err)
	}
	if names, _ := r.Pending(); len(names) != 0 {
		t.Fatalf("left %v", names)
	}
}

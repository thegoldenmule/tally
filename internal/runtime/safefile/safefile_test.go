package safefile

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestReadFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadFile(p, 5); err != nil || string(b) != "hello" {
		t.Fatalf("ReadFile = %q, %v", b, err)
	}
	if _, err := ReadFile(p, 4); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over the cap: %v, want ErrTooLarge", err)
	}
	if _, err := ReadFile(dir, 10); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("directory: %v, want ErrNotRegular", err)
	}
	if _, err := ReadFile(filepath.Join(dir, "missing"), 10); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}

func TestReadHead(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, bytes.Repeat([]byte("x"), 100), 0o600); err != nil {
		t.Fatal(err)
	}
	b, cut, err := ReadHead(p, 10)
	if err != nil || len(b) != 10 || !cut {
		t.Fatalf("ReadHead = %d bytes, cut %v, %v", len(b), cut, err)
	}
	b, cut, err = ReadHead(p, 100)
	if err != nil || len(b) != 100 || cut {
		t.Fatalf("ReadHead exact = %d bytes, cut %v, %v", len(b), cut, err)
	}
}

func TestRefusesSymlink(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink: %v", err)
	}
	if _, err := ReadFile(link, 10); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("symlink: %v, want ErrNotRegular", err)
	}
	if _, _, err := ReadHead(link, 10); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("symlink head: %v, want ErrNotRegular", err)
	}
}

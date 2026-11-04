package store_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/store"
)

// The database and its -wal and -shm are private whatever the umask, and
// an existing database created 0644 is tightened at open.
func TestDBFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	path := filepath.Join(t.TempDir(), "tally.db")
	check := func(when string) {
		t.Helper()
		for _, p := range []string{path, path + "-wal", path + "-shm"} {
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			if m := fi.Mode().Perm(); m != 0o600 {
				t.Errorf("%s: %s is %v, want 0600", when, filepath.Base(p), m)
			}
		}
	}
	d, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.PutBlob(ctx, store.BlobPrompt, []byte("p"), time.Now()); err != nil {
		t.Fatal(err)
	}
	check("new database")
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// An older binary created the files 0644.
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if _, err := os.Stat(p); err == nil {
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(path+"-wal", nil, 0o644); err != nil { // make sure all three exist
		t.Fatal(err)
	}
	d = openAt(t, path, store.Options{})
	if _, err := d.PutBlob(ctx, store.BlobPrompt, []byte("p"), time.Now()); err != nil {
		t.Fatal(err)
	}
	check("reopened database")
}

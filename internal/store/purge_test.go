package store_test

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/store"
)

// canaryFiles reports which of the database's files contain canary.
func canaryFiles(t *testing.T, path string, canary []byte) []string {
	t.Helper()
	var found []string
	for _, p := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, canary) {
			found = append(found, filepath.Base(p))
		}
	}
	return found
}

// A purged blob's text is gone from the raw database bytes: secure_delete
// zeroes the cells, and the checkpoint after the purge copies the zeroed
// pages into tally.db and truncates tally.db-wal, which held the insert.
func TestPurgedTextLeavesNoTraceOnDisk(t *testing.T) {
	for _, tc := range []struct {
		name         string
		secureDelete bool
	}{{"secure_delete", true}, {"control without secure_delete", false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "tally.db")
			d := openAt(t, path, store.Options{})
			if !tc.secureDelete {
				if _, err := d.WriteDB().ExecContext(ctx, "PRAGMA secure_delete = OFF"); err != nil {
					t.Fatal(err)
				}
			}
			canary := []byte("CANARY-9b7e1d-the-secret-prompt")
			old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			// A small blob shares a page with a surviving one; a large one
			// spills into overflow pages that are freed whole.
			if _, err := d.PutBlob(ctx, store.BlobPrompt, canary, old); err != nil {
				t.Fatal(err)
			}
			if _, err := d.PutBlob(ctx, store.BlobCommand, bytes.Repeat(canary, 400), old); err != nil {
				t.Fatal(err)
			}
			if _, err := d.PutBlob(ctx, store.BlobPrompt, []byte("kept"), old.AddDate(1, 0, 0)); err != nil {
				t.Fatal(err)
			}
			if len(canaryFiles(t, path, canary)) == 0 {
				t.Fatal("the canary is not on disk before the purge; the test would prove nothing")
			}
			rec, err := store.Purge(ctx, d, store.TextBlobKinds, old.Add(time.Hour), store.PurgeUser)
			if err != nil || rec.Deleted != 2 {
				t.Fatalf("purge %+v %v", rec, err)
			}
			found := canaryFiles(t, path, canary)
			if tc.secureDelete {
				if len(found) > 0 {
					t.Fatalf("purged text survives in %v", found)
				}
				if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
					t.Fatalf("WAL not truncated: %d bytes", fi.Size())
				}
			} else if len(found) == 0 {
				// The control shows the check above can fail: without
				// secure_delete SQLite leaves deleted cells in place.
				t.Fatal("without secure_delete the canary should survive the purge")
			}
		})
	}
}

func TestPurgeRecordAndLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	d := openAt(t, path, store.Options{Now: func() time.Time { return now }})
	if rec, err := d.LastPurge(); err != nil || rec != nil {
		t.Fatalf("fresh store has a purge record %+v %v", rec, err)
	}
	// A retention pass that deletes nothing is not recorded.
	if _, err := store.Purge(ctx, d, store.TextBlobKinds, now, store.PurgeRetention); err != nil {
		t.Fatal(err)
	}
	if rec, _ := d.LastPurge(); rec != nil {
		t.Fatalf("empty retention pass recorded %+v", rec)
	}
	if _, err := d.PutBlob(ctx, store.BlobPrompt, []byte("secret words"), now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	cutoff := now.Add(-time.Hour)
	if _, err := store.Purge(ctx, d, []store.BlobKind{store.BlobPrompt}, cutoff, store.PurgeUser); err != nil {
		t.Fatal(err)
	}
	rec, err := d.LastPurge()
	if err != nil || rec == nil {
		t.Fatalf("no record: %v", err)
	}
	want := store.PurgeRecord{At: now, Trigger: store.PurgeUser, Cutoff: cutoff, Kinds: []store.BlobKind{store.BlobPrompt}, Deleted: 1}
	if !rec.At.Equal(want.At) || !rec.Cutoff.Equal(want.Cutoff) || rec.Trigger != want.Trigger || !slices.Equal(rec.Kinds, want.Kinds) || rec.Deleted != 1 || rec.Artifacts != 0 {
		t.Fatalf("record %+v, want %+v", rec, want)
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(path), "purge-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret") {
		t.Fatalf("the purge record holds text: %s", raw)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(filepath.Dir(path), "purge-state.json")); fi.Mode().Perm() != 0o600 {
			t.Fatalf("purge-state.json mode %v", fi.Mode().Perm())
		}
	}
	// An empty user purge is still recorded (the user asked).
	if _, err := store.Purge(ctx, d, store.TextBlobKinds, cutoff, store.PurgeUser); err != nil {
		t.Fatal(err)
	}
	if rec, _ := d.LastPurge(); rec == nil || rec.Deleted != 0 || len(rec.Kinds) != len(store.TextBlobKinds) {
		t.Fatalf("empty user purge record %+v", rec)
	}
}

func TestCheckPurgeCutoff(t *testing.T) {
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		cutoff, want time.Time
		err          bool
	}{
		{now.Add(-time.Hour), now.Add(-time.Hour), false},
		{now, now, false},
		{now.Add(30 * time.Second), now, false}, // clock skew: clamped
		{now.Add(store.PurgeClockSkew + time.Second), time.Time{}, true},
		{now.AddDate(0, 0, 1), time.Time{}, true},
	} {
		got, err := store.CheckPurgeCutoff(tc.cutoff, now)
		if tc.err {
			if !errors.Is(err, store.ErrFutureCutoff) {
				t.Errorf("%v: err %v", tc.cutoff, err)
			}
			continue
		}
		if err != nil || !got.Equal(tc.want) {
			t.Errorf("%v: got %v %v, want %v", tc.cutoff, got, err, tc.want)
		}
	}
}

func TestPruneRollbackArtifacts(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	write := func(name string, mod time.Time) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	old := now.AddDate(0, 0, -30)
	write("rollback-20261004T120000Z.jsonl", old)
	write("rollback-20261004T120000Z.blobs.jsonl", old)
	write("failed-20261004T120000Z.db-shm", old)
	write("rollback-unstamped.jsonl", old)                                      // no stamp: its mtime counts
	write("rollback-20261103T113000Z.jsonl", now.Add(-30*time.Minute))          // a rollback that may still run
	write("failed-20261004T120000Z.db", now.Add(-10*time.Minute))               // stamped old, but just moved: kept
	write("rollback-20261102T120000Z.jsonl", now.Add(-24*time.Hour))            // after the cutoff
	write("daily-2026-10-01.db", old)                                           // not a rollback artifact
	write("manual-20261004-120000.db", old)                                     // not a rollback artifact
	if err := os.Mkdir(filepath.Join(dir, "rollback-dir"), 0o700); err != nil { // directories are left alone
		t.Fatal(err)
	}
	removed, err := store.PruneRollbackArtifacts(dir, now.AddDate(0, 0, -7), now)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(removed)
	want := []string{"failed-20261004T120000Z.db-shm", "rollback-20261004T120000Z.blobs.jsonl", "rollback-20261004T120000Z.jsonl", "rollback-unstamped.jsonl"}
	if !slices.Equal(removed, want) {
		t.Fatalf("removed %v, want %v", removed, want)
	}
	// Even a cutoff of now keeps the artifacts of the last hour.
	removed, err = store.PruneRollbackArtifacts(dir, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(removed, []string{"rollback-20261102T120000Z.jsonl"}) {
		t.Fatalf("cutoff now removed %v", removed)
	}
	if removed, err := store.PruneRollbackArtifacts(filepath.Join(dir, "missing"), now, now); err != nil || len(removed) != 0 {
		t.Fatalf("missing dir: %v %v", removed, err)
	}
}

// A reader holding a snapshot keeps the checkpoint from completing: the
// purge still succeeds (the rows are deleted), it logs a warning, and the
// next pass checkpoints even though it deletes nothing.
func TestPurgeCheckpointBusyRetries(t *testing.T) {
	var logs bytes.Buffer
	path := filepath.Join(t.TempDir(), "tally.db")
	d := openAt(t, path, store.Options{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	canary := []byte("CANARY-busy-checkpoint-prompt")
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := d.PutBlob(ctx, store.BlobPrompt, canary, old); err != nil {
		t.Fatal(err)
	}
	conn, err := d.ReadDB().Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rtx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := rtx.QueryRowContext(ctx, "SELECT COUNT(*) FROM blobs").Scan(&n); err != nil || n != 1 {
		t.Fatalf("reader: %d %v", n, err)
	}
	if _, err := d.WriteDB().ExecContext(ctx, "PRAGMA busy_timeout = 0"); err != nil { // fail fast instead of waiting 5 s
		t.Fatal(err)
	}
	rec, err := store.Purge(ctx, d, store.TextBlobKinds, old.Add(time.Hour), store.PurgeUser)
	if err != nil || rec.Deleted != 1 {
		t.Fatalf("purge with a reader: %+v %v", rec, err)
	}
	if !strings.Contains(logs.String(), "checkpoint incomplete") {
		t.Fatalf("no warning logged:\n%s", logs.String())
	}
	_ = rtx.Rollback()
	if rec, err := store.Purge(ctx, d, store.TextBlobKinds, old.Add(time.Hour), store.PurgeRetention); err != nil || rec.Deleted != 0 {
		t.Fatalf("retry pass: %+v %v", rec, err)
	}
	if found := canaryFiles(t, path, canary); len(found) > 0 {
		t.Fatalf("purged text survives in %v after the retry", found)
	}
	if fi, err := os.Stat(path + "-wal"); err == nil && fi.Size() != 0 {
		t.Fatalf("WAL not truncated by the retry: %d bytes", fi.Size())
	}
}

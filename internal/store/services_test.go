package store_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
)

var (
	_ app.Service = (*store.BackupService)(nil)
	_ app.Service = (*store.RetentionService)(nil)
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

func TestDailyBackupAndPrune(t *testing.T) {
	backedUp := make(chan struct{}, 4)
	d := openTemp(t, store.Options{OnAppend: func(envs []events.Envelope) {
		for _, e := range envs {
			if e.Type == events.TypeSystemBackupCreated {
				backedUp <- struct{}{}
			}
		}
	}})
	dir := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Older backups and a pre-migrate backup that pruning must keep.
	for _, n := range []string{"daily-2026-10-01.db", "daily-2026-10-02.db", "daily-2026-10-03.db", "pre-migrate-1-2.db"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 11, 3, 9, 0, 0, 0, time.Local)
	b := &store.BackupService{DB: d, Dir: dir, Now: func() time.Time { return now }, Keep: func(context.Context) int { return 2 }}
	path, err := b.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	<-backedUp
	if filepath.Base(path) != "daily-2026-11-03.db" {
		t.Fatalf("path %q", path)
	}
	got := names(t, dir)
	want := []string{"daily-2026-10-03.db", "daily-2026-11-03.db", "pre-migrate-1-2.db"}
	if !slices.Equal(got, want) {
		t.Fatalf("files %v, want %v", got, want)
	}
	// The backup is a readable database, and the event records it.
	bk, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = bk.Close()
	envs, _ := d.ReadStream(ctx, events.SystemStream, 0)
	if len(envs) != 1 || envs[0].Type != events.TypeSystemBackupCreated {
		t.Fatalf("events %+v", envs)
	}
	// Same day again: nothing new.
	if path, err := b.RunOnce(ctx); err != nil || path != "" {
		t.Fatalf("second run %q %v", path, err)
	}
	// Service lifecycle.
	now = now.Add(24 * time.Hour)
	b.Interval = time.Hour
	if err := b.Start(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-backedUp:
	case <-time.After(10 * time.Second):
		t.Fatal("service did not back up")
	}
	if !slices.Contains(names(t, dir), "daily-2026-11-04.db") {
		t.Fatalf("files %v", names(t, dir))
	}
	if err := b.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRetention(t *testing.T) {
	backups := filepath.Join(t.TempDir(), "backups")
	d := openTemp(t, store.Options{BackupDir: backups})
	now := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	old := now.Add(-100 * 24 * time.Hour)
	recent := now.Add(-10 * 24 * time.Hour)
	var oldIDs, newIDs []string
	for _, k := range store.TextBlobKinds {
		a, _ := d.PutBlob(ctx, k, []byte("old"), old)
		b, _ := d.PutBlob(ctx, k, []byte("new"), recent)
		oldIDs, newIDs = append(oldIDs, a), append(newIDs, b)
	}
	if !slices.Contains(store.TextBlobKinds, store.BlobHookPayload) {
		t.Fatal("the redacted hook payload still holds free text and must be retained like text")
	}
	// Rollback artifacts: the old ones go with the text, the recent stay.
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	writeAt := func(name string, at time.Time) {
		p := filepath.Join(backups, name)
		if err := os.WriteFile(p, []byte("prompt text"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	oldStamp, newStamp := old.Format("20060102T150405Z"), recent.Format("20060102T150405Z")
	for _, n := range []string{"rollback-%s.jsonl", "rollback-%s.blobs.jsonl", "rollback-%s.purged.jsonl", "failed-%s.db", "failed-%s.db-wal"} {
		writeAt(fmt.Sprintf(n, oldStamp), old)
		writeAt(fmt.Sprintf(n, newStamp), recent)
	}
	writeAt("pre-migrate-1-2.db", old)
	writeAt("daily-2026-07-01.db", old)

	days := 90
	r := &store.RetentionService{Blobs: d, Days: func(context.Context) int { return days }, Now: func() time.Time { return now }}
	n, err := r.RunOnce(ctx)
	if err != nil || n != int64(len(store.TextBlobKinds)) {
		t.Fatalf("purged %d %v", n, err)
	}
	for i := range oldIDs {
		if _, err := d.GetBlob(ctx, oldIDs[i]); err == nil {
			t.Fatalf("old %s blob kept", store.TextBlobKinds[i])
		}
		if _, err := d.GetBlob(ctx, newIDs[i]); err != nil {
			t.Fatalf("recent %s blob purged", store.TextBlobKinds[i])
		}
	}
	got := names(t, backups)
	want := []string{"daily-2026-07-01.db", "failed-" + newStamp + ".db", "failed-" + newStamp + ".db-wal", "pre-migrate-1-2.db",
		"rollback-" + newStamp + ".blobs.jsonl", "rollback-" + newStamp + ".jsonl", "rollback-" + newStamp + ".purged.jsonl"}
	if !slices.Equal(got, want) {
		t.Fatalf("backups %v, want %v", got, want)
	}
	if rec, err := d.LastPurge(); err != nil || rec == nil || rec.Trigger != store.PurgeRetention || rec.Deleted != n || rec.Artifacts != 5 {
		t.Fatalf("last purge %+v %v", rec, err)
	}
	days = -1
	if n, _ := r.RunOnce(ctx); n != 0 || len(names(t, backups)) != len(want) {
		t.Fatalf("keep forever purged %d, backups %v", n, names(t, backups))
	}
	days = 0
	if n, _ := r.RunOnce(ctx); n != int64(len(store.TextBlobKinds)) {
		t.Fatalf("days=0 purged %d", n)
	}
	if got := names(t, backups); !slices.Equal(got, []string{"daily-2026-07-01.db", "pre-migrate-1-2.db"}) {
		t.Fatalf("days=0 kept %v", got)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

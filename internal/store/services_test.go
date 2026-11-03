package store_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"tally/internal/app"
	"tally/internal/events"
	"tally/internal/store"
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
	d := openTemp(t, store.Options{})
	now := time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	old := now.Add(-100 * 24 * time.Hour)
	recent := now.Add(-10 * 24 * time.Hour)
	var ids []string
	for _, k := range append(slices.Clone(store.TextBlobKinds), store.BlobHookPayload) {
		a, _ := d.PutBlob(ctx, k, []byte("old"), old)
		b, _ := d.PutBlob(ctx, k, []byte("new"), recent)
		ids = append(ids, a, b)
	}
	days := 90
	r := &store.RetentionService{Blobs: d, Days: func(context.Context) int { return days }, Now: func() time.Time { return now }}
	n, err := r.RunOnce(ctx)
	if err != nil || n != int64(len(store.TextBlobKinds)) {
		t.Fatalf("purged %d %v", n, err)
	}
	// The raw payload is not text and is kept.
	if _, err := d.GetBlob(ctx, ids[len(ids)-2]); err != nil {
		t.Fatal("hook payload blob purged")
	}
	days = -1
	if n, _ := r.RunOnce(ctx); n != 0 {
		t.Fatalf("keep forever purged %d", n)
	}
	days = 0
	if n, _ := r.RunOnce(ctx); n != int64(len(store.TextBlobKinds)) {
		t.Fatalf("days=0 purged %d", n)
	}
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

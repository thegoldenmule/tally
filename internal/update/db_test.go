package update

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"tally/internal/store"
	"tally/internal/store/migrations"
)

func TestRestoreBackupKeepsNewerEvents(t *testing.T) {
	p := newPaths(t)
	newDB(t, p.DB, 5)
	backup := filepath.Join(p.Backups, "pre-migrate-1-2.db")
	vacuumInto(t, p.DB, backup)
	addEvents(t, p.DB, "new-1", "new-2", "new-3")
	before := dbEvents(t, p.DB)

	now := time.Date(2026, 11, 3, 15, 4, 5, 0, time.UTC)
	res, err := RestoreBackup(context.Background(), p.DB, backup, p.Backups, now)
	if err != nil {
		t.Fatal(err)
	}
	if res.Export.Events != 3 || res.Export.Blobs != 1 || res.Reappended != 3 || res.Export.AfterSeq != 5 {
		t.Fatalf("%+v", res)
	}
	if res.Export.EventsPath != filepath.Join(p.Backups, "rollback-20261103T150405Z.jsonl") {
		t.Fatal(res.Export.EventsPath)
	}
	if lines := strings.Count(string(readFile(t, res.Export.EventsPath)), "\n"); lines != 3 {
		t.Fatalf("export has %d lines", lines)
	}
	if _, err := os.Stat(res.FailedDB); err != nil {
		t.Fatalf("replaced database not kept: %v", err)
	}
	after := dbEvents(t, p.DB)
	if len(after) != len(before) {
		t.Fatalf("%d events after restore, want %d", len(after), len(before))
	}
	for i := range before {
		if after[i] != before[i] {
			t.Fatalf("event %d: %+v, want %+v", i, after[i], before[i])
		}
	}
	if !hasBlob(t, p.DB, "blob-new-1") {
		t.Fatal("blob lost")
	}

	// Re-appending is idempotent (same ids).
	n, err := Reappend(context.Background(), p.DB, res.Export)
	if err != nil || n != 0 {
		t.Fatalf("second re-append: %d %v", n, err)
	}
	if len(dbEvents(t, p.DB)) != len(before) {
		t.Fatal("duplicates")
	}
}

// A current database that does not open is moved aside, not exported.
func TestRestoreBackupUnreadableDB(t *testing.T) {
	p := newPaths(t)
	newDB(t, p.DB, 2)
	backup := filepath.Join(p.Backups, "pre-migrate-1-2.db")
	vacuumInto(t, p.DB, backup)
	writeFile(t, p.DB, []byte("this is not a database"))
	res, err := RestoreBackup(context.Background(), p.DB, backup, p.Backups, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Export.EventsPath != "" || res.FailedDB == "" || len(dbEvents(t, p.DB)) != 2 {
		t.Fatalf("%+v", res)
	}
	if string(readFile(t, res.FailedDB)) != "this is not a database" {
		t.Fatal("unreadable database not kept")
	}
}

// newerMigrations is the real migrations plus one more, as a newer binary
// would ship.
func newerMigrations(t *testing.T) fs.FS {
	t.Helper()
	fsys := fstest.MapFS{}
	ents, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := fs.ReadFile(migrations.FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		fsys[e.Name()] = &fstest.MapFile{Data: b}
	}
	fsys["99999999999999_g_newer.sql"] = &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE g_newer (x INTEGER);\n-- +goose Down\nDROP TABLE g_newer;\n")}
	return fsys
}

func TestDowngradeGuard(t *testing.T) {
	ctx := context.Background()
	p := newPaths(t)

	// No database yet: nothing to guard.
	if err := CheckSchema(ctx, p.DB, p.Backups, migrations.FS); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.DB); !os.IsNotExist(err) {
		t.Fatal("CheckSchema created the database")
	}

	newDB(t, p.DB, 3)
	if err := CheckSchema(ctx, p.DB, p.Backups, migrations.FS); err != nil {
		t.Fatal(err)
	}
	// The newer binary backs up and migrates.
	_, bin, err := SchemaVersions(ctx, p.DB, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(p.Backups, fmt.Sprintf("pre-migrate-%d-99999999999999.db", bin))
	vacuumInto(t, p.DB, backup)
	d, err := sql.Open("sqlite", store.DSN(p.DB))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Migrate(ctx, d, newerMigrations(t)); err != nil {
		t.Fatal(err)
	}
	d.Close()
	addEvents(t, p.DB, "after-migrate")

	// The older binary refuses to start and points at the matching backup.
	err = CheckSchema(ctx, p.DB, p.Backups, migrations.FS)
	var tooNew *SchemaTooNewError
	if !errors.As(err, &tooNew) {
		t.Fatalf("got %v", err)
	}
	if tooNew.Binary != bin || tooNew.DB != 99999999999999 || tooNew.Backup != backup {
		t.Fatalf("%+v", tooNew)
	}
	if !strings.Contains(err.Error(), "--db-only --backup") {
		t.Fatal(err)
	}

	// The offered recovery restores the backup and keeps the newer event.
	if _, err := Rollback(ctx, RollbackOptions{Paths: p, Backup: tooNew.Backup, DBOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := CheckSchema(ctx, p.DB, p.Backups, migrations.FS); err != nil {
		t.Fatalf("after restore: %v", err)
	}
	evs := dbEvents(t, p.DB)
	if len(evs) != 4 || evs[3].ID != "after-migrate" {
		t.Fatalf("%+v", evs)
	}
}

func TestPreMigrateBackups(t *testing.T) {
	dir := t.TempDir()
	for i, n := range []string{"pre-migrate-1-2.db", "pre-migrate-2-3.db", "daily-2026-11-03.db", "pre-migrate-x-3.db"} {
		writeFile(t, filepath.Join(dir, n), nil)
		ts := time.Date(2026, 11, 1+i, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(filepath.Join(dir, n), ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	bks, err := PreMigrateBackups(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(bks) != 2 || bks[0].From != 2 || bks[0].To != 3 || bks[1].From != 1 {
		t.Fatalf("%+v", bks)
	}
	if bks, err := PreMigrateBackups(filepath.Join(dir, "missing")); err != nil || bks != nil {
		t.Fatal(bks, err)
	}
}

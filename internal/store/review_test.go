package store_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store"
)

// A database migrated by a newer binary is refused before projections run.
func TestSchemaNewerIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	newer := withMigrations(t, map[string]string{"99990000000001_test_counting.sql": countingMigration})
	d := openAt(t, path, store.Options{Migrations: newer})
	_ = d.Close()
	_, err := store.Open(ctx, path, store.Options{Projections: registry(t, countingProjector{1})})
	var sn *store.SchemaNewerError
	if !errors.Is(err, store.ErrSchemaNewer) || !errors.As(err, &sn) || sn.DB != 99990000000001 || sn.Binary >= sn.DB {
		t.Fatalf("want ErrSchemaNewer, got %v", err)
	}
}

func TestRegistryFrozenAtOpen(t *testing.T) {
	reg := registry(t)
	openTemp(t, store.Options{Projections: reg})
	if err := reg.Register(countingProjector{1}); !errors.Is(err, projections.ErrFrozen) {
		t.Fatalf("register after open: %v", err)
	}
}

// Unknown types are counted during replays too, not only on append.
func TestUnknownTypesCountedOnReplay(t *testing.T) {
	fsys := withMigrations(t, map[string]string{"99990000000001_test_counting.sql": countingMigration})
	path := filepath.Join(t.TempDir(), "tally.db")
	d := openAt(t, path, store.Options{Migrations: fsys})
	alien := draft("x:1", 0)
	alien.Type = "from.the.future"
	if _, err := d.Append(ctx, []events.Draft{alien, gapDraft("g1")}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	key := projections.SkipKey{Projector: projections.UnknownTypeProjector, Type: "from.the.future"}
	d = openAt(t, path, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{1})})
	if n := d.Skipped()[key]; n != 1 {
		t.Fatalf("sync counted %d", n)
	}
	if _, err := d.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	if n := d.Skipped()[key]; n != 2 {
		t.Fatalf("rebuild counted %d total", n)
	}
}

func TestBackupFilesArePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	d := openTemp(t, store.Options{})
	dest := filepath.Join(t.TempDir(), "b", "x.db")
	if err := d.Backup(ctx, dest); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dest)
	if err != nil || fi.Mode().Perm() != 0o600 || fi.Size() == 0 {
		t.Fatalf("backup %v %v", fi.Mode(), err)
	}
	if err := d.Backup(ctx, dest); err == nil {
		t.Fatal("backup overwrote an existing file")
	}
}

func TestPrunePreMigrateBackups(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for i, n := range []string{"pre-migrate-1-2.db", "pre-migrate-2-3.db", "pre-migrate-3-4.db", "pre-migrate-4-5.db", "pre-migrate-5-6.db", "daily-2026-11-01.db"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := base.Add(time.Duration(i) * time.Hour)
		_ = os.Chtimes(p, mt, mt)
	}
	if err := store.PrunePreMigrateBackups(dir, store.PreMigrateKeep); err != nil {
		t.Fatal(err)
	}
	got := names(t, dir)
	want := []string{"daily-2026-11-01.db", "pre-migrate-3-4.db", "pre-migrate-4-5.db", "pre-migrate-5-6.db"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

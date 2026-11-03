package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	goruntime "runtime"

	"tally/internal/projections/builtin"
	"tally/internal/runtime"
	"tally/internal/store"
)

// Helpers shared by the offline store commands (rebuild, purge,
// export-events, events tail). They open the database directly: reads use
// a read-only handle that never blocks the daemon, and writes go through
// BEGIN IMMEDIATE with busy_timeout, so they wait for the daemon's writer.

// resolveDataDir returns --data-dir, else $TALLY_DATA_DIR, else the
// platform default from runtime.ResolveDataDir.
func resolveDataDir(flag string) (dir string, err error) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv(runtime.EnvDataDir); env != "" {
		return env, nil
	}
	defer func() {
		// runtime.ResolveDataDir is WP D's; until it lands it panics.
		if recover() != nil {
			dir, err = "", errors.New("cannot determine the data directory; pass --data-dir or set "+runtime.EnvDataDir)
		}
	}()
	return runtime.ResolveDataDir("")
}

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// dataPaths resolves the data directory layout.
func dataPaths(flag string) (runtime.Paths, error) {
	dir, err := resolveDataDir(flag)
	if err != nil {
		return runtime.Paths{}, err
	}
	return runtime.NewPaths(dir, exeSuffix()), nil
}

// openStoreRW opens the database for writing, with the WP B projectors and
// pre-migrate backups into <data>/backups. It refuses to create a database
// that does not exist yet.
func openStoreRW(ctx context.Context, flag string) (*store.DB, runtime.Paths, error) {
	p, err := dataPaths(flag)
	if err != nil {
		return nil, p, err
	}
	if _, err := os.Stat(p.DB); err != nil {
		return nil, p, fmt.Errorf("no database at %s: %w", p.DB, err)
	}
	reg, err := builtin.Registry()
	if err != nil {
		return nil, p, err
	}
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, BackupDir: p.Backups})
	return d, p, err
}

// openStoreRO opens the database read-only.
func openStoreRO(ctx context.Context, flag string) (*store.DB, error) {
	p, err := dataPaths(flag)
	if err != nil {
		return nil, err
	}
	return store.OpenReadOnly(ctx, p.DB)
}

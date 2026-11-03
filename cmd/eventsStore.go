package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	goruntime "runtime"

	"github.com/gofrs/flock"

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

// ErrDaemonRunning is returned by the offline write commands while the
// daemon holds <data>/daemon.lock.
var ErrDaemonRunning = errors.New("the tally daemon is running")

// offlineStore is a read-write store opened by an offline command, which
// holds daemon.lock for as long as it is open.
type offlineStore struct {
	*store.DB
	lock *flock.Flock
}

// Close closes the database and releases daemon.lock.
func (o *offlineStore) Close() error {
	err := o.DB.Close()
	return errors.Join(err, o.lock.Unlock())
}

// openStoreRW opens the database for writing, with the WP B projectors and
// pre-migrate backups into <data>/backups. It first takes <data>/daemon.lock
// (the daemon's single-instance lock, PLAN.md §10.2) and refuses with
// [ErrDaemonRunning] when the daemon holds it; the lock is held until
// Close, so the daemon cannot start meanwhile. It refuses to create a
// database that does not exist yet.
//
// The projector set here is WP B's; Phase 3 replaces it with the shared
// list the daemon's composition root uses.
func openStoreRW(ctx context.Context, flag string) (*offlineStore, error) {
	p, err := dataPaths(flag)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(p.DB); err != nil {
		return nil, fmt.Errorf("no database at %s: %w", p.DB, err)
	}
	lock := flock.New(p.DaemonLock)
	ok, err := lock.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", p.DaemonLock, err)
	}
	if !ok {
		return nil, fmt.Errorf("%w (it holds %s); stop it first, or use the daemon's API", ErrDaemonRunning, p.DaemonLock)
	}
	reg, err := builtin.Registry()
	if err != nil {
		_ = lock.Unlock()
		return nil, err
	}
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, BackupDir: p.Backups})
	if err != nil {
		_ = lock.Unlock()
		return nil, err
	}
	return &offlineStore{DB: d, lock: lock}, nil
}

// openStoreRO opens the database read-only.
func openStoreRO(ctx context.Context, flag string) (*store.DB, error) {
	p, err := dataPaths(flag)
	if err != nil {
		return nil, err
	}
	return store.OpenReadOnly(ctx, p.DB)
}

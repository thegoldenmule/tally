package update

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"tally/internal/events"
	"tally/internal/runtime"
)

// ErrNoPrevious means there is no bin/tally.prev to roll back to.
var ErrNoPrevious = errors.New("update: no previous binary (bin/tally.prev) to roll back to")

// RollbackOptions configures [Rollback].
type RollbackOptions struct {
	Paths runtime.Paths
	// Backup is the pre-migrate backup to restore. Empty means: the one
	// recorded in update-state.json, else the newest pre-migrate backup
	// written since the switch, else none (the schema did not change, so
	// only the binary is swapped).
	Backup string
	// DBOnly restores Backup (required) and keeps the binary: the recovery
	// the downgrade guard offers ([SchemaTooNewError]).
	DBOnly bool
	// Actor is recorded on the system.updated event (default daemon).
	Actor events.Actor
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// RollbackResult reports a rollback.
type RollbackResult struct {
	// From is the version rolled back from, To the version restored (from
	// update-state.json; empty when it is unknown).
	From, To string
	// Restore is set when a database backup was restored.
	Restore *RestoreResult
	// FailedBinary is where the rolled-back binary was moved.
	FailedBinary string
}

// Rollback undoes the last binary switch without losing data (PLAN.md §12.3
// step 4). No daemon may be running on the data directory:
//
//  1. If a pre-migrate backup applies, every event (and blob) the backup
//     does not have is exported to backups/rollback-<ts>.jsonl.
//  2. bin/tally.prev is swapped back into place (the failed binary is kept
//     as bin/tally.failed) and the pre-migrate database is restored.
//  3. The exported events are re-appended with their ids (idempotent).
//  4. system.updated {rolled_back: true} is appended.
//
// update-state.json is then marked rolled back, and the failed version is
// remembered so checks do not offer it again.
func Rollback(ctx context.Context, o RollbackOptions) (RollbackResult, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Actor == "" {
		o.Actor = events.ActorDaemon
	}
	p := o.Paths
	st, err := ReadState(p.UpdateState)
	if err != nil {
		return RollbackResult{}, err
	}
	res := RollbackResult{From: st.To, To: st.From}
	now := o.Now().UTC()

	if o.DBOnly {
		if o.Backup == "" {
			return res, errors.New("update: a database-only restore needs a backup file")
		}
		rr, err := RestoreBackup(ctx, p.DB, o.Backup, p.Backups, now)
		if err != nil {
			return res, err
		}
		res.Restore = &rr
		return res, nil
	}

	if _, err := os.Stat(p.BinPrev); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return res, ErrNoPrevious
		}
		return res, err
	}
	backup, err := pickBackup(o.Backup, st, p.Backups)
	if err != nil {
		return res, err
	}

	// Export before anything is touched, so a failure leaves all as it was.
	var ex *Export
	if backup != "" && dbReadable(ctx, p.DB) {
		e, err := ExportNewer(ctx, p.DB, backup, filepath.Join(p.Backups, "rollback-"+stamp(now)+".jsonl"))
		if err != nil {
			return res, err
		}
		ex = &e
	}

	failed, err := swapBinary(p, now)
	if err != nil {
		return res, err
	}
	res.FailedBinary = failed

	if backup != "" {
		rr, err := restoreDB(ctx, p.DB, backup, p.Backups, ex, now)
		if err != nil {
			return res, err
		}
		res.Restore = &rr
	}

	if dbReadable(ctx, p.DB) {
		ev := events.SystemUpdatedV1{From: st.To, To: st.From, RolledBack: true}
		if err := appendSystemUpdated(ctx, p.DB, ev, o.Actor, now); err != nil {
			return res, fmt.Errorf("update: record rollback: %w", err)
		}
	}

	st.RolledBack, st.RolledBackAt, st.RollbackRequested = true, &now, false
	if st.To != "" {
		st.SkipVersion = st.To
	}
	return res, WriteState(p.UpdateState, st)
}

// pickBackup chooses the pre-migrate backup of a rollback.
func pickBackup(explicit string, st State, dir string) (string, error) {
	if explicit != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("update: backup: %w", err)
		}
		return explicit, nil
	}
	if st.PreMigrateBackup != "" {
		if _, err := os.Stat(st.PreMigrateBackup); err == nil {
			return st.PreMigrateBackup, nil
		}
	}
	if st.StartedAt.IsZero() {
		return "", nil
	}
	bks, err := PreMigrateBackups(dir)
	if err != nil {
		return "", err
	}
	// Allow for coarse file-system timestamps.
	since := st.StartedAt.Add(-2 * time.Second)
	for _, b := range bks {
		if !b.ModTime.Before(since) {
			return b.Path, nil
		}
	}
	return "", nil
}

// swapBinary moves bin/tally aside and bin/tally.prev into its place. It
// returns where the failed binary went. Renaming a running executable is
// allowed on every OS (deleting one is not on Windows), so this works from
// inside the binary being rolled back.
func swapBinary(p runtime.Paths, now time.Time) (string, error) {
	failed := p.Bin + ".failed"
	if err := os.Remove(failed); err != nil && !errors.Is(err, fs.ErrNotExist) {
		failed = p.Bin + ".failed-" + stamp(now) // still running (Windows)
	}
	if err := os.Rename(p.Bin, failed); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("update: move failed binary aside: %w", err)
		}
		failed = ""
	}
	if err := os.Rename(p.BinPrev, p.Bin); err != nil {
		if failed != "" {
			_ = os.Rename(failed, p.Bin)
		}
		return "", fmt.Errorf("update: restore previous binary: %w", err)
	}
	return failed, nil
}

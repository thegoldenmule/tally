package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// ErrNoPrevious means there is no bin/tally.prev to roll back to.
var ErrNoPrevious = errors.New("update: no previous binary (bin/tally.prev) to roll back to")

// ErrRollbackExpired means bin/tally.prev is no longer offered for a
// rollback through the API: [RollbackWindow] has passed since update-ok, or
// the state records no switch it belongs to (State.PreviousFresh). The
// API maps it to 409.
var ErrRollbackExpired = errors.New("update: the previous binary is no longer offered for rollback (the window ends 7 days after the update was confirmed healthy)")

// RollbackOptions configures [Rollback].
type RollbackOptions struct {
	Paths runtime.Paths
	// Backup is the pre-migrate backup to restore. Empty means: the one
	// recorded in update-state.json, else the oldest pre-migrate backup
	// written since the switch, else none (only the binary is swapped,
	// which is refused when the database schema has moved past
	// State.FromSchema).
	Backup string
	// DBOnly restores Backup (required) and keeps the binary: the recovery
	// the downgrade guard offers ([SchemaTooNewError]). The backup's schema
	// must be one this binary supports.
	DBOnly bool
	// Actor is recorded on the system.updated event (default daemon).
	Actor events.Actor
	// Manual means a user asked for the rollback (API, UI or CLI): the
	// version rolled back from is not added to State.SkipVersions, and
	// State.RolledBackManually records it instead, so later checks offer
	// it again. False means a failed health check forced it: the version
	// is skipped.
	Manual bool
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// RollbackResult reports a rollback.
type RollbackResult struct {
	// From is the version rolled back from, To the version restored (from
	// update-state.json; empty when it is unknown).
	From, To string
	// Backup is the database backup that was restored ("" for none).
	Backup string
	// Export is what was saved from the replaced database (nil if nothing).
	Export *Export
	// Reappended is how many exported events this run appended (a resumed
	// rollback may find them already appended).
	Reappended int
	// FailedDB is where the replaced database was moved.
	FailedDB string
	// FailedBinary is where the rolled-back binary was kept.
	FailedBinary string
}

// testHook, when set by tests, is called after each crash-relevant step
// ("planned", "exported", "moved-aside", "restored", "bin-aside"); an error
// stops the rollback there, simulating a crash.
var testHook func(step string) error

func hook(step string) error {
	if testHook == nil {
		return nil
	}
	return testHook(step)
}

// Rollback undoes the last binary switch without losing data (PLAN.md §12.3
// step 4). No daemon may have the database open, and it holds update.lock.
// It is a state machine recorded in update-state.json (State.Rollback), so
// a crash at any point is resumed by the next Rollback or [Startup], in
// whichever binary runs then:
//
//  1. planned: the backup and versions are chosen and recorded.
//  2. exported: every event and blob the backup does not have, and the ids
//     of blobs purged since the backup, are saved to
//     backups/rollback-<ts>.jsonl (+ .blobs.jsonl, .purged.jsonl).
//  3. restored: the current database is moved to backups/failed-<ts>.db,
//     the backup is copied into place, and in one transaction the export is
//     re-appended by id, the purges are re-applied and
//     system.updated {rolled_back: true} is appended (with an id fixed in
//     step 1, so a resumed run appends it once).
//  4. done: bin/tally.prev replaces bin/tally (the failed binary is kept as
//     bin/tally.failed) and the state is marked rolled back. Unless the
//     rollback is manual (RollbackOptions.Manual), the failed version is
//     never offered again.
//
// The binary is swapped last: until then the database matches the binary
// that is installed, and an interrupted rollback leaves a recorded phase to
// resume, never a half state that would start. A rollback that is in
// progress is resumed whatever options are passed.
func Rollback(ctx context.Context, o RollbackOptions) (RollbackResult, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Actor == "" {
		o.Actor = events.ActorDaemon
	}
	p := o.Paths
	unlock, err := lockUpdate(p)
	if err != nil {
		return RollbackResult{}, err
	}
	defer unlock()
	st, err := ReadState(p.UpdateState)
	if err != nil {
		return RollbackResult{}, err
	}
	if !st.RollbackInProgress() {
		if st, err = planRollback(ctx, o, st); err != nil {
			return RollbackResult{From: st.To, To: st.From}, err
		}
	}
	return runRollback(ctx, p, st, o.Now().UTC())
}

// planRollback checks the preconditions and records the plan. Nothing is
// touched when it fails.
func planRollback(ctx context.Context, o RollbackOptions, st State) (State, error) {
	p := o.Paths
	now := o.Now().UTC()
	pr := &RollbackProgress{
		Phase: PhasePlanned, From: st.To, To: st.From, DBOnly: o.DBOnly,
		EventID: ulid.Make().String(), Actor: string(o.Actor), Manual: o.Manual, StartedAt: now,
		FailedDB: filepath.Join(p.Backups, "failed-"+stamp(now)+".db"),
	}
	if o.DBOnly {
		if o.Backup == "" {
			return st, errors.New("update: a database-only restore needs a backup file")
		}
		if !exists(o.Backup) {
			return st, fmt.Errorf("update: backup %s does not exist", o.Backup)
		}
		if err := checkBackupSchema(ctx, o.Backup); err != nil {
			return st, err
		}
		pr.Backup = o.Backup
	} else {
		if !exists(p.BinPrev) {
			return st, ErrNoPrevious
		}
		backup, err := pickBackup(o.Backup, st, p.Backups)
		if err != nil {
			return st, err
		}
		if backup == "" {
			cur, err := dbSchemaVersion(ctx, p.DB)
			if err != nil {
				return st, err
			}
			if cur > st.FromSchema {
				return st, fmt.Errorf("update: no pre-migrate backup to restore, and the database (schema %d) is newer than %s supports (schema %d): %w",
					cur, orVersion(st.From), st.FromSchema, &SchemaTooNewError{DB: cur, Binary: st.FromSchema})
			}
		}
		pr.Backup = backup
	}
	st.Rollback, st.RollbackRequested, st.RollbackManual = pr, false, false
	if err := WriteState(p.UpdateState, st); err != nil {
		return st, err
	}
	return st, hook(PhasePlanned)
}

func orVersion(v string) string {
	if v == "" {
		return "the previous binary"
	}
	return v
}

// runRollback runs the recorded phases from where they stopped.
func runRollback(ctx context.Context, p runtime.Paths, st State, now time.Time) (RollbackResult, error) {
	pr := st.Rollback
	res := RollbackResult{From: pr.From, To: pr.To, Backup: pr.Backup, Export: pr.Export}
	save := func(phase string) error {
		pr.Phase = phase
		st.Rollback = pr
		if err := WriteState(p.UpdateState, st); err != nil {
			return err
		}
		return hook(phase)
	}
	for pr.Phase != PhaseDone {
		switch pr.Phase {
		case PhasePlanned:
			if pr.Backup != "" && dbReadable(ctx, p.DB) {
				ex, err := ExportNewer(ctx, p.DB, pr.Backup, filepath.Join(p.Backups, "rollback-"+stamp(pr.StartedAt)+".jsonl"))
				if err != nil {
					return res, err
				}
				pr.Export, res.Export = &ex, &ex
			}
			if err := save(PhaseExported); err != nil {
				return res, err
			}
		case PhaseExported:
			var extra []events.Draft
			if !pr.DBOnly {
				d, err := rollbackEvent(pr, now)
				if err != nil {
					return res, err
				}
				extra = append(extra, d)
			}
			if pr.Backup != "" {
				if err := moveDBAside(p.DB, pr.FailedDB); err != nil {
					return res, err
				}
				if err := hook("moved-aside"); err != nil {
					return res, err
				}
				if !exists(p.DB) {
					if err := copyFile(pr.Backup, p.DB); err != nil {
						return res, fmt.Errorf("update: restore %s: %w", pr.Backup, err)
					}
				}
				if exists(pr.FailedDB) {
					res.FailedDB = pr.FailedDB
				}
			}
			if pr.Backup != "" || dbReadable(ctx, p.DB) {
				n, err := Reappend(ctx, p.DB, pr.Export, extra...)
				if err != nil {
					return res, err
				}
				res.Reappended = n
			}
			next := PhaseRestored
			if pr.DBOnly {
				next = PhaseDone
			}
			if err := save(next); err != nil {
				return res, err
			}
		case PhaseRestored:
			failed, err := swapBinary(p)
			if err != nil {
				return res, err
			}
			res.FailedBinary = failed
			t := now
			st.RolledBack, st.RolledBackAt, st.RolledBackManually = true, &t, pr.Manual
			if !pr.Manual && pr.From != "" && !st.Skipped(pr.From) {
				st.SkipVersions = append(st.SkipVersions, pr.From)
			}
			if err := save(PhaseDone); err != nil {
				return res, err
			}
		default:
			return res, fmt.Errorf("update: unknown rollback phase %q in %s", pr.Phase, p.UpdateState)
		}
	}
	return res, nil
}

// rollbackEvent is the system.updated {rolled_back: true} draft of pr.
func rollbackEvent(pr *RollbackProgress, now time.Time) (events.Draft, error) {
	data, err := json.Marshal(events.SystemUpdatedV1{From: pr.From, To: pr.To, RolledBack: true})
	if err != nil {
		return events.Draft{}, err
	}
	return events.Draft{
		ID: pr.EventID, Stream: events.SystemStream, Type: events.TypeSystemUpdated, TypeVersion: 1,
		OccurredAt: now, Source: events.SourceSystem, Actor: events.Actor(pr.Actor), Data: data,
	}, nil
}

// pickBackup chooses the pre-migrate backup of a rollback: the explicit
// one, else the one recorded by [RecordPreMigrateBackup], else the OLDEST
// pre-migrate backup written since the switch (the first migration away
// from the old binary's schema).
func pickBackup(explicit string, st State, dir string) (string, error) {
	if explicit != "" {
		if !exists(explicit) {
			return "", fmt.Errorf("update: backup %s does not exist", explicit)
		}
		return explicit, nil
	}
	if st.PreMigrateBackup != "" && exists(st.PreMigrateBackup) {
		return st.PreMigrateBackup, nil
	}
	if st.StartedAt.IsZero() {
		return "", nil
	}
	bks, err := PreMigrateBackups(dir) // newest first
	if err != nil {
		return "", err
	}
	// Allow for coarse file-system timestamps.
	since := st.StartedAt.Add(-2 * time.Second)
	pick := ""
	for _, b := range bks {
		if !b.ModTime.Before(since) {
			pick = b.Path
		}
	}
	return pick, nil
}

// swapBinary puts bin/tally.prev in place of bin/tally and returns where the
// failed binary was kept. It is idempotent: without bin/tally.prev it
// checks that bin/tally exists and does nothing. On Unix the failed binary
// is linked (or copied) aside first and the swap is one atomic rename, so
// there is always a bin/tally. Windows cannot rename over a running
// executable, so there it is moved aside first; a crash between the two
// renames leaves no bin/tally, and the rerun finishes the swap.
func swapBinary(p runtime.Paths) (string, error) {
	failed := p.Bin + ".failed"
	if !exists(p.BinPrev) {
		if !exists(p.Bin) {
			return "", fmt.Errorf("update: neither %s nor %s exists", p.Bin, p.BinPrev)
		}
		return failed, nil // already swapped
	}
	if goruntime.GOOS != "windows" {
		if exists(p.Bin) {
			_ = os.Remove(failed)
			if err := os.Link(p.Bin, failed); err != nil {
				if err := copyExecutable(p.Bin, failed); err != nil {
					return "", fmt.Errorf("update: keep failed binary: %w", err)
				}
			}
		}
		if err := hook("bin-aside"); err != nil {
			return "", err
		}
		if err := os.Rename(p.BinPrev, p.Bin); err != nil {
			return "", fmt.Errorf("update: restore previous binary: %w", err)
		}
		return failed, nil
	}
	if exists(p.Bin) {
		if err := os.Remove(failed); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = p.Bin + ".failed-" + stamp(time.Now()) // still running
		}
		if err := retry(func() error { return os.Rename(p.Bin, failed) }); err != nil {
			return "", fmt.Errorf("update: move failed binary aside: %w", err)
		}
	}
	if err := hook("bin-aside"); err != nil {
		return "", err
	}
	if err := retry(func() error { return os.Rename(p.BinPrev, p.Bin) }); err != nil {
		return "", fmt.Errorf("update: restore previous binary: %w", err)
	}
	return failed, nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// PrunePrevious deletes bin/tally.prev once it is no longer offered for a
// rollback: [RollbackWindow] has passed since the switch's update-ok and no
// rollback is requested or running. It never deletes it while a switch
// waits for update-ok, nor when the state records no switch (the binary's
// origin is unknown). It holds update.lock, so it never races an apply or a
// rollback, and returns [ErrBusy] while one runs. It reports whether it
// deleted the file.
func PrunePrevious(p runtime.Paths, now time.Time) (bool, error) {
	if !exists(p.BinPrev) {
		return false, nil
	}
	unlock, err := lockUpdate(p)
	if err != nil {
		return false, err
	}
	defer unlock()
	st, err := ReadState(p.UpdateState)
	if err != nil || !st.previousExpired(now) {
		return false, err
	}
	if err := retry(func() error { return os.Remove(p.BinPrev) }); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("update: prune %s: %w", p.BinPrev, err)
	}
	return true, nil
}

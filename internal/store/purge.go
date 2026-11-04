package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BlobPurger deletes blobs by kind and age. [Blobs] includes it; the API's
// narrower store interface does too.
type BlobPurger interface {
	// PurgeBlobs deletes blobs of kind with CreatedAt before the cutoff and
	// returns how many it deleted.
	PurgeBlobs(ctx context.Context, kind BlobKind, before time.Time) (int64, error)
}

// PurgeTrigger names what started a purge in its [PurgeRecord].
type PurgeTrigger string

// PurgeTrigger values.
const (
	// PurgeRetention is the prompt_retention_days pass ([RetentionService]).
	PurgeRetention PurgeTrigger = "retention"
	// PurgeUser is an explicit purge: POST /api/system/purge or `tally purge`.
	PurgeUser PurgeTrigger = "user"
)

// PurgeRecord describes one purge. It never holds text: only the kinds,
// the cutoff and counts. There is no purge event type in the contract
// (internal/events), so the store keeps the last record in a small state
// file next to the database ([DB.LastPurge]) and logs it at info level.
type PurgeRecord struct {
	// At is when the purge ran.
	At time.Time `json:"at"`
	// Trigger is what started it.
	Trigger PurgeTrigger `json:"trigger" enum:"retention,user"`
	// Cutoff: blobs created before it were deleted.
	Cutoff time.Time `json:"cutoff"`
	// Kinds are the blob kinds purged.
	Kinds []BlobKind `json:"kinds"`
	// Deleted is how many blobs were deleted.
	Deleted int64 `json:"deleted"`
	// Artifacts is how many rollback exports and moved-aside databases
	// (backups/rollback-*, backups/failed-*) were deleted with them.
	Artifacts int `json:"artifacts" doc:"rollback-* and failed-* backup files deleted"`
}

// PurgeFinisher is optionally implemented by a [BlobPurger]. [Purge] calls
// FinishPurge after the deletes so the store can erase what the deleted
// rows leave behind and record the purge; it may set rec.Artifacts.
type PurgeFinisher interface {
	FinishPurge(ctx context.Context, rec *PurgeRecord) error
}

// PurgeClockSkew is how far in the future a purge cutoff may be: a client
// computing "now minus the retention" on a clock slightly ahead of the
// daemon's is not refused. Such a cutoff is clamped to now.
const PurgeClockSkew = time.Minute

// ErrFutureCutoff is returned by [CheckPurgeCutoff] for a cutoff in the future.
var ErrFutureCutoff = errors.New("store: purge cutoff is in the future")

// CheckPurgeCutoff bounds a purge cutoff: one more than [PurgeClockSkew]
// after now is [ErrFutureCutoff] (it would purge text that has not been
// written yet, which is never what the caller means); one within the skew
// is clamped to now.
func CheckPurgeCutoff(cutoff, now time.Time) (time.Time, error) {
	if cutoff.After(now.Add(PurgeClockSkew)) {
		return cutoff, fmt.Errorf("%w: %s is after now (%s)", ErrFutureCutoff, cutoff.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	if cutoff.After(now) {
		return now, nil
	}
	return cutoff, nil
}

// Purge deletes blobs of kinds created before cutoff (PLAN.md §5.5) and,
// when b is a [PurgeFinisher] (the real [DB]), finishes the purge: the
// WAL is checkpointed and truncated, old rollback artifacts are deleted
// and the purge is recorded. The returned record has the total count; on
// an error it holds what was deleted so far.
func Purge(ctx context.Context, b BlobPurger, kinds []BlobKind, cutoff time.Time, trigger PurgeTrigger) (PurgeRecord, error) {
	rec := PurgeRecord{Trigger: trigger, Cutoff: cutoff.UTC(), Kinds: append([]BlobKind{}, kinds...)}
	for _, k := range kinds {
		n, err := b.PurgeBlobs(ctx, k, cutoff)
		if err != nil {
			return rec, err
		}
		rec.Deleted += n
	}
	if f, ok := b.(PurgeFinisher); ok {
		if err := f.FinishPurge(ctx, &rec); err != nil {
			return rec, err
		}
	}
	return rec, nil
}

// purgeStateFile is the last [PurgeRecord], next to the database file.
const purgeStateFile = "purge-state.json"

func (d *DB) purgeStatePath() string { return filepath.Join(filepath.Dir(d.path), purgeStateFile) }

// FinishPurge implements [PurgeFinisher]. When rows were deleted (or an
// earlier checkpoint was incomplete) it runs PRAGMA
// wal_checkpoint(TRUNCATE): with secure_delete on, the deleted cells are
// zeroed in the pages the delete wrote to the WAL, and the checkpoint
// copies those pages into the database file and empties the WAL, which
// still held the text in the frames of the original insert. A checkpoint
// that a reader keeps from completing is logged, not returned (the rows
// are deleted; the next purge or retention pass checkpoints again). It
// then deletes the rollback artifacts in Options.BackupDir created before
// rec.Cutoff ([PruneRollbackArtifacts]) and, unless a retention pass did
// nothing, records rec (at Options.Now) in <db dir>/purge-state.json and
// logs it without any text.
func (d *DB) FinishPurge(ctx context.Context, rec *PurgeRecord) error {
	if d.readOnly {
		return ErrReadOnly
	}
	rec.At = d.opts.Now().UTC()
	var errs []error
	if rec.Deleted > 0 || d.checkpointPending.Load() {
		err := d.checkpointTruncate(ctx)
		d.checkpointPending.Store(err != nil)
		if errors.Is(err, errCheckpointBusy) {
			d.opts.Logger.Warn("store: purge checkpoint incomplete; retrying on the next purge", "err", err)
			err = nil
		}
		errs = append(errs, err)
	}
	if d.opts.BackupDir != "" {
		removed, err := PruneRollbackArtifacts(d.opts.BackupDir, rec.Cutoff, rec.At)
		rec.Artifacts = len(removed)
		errs = append(errs, err)
	}
	if rec.Trigger == PurgeRetention && rec.Deleted == 0 && rec.Artifacts == 0 {
		return errors.Join(errs...)
	}
	errs = append(errs, writePurgeState(d.purgeStatePath(), *rec))
	d.opts.Logger.Info("store: purge", "trigger", rec.Trigger, "kinds", rec.Kinds,
		"cutoff", rec.Cutoff.Format(time.RFC3339), "deleted", rec.Deleted, "artifacts", rec.Artifacts)
	return errors.Join(errs...)
}

// errCheckpointBusy marks a checkpoint a reader kept from completing.
var errCheckpointBusy = errors.New("store: checkpoint busy")

// checkpointTruncate checkpoints the whole WAL into the database file and
// truncates it to zero bytes. A reader holding an old snapshot makes the
// checkpoint incomplete: that is [errCheckpointBusy].
func (d *DB) checkpointTruncate(ctx context.Context) error {
	var busy, logFrames, done int64
	if err := d.w.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done); err != nil {
		return fmt.Errorf("store: checkpoint: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("%w (%d of %d WAL frames copied); purged text may remain in %s-wal", errCheckpointBusy, done, logFrames, d.path)
	}
	return nil
}

// LastPurge returns the last recorded purge, or nil when none was recorded.
func (d *DB) LastPurge() (*PurgeRecord, error) {
	b, err := os.ReadFile(d.purgeStatePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: last purge: %w", err)
	}
	var rec PurgeRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, fmt.Errorf("store: last purge: %w", err)
	}
	return &rec, nil
}

func writePurgeState(path string, rec PurgeRecord) error {
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("store: record purge: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("store: record purge: %w", err)
	}
	return nil
}

// Rollback artifacts, written by internal/update into the backups
// directory: rollback-<ts>.jsonl with its .blobs.jsonl and .purged.jsonl
// siblings (the export of the events and blobs newer than the restored
// backup: blobs hold prompt text) and failed-<ts>.db with -wal and -shm
// (the whole database a rollback moved aside). <ts> is 20060102T150405Z.
const (
	rollbackPrefix   = "rollback-"
	failedDBPrefix   = "failed-"
	artifactStampFmt = "20060102T150405Z"
	// RollbackArtifactMinAge protects the artifacts of a rollback that may
	// still be running (its phases read the export back and resume after a
	// crash): younger artifacts are never pruned, whatever the cutoff.
	RollbackArtifactMinAge = time.Hour
)

// PruneRollbackArtifacts deletes the rollback artifacts in dir (see
// above) created before cutoff, and returns the names it deleted. The
// rule is the text retention rule: a rollback artifact holds text of every
// kind, so it goes once it is older than the purge or retention cutoff
// (prompt_retention_days, or any `tally purge --before`, whatever its
// kinds). Its creation time is the <ts> in its name, or its modification
// time when the name has none; an artifact modified within
// [RollbackArtifactMinAge] of now is kept. Other files are left alone.
func PruneRollbackArtifacts(dir string, cutoff, now time.Time) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: prune rollback artifacts: %w", err)
	}
	var removed []string
	var errs []error
	for _, e := range ents {
		n := e.Name()
		rest, ok := strings.CutPrefix(n, rollbackPrefix)
		if !ok {
			rest, ok = strings.CutPrefix(n, failedDBPrefix)
		}
		if !ok || e.IsDir() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		created := fi.ModTime()
		stamp, _, _ := strings.Cut(rest, ".")
		if t, err := time.Parse(artifactStampFmt, stamp); err == nil {
			created = t
		}
		if !created.Before(cutoff) || now.Sub(fi.ModTime()) < RollbackArtifactMinAge || now.Sub(created) < RollbackArtifactMinAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, n)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		removed = append(removed, n)
	}
	if err := errors.Join(errs...); err != nil {
		return removed, fmt.Errorf("store: prune rollback artifacts: %w", err)
	}
	return removed, nil
}

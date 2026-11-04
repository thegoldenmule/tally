package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// State is update-state.json (PLAN.md §10.1, §12.3): the record of the last
// binary switch, which the restart and rollback logic reads.
type State struct {
	// From and To are the versions before and after the switch.
	From string `json:"from"`
	To   string `json:"to"`
	// Attempts counts starts of To since the switch without update-ok.
	Attempts int `json:"attempts"`
	// StartedAt is when the binary was switched.
	StartedAt time.Time `json:"started_at"`
	// Staged is written just before the binary is renamed into place and
	// cleared right after ([Updater.Apply]). A staged state found at start
	// means Apply was interrupted: [Startup] keeps it if the running binary
	// is To (the rename happened) and drops it otherwise.
	Staged bool `json:"staged,omitempty"`
	// FromSchema is the database schema (goose) version when the switch was
	// made, i.e. what From runs on. A rollback without a pre-migrate backup
	// is refused once the database is newer than this.
	FromSchema int64 `json:"from_schema,omitempty"`
	// UpdateOK is the "update-ok" mark: To ran healthy for 30 s.
	UpdateOK bool       `json:"update_ok,omitempty"`
	OKAt     *time.Time `json:"ok_at,omitempty"`
	// PreMigrateBackup is the backup the first start of To took before
	// migrating (recorded with [RecordPreMigrateBackup]); rollback restores it.
	PreMigrateBackup string `json:"pre_migrate_backup,omitempty"`
	// RollbackRequested makes the next start roll back (set by an API or CLI
	// rollback request while the daemon runs, or by a failed [Takeover] that
	// could not roll back in place).
	RollbackRequested bool `json:"rollback_requested,omitempty"`
	// RollbackManual marks the requested rollback as asked for by a user
	// (API, UI or CLI) rather than forced by a failed health check, so the
	// version is not added to SkipVersions. A request written by an older
	// binary has no mark and counts as failed (it is skipped).
	RollbackManual bool `json:"rollback_manual,omitempty"`
	// Rollback is the progress of a rollback, recorded before each step so
	// that a crash at any point resumes at the next start ([Startup]) in
	// whichever binary runs. Nil when no rollback was started.
	Rollback *RollbackProgress `json:"rollback,omitempty"`
	// RolledBack is set after a rollback; From and To keep the versions of
	// the rolled-back switch.
	RolledBack   bool       `json:"rolled_back,omitempty"`
	RolledBackAt *time.Time `json:"rolled_back_at,omitempty"`
	// RolledBackManually is set with RolledBack when a user asked for the
	// rollback: To was not added to SkipVersions, so later checks offer it
	// again.
	RolledBackManually bool `json:"rolled_back_manually,omitempty"`
	// SkipVersions are versions that were rolled back because they failed
	// their health check (no update-ok after [MaxAttempts] starts, or a
	// failed [Takeover]). Checks never offer them again and Apply refuses
	// them; only an explicit --from-file can install one. They survive
	// later switches. A manual rollback does not add to them.
	SkipVersions []string `json:"skip_versions,omitempty"`
}

// RollbackWindow is how long after update-ok the previous binary
// (bin/tally.prev) stays offered for a rollback through the API and the UI.
// Once it has passed, [Service.Rollback] returns [ErrRollbackExpired],
// can_rollback is false and the service deletes bin/tally.prev
// ([PrunePrevious]). While a switch waits for update-ok there is no limit.
const RollbackWindow = 7 * 24 * time.Hour

// Rollback phases, in order (PLAN.md §12.3 step 4). Each phase names the
// last step that completed; every step is idempotent.
const (
	// PhasePlanned: backup and versions chosen, nothing touched yet.
	PhasePlanned = "planned"
	// PhaseExported: newer events, blobs and purged blob ids are saved.
	PhaseExported = "exported"
	// PhaseRestored: the pre-migrate database is in place and the export is
	// re-appended (one transaction, with the system.updated event).
	PhaseRestored = "restored"
	// PhaseDone: bin/tally.prev is back in place as bin/tally.
	PhaseDone = "done"
)

// RollbackProgress is the crash-safe record of a rollback in progress.
type RollbackProgress struct {
	Phase string `json:"phase"`
	// From is the version rolled back from, To the version restored.
	From string `json:"from"`
	To   string `json:"to"`
	// Backup is the pre-migrate database to restore; "" swaps only the binary.
	Backup string `json:"backup,omitempty"`
	// DBOnly restores Backup and keeps the binary.
	DBOnly bool `json:"db_only,omitempty"`
	// Export is the saved data of the replaced database (paths and counts).
	Export *Export `json:"export,omitempty"`
	// FailedDB is where the replaced database is moved.
	FailedDB string `json:"failed_db,omitempty"`
	// EventID is the id of the system.updated event, fixed up front so that
	// a resumed rollback appends it once.
	EventID string `json:"event_id"`
	Actor   string `json:"actor,omitempty"`
	// Manual is RollbackOptions.Manual, kept so that a resumed rollback
	// skips the version (or not) as planned.
	Manual    bool      `json:"manual,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// Pending reports whether a switch is waiting for update-ok.
func (s State) Pending() bool {
	return s.To != "" && !s.Staged && !s.UpdateOK && !s.RolledBack && s.Rollback == nil
}

// PreviousFresh reports whether bin/tally.prev, if present, may still be
// rolled back to through the API at now: the state records a completed
// switch that was not rolled back, no rollback is running, and either
// update-ok is not written yet or it was written less than
// [RollbackWindow] before now. Without OKAt (a hand-edited state) the
// window counts from StartedAt.
func (s State) PreviousFresh(now time.Time) bool {
	if s.To == "" || s.Staged || s.RolledBack || s.RollbackInProgress() {
		return false
	}
	if !s.UpdateOK {
		return true
	}
	return now.Before(s.okTime().Add(RollbackWindow))
}

// previousExpired reports whether bin/tally.prev may be deleted at now: a
// switch was confirmed by update-ok more than [RollbackWindow] ago and no
// rollback is requested or running. It is false while a switch is pending.
func (s State) previousExpired(now time.Time) bool {
	if s.To == "" || s.Staged || !s.UpdateOK || s.RolledBack || s.RollbackRequested || s.RollbackInProgress() {
		return false
	}
	return !now.Before(s.okTime().Add(RollbackWindow))
}

func (s State) okTime() time.Time {
	if s.OKAt != nil {
		return *s.OKAt
	}
	return s.StartedAt
}

// RollbackInProgress reports whether a rollback was started and not finished.
func (s State) RollbackInProgress() bool { return s.Rollback != nil && s.Rollback.Phase != PhaseDone }

// Skipped reports whether version was rolled back before.
func (s State) Skipped(version string) bool {
	for _, v := range s.SkipVersions {
		if sameVersion(v, version) {
			return true
		}
	}
	return false
}

// ReadState reads update-state.json. A missing file is the zero State.
func ReadState(path string) (State, error) {
	b, err := readFileRetry(path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("update: read state: %w", err)
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return State{}, fmt.Errorf("update: parse %s: %w", path, err)
	}
	return s, nil
}

// WriteState writes update-state.json atomically (temp file, then rename),
// mode 0600.
func WriteState(path string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("update: write state: %w", err)
	}
	return nil
}

// MarkOK writes the update-ok mark if a switch to version is pending.
// It returns whether it marked anything.
func MarkOK(path, version string, now time.Time) (bool, error) {
	s, err := ReadState(path)
	if err != nil {
		return false, err
	}
	if !s.Pending() || !sameVersion(s.To, version) {
		return false, nil
	}
	now = now.UTC()
	s.UpdateOK, s.OKAt = true, &now
	return true, WriteState(path, s)
}

// RecordPreMigrateBackup stores the path of the pre-migrate backup taken by
// the first start after a switch, so a rollback restores exactly that file.
// The daemon calls it right after it writes the backup (PLAN.md §5.5); it is
// a no-op when no switch is pending or a backup is already recorded.
func RecordPreMigrateBackup(path, backup string) error {
	s, err := ReadState(path)
	if err != nil {
		return err
	}
	if !s.Pending() || s.PreMigrateBackup != "" {
		return nil
	}
	s.PreMigrateBackup = backup
	return WriteState(path, s)
}

// RequestRollback marks the state so that the next start of the daemon rolls
// back (the running daemon cannot swap its database under itself). It is a
// user's request (API, UI or CLI): the version rolled back from is not
// added to SkipVersions (State.RollbackManual).
func RequestRollback(path string) error { return requestRollback(path, true) }

// requestRollback marks the state for a rollback at the next start; manual
// false means a failed health check forced it, so the version is skipped. A
// forced request wins over a manual one already recorded.
func requestRollback(path string, manual bool) error {
	s, err := ReadState(path)
	if err != nil {
		return err
	}
	if !s.RollbackRequested {
		s.RollbackManual = manual
	} else {
		s.RollbackManual = s.RollbackManual && manual
	}
	s.RollbackRequested = true
	return WriteState(path, s)
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

// writeFileAtomic writes data to a temp file in path's directory and renames
// it over path. On Windows a rename can fail while another process has the
// target open, so it retries briefly.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	return retry(func() error { return os.Rename(tmp, path) })
}

func readFileRetry(path string) ([]byte, error) {
	var b []byte
	err := retry(func() error {
		var err error
		b, err = os.ReadFile(path)
		return err
	})
	return b, err
}

// retry runs fn up to 20 times, 25 ms apart, while it fails with an error
// other than "not exist" (Windows sharing violations are transient).
func retry(fn func() error) error {
	var err error
	for i := 0; i < 20; i++ {
		if err = fn(); err == nil || errors.Is(err, fs.ErrNotExist) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
	}
	return err
}

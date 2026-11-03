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
	// UpdateOK is the "update-ok" mark: To ran healthy for 30 s.
	UpdateOK bool       `json:"update_ok,omitempty"`
	OKAt     *time.Time `json:"ok_at,omitempty"`
	// PreMigrateBackup is the backup the first start of To took before
	// migrating (recorded with [RecordPreMigrateBackup]); rollback restores it.
	PreMigrateBackup string `json:"pre_migrate_backup,omitempty"`
	// RollbackRequested makes the next start roll back (set by an API or CLI
	// rollback request while the daemon runs).
	RollbackRequested bool `json:"rollback_requested,omitempty"`
	// RolledBack is set after a rollback; From and To keep the versions of
	// the failed switch.
	RolledBack   bool       `json:"rolled_back,omitempty"`
	RolledBackAt *time.Time `json:"rolled_back_at,omitempty"`
	// SkipVersion is a version that was rolled back; checks do not offer it
	// again (a newer release, or an explicit --from-file, still can).
	SkipVersion string `json:"skip_version,omitempty"`
}

// Pending reports whether a switch is waiting for update-ok.
func (s State) Pending() bool { return s.To != "" && !s.UpdateOK && !s.RolledBack }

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
// back (the running daemon cannot swap its database under itself).
func RequestRollback(path string) error {
	s, err := ReadState(path)
	if err != nil {
		return err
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

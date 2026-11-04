package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
)

// ErrDaemonRunning means a daemon holds daemon.lock, so the binary and the
// database must not be swapped from outside it.
var ErrDaemonRunning = errors.New("update: the daemon is running; stop it first (`tally stop`)")

// EnvSupervisor is set by the launchd and systemd registrations (WP D) on
// the daemon they run; its presence means a service manager restarts the
// daemon after [ExitRestart].
const EnvSupervisor = "TALLY_SUPERVISOR"

// Supervised reports whether a service manager runs this daemon, i.e.
// whether to restart with [ExitRestart] rather than [Takeover].
func Supervised() bool { return os.Getenv(EnvSupervisor) != "" }

// LockOffline takes daemon.lock for an offline operation such as
// `tally update rollback`, so no daemon can start meanwhile. It returns
// [ErrDaemonRunning] if a daemon holds the lock. Call the returned function
// to release it.
func LockOffline(p runtime.Paths) (func(), error) {
	l, err := lock.TryAcquire(p.DaemonLock)
	if errors.Is(err, lock.ErrHeld) {
		return nil, ErrDaemonRunning
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = l.Release() }, nil
}

// updateLockPath is <data>/update.lock, held around every apply and
// rollback so that two of them (CLI and daemon, or two CLIs) never overlap.
func updateLockPath(p runtime.Paths) string { return filepath.Join(p.DataDir, "update.lock") }

// lockUpdate takes update.lock or returns [ErrBusy].
func lockUpdate(p runtime.Paths) (func(), error) {
	unlock, ok, err := tryFlock(updateLockPath(p))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w (another update or rollback holds %s)", ErrBusy, updateLockPath(p))
	}
	return unlock, nil
}

func tryFlock(path string) (func(), bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, err
	}
	l := flock.New(path)
	ok, err := l.TryLock()
	if err != nil {
		return nil, false, fmt.Errorf("update: lock %s: %w", path, err)
	}
	if !ok {
		return nil, false, nil
	}
	return func() { _ = l.Unlock() }, true, nil
}

// retryLock calls try until it succeeds or the timeout passes.
func retryLock(try func() (bool, error), timeout, every time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		ok, err := try()
		if err != nil || ok {
			return ok, err
		}
		if time.Now().After(deadline) {
			return false, nil
		}
		time.Sleep(every)
	}
}

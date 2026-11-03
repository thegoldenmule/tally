package update

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"

	"tally/internal/runtime"
)

// ErrDaemonRunning means a daemon holds daemon.lock, so the binary and the
// database must not be swapped from outside it.
var ErrDaemonRunning = errors.New("update: the daemon is running; stop it first (`tally stop`)")

// LockOffline takes daemon.lock for an offline operation such as
// `tally update rollback`, so no daemon can start meanwhile. It returns
// [ErrDaemonRunning] if a daemon holds the lock. Call the returned function
// to release it.
func LockOffline(p runtime.Paths) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(p.DaemonLock), 0o700); err != nil {
		return nil, err
	}
	l := flock.New(p.DaemonLock)
	ok, err := l.TryLock()
	if err != nil {
		return nil, fmt.Errorf("update: lock %s: %w", p.DaemonLock, err)
	}
	if !ok {
		return nil, ErrDaemonRunning
	}
	return func() { _ = l.Unlock() }, nil
}

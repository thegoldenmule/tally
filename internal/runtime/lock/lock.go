// Package lock is the daemon's single-instance lock (PLAN.md §10.2):
// flock(2) on Unix and LockFileEx on Windows, through gofrs/flock, on
// <data>/daemon.lock. The lock is held for the daemon's lifetime and released
// by the OS if the process dies.
//
// daemon.lock holds nothing; discovery data lives in daemon.json because
// Windows locks are mandatory and other processes could not read a locked file.
package lock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
)

// ErrHeld means another process holds the lock: a daemon is already running.
// The daemon exits 0 on it, which service managers treat as "do not restart".
var ErrHeld = errors.New("lock: another tally daemon holds the lock")

// Lock is a held single-instance lock.
type Lock struct {
	f *flock.Flock
}

// TryAcquire takes the lock at path without blocking. It returns [ErrHeld]
// when another process holds it.
func TryAcquire(path string) (*Lock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f := flock.New(path, flock.SetPermissions(0o600))
	ok, err := f.TryLock()
	if err != nil {
		return nil, fmt.Errorf("lock: %s: %w", path, err)
	}
	if !ok {
		return nil, ErrHeld
	}
	return &Lock{f: f}, nil
}

// Release releases the lock. It is safe to call more than once.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	return l.f.Unlock()
}

// Held reports whether some process currently holds the lock at path, by
// trying to take it and releasing it at once. Only diagnostics (`tally
// doctor`) use it; the hook must not, because a daemon starting at the same
// moment would see the lock as held and exit.
func Held(path string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	l, err := TryAcquire(path)
	if errors.Is(err, ErrHeld) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, l.Release()
}

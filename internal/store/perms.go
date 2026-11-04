package store

import (
	"errors"
	"fmt"
	"os"
)

// privateMode is the mode of the database and its -wal and -shm files:
// they hold prompts and commands, so only the owner may read them.
const privateMode os.FileMode = 0o600

// privateDBFiles makes the database at path private whatever the umask.
// A missing database file is created empty with mode 0600 (SQLite accepts
// an empty file as a new database, and its unix VFS creates the -wal and
// -shm files with the database file's mode). Existing files (the database,
// -wal and -shm, for example from a binary that created them 0644) are
// chmod'ed to 0600. [Open] calls it before opening and again after the
// first writes, when SQLite has created the -wal and -shm. On Windows
// chmod only controls the read-only bit; the per-user data directory
// protects the files there.
func privateDBFiles(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, privateMode)
	switch {
	case err == nil:
		if err := f.Close(); err != nil {
			return fmt.Errorf("store: create %s: %w", path, err)
		}
	case !errors.Is(err, os.ErrExist):
		return fmt.Errorf("store: create %s: %w", path, err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("store: %w", err)
		}
		if fi.Mode().Perm()&^privateMode != 0 {
			if err := os.Chmod(p, privateMode); err != nil {
				return fmt.Errorf("store: %w", err)
			}
		}
	}
	return nil
}

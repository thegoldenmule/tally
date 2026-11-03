//go:build !windows

package install

import "os"

// RemoveLater deletes dir at once: Unix can delete a running executable.
func RemoveLater(dir string) error { return os.RemoveAll(dir) }

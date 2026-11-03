//go:build !windows

package runtime

import (
	"errors"
	"syscall"
)

// ProcessAlive reports whether a process with this pid exists. EPERM (a
// process of another user) counts as alive.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func detachedAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

func windowsProfile() string { return "" }

func localAppData() string { return "" }

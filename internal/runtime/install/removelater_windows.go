//go:build windows

package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// RemoveLater deletes dir a few seconds after this process exits, with a
// detached `cmd /c` (PLAN.md §10.3: a running exe cannot delete itself).
func RemoveLater(dir string) error {
	if strings.ContainsAny(dir, `"%^&|<>`) {
		return &os.PathError{Op: "remove later", Path: dir, Err: syscall.EINVAL}
	}
	comspec := os.Getenv("ComSpec")
	if comspec == "" {
		comspec = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	cmd := exec.Command(comspec)
	// ping waits ~4 s without needing a console (timeout.exe does).
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:       `/d /c ping -n 5 127.0.0.1 >nul & rmdir /s /q "` + dir + `"`,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
	cmd.Dir = os.TempDir()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

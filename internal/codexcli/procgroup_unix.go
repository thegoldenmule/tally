//go:build unix

package codexcli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// ownGroup starts codex in its own process group and kills the whole group
// when the call's context ends. An npm install runs codex as a node wrapper
// around the native binary: killing only the wrapper would leave the
// grandchild running, holding the output pipes.
func ownGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

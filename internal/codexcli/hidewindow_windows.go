//go:build windows

package codexcli

import (
	"os/exec"
	"syscall"
)

// createNoWindow is CREATE_NO_WINDOW: the daemon has no console, so a
// console child (codex.exe) would otherwise flash a new window.
const createNoWindow = 0x08000000

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

//go:build !windows

package codexcli

import "os/exec"

func hideWindow(*exec.Cmd) {}

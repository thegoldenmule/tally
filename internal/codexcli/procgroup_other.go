//go:build !unix

package codexcli

import "os/exec"

// ownGroup is a no-op off Unix: on cancel only codex itself is killed (a
// codex.cmd shim's node and codex.exe children are not), and execRunner's
// WaitDelay stops it waiting for children that keep its pipes open.
func ownGroup(*exec.Cmd) {}

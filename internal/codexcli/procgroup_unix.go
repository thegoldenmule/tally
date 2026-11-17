//go:build unix

package codexcli

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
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

// forwardSignals covers the time codex runs in its own group: the terminal
// sends Ctrl-C (and a closing terminal SIGHUP) to the foreground group only,
// so tally kills codex's group itself, then lets the signal take its usual
// effect on tally (exit for the CLI, shutdown for the daemon). The returned
// func stops forwarding.
func forwardSignals(pid int) (stop func()) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case s := <-sigs:
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			signal.Stop(sigs)
			_ = syscall.Kill(os.Getpid(), s.(syscall.Signal))
		case <-done:
			signal.Stop(sigs)
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

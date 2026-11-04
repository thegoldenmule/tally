package update

import (
	"os/exec"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
)

// L13: when Takeover cannot wait on the child (the spawner reaped it, as
// can happen on Windows after Release), it kills the pid only while
// runtime.ProcessIdentity proves it is the same process.
func TestL13StopByIdentity(t *testing.T) {
	start := func(t *testing.T) (*exec.Cmd, chan struct{}) {
		t.Helper()
		p := newPaths(t)
		writeFile(t, p.Bin, stubBinary(t, "1.1.0"))
		cmd := exec.Command(p.Bin, "daemon", "--data-dir", p.DataDir)
		cmd.Env = stubEnv("hang")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		reaped := make(chan struct{})
		go func() { _ = cmd.Wait(); close(reaped) }() // the "spawner" reaps it
		t.Cleanup(func() { _ = cmd.Process.Kill(); <-reaped })
		return cmd, reaped
	}
	notOurs := func(cmd *exec.Cmd, ident string) *child {
		c := &child{pid: cmd.Process.Pid, proc: cmd.Process, ident: ident, waited: make(chan struct{})}
		close(c.waited) // our Wait failed
		return c
	}

	cmd, reaped := start(t)
	id, err := runtime.ProcessIdentity(cmd.Process.Pid)
	if err != nil {
		t.Skipf("no process identity on this OS: %v", err)
	}
	if err := notOurs(cmd, id).stop(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reaped:
	case <-time.After(5 * time.Second):
		t.Fatal("proven process was not killed")
	}

	// A different identity means the pid was reused: it must not be killed.
	cmd, reaped = start(t)
	if err := notOurs(cmd, "some-other-process").stop(time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reaped:
		t.Fatal("killed a process whose identity did not match")
	case <-time.After(300 * time.Millisecond):
	}
	// No identity at all: refuse, so the rollback is deferred.
	if err := notOurs(cmd, "").stop(time.Second); err == nil {
		t.Fatal("killed without proof")
	}
}

// The supervisor variable is the one WP D's launchd/systemd registrations set.
func TestSupervisorEnv(t *testing.T) {
	if EnvSupervisor != autostart.EnvSupervisor {
		t.Fatalf("%q != autostart's %q", EnvSupervisor, autostart.EnvSupervisor)
	}
	t.Setenv(EnvSupervisor, "")
	if Supervised() {
		t.Fatal("unset means unsupervised")
	}
	t.Setenv(EnvSupervisor, "launchd")
	if !Supervised() {
		t.Fatal("set means supervised")
	}
}

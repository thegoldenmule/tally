package install

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
)

func TestMain(m *testing.M) {
	if os.Getenv("TALLY_TEST_SLEEP") != "" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// foreign starts a live process that is not tally and returns its pid.
func foreign(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "TALLY_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func refusedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestStopNeverKillsAForeignProcess is the pid-reuse case: daemon.json is
// left over (no clean shutdown) and its pid now belongs to something else.
func TestStopNeverKillsAForeignProcess(t *testing.T) {
	ctx := context.Background()
	p := runtime.NewPaths(t.TempDir(), "")
	_ = runtime.EnsureDirs(p)
	_, _ = runtime.LoadOrCreateToken(p)
	pid := foreign(t)
	id, err := runtime.ProcessIdentity(pid)
	if err != nil {
		t.Fatal(err)
	}
	port := refusedPort(t)
	cases := []struct {
		name string
		info runtime.DaemonInfo
		hold bool
		want error
	}{
		{"reused pid (identity differs)", runtime.DaemonInfo{PID: pid, Port: port, ProcStart: "darwin:1.2"}, false, nil},
		{"no identity recorded, lock free", runtime.DaemonInfo{PID: pid, Port: port}, false, nil},
		{"identity matches but lock free", runtime.DaemonInfo{PID: pid, Port: port, ProcStart: id}, false, nil},
		{"no identity, lock held by someone", runtime.DaemonInfo{PID: pid, Port: port}, true, ErrUnverified},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := runtime.WriteDaemonInfo(p, c.info); err != nil {
				t.Fatal(err)
			}
			if c.hold {
				l, err := lock.TryAcquire(p.DaemonLock)
				if err != nil {
					t.Fatal(err)
				}
				defer l.Release()
			}
			if IsRunning(p) {
				t.Fatal("a foreign process counted as a running daemon (start would never spawn)")
			}
			err := StopDaemon(ctx, p)
			if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
				t.Fatalf("StopDaemon: %v, want %v", err, c.want)
			}
			if !runtime.ProcessAlive(pid) {
				t.Fatal("StopDaemon killed a process that is not tally")
			}
			_, statErr := os.Stat(p.DaemonJSON)
			if c.want == nil && !os.IsNotExist(statErr) {
				t.Fatal("proven-stale daemon.json not removed")
			}
			if c.want != nil && statErr != nil {
				t.Fatal("unverified daemon.json removed")
			}
		})
	}
	// A dead pid: stale file removed.
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	_ = cmd.Run()
	_ = runtime.WriteDaemonInfo(p, runtime.DaemonInfo{PID: cmd.ProcessState.Pid(), Port: port})
	if err := StopDaemon(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.DataDir, "daemon.json")); !os.IsNotExist(err) {
		t.Fatal("dead pid's daemon.json kept")
	}
}

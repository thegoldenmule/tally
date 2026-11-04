package hook

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
)

// TestColdStartBudgetWithDaemon is the SessionStart variant of the
// cold-start gate with EnsureDaemon enabled (no TALLY_HOOK_NO_DAEMON) while
// a real daemon already runs on the data dir: the hook must stay inside the
// budget, must not start a second daemon, and must log no error (Phase 3,
// A's deferred review finding 6). The daemon gets a scratch HOME and
// CLAUDE_CONFIG_DIR and no claude CLI on PATH, so it touches nothing real.
func TestColdStartBudgetWithDaemon(t *testing.T) {
	if !benchMode() {
		t.Skip("set TALLY_HOOK_BENCH=1 (task bench:hook)")
	}
	exe := tallyBinary(t)
	data := t.TempDir()
	home := t.TempDir()
	scratchEnv := func(env []string) []string {
		env = slices.DeleteFunc(env, func(kv string) bool {
			for _, k := range []string{"HOME=", "USERPROFILE=", "CLAUDE_CONFIG_DIR=", "PATH=", runtime.EnvDataDir + "=", "TALLY_PORT="} {
				if strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(k)) {
					return true
				}
			}
			return false
		})
		// The OS's own directories only: no claude CLI for the daemon.
		path := "/usr/bin:/bin"
		if sys := os.Getenv("SystemRoot"); sys != "" {
			path = filepath.Join(sys, "System32") + ";" + sys
		}
		return append(env, "HOME="+home, "USERPROFILE="+home, "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"), "PATH="+path)
	}

	d := exec.Command(exe, "daemon", "--data-dir", data, "--port", "0")
	d.Env = scratchEnv(os.Environ())
	d.Dir = data
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	// Reap the daemon as soon as it exits: an unreaped zombie still answers
	// kill(pid, 0), and `tally stop` waits for the pid to disappear.
	done := make(chan error, 1)
	go func() { done <- d.Wait() }()
	p := runtime.NewPaths(data, exeSuffix())
	defer func() {
		// Stop through the API like `tally stop`; kill if it does not exit.
		stop := exec.Command(exe, "stop", "--data-dir", data)
		stop.Env = scratchEnv(os.Environ())
		t0 := time.Now()
		out, err := stop.CombinedOutput()
		if err != nil {
			t.Errorf("tally stop: %v after %s: %s", err, time.Since(t0).Round(time.Millisecond), out)
			log, _ := os.ReadFile(p.DaemonLog)
			t.Logf("daemon.log:\n%s", log)
		}
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			_ = d.Process.Kill()
			<-done
			t.Error("daemon did not stop; killed")
		}
	}()
	t0 := time.Now()
	var info runtime.DaemonInfo
	deadline := time.Now().Add(20 * time.Second)
	for {
		var err error
		if info, err = runtime.ReadDaemonInfo(p); err == nil {
			break
		}
		if !errors.Is(err, runtime.ErrNoDaemon) || time.Now().After(deadline) {
			t.Fatalf("daemon not up: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	t.Logf("daemon up in %s", time.Since(t0).Round(time.Millisecond))
	runs := 200
	if v, err := strconv.Atoi(os.Getenv("TALLY_HOOK_BENCH_N")); err == nil && v > 0 {
		runs = v
	}
	env := slices.DeleteFunc(scratchEnv(hookEnv(data)), func(kv string) bool { return strings.HasPrefix(kv, EnvNoDaemon+"=") })
	args := []string{"--data-dir", data, "--plugin-version", "0.3.0"}
	raw := readFixture(t, "SessionStart.startup.print.json")
	for range 5 {
		runHook(t, exe, raw, env, args...)
	}
	var ts []time.Duration
	for range runs {
		r := runHook(t, exe, raw, env, args...)
		if r.code != 0 || len(r.stdout)+len(r.stderr) != 0 {
			t.Fatalf("exit %d stdout %q stderr %q", r.code, r.stdout, r.stderr)
		}
		ts = append(ts, r.elapsed)
	}
	p95 := percentile(ts, 95)
	t.Logf("%-36s %s (EnsureDaemon on, daemon running; budget p95 < %s)", "SessionStart+daemon", summary(ts), Budget())
	if p95 >= Budget() {
		t.Fatalf("SessionStart with a running daemon: p95 %s is over the %s budget", p95, Budget())
	}
	if now, err := runtime.ReadDaemonInfo(p); err != nil || now.PID != info.PID {
		t.Fatalf("daemon changed: %+v %v (was pid %d)", now, err, info.PID)
	}
	if b, err := os.ReadFile(p.HookErrorsLog); err == nil && len(b) > 0 {
		t.Fatalf("hook errors: %s", b)
	}
}

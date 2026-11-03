package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"tally/internal/app"
	"tally/internal/runtime"
	"tally/internal/runtime/lock"
)

// run executes the root command with args and returns stdout+stderr.
func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	rootCmd.SetArgs(args)
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetIn(strings.NewReader(""))
	err := rootCmd.Execute()
	return out.String(), err
}

func TestDaemonExitsZeroWhenLockHeld(t *testing.T) {
	dir := t.TempDir()
	p := runtime.NewPaths(dir, exeSuffix())
	l, err := lock.TryAcquire(p.DaemonLock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	out, err := run(t, "daemon", "--data-dir", dir, "--port", "0")
	if err != nil || !strings.Contains(out, "another daemon") {
		t.Fatalf("held lock: err=%v out=%q", err, out)
	}
}

func TestFlagOrEnvInt(t *testing.T) {
	t.Setenv("TALLY_PORT", "47700")
	daemonCmd.Flags().Lookup("port").Changed = false
	if n, err := flagOrEnvInt(daemonCmd, "port", 1, "TALLY_PORT"); err != nil || n != 47700 {
		t.Fatalf("env: %d %v", n, err)
	}
	t.Setenv("TALLY_PORT", "nope")
	if _, err := flagOrEnvInt(daemonCmd, "port", 1, "TALLY_PORT"); err == nil {
		t.Fatal("bad env accepted")
	}
	t.Setenv("TALLY_PORT", "")
	if n, _ := flagOrEnvInt(daemonCmd, "port", 5, "TALLY_PORT"); n != 5 {
		t.Fatalf("default: %d", n)
	}
}

func TestExpandWindowsEnvAndConfirm(t *testing.T) {
	t.Setenv("TALLY_TEST_X", `C:\x`)
	if got := expandWindowsEnv(`%TALLY_TEST_X%\bin;%NOPE_NOT_SET%;50%`); got != `C:\x\bin;%NOPE_NOT_SET%;50%` {
		t.Fatalf("expand %q", got)
	}
	for in, want := range map[string]bool{"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false} {
		if got, _ := confirm(strings.NewReader(in), io.Discard, "q?"); got != want {
			t.Errorf("confirm(%q) = %v", in, got)
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("TALLY_TEST_SLEEP") != "" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestStartWithStaleDaemonJSON: daemon.json survived a crash or logoff and
// its pid now belongs to an unrelated live process. `tally start` must spawn
// a daemon (not report "already running"), and `tally stop` before that
// must leave the foreign process alone.
func TestStartWithStaleDaemonJSON(t *testing.T) {
	dir := t.TempDir()
	p := runtime.NewPaths(dir, exeSuffix())
	_ = runtime.EnsureDirs(p)
	child := exec.Command(os.Args[0], "-test.run=^$")
	child.Env = append(os.Environ(), "TALLY_TEST_SLEEP=1")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	ln, _ := net.Listen("tcp4", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	stale := runtime.DaemonInfo{PID: child.Process.Pid, Port: port, ProcStart: "linux:old-boot:1"}

	_ = runtime.WriteDaemonInfo(p, stale)
	if out, err := run(t, "stop", "--data-dir", dir); err != nil || !strings.Contains(out, "not running") {
		t.Fatalf("stop: %v %q", err, out)
	}
	if !runtime.ProcessAlive(child.Process.Pid) {
		t.Fatal("tally stop killed an unrelated process")
	}

	_ = runtime.WriteDaemonInfo(p, stale)
	done := make(chan error, 1)
	spawned := 0
	defer func(orig func(runtime.Paths, string) error) { spawnDaemon = orig }(spawnDaemon)
	spawnDaemon = func(p runtime.Paths, _ string) error {
		spawned++
		go func() {
			done <- app.RunDaemon(context.Background(), app.DaemonOptions{Paths: p, Version: "v-test",
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
		}()
		return nil
	}
	out, err := run(t, "start", "--data-dir", dir)
	if err != nil || spawned != 1 || !strings.Contains(out, "tally is running at") {
		t.Fatalf("start: spawned=%d %v %q", spawned, err, out)
	}
	if info, err := runtime.ReadDaemonInfo(p); err != nil || info.PID != os.Getpid() {
		t.Fatalf("daemon.json after start: %+v %v", info, err)
	}
	if out, err := run(t, "stop", "--data-dir", dir); err != nil || !strings.Contains(out, "tally stopped") {
		t.Fatalf("stop: %v %q", err, out)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !runtime.ProcessAlive(child.Process.Pid) {
		t.Fatal("unrelated process died")
	}
}

// TestLifecycleCommands drives start/status/open/doctor/stop against a daemon
// running in this process (temp data dir, random port).
func TestLifecycleCommands(t *testing.T) {
	dir := t.TempDir()
	p := runtime.NewPaths(dir, exeSuffix())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- app.RunDaemon(context.Background(), app.DaemonOptions{Paths: p, Version: "v-test", Port: 0,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Ready: func(runtime.DaemonInfo) { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	}

	out, err := run(t, "start", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "already running at http://127.0.0.1:") {
		t.Fatalf("start: %v %q", err, out)
	}
	out, err = run(t, "status", "--data-dir", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st statusOutput
	if err := json.Unmarshal([]byte(out), &st); err != nil || !st.Running || !st.Healthy || st.PID != os.Getpid() || st.Autostart != "none" {
		t.Fatalf("status %+v %v\n%s", st, err, out)
	}
	opened := ""
	defer func(orig func(string) error) { openBrowser = orig }(openBrowser)
	openBrowser = func(u string) error { opened = u; return nil }
	out, err = run(t, "open", "--data-dir", dir, "--print=false")
	if err != nil || !strings.HasPrefix(opened, st.URL+"/auth?code=") {
		t.Fatalf("open: %v %q opened %q", err, out, opened)
	}
	out, err = run(t, "open", "--data-dir", dir, "--print")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(out), st.URL+"/auth?code=") {
		t.Fatalf("open --print: %v %q", err, out)
	}
	keyBefore, _ := os.ReadFile(p.SessionKey)
	out, err = run(t, "open", "--data-dir", dir, "--print=false", "--sign-out-all")
	keyAfter, _ := os.ReadFile(p.SessionKey)
	if err != nil || !strings.Contains(out, "Signed out every browser") || len(keyBefore) == 0 || string(keyBefore) == string(keyAfter) {
		t.Fatalf("sign-out-all: %v %q (key changed: %v)", err, out, string(keyBefore) != string(keyAfter))
	}
	out, _ = run(t, "doctor", "--data-dir", dir, "--json")
	var rep struct {
		Results []struct{ Name, Status string }
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("doctor json: %v\n%s", err, out)
	}
	for _, r := range rep.Results {
		if r.Name == "daemon" && r.Status == "fail" {
			t.Fatalf("doctor says the daemon failed: %s", out)
		}
	}
	out, err = run(t, "stop", "--data-dir", dir)
	if err != nil || !strings.Contains(out, "tally stopped") {
		t.Fatalf("stop: %v %q", err, out)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("daemon did not stop")
	}
	out, _ = run(t, "status", "--data-dir", dir, "--json=false")
	if !strings.Contains(out, "not running") {
		t.Fatalf("status after stop: %q", out)
	}
	out, _ = run(t, "stop", "--data-dir", dir)
	if !strings.Contains(out, "not running") {
		t.Fatalf("second stop: %q", out)
	}
}

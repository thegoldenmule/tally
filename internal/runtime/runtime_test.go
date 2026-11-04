package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrg/xdg"
)

// TestMain doubles as the helper process for TestSpawnDetached.
func TestMain(m *testing.M) {
	if os.Getenv("TALLY_TEST_SLEEP") != "" {
		time.Sleep(2 * time.Minute)
		os.Exit(0)
	}
	if out := os.Getenv("TALLY_TEST_SPAWN_OUT"); out != "" {
		cwd, _ := os.Getwd()
		rec := map[string]any{"pid": os.Getpid(), "cwd": cwd, "env": os.Environ(), "args": os.Args[1:], "pgrp": pgrp()}
		b, _ := json.Marshal(rec)
		_ = WriteFileAtomic(out, b, 0o600)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestNewPaths(t *testing.T) {
	p := NewPaths(filepath.Join("data", "tally"), ".exe")
	if p.Bin != filepath.Join("data", "tally", "bin", "tally.exe") || p.SpoolIncoming != filepath.Join("data", "tally", "spool", "incoming") {
		t.Fatalf("%+v", p)
	}
	if p.DaemonJSON == p.DaemonLock {
		t.Fatal("daemon.json must be separate from the lock (Windows locks are mandatory)")
	}
}

func TestChildEnv(t *testing.T) {
	in := []string{"HOME=/Users/me", "CLAUDECODE=1", "CLAUDE_PID=1", "CLAUDE_CODE_MESSAGING_TOKEN=x", "TALLY_CHILD=1", "TALLY_DATA_DIR=/d", "CLAUDEX=keep", pathBin}
	want := []string{"HOME=/Users/me", "TALLY_DATA_DIR=/d", "CLAUDEX=keep", pathBin}
	if got := ChildEnv(in); !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}

func TestDaemonEnvKeepsClaudeConfigDir(t *testing.T) {
	in := []string{"HOME=/h", "CLAUDECODE=1", "CLAUDE_CONFIG_DIR=/cfg", "CLAUDE_PID=1", "TALLY_CHILD=1", pathBin}
	want := []string{"HOME=/h", "CLAUDE_CONFIG_DIR=/cfg", pathBin}
	if got := DaemonEnv(in); !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	if got := ChildEnv(in); slices.Contains(got, "CLAUDE_CONFIG_DIR=/cfg") {
		t.Fatalf("ChildEnv kept CLAUDE_CONFIG_DIR: %v", got)
	}
}

// pathBin is a PATH with one absolute directory on this OS (a daemon's
// environment drops relative entries, and "/bin" has no drive on Windows).
var pathBin = "PATH=" + func() string {
	if v := filepath.VolumeName(os.TempDir()); v != "" {
		return v + `\bin`
	}
	return "/bin"
}()

// TestDaemonEnvSanitizes (L8): a spawned daemon never inherits
// TALLY_SUPERVISOR, relative PATH entries or project node_modules dirs.
func TestDaemonEnvSanitizes(t *testing.T) {
	abs := func(p string) string { return filepath.Join(string(filepath.Separator)+"x", p) }
	if filepath.VolumeName(os.TempDir()) != "" {
		abs = func(p string) string { return filepath.Join(filepath.VolumeName(os.TempDir())+`\x`, p) }
	}
	sep := string(os.PathListSeparator)
	path := strings.Join([]string{abs("repo/node_modules/.bin"), ".", "", "bin", abs("usr/bin"), abs("home/me/.local/bin")}, sep)
	in := []string{"HOME=/h", "TALLY_SUPERVISOR=launchd", "PATH=" + path}
	want := []string{"HOME=/h", "PATH=" + abs("usr/bin") + sep + abs("home/me/.local/bin")}
	if got := DaemonEnv(in); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// A hook's own children keep PATH as it is.
	if got := ChildEnv(in); !slices.Contains(got, "PATH="+path) {
		t.Fatalf("ChildEnv changed PATH: %v", got)
	}
}

func TestResolveDataDirPrecedence(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv(EnvDataDir, filepath.Join(tmp, "env"))
	got, err := ResolveDataDir(filepath.Join(tmp, "flag"))
	if err != nil || got != filepath.Join(tmp, "flag") {
		t.Fatalf("flag: %q %v", got, err)
	}
	if got, _ := ResolveDataDir(""); got != filepath.Join(tmp, "env") {
		t.Fatalf("env: %q", got)
	}
	t.Setenv(EnvDataDir, "")
	rel, _ := ResolveDataDir("rel")
	if !filepath.IsAbs(rel) {
		t.Fatalf("relative flag not made absolute: %q", rel)
	}
}

// TestDataHomeMatchesXDG checks the stdlib reimplementation against
// github.com/adrg/xdg for the current OS, with and without XDG_DATA_HOME.
func TestDataHomeMatchesXDG(t *testing.T) {
	tmp := t.TempDir()
	if goruntime.GOOS != "windows" {
		t.Setenv("HOME", tmp)
	}
	for _, v := range []string{"", filepath.Join(tmp, "xdgdata"), "relative/ignored"} {
		t.Setenv(EnvDataDir, "")
		t.Setenv("XDG_DATA_HOME", v)
		xdg.Reload()
		got, err := ResolveDataDir("")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(xdg.DataHome, "tally"); got != want {
			t.Errorf("XDG_DATA_HOME=%q: got %q, xdg says %q", v, got, want)
		}
	}
	if goruntime.GOOS != "windows" {
		t.Setenv("XDG_DATA_HOME", "~/tilde")
		xdg.Reload()
		got, _ := ResolveDataDir("")
		if want := filepath.Join(xdg.DataHome, "tally"); got != want {
			t.Errorf("tilde: got %q, xdg says %q", got, want)
		}
	}
}

func testPaths(t *testing.T) Paths {
	t.Helper()
	p := NewPaths(t.TempDir(), "")
	if err := EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDaemonInfoRoundTrip(t *testing.T) {
	p := testPaths(t)
	if _, err := ReadDaemonInfo(p); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("missing file: %v", err)
	}
	info := DaemonInfo{PID: os.Getpid(), Port: 47615, Version: "v1", StartedAt: time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)}
	if err := WriteDaemonInfo(p, info); err != nil {
		t.Fatal(err)
	}
	got, err := ReadDaemonInfo(p)
	self, idErr := ProcessIdentity(os.Getpid())
	if idErr != nil {
		t.Fatalf("ProcessIdentity(self): %v", idErr)
	}
	if got.ProcStart != self {
		t.Fatalf("proc_start %q, want %q", got.ProcStart, self)
	}
	got.ProcStart = ""
	if err != nil || got != info {
		t.Fatalf("got %+v %v", got, err)
	}
	if goruntime.GOOS != "windows" {
		fi, _ := os.Stat(p.DaemonJSON)
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode())
		}
	}
	b, _ := os.ReadFile(p.DaemonJSON)
	if strings.Contains(string(b), "token") {
		t.Fatal("daemon.json must hold no secrets")
	}
	// Someone else's daemon.json is not removed.
	if err := RemoveDaemonInfo(p, info.PID+1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.DaemonJSON); err != nil {
		t.Fatal("removed another pid's daemon.json")
	}
	if err := RemoveDaemonInfo(p, info.PID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p.DaemonJSON); !os.IsNotExist(err) {
		t.Fatal("daemon.json not removed")
	}
}

func TestReadDaemonInfoDeadPidAndGarbage(t *testing.T) {
	p := testPaths(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dead := cmd.ProcessState.Pid()
	_ = WriteDaemonInfo(p, DaemonInfo{PID: dead, Port: 1})
	if info, err := ReadDaemonInfo(p); !errors.Is(err, ErrNoDaemon) || info.PID != dead {
		t.Fatalf("dead pid: %+v %v", info, err)
	}
	_ = os.WriteFile(p.DaemonJSON, []byte("{not json"), 0o600)
	if _, err := ReadDaemonInfo(p); !errors.Is(err, ErrNoDaemon) {
		t.Fatalf("garbage: %v", err)
	}
	if ProcessAlive(0) || ProcessAlive(-1) || !ProcessAlive(os.Getpid()) {
		t.Fatal("ProcessAlive")
	}
}

func TestTokenIsStableAndPrivate(t *testing.T) {
	p := testPaths(t)
	if _, err := ReadToken(p); !errors.Is(err, ErrNoToken) {
		t.Fatalf("missing: %v", err)
	}
	a, err := LoadOrCreateToken(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 2*TokenBytes {
		t.Fatalf("token length %d", len(a))
	}
	b, _ := LoadOrCreateToken(p)
	if a != b {
		t.Fatal("token changed between loads")
	}
	if goruntime.GOOS != "windows" {
		fi, _ := os.Stat(p.AuthToken)
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", fi.Mode())
		}
		_ = os.Chmod(p.AuthToken, 0o644)
		_, _ = LoadOrCreateToken(p)
		fi, _ = os.Stat(p.AuthToken)
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode not tightened: %v", fi.Mode())
		}
	}
	if !TokenEqual(a, b) || TokenEqual(a, a[:10]) || TokenEqual(a, strings.Repeat("0", len(a))) {
		t.Fatal("TokenEqual")
	}
	_ = os.WriteFile(p.AuthToken, []byte("short"), 0o600)
	if _, err := LoadOrCreateToken(p); err == nil {
		t.Fatal("malformed token accepted")
	}
}

func TestTokenConcurrentCreatorsAgree(t *testing.T) {
	p := testPaths(t)
	var wg sync.WaitGroup
	toks := make([]string, 8)
	for i := range toks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, err := LoadOrCreateToken(p)
			if err != nil {
				t.Error(err)
			}
			toks[i] = tok
		}()
	}
	wg.Wait()
	for _, tok := range toks {
		if tok != toks[0] {
			t.Fatalf("creators disagree: %v", toks)
		}
	}
	left, _ := filepath.Glob(filepath.Join(p.DataDir, ".auth.token.tmp-*"))
	if len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

type fakeEnv struct {
	calls   []string
	runErr  error
	spawned []SpawnOptions
	alive   bool
}

func (f *fakeEnv) ensurer(goos, home string) ensurer {
	return ensurer{
		goos: goos,
		home: func() (string, error) { return home, nil },
		uid:  func() int { return 501 },
		run: func(_ context.Context, name string, args ...string) error {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			return f.runErr
		},
		exe: func() (string, error) { return "/opt/tally/bin/tally", nil },
		spawn: func(o SpawnOptions) (int, error) {
			f.spawned = append(f.spawned, o)
			return 42, nil
		},
		environ: func() []string {
			return []string{pathBin, "CLAUDECODE=1", "CLAUDE_PROJECT_DIR=/repo", "TALLY_CHILD=1"}
		},
		read: func(Paths) (DaemonInfo, error) {
			if f.alive {
				return DaemonInfo{PID: 1, Port: 2}, nil
			}
			return DaemonInfo{}, ErrNoDaemon
		},
		probe: func(int) bool { return f.alive },
	}
}

// startForeign starts a process that is not tally (the test binary sleeping)
// and returns its pid; it is killed at cleanup.
func startForeign(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "TALLY_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd.Process.Pid
}

func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

// TestStaleDaemonJSONWithForeignPid: a daemon.json whose pid now belongs to
// another live process is not mistaken for a running daemon.
func TestStaleDaemonJSONWithForeignPid(t *testing.T) {
	p := testPaths(t)
	pid := startForeign(t)
	port := closedPort(t)
	foreignID, err := ProcessIdentity(pid)
	if err != nil {
		t.Fatalf("identity of a live child: %v", err)
	}
	if self, _ := ProcessIdentity(os.Getpid()); self == foreignID {
		t.Fatal("two processes share an identity")
	}

	// The recorded identity is that of an earlier process: proven stale.
	_ = WriteDaemonInfo(p, DaemonInfo{PID: pid, Port: port, ProcStart: "darwin:1.2"})
	info, err := ReadDaemonInfo(p)
	if !errors.Is(err, ErrNoDaemon) || info.PID != pid {
		t.Fatalf("reused pid: %+v %v", info, err)
	}
	if IdentityProven(info) || IdentityMatches(info) {
		t.Fatal("identity matched a foreign process")
	}

	spawnedFor := func(info DaemonInfo) int {
		_ = WriteDaemonInfo(p, info)
		f := &fakeEnv{}
		e := f.ensurer("windows", t.TempDir())
		e.read = ReadDaemonInfo
		e.probe = tcpProbe
		if err := e.ensure(p); err != nil {
			t.Fatal(err)
		}
		return len(f.spawned)
	}
	if n := spawnedFor(DaemonInfo{PID: pid, Port: port, ProcStart: "darwin:1.2"}); n != 1 {
		t.Fatal("reused pid: not spawned")
	}
	// No recorded identity (an older daemon.json) and nothing listening.
	if n := spawnedFor(DaemonInfo{PID: pid, Port: port}); n != 1 {
		t.Fatal("alive pid, refused port: not spawned")
	}
	// Even the right identity does not help when the port refuses.
	if n := spawnedFor(DaemonInfo{PID: pid, Port: port, ProcStart: foreignID}); n != 1 {
		t.Fatal("matching identity, refused port: not spawned")
	}
	if !ProcessAlive(pid) {
		t.Fatal("the foreign process was harmed")
	}
}

func TestEnsureDaemon(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	p := NewPaths(data, "")
	if err := EnsureDaemon(p); !errors.Is(err, ErrEnsureInTest) {
		t.Fatalf("EnsureDaemon inside a test: %v", err)
	}

	t.Run("running daemon: nothing to do", func(t *testing.T) {
		f := &fakeEnv{alive: true}
		if err := f.ensurer("darwin", t.TempDir()).ensure(p); err != nil || len(f.calls)+len(f.spawned) != 0 {
			t.Fatalf("%v %+v", err, f)
		}
	})
	t.Run("no service: spawn detached in the data dir with a clean env", func(t *testing.T) {
		for _, goos := range []string{"darwin", "linux", "windows"} {
			f := &fakeEnv{}
			if err := f.ensurer(goos, t.TempDir()).ensure(p); err != nil {
				t.Fatal(err)
			}
			if len(f.calls) != 0 || len(f.spawned) != 1 {
				t.Fatalf("%s: %+v", goos, f)
			}
			o := f.spawned[0]
			if o.Exe != "/opt/tally/bin/tally" || o.Dir != data || !slices.Equal(o.Args, []string{"daemon", "--data-dir", data}) || !slices.Equal(o.Env, []string{pathBin}) {
				t.Fatalf("%s: spawn %+v", goos, o)
			}
		}
	})
	t.Run("launchd plist: kickstart", func(t *testing.T) {
		home := t.TempDir()
		_ = os.MkdirAll(filepath.Dir(LaunchAgentPath(home)), 0o700)
		_ = os.WriteFile(LaunchAgentPath(home), []byte("<plist/>"), 0o600)
		f := &fakeEnv{}
		if err := f.ensurer("darwin", home).ensure(p); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.calls, []string{"launchctl kickstart gui/501/" + LaunchdLabel}) || len(f.spawned) != 0 {
			t.Fatalf("%+v", f)
		}
		f = &fakeEnv{runErr: errors.New("not loaded")}
		_ = f.ensurer("darwin", home).ensure(p)
		if len(f.calls) != 1 || len(f.spawned) != 1 {
			t.Fatalf("fallback: %+v", f)
		}
	})
	t.Run("systemd unit: systemctl --user start", func(t *testing.T) {
		home := t.TempDir()
		_ = os.MkdirAll(filepath.Dir(SystemdUserUnitPath(home)), 0o700)
		_ = os.WriteFile(SystemdUserUnitPath(home), []byte("[Unit]"), 0o600)
		f := &fakeEnv{}
		_ = f.ensurer("linux", home).ensure(p)
		if !slices.Equal(f.calls, []string{"systemctl --user start --no-block tally.service"}) || len(f.spawned) != 0 {
			t.Fatalf("%+v", f)
		}
	})
}

func TestSpawnDetached(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "child.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := ChildEnv(append(os.Environ(), "TALLY_TEST_SPAWN_OUT="+out, "CLAUDE_PROJECT_DIR=/repo", "TALLY_CHILD=1"))
	pid, err := SpawnDetached(SpawnOptions{Exe: exe, Args: []string{"-test.run=^$", "extra"}, Dir: dir, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		PID  int      `json:"pid"`
		CWD  string   `json:"cwd"`
		Env  []string `json:"env"`
		Args []string `json:"args"`
		Pgrp int      `json:"pgrp"`
	}
	// The detached child is still ours to wait for (no polling): it writes its
	// report and exits.
	proc, err := os.FindProcess(pid)
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { _, err := proc.Wait(); waited <- err }()
	select {
	case err := <-waited:
		if err != nil {
			t.Fatalf("wait for child: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("child did not exit")
	}
	b, err := os.ReadFile(out)
	if err != nil || json.Unmarshal(b, &rec) != nil {
		t.Fatalf("child report: %v %q", err, b)
	}
	if rec.PID != pid {
		t.Fatalf("pid %d, child says %d", pid, rec.PID)
	}
	if rd, _ := filepath.EvalSymlinks(dir); rec.CWD != dir && rec.CWD != rd {
		if r2, _ := filepath.EvalSymlinks(rec.CWD); r2 != rd {
			t.Fatalf("cwd %q want %q", rec.CWD, dir)
		}
	}
	for _, kv := range rec.Env {
		if strings.HasPrefix(kv, "CLAUDE_") || strings.HasPrefix(kv, "TALLY_CHILD=") {
			t.Fatalf("leaked %s", kv)
		}
	}
	if goruntime.GOOS != "windows" && rec.Pgrp != rec.PID {
		t.Fatalf("child is not a session leader: pgrp %d pid %d", rec.Pgrp, rec.PID)
	}
	if _, err := SpawnDetached(SpawnOptions{Exe: "relative"}); err == nil {
		t.Fatal("relative exe accepted")
	}
}

// TestImportsStayLight enforces the package contract: the hook imports this
// package, so it may depend only on the standard library and golang.org/x/sys.
func TestImportsStayLight(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go tool not on PATH")
	}
	for _, goos := range []string{"darwin", "linux", "windows"} {
		cmd := exec.Command(gobin, "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=0")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: go list: %v\n%s", goos, err, out)
		}
		for _, dep := range strings.Fields(string(out)) {
			if dep == "github.com/thegoldenmule/tally/internal/runtime" || strings.HasPrefix(dep, "golang.org/x/sys/") {
				continue
			}
			t.Errorf("%s: internal/runtime depends on %s", goos, dep)
		}
	}
}

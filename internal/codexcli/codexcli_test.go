package codexcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

// fakeCodex is a [Runner] over an in-memory server table that answers like
// Codex 0.169.0 (codex-rs/cli/src/mcp_cmd.rs).
type fakeCodex struct {
	servers map[string]Server
	calls   [][]string
	dirs    []string
	// getErr, when set, replaces `mcp get`'s reply.
	getErr error
}

func (f *fakeCodex) run(_ context.Context, _ []string, dir, _ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	f.dirs = append(f.dirs, dir)
	if len(args) < 2 || args[0] != "mcp" {
		return nil, fmt.Errorf("exit status 2: unsupported %q", args)
	}
	switch args[1] {
	case "list":
		names := make([]string, 0, len(f.servers))
		for n := range f.servers {
			names = append(names, n)
		}
		slices.Sort(names)
		var b strings.Builder
		b.WriteString("[")
		for i, n := range names {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(serverJSON(f.servers[n]))
		}
		b.WriteString("]")
		return []byte(b.String()), nil
	case "get":
		if f.getErr != nil {
			return nil, f.getErr
		}
		s, ok := f.servers[args[2]]
		if !ok {
			return nil, fmt.Errorf("exit status 1: Error: No MCP server named '%s' found.", args[2])
		}
		return []byte(serverJSON(s)), nil
	case "add":
		if f.servers == nil {
			f.servers = map[string]Server{}
		}
		if args[3] != "--" {
			return nil, fmt.Errorf("exit status 2: want --, got %q", args)
		}
		f.servers[args[2]] = Server{Name: args[2], Enabled: true, Transport: Transport{Type: "stdio", Command: args[4], Args: slices.Clone(args[5:])}}
		return []byte(fmt.Sprintf("Added global MCP server '%s'.\n", args[2])), nil
	case "remove":
		if _, ok := f.servers[args[2]]; !ok {
			return []byte(fmt.Sprintf("No MCP server named '%s' found.\n", args[2])), nil
		}
		delete(f.servers, args[2])
		return []byte(fmt.Sprintf("Removed global MCP server '%s'.\n", args[2])), nil
	}
	return nil, fmt.Errorf("exit status 2: unsupported %q", args)
}

// serverJSON is the exact shape Codex prints, nulls included.
func serverJSON(s Server) string {
	t := s.Transport
	if t.Type == "streamable_http" {
		return fmt.Sprintf(`{"name":%q,"enabled":%t,"disabled_reason":null,"transport":{"type":"streamable_http","url":%q,"bearer_token_env_var":null,"http_headers":null,"env_http_headers":null,"http_headers_helper":null},"startup_timeout_sec":null,"tool_timeout_sec":null,"auth_status":"unsupported"}`, s.Name, s.Enabled, t.URL)
	}
	args := "[]"
	if len(t.Args) > 0 {
		q := make([]string, len(t.Args))
		for i, a := range t.Args {
			q[i] = fmt.Sprintf("%q", a)
		}
		args = "[" + strings.Join(q, ",") + "]"
	}
	return fmt.Sprintf(`{
  "name": %q,
  "enabled": %t,
  "disabled_reason": null,
  "transport": {"type": "stdio", "command": %q, "args": %s, "env": {"SECRET": "x"}, "env_vars": [], "cwd": null},
  "startup_timeout_sec": null,
  "tool_timeout_sec": 60.0,
  "auth_status": "unsupported"
}`, s.Name, s.Enabled, t.Command, args)
}

// newFake returns a client whose CLI exists (this test binary) and whose
// runner is f: nothing real is ever run.
func newFake(t *testing.T, f *fakeCodex) *Client {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{CLI: self, Run: f.run, Dir: t.TempDir()})
}

func TestCommands(t *testing.T) {
	f := &fakeCodex{}
	c := newFake(t, f)
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), "bin", "tally")

	if err := c.AddMCP(ctx, "tally", bin, []string{"mcp", "--data-dir", "/d"}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mcp", "add", "tally", "--", bin, "mcp", "--data-dir", "/d"}; !slices.Equal(f.calls[0], want) {
		t.Errorf("add argv %q, want %q", f.calls[0], want)
	}
	list, err := c.ListMCP(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list %+v %v", list, err)
	}
	if s := list[0]; s.Name != "tally" || !s.Enabled || s.Transport.Type != "stdio" || s.Transport.Command != bin ||
		!slices.Equal(s.Transport.Args, []string{"mcp", "--data-dir", "/d"}) || s.CommandLine() != bin+" mcp --data-dir /d" {
		t.Errorf("list[0] = %+v", s)
	}
	if s, ok, err := c.GetMCP(ctx, "tally"); err != nil || !ok || s.Transport.Command != bin {
		t.Errorf("get = %+v %v %v", s, ok, err)
	}
	if err := c.RemoveMCP(ctx, "tally"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls[len(f.calls)-1], []string{"mcp", "remove", "tally"}) {
		t.Errorf("remove argv %q", f.calls[len(f.calls)-1])
	}
	if _, ok, err := c.GetMCP(ctx, "tally"); err != nil || ok {
		t.Errorf("get after remove: ok=%v %v", ok, err)
	}
	if err := c.RemoveMCP(ctx, "tally"); err != nil {
		t.Errorf("removing an absent server: %v", err)
	}
	if list, err := c.ListMCP(ctx); err != nil || len(list) != 0 {
		t.Errorf("empty list %+v %v", list, err)
	}
	for _, d := range f.dirs {
		if d != c.cfg.Dir {
			t.Errorf("codex ran in %q, want the configured dir", d)
		}
	}

	// Refused before anything runs.
	n := len(f.calls)
	if err := c.AddMCP(ctx, "tally", "tally", nil); err == nil {
		t.Error("a relative command was accepted")
	}
	for _, bad := range []string{"", "a b", "x;y", "é"} {
		if err := c.RemoveMCP(ctx, bad); err == nil {
			t.Errorf("name %q was accepted", bad)
		}
	}
	if len(f.calls) != n {
		t.Error("an invalid call reached codex")
	}
}

func TestHomeSetsCODEXHOME(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	run := func(_ context.Context, env []string, _, _ string, _ ...string) ([]byte, error) {
		got = env
		return []byte("[]"), nil
	}
	codexHome := func(env []string) []string {
		var v []string
		for _, kv := range env {
			if k, val, _ := strings.Cut(kv, "="); k == "CODEX_HOME" {
				v = append(v, val)
			}
		}
		return v
	}
	base := []string{"PATH=/bin", "CODEX_HOME=/from/shell"}

	home := "/custom/codex"
	c := New(Config{CLI: self, Run: run, Env: base, Dir: t.TempDir(),
		Home: func(context.Context) string { return home }})
	if _, err := c.ListMCP(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := codexHome(got); !slices.Equal(v, []string{"/custom/codex"}) {
		t.Fatalf("CODEX_HOME = %q, want exactly [/custom/codex]", v)
	}
	if v := codexHome(base); !slices.Equal(v, []string{"/from/shell"}) {
		t.Fatalf("Config.Env was modified: %q", v)
	}

	// An empty Home leaves the environment as it is.
	home = ""
	if _, err := c.ListMCP(context.Background()); err != nil {
		t.Fatal(err)
	}
	if v := codexHome(got); !slices.Equal(v, []string{"/from/shell"}) {
		t.Fatalf("CODEX_HOME = %q, want the inherited [/from/shell]", v)
	}
}

func TestGetFallsBackToList(t *testing.T) {
	f := &fakeCodex{servers: map[string]Server{"tally": {Name: "tally", Enabled: true, Transport: Transport{Type: "streamable_http", URL: "http://x"}}},
		getErr: errors.New("exit status 2: unexpected argument '--json'")}
	c := newFake(t, f)
	s, ok, err := c.GetMCP(context.Background(), "tally")
	if err != nil || !ok || s.Transport.URL != "http://x" || s.CommandLine() != "http://x" {
		t.Fatalf("get = %+v %v %v", s, ok, err)
	}
	if got := f.calls[len(f.calls)-1]; !slices.Equal(got, []string{"mcp", "list", "--json"}) {
		t.Errorf("fallback ran %q", got)
	}
}

func TestNoCLI(t *testing.T) {
	c := New(Config{CLI: filepath.Join(t.TempDir(), "codex"), Run: func(context.Context, []string, string, string, ...string) ([]byte, error) {
		t.Fatal("ran a missing codex")
		return nil, nil
	}})
	if c.Available() {
		t.Error("a missing CLI is available")
	}
	if _, err := c.ListMCP(context.Background()); !errors.Is(err, ErrCLINotFound) {
		t.Errorf("list: %v", err)
	}
	r, err := c.Registration(context.Background(), t.TempDir(), "")
	if err != nil || r.State != StateNoCLI || r.Summary() != "codex not found" {
		t.Errorf("registration %+v %v", r, err)
	}
}

func TestRegistration(t *testing.T) {
	ctx := context.Background()
	data, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	bin := filepath.Join(data, "bin", "tally"+suffix)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"mcp", "--data-dir", data}
	f := &fakeCodex{}
	c := newFake(t, f)

	r, err := c.Registration(ctx, data, "/elsewhere/tally")
	if err != nil || r.State != StateAbsent || r.Command != bin || !slices.Equal(r.Args, args) || r.Summary() != "mcp not registered" {
		t.Fatalf("absent: %+v %v", r, err)
	}
	if err := c.Register(ctx, r); err != nil {
		t.Fatal(err)
	}
	r, err = c.Registration(ctx, data, "")
	if err != nil || r.State != StateRegistered || !r.Ours || r.Summary() != "mcp registered" {
		t.Fatalf("registered: %+v %v", r, err)
	}

	// Disabled in Codex: still ours and registered.
	s := f.servers["tally"]
	s.Enabled = false
	f.servers["tally"] = s
	if r, _ := c.Registration(ctx, data, ""); r.State != StateRegistered || r.Summary() != "mcp registered (disabled in Codex)" {
		t.Errorf("disabled: %+v", r)
	}

	// The same data dir from another tally binary: ours, but not the command.
	f.servers["tally"] = Server{Name: "tally", Enabled: true, Transport: Transport{Type: "stdio", Command: "/opt/homebrew/bin/tally" + suffix, Args: args}}
	r, _ = c.Registration(ctx, data, "")
	if r.State != StateOther || !r.Ours || !strings.Contains(r.Summary(), "an older tally command (/opt/homebrew/bin/tally") {
		t.Errorf("older: %+v %q", r, r.Summary())
	}

	// Another data dir, or not tally at all: not ours.
	for _, srv := range []Server{
		{Name: "tally", Enabled: true, Transport: Transport{Type: "stdio", Command: bin, Args: []string{"mcp", "--data-dir", filepath.Join(data, "other")}}},
		{Name: "tally", Enabled: true, Transport: Transport{Type: "stdio", Command: "/usr/local/bin/my-tally-server", Args: []string{"mcp", "--data-dir", data}}},
		{Name: "tally", Enabled: true, Transport: Transport{Type: "stdio", Command: bin, Args: []string{"mcp"}}},
		{Name: "tally", Enabled: true, Transport: Transport{Type: "streamable_http", URL: "http://127.0.0.1:1/mcp"}},
	} {
		f.servers["tally"] = srv
		r, err := c.Registration(ctx, data, "")
		if err != nil || r.State != StateOther || r.Ours || !strings.Contains(r.Summary(), "another server named tally") {
			t.Errorf("%+v: %+v %v", srv, r, err)
		}
	}

	if err := c.Unregister(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.servers["tally"]; ok {
		t.Error("unregister left the entry")
	}
	if err := c.Register(ctx, Registration{Args: args}); err == nil {
		t.Error("registered an empty command")
	}
}

func TestLookCLI(t *testing.T) {
	defer func(v bool) { CLIFallback = v }(CLIFallback)
	none := func(string) (string, error) { return "", errors.New("not found") }
	on := func(name, path string) func(string) (string, error) {
		return func(n string) (string, error) {
			if n == name {
				return path, nil
			}
			return "", errors.New("not found")
		}
	}
	env := func(k string) string {
		return map[string]string{"LOCALAPPDATA": `C:\Users\me\AppData\Local`}[k]
	}
	usableAll := func(string) bool { return true }
	usableNone := func(string) bool { return false }

	CLIFallback = true
	if got := lookCLIWith("darwin", on("codex", "/usr/bin/codex"), "/Users/me", env, usableNone); got != "/usr/bin/codex" {
		t.Errorf("PATH: %q", got)
	}
	if got := lookCLIWith("darwin", none, "/Users/me", env, usableAll); got != filepath.Join("/Users/me", ".local", "bin", "codex") {
		t.Errorf("fallback: %q", got)
	}
	if got := lookCLIWith("windows", on("codex", `C:\npm\codex.cmd`), `C:\Users\me`, env, usableNone); got != `C:\npm\codex.cmd` {
		t.Errorf("shim only: %q", got)
	}
	if got := lookCLIWith("windows", on("codex", `C:\npm\codex.cmd`), `C:\Users\me`, env, usableAll); !strings.HasSuffix(got, "codex.exe") {
		t.Errorf("an installed codex.exe should beat the shim: %q", got)
	}
	CLIFallback = false
	if got := lookCLIWith("darwin", none, "/Users/me", env, usableAll); got != "" {
		t.Errorf("fallback off: %q", got)
	}
	ds := wellKnownCLIPaths("darwin", "/h", func(k string) string { return map[string]string{"CODEX_INSTALL_DIR": "/custom"}[k] })
	if ds[0] != filepath.Join("/custom", "codex") {
		t.Errorf("CODEX_INSTALL_DIR first: %q", ds)
	}
}

func TestExecRunnerKillsGrandchildren(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("process groups are Unix-only")
	}
	// A wrapper that backgrounds a long-lived child holding stdout, like
	// npm's node wrapper around the native codex binary.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := execRunner(ctx, os.Environ(), t.TempDir(), "/bin/sh", "-c", "sleep 30 & sleep 30")
	if err == nil {
		t.Fatal("a killed codex reported success")
	}
	if d := time.Since(start); d > waitDelay {
		t.Fatalf("execRunner returned %s after the deadline; want well within %s", d, waitDelay)
	}
}

func TestCheckShimArgs(t *testing.T) {
	ok := []string{"mcp", "add", "tally", "--", `C:\Users\Jo Doe\AppData\Local\tally\bin\tally.exe`, "mcp", "--data-dir", `C:\Users\Jo Doe\AppData\Local\tally`}
	if err := checkShimArgs(`C:\npm\codex.cmd`, ok); err != nil {
		t.Errorf("plain args refused: %v", err)
	}
	if err := checkShimArgs(`C:\npm\codex.cmd`, []string{"--data-dir", `C:\Users\Jo (Work)\AppData\Local\tally`}); err != nil {
		t.Errorf("parentheses refused: %v", err)
	}
	for _, bad := range []string{`C:\a&b\tally`, `C:\100%\tally`, `C:\x^y`, `C:\a|b`, `C:\a>b`, `C:\a<b`, `C:\a"b`, `C:\wow!\tally`, "a\nb"} {
		if err := checkShimArgs(`C:\npm\CODEX.CMD`, []string{"mcp", "--data-dir", bad}); err == nil {
			t.Errorf("%q passed through a .cmd shim", bad)
		}
		if err := checkShimArgs(`C:\npm\codex.bat`, []string{bad}); err == nil {
			t.Errorf("%q passed through a .bat shim", bad)
		}
		if err := checkShimArgs(`C:\Codex\bin\codex.exe`, []string{bad}); err != nil {
			t.Errorf("%q refused for codex.exe: %v", bad, err)
		}
	}
}

func TestLockSerialisesChanges(t *testing.T) {
	f := &fakeCodex{}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	lockFile := LockPath(filepath.Join(t.TempDir(), "data")) // the data dir does not exist yet
	c := New(Config{CLI: self, Run: f.run, Dir: t.TempDir(), LockFile: lockFile})
	ctx := context.Background()
	bin := filepath.Join(t.TempDir(), "tally")
	if err := c.AddMCP(ctx, "tally", bin, nil); err != nil {
		t.Fatal(err)
	}

	// Another process (here: another handle on the file) holds the lock:
	// add and remove wait, and run nothing while they cannot get it.
	held := flock.New(lockFile)
	if ok, err := held.TryLock(); err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	n := len(f.calls)
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if err := c.RemoveMCP(short, "tally"); err == nil {
		t.Error("remove ran under a held lock")
	}
	if err := c.AddMCP(short, "tally", bin, nil); err == nil {
		t.Error("add ran under a held lock")
	}
	if len(f.calls) != n {
		t.Fatalf("codex ran under a held lock: %q", f.calls[n:])
	}
	if err := held.Unlock(); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveMCP(ctx, "tally"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.calls[len(f.calls)-1], []string{"mcp", "remove", "tally"}) {
		t.Errorf("calls %q", f.calls)
	}
}

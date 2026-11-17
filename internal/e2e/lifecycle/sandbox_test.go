package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// EnvEnable turns the lifecycle test on (`task lifecycle` sets it).
const EnvEnable = "TALLY_LIFECYCLE"

const (
	fakeClaudeStateEnv = "TALLY_FAKE_CLAUDE_STATE"
	fakeClaudeBinEnv   = "TALLY_FAKE_CLAUDE_BIN"
)

// The fake claude CLI is this test binary copied to <fakebin>/claude(.exe):
// started under that name it runs the emulator instead of the tests, the
// same on every OS (no shell scripts). State and a call log live in the
// directory named by TALLY_FAKE_CLAUDE_STATE.
func init() {
	base := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if base == "claude" && os.Getenv(fakeClaudeStateEnv) != "" {
		os.Exit(fakeClaude(os.Args[1:], os.Stdout, os.Stderr))
	}
	if base == "codex" && os.Getenv(fakeCodexStateEnv) != "" {
		os.Exit(fakeCodex(os.Args[1:], os.Stdout, os.Stderr))
	}
}

type fakeClaudeState struct {
	Marketplace string `json:"marketplace"`
	Installed   bool   `json:"installed"`
	Enabled     bool   `json:"enabled"`
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// fakeClaude emulates the subcommands claudeplugin.CLIManager calls. Every
// call is logged with whether the tally binary existed at that moment.
func fakeClaude(args []string, stdout, stderr io.Writer) int {
	dir := os.Getenv(fakeClaudeStateEnv)
	line := fmt.Sprintf("%s bin=%t", strings.Join(args, " "), exists(os.Getenv(fakeClaudeBinEnv)))
	if len(args) > 3 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "add" {
		line += fmt.Sprintf(" rendered=%t", exists(filepath.Join(args[3], filepath.FromSlash(claudeplugin.PluginManifestFile))))
	}
	if f, err := os.OpenFile(filepath.Join(dir, "argv.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = fmt.Fprintln(f, line)
		_ = f.Close()
	}
	var st fakeClaudeState
	statePath := filepath.Join(dir, "state.json")
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	save := func() {
		b, _ := json.Marshal(st)
		_ = os.WriteFile(statePath, b, 0o600)
	}
	out := func(v any) int { _ = json.NewEncoder(stdout).Encode(v); return 0 }
	switch {
	case len(args) == 1 && args[0] == "--version":
		_, _ = fmt.Fprintln(stdout, "2.1.0 (Claude Code)")
	case len(args) >= 3 && args[0] == "plugin" && args[1] == "list":
		list := []map[string]any{}
		if st.Installed {
			list = append(list, map[string]any{"id": claudeplugin.PluginID, "version": "0.0.0-test", "scope": claudeplugin.Scope, "enabled": st.Enabled})
		}
		return out(list)
	case len(args) >= 4 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "list":
		list := []map[string]any{}
		if st.Marketplace != "" {
			list = append(list, map[string]any{"name": claudeplugin.MarketplaceName, "path": st.Marketplace, "installLocation": st.Marketplace})
		}
		return out(list)
	case len(args) >= 4 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "add":
		st.Marketplace = args[3]
		save()
	case len(args) >= 3 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "remove":
		st.Marketplace = ""
		save()
	case len(args) >= 2 && args[0] == "plugin" && args[1] == "install":
		st.Installed, st.Enabled = true, true
		save()
		return out(map[string]any{"ok": true})
	case len(args) >= 2 && args[0] == "plugin" && args[1] == "uninstall":
		st.Installed, st.Enabled = false, false
		save()
		return out(map[string]any{"ok": true})
	case len(args) >= 2 && args[0] == "plugin" && (args[1] == "enable" || args[1] == "update"):
		st.Enabled = true
		save()
	default:
		_, _ = fmt.Fprintf(stderr, "fake claude: unsupported args %q\n", args)
		return 2
	}
	return 0
}

// sandbox is the isolated world every child process runs in.
type sandbox struct {
	t    *testing.T
	root string
	// Home is HOME (USERPROFILE on Windows).
	home string
	// data is <XDG_DATA_HOME>/tally, the default data directory under the sandbox.
	data string
	// fakebin holds the fake claude; claudeState is its state directory.
	fakebin, claudeState string
	claudeCfg            string
	// codexState is the fake codex's state directory; codexHome is
	// CODEX_HOME (never written: the fake keeps its table in codexState).
	codexState, codexHome string
	dryrun                string
	download              string
	env                   []string
	paths                 runtime.Paths
}

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// newSandbox creates the sandbox and refuses to continue unless every
// directory a child could write to is inside it and HOME is not the
// developer's real home.
func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	if os.Getenv(EnvEnable) != "1" {
		t.Skip("set " + EnvEnable + "=1 (task lifecycle) to run the install/update/uninstall lifecycle")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &sandbox{t: t, root: root}
	j := func(p ...string) string { return filepath.Join(append([]string{root}, p...)...) }
	s.home = j("home")
	s.fakebin = j("fakebin")
	s.claudeState = j("claude-state")
	s.codexState = j("codex-state")
	s.codexHome = j("codex-home")
	s.claudeCfg = j("claude-config")
	s.dryrun = j("dryrun")
	s.download = j("download")
	for _, d := range []string{s.home, s.fakebin, s.claudeState, s.claudeCfg, s.codexState, s.codexHome, s.dryrun, s.download, j("tmp"), j("xdg", "config"), j("xdg", "data"), j("xdg", "cache"), j("xdg", "state"), j("Local"), j("Roaming")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.data = j("xdg", "data", "tally")
	s.paths = runtime.NewPaths(s.data, exeSuffix())

	// The fake claude: this test binary under another name.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(s.fakebin, name+exeSuffix()), src, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sep := string(os.PathListSeparator)
	pathDirs := []string{s.fakebin, filepath.Join(s.home, ".local", "bin")}
	var env []string
	if goruntime.GOOS == "windows" {
		sys := os.Getenv("SystemRoot")
		pathDirs = append(pathDirs, filepath.Join(sys, "System32"), sys)
		for _, k := range []string{"SystemRoot", "windir", "ComSpec", "PATHEXT", "OS", "PROCESSOR_ARCHITECTURE", "NUMBER_OF_PROCESSORS"} {
			if v, ok := os.LookupEnv(k); ok {
				env = append(env, k+"="+v)
			}
		}
		env = append(env, "USERPROFILE="+s.home, "LOCALAPPDATA="+j("Local"), "APPDATA="+j("Roaming"), "TEMP="+j("tmp"), "TMP="+j("tmp"))
	} else {
		pathDirs = append(pathDirs, "/usr/bin", "/bin")
		env = append(env, "TMPDIR="+j("tmp"), "LOCALAPPDATA="+j("Local"), "APPDATA="+j("Roaming"))
	}
	env = append(env,
		"HOME="+s.home,
		"PATH="+strings.Join(pathDirs, sep),
		"XDG_CONFIG_HOME="+j("xdg", "config"),
		// XDG_DATA_HOME also pins the data directory on Windows, where the
		// known-folder API (not %LOCALAPPDATA%) would name the real one.
		"XDG_DATA_HOME="+j("xdg", "data"),
		"XDG_CACHE_HOME="+j("xdg", "cache"),
		"XDG_STATE_HOME="+j("xdg", "state"),
		"CLAUDE_CONFIG_DIR="+s.claudeCfg,
		fakeClaudeStateEnv+"="+s.claudeState,
		fakeClaudeBinEnv+"="+s.paths.Bin,
		fakeCodexStateEnv+"="+s.codexState,
		"CODEX_HOME="+s.codexHome,
		"TALLY_INSTALL_DRYRUN="+s.dryrun,
		// Never bind (or collide with a real daemon on) the well-known port.
		"TALLY_PORT=0",
		// A second of health instead of 30, and a bounded takeover wait
		// (tally_e2e builds only).
		"TALLY_E2E_HEALTHY_AFTER=1s",
		"TALLY_E2E_TAKEOVER_TIMEOUT=45s",
	)
	s.env = env
	s.assertIsolated(s.env)
	return s
}

// assertIsolated fails the test unless env points every home-like variable
// into the sandbox. It runs before every child process.
func (s *sandbox) assertIsolated(env []string) {
	s.t.Helper()
	get := func(k string) string {
		for i := len(env) - 1; i >= 0; i-- {
			if kk, v, ok := strings.Cut(env[i], "="); ok && strings.EqualFold(kk, k) {
				return v
			}
		}
		return ""
	}
	inside := func(p string) bool {
		rel, err := filepath.Rel(s.root, p)
		return p != "" && err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	realHome, _ := os.UserHomeDir()
	home := get("HOME")
	if goruntime.GOOS == "windows" {
		home = get("USERPROFILE")
	}
	if home == "" || (realHome != "" && sameDir(home, realHome)) || !inside(home) {
		s.t.Fatalf("refusing to run: HOME %q is not an isolated sandbox directory (real home %q)", home, realHome)
	}
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "LOCALAPPDATA", "APPDATA", "TALLY_INSTALL_DRYRUN"} {
		if !inside(get(k)) {
			s.t.Fatalf("refusing to run: %s=%q is outside the sandbox %s", k, get(k), s.root)
		}
	}
	for _, d := range filepath.SplitList(get("PATH")) {
		if inside(d) || strings.HasPrefix(d, "/usr/bin") || d == "/bin" || (goruntime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(d), strings.ToLower(os.Getenv("SystemRoot")))) {
			continue
		}
		s.t.Fatalf("refusing to run: PATH entry %q is outside the sandbox", d)
	}
	if v := get(runtime.EnvDataDir); v != "" && !inside(v) {
		s.t.Fatalf("refusing to run: %s=%q is outside the sandbox", runtime.EnvDataDir, v)
	}
}

func sameDir(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// result is one finished command.
type result struct {
	out    string
	code   int
	err    error
	waited time.Duration
}

// run executes exe with args in the sandbox and returns its combined
// output. It fails the test on a non-zero exit unless allowFail.
func (s *sandbox) run(allowFail bool, exe string, args ...string) result {
	s.t.Helper()
	s.assertIsolated(s.env)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = s.env
	cmd.Dir = s.home
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	t0 := time.Now()
	err := cmd.Run()
	r := result{out: buf.String(), err: err, waited: time.Since(t0)}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	}
	s.t.Logf("$ %s %s  (exit %d, %s)\n%s", filepath.Base(exe), strings.Join(args, " "), r.code, r.waited.Round(time.Millisecond), strings.TrimSpace(r.out))
	if err != nil && !allowFail {
		s.t.Fatalf("%s %s failed: %v", filepath.Base(exe), strings.Join(args, " "), err)
	}
	return r
}

// claudeCalls returns the fake claude's call log.
func (s *sandbox) claudeCalls() []string {
	b, _ := os.ReadFile(filepath.Join(s.claudeState, "argv.log"))
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

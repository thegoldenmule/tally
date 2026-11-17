package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
	"github.com/thegoldenmule/tally/internal/runtime/pathenv"
	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

// world is a fake machine: every side effect is logged in order.
type world struct {
	log     []string
	running bool
	opened  bool
}

func (w *world) add(s string) { w.log = append(w.log, s) }

func (w *world) index(s string) int { return slices.Index(w.log, s) }

type loggedAutostart struct {
	autostart.Manager
	w *world
}

func (m loggedAutostart) Install(s autostart.Spec) ([]string, error) {
	m.w.add("autostart.install")
	return m.Manager.Install(s)
}
func (m loggedAutostart) Uninstall() error {
	m.w.add("autostart.uninstall")
	return m.Manager.Uninstall()
}
func (m loggedAutostart) Start() error {
	m.w.add("autostart.start")
	m.w.running = true
	return nil
}

// supervisedFake is an in-memory supervised manager (launchd/systemd stand-in).
type supervisedFake struct {
	installed *autostart.Spec
}

func (f *supervisedFake) Kind() autostart.Kind { return autostart.KindLaunchd }
func (f *supervisedFake) Location() string     { return "fake.plist" }
func (f *supervisedFake) Supervised() bool     { return true }
func (f *supervisedFake) Install(s autostart.Spec) ([]string, error) {
	f.installed = &s
	return []string{"a note"}, nil
}
func (f *supervisedFake) Uninstall() error         { f.installed = nil; return nil }
func (f *supervisedFake) Installed() (bool, error) { return f.installed != nil, nil }
func (f *supervisedFake) Start() error             { return nil }

type loggedPath struct {
	pathenv.Editor
	w *world
}

func (e loggedPath) Add(b, x string) (pathenv.Result, error) {
	e.w.add("path.add")
	return e.Editor.Add(b, x)
}
func (e loggedPath) Remove(b, x string) error { e.w.add("path.remove"); return e.Editor.Remove(b, x) }

type loggedPlugin struct {
	*plugintest.Fake
	w         *world
	uninstErr error
}

func (p loggedPlugin) Render(ctx context.Context) (claudeplugin.RenderResult, error) {
	p.w.add("plugin.render")
	return p.Fake.Render(ctx)
}
func (p loggedPlugin) Install(ctx context.Context) error {
	p.w.add("plugin.install")
	return p.Fake.Install(ctx)
}
func (p loggedPlugin) Uninstall(ctx context.Context) error {
	p.w.add("plugin.uninstall")
	if p.uninstErr != nil {
		return p.uninstErr
	}
	return p.Fake.Uninstall(ctx)
}

type setup struct {
	in     *Installer
	w      *world
	plugin *plugintest.Fake
	reg    *winreg.Memory
	home   string
	out    *bytes.Buffer
}

func newSetup(t *testing.T, mech string) *setup {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	_ = os.MkdirAll(home, 0o700)
	p := runtime.NewPaths(filepath.Join(root, "data dir", "tally"), exeSuffix())
	src := filepath.Join(root, "Downloads", "tally"+exeSuffix())
	_ = os.MkdirAll(filepath.Dir(src), 0o700)
	if err := os.WriteFile(src, []byte("#!/bin/sh\necho downloaded tally\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	w := &world{}
	reg := winreg.NewMemory()
	env := autostart.Env{GOOS: mech, Home: home, ConfigHome: filepath.Join(home, ".config"),
		SystemdUser: func() bool { return false }, Registry: reg.Open}
	var m autostart.Manager
	switch mech {
	case "supervised":
		m = &supervisedFake{}
	default:
		var err error
		if m, err = autostart.For(env); err != nil {
			t.Fatal(err)
		}
	}
	var ed pathenv.Editor
	if goruntime.GOOS == "windows" {
		ed = pathenv.Registry{Open: reg.Open}
	} else {
		ed = pathenv.Symlink{Home: home, PATH: "/usr/bin" + string(os.PathListSeparator) + filepath.Join(home, ".local", "bin")}
	}
	plugin := plugintest.NewFake()
	plugin.Path = p.ClaudeMarketplace
	out := &bytes.Buffer{}
	s := &setup{w: w, plugin: plugin, reg: reg, home: home, out: out}
	logged := loggedAutostart{Manager: m, w: w}
	s.in = &Installer{
		Paths: p, Source: src,
		Autostart: logged, AutostartAll: []autostart.Manager{logged},
		PathEditor: loggedPath{Editor: ed, w: w},
		Plugin:     loggedPlugin{Fake: plugin, w: w},
		Out:        out,
		Running:    func() bool { return w.running },
		StopDaemon: func(context.Context) error { w.add("daemon.stop"); w.running = false; return nil },
		SpawnDaemon: func(context.Context) error {
			w.add("daemon.spawn")
			w.running = true
			return nil
		},
		WaitReady: func(context.Context) (string, error) {
			if !w.running {
				return "", errors.New("not running")
			}
			return "http://127.0.0.1:47615", nil
		},
		Open:    func(context.Context) error { w.opened = true; w.add("open"); return nil },
		Claude:  ClaudeAsk,
		Confirm: func(string) (bool, error) { w.add("confirm"); return true, nil },
	}
	return s
}

func exeSuffix() string {
	if goruntime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

func before(t *testing.T, w *world, a, b string) {
	t.Helper()
	ia, ib := w.index(a), w.index(b)
	if ia < 0 || ib < 0 || ia > ib {
		t.Fatalf("%s must come before %s: %v", a, b, w.log)
	}
}

// TestInstallUninstallRoundTrip is the PLAN.md §15.3 row D round trip, run on
// every CI OS and locally on macOS. Mechanisms: an in-memory supervised
// manager (launchd/systemd stand-in), the real Run-key manager on an
// in-memory registry and the real XDG manager in a temp config home.
func TestInstallUninstallRoundTrip(t *testing.T) {
	for _, mech := range []string{"supervised", "windows", "linux"} {
		t.Run(mech, func(t *testing.T) {
			s := newSetup(t, mech)
			ctx := context.Background()
			p := s.in.Paths
			if err := s.in.Install(ctx); err != nil {
				t.Fatalf("install: %v\n%s", err, s.out)
			}
			// 1. binary copied, executable
			b, err := os.ReadFile(p.Bin)
			if err != nil || !strings.Contains(string(b), "downloaded tally") {
				t.Fatalf("binary: %v", err)
			}
			if goruntime.GOOS != "windows" {
				if fi, _ := os.Stat(p.Bin); fi.Mode().Perm()&0o111 == 0 {
					t.Fatalf("binary not executable: %v", fi.Mode())
				}
			}
			if _, err := runtime.ReadToken(p); err != nil {
				t.Fatal("no auth.token:", err)
			}
			// 2. PATH
			if goruntime.GOOS == "windows" {
				k, _ := s.reg.Open(winreg.EnvironmentPath)
				if v, _, _ := k.GetString("Path"); !strings.Contains(v, filepath.Dir(p.Bin)) {
					t.Fatalf("user Path %q", v)
				}
			} else if dest, _ := os.Readlink(filepath.Join(s.home, ".local", "bin", "tally")); dest != p.Bin {
				t.Fatalf("symlink -> %q", dest)
			}
			// 3. autostart + start; 4-5 plugin; 6 open
			if ok, _ := s.in.Autostart.Installed(); !ok {
				t.Fatal("autostart not registered")
			}
			if mech == "supervised" {
				before(t, s.w, "autostart.install", "autostart.start")
			} else {
				before(t, s.w, "autostart.install", "daemon.spawn")
			}
			before(t, s.w, "plugin.render", "plugin.install")
			before(t, s.w, "confirm", "plugin.install")
			if st, _ := s.plugin.Status(ctx); !st.Plugin.Installed {
				t.Fatal("plugin not installed")
			}
			if !s.w.opened || !strings.Contains(s.out.String(), "http://127.0.0.1:47615") {
				t.Fatalf("UI not opened/printed:\n%s", s.out)
			}

			// Reinstall: the running daemon is stopped before the binary is replaced.
			s.w.log = nil
			if err := s.in.Install(ctx); err != nil {
				t.Fatal(err)
			}
			before(t, s.w, "daemon.stop", "autostart.install")

			// Uninstall keeps data; plugin first.
			s.w.log = nil
			if err := s.in.Uninstall(ctx, false); err != nil {
				t.Fatalf("uninstall: %v\n%s", err, s.out)
			}
			if s.w.log[0] != "plugin.uninstall" {
				t.Fatalf("plugin must be uninstalled first: %v", s.w.log)
			}
			before(t, s.w, "plugin.uninstall", "autostart.uninstall")
			before(t, s.w, "autostart.uninstall", "path.remove")
			if st, _ := s.plugin.Status(ctx); st.Plugin.Installed {
				t.Fatal("plugin still installed")
			}
			if ok, _ := s.in.Autostart.Installed(); ok {
				t.Fatal("autostart still registered")
			}
			if s.w.running {
				t.Fatal("daemon still running")
			}
			if _, err := os.Stat(p.Bin); !os.IsNotExist(err) {
				t.Fatal("binary left behind")
			}
			if _, err := os.Stat(p.AuthToken); err != nil {
				t.Fatal("data removed without --purge-data")
			}
			if goruntime.GOOS == "windows" {
				k, _ := s.reg.Open(winreg.EnvironmentPath)
				if v, _, _ := k.GetString("Path"); strings.Contains(v, filepath.Dir(p.Bin)) {
					t.Fatalf("user Path still has bin: %q", v)
				}
			} else if _, err := os.Lstat(filepath.Join(s.home, ".local", "bin", "tally")); !os.IsNotExist(err) {
				t.Fatal("symlink left behind")
			}
			if len(s.reg.Values(winreg.RunKeyPath)) != 0 {
				t.Fatal("Run key value left behind")
			}

			// Install again, then purge everything.
			if err := s.in.Install(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.in.Uninstall(ctx, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(p.DataDir); !os.IsNotExist(err) {
				t.Fatal("data dir not purged")
			}
		})
	}
}

// TestRoundTripWithRealCLIManager composes the real claudeplugin.CLIManager
// (not plugintest.Fake) with the installer. The claude CLI is a fake
// executable on PATH that logs its argv; CLAUDE_CONFIG_DIR is a temp dir.
func TestRoundTripWithRealCLIManager(t *testing.T) {
	s := newSetup(t, "supervised")
	p := s.in.Paths
	cfgDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)
	_, calls := installFakeClaude(t, p.Bin)
	m, err := claudeplugin.New(claudeplugin.Config{
		DataDir: p.DataDir, Version: "0.0.0-test", Exe: s.in.Source,
		ClaudeConfigDir: cfgDir, ManagedSettingsDir: filepath.Join(cfgDir, "no-managed"),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.in.Plugin = m
	ctx := context.Background()
	if err := s.in.Install(ctx); err != nil {
		t.Fatalf("install: %v\n%s", err, s.out)
	}
	log := strings.Join(calls(), "\n")
	// The marketplace is registered only after the binary was copied and the
	// plugin rendered; the plugin install follows.
	if !strings.Contains(log, "plugin marketplace add "+m.MarketplaceDir()) || !strings.Contains(log, "bin=true rendered=true") {
		t.Fatalf("marketplace add before copy/render:\n%s", log)
	}
	if !strings.Contains(log, "plugin install "+claudeplugin.PluginID) {
		t.Fatalf("plugin not installed:\n%s", log)
	}
	// hooks.json points at <data>/bin/tally(.exe), not the downloaded copy.
	hooks, err := os.ReadFile(filepath.Join(m.PluginFolder(), "hooks", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string } `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(hooks, &doc); err != nil || len(doc.Hooks) == 0 {
		t.Fatalf("hooks.json: %v\n%s", err, hooks)
	}
	want := filepath.Join(p.DataDir, "bin", "tally"+exeSuffix())
	if p.Bin != want {
		t.Fatalf("paths.Bin %q, want %q", p.Bin, want)
	}
	for ev, groups := range doc.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				if h.Command != want {
					t.Errorf("%s hook command %q, want %q", ev, h.Command, want)
				}
			}
		}
	}
	if st, err := m.Status(ctx); err != nil || !st.Plugin.Installed || !st.MarketplaceRegistered {
		t.Fatalf("status %+v, %v", st, err)
	}

	before := len(calls())
	if err := s.in.Uninstall(ctx, false); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, s.out)
	}
	var uninst []string
	for _, c := range calls()[before:] {
		if strings.HasPrefix(c, "plugin uninstall") || strings.HasPrefix(c, "plugin marketplace remove") {
			uninst = append(uninst, c)
		}
	}
	// The plugin goes first, while the binary its hooks run still exists.
	if len(uninst) != 2 || !strings.HasPrefix(uninst[0], "plugin uninstall "+claudeplugin.PluginID) || !strings.HasSuffix(uninst[0], "bin=true") ||
		!strings.HasPrefix(uninst[1], "plugin marketplace remove") {
		t.Fatalf("uninstall calls: %v", uninst)
	}
	if _, err := os.Stat(p.Bin); !os.IsNotExist(err) {
		t.Fatal("binary left behind")
	}
	if st, _ := m.Status(ctx); st.Plugin.Installed || st.MarketplaceRegistered {
		t.Fatalf("plugin still registered: %+v", st)
	}
}

func TestInstallWithoutClaudeCLI(t *testing.T) {
	s := newSetup(t, "supervised")
	s.plugin.CLIFound = false
	ctx := context.Background()
	if err := s.in.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.out.String(), "claude plugin marketplace add") {
		t.Fatalf("manual commands not printed:\n%s", s.out)
	}
	// Uninstall with a missing CLI prints the commands and still finishes.
	s.in.Plugin = loggedPlugin{Fake: s.plugin, w: s.w, uninstErr: claudeplugin.ErrCLINotFound}
	if err := s.in.Uninstall(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.out.String(), "claude plugin uninstall") {
		t.Fatalf("manual uninstall not printed:\n%s", s.out)
	}
}

func TestInstallNoClaude(t *testing.T) {
	s := newSetup(t, "supervised")
	s.in.Claude = ClaudeNo
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.w.index("plugin.install") >= 0 || s.w.index("confirm") >= 0 || s.w.index("plugin.render") < 0 {
		t.Fatalf("--no-claude: %v", s.w.log)
	}
}

// --no-mcp turns MCP off once the daemon is up and before the plugin is
// rendered or installed; the notice comes after the plugin step and learns
// whether the plugin was installed.
func TestInstallMCP(t *testing.T) {
	s := newSetup(t, "supervised")
	var noticeInstalled []bool
	s.in.MCPOff = func(context.Context) error { s.w.add("mcp.off"); return nil }
	s.in.MCPNotice = func(_ context.Context, installed bool) string {
		s.w.add("mcp.notice")
		noticeInstalled = append(noticeInstalled, installed)
		return "MCP NOTICE"
	}
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	before(t, s.w, "autostart.start", "mcp.off")
	before(t, s.w, "mcp.off", "plugin.render")
	before(t, s.w, "plugin.install", "mcp.notice")
	before(t, s.w, "mcp.notice", "open")
	if !slices.Equal(noticeInstalled, []bool{true}) || !strings.Contains(s.out.String(), "Turned off Claude's MCP access") ||
		!strings.Contains(s.out.String(), "MCP NOTICE\n") {
		t.Fatalf("notice %v, output:\n%s", noticeInstalled, s.out)
	}

	// Without the plugin the notice hears so; a failing --no-mcp stops the
	// install before the plugin is touched.
	s = newSetup(t, "supervised")
	s.in.Claude = ClaudeNo
	s.in.MCPNotice = func(_ context.Context, installed bool) string {
		noticeInstalled = append(noticeInstalled, installed)
		return ""
	}
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if noticeInstalled[len(noticeInstalled)-1] {
		t.Error("notice told the plugin was installed with --no-claude")
	}
	s = newSetup(t, "supervised")
	s.in.MCPOff = func(context.Context) error { return errors.New("daemon refused") }
	if err := s.in.Install(context.Background()); err == nil || !strings.Contains(err.Error(), "daemon refused") {
		t.Fatalf("err %v", err)
	}
	if s.w.index("plugin.render") >= 0 || s.w.index("plugin.install") >= 0 {
		t.Fatalf("plugin touched after a failed --no-mcp: %v", s.w.log)
	}
}

// The plugin render and install run under the plugin lock, taken after
// --no-mcp and after the install question; a lock that does not come skips
// both with a warning, and the install still finishes.
func TestInstallPluginLock(t *testing.T) {
	s := newSetup(t, "supervised")
	s.in.MCPOff = func(context.Context) error { s.w.add("mcp.off"); return nil }
	s.in.LockPlugin = func(context.Context) (func(), error) {
		s.w.add("lock")
		return func() { s.w.add("unlock") }, nil
	}
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	before(t, s.w, "mcp.off", "confirm")
	before(t, s.w, "confirm", "lock")
	before(t, s.w, "lock", "plugin.render")
	before(t, s.w, "plugin.install", "unlock")
	before(t, s.w, "unlock", "open")

	s = newSetup(t, "supervised")
	s.in.LockPlugin = func(context.Context) (func(), error) { return nil, errors.New("another plugin action is running") }
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.w.index("plugin.render") >= 0 || s.w.index("plugin.install") >= 0 || !s.w.opened {
		t.Fatalf("busy lock: %v", s.w.log)
	}
	if !strings.Contains(s.out.String(), "another plugin action is running") || !strings.Contains(s.out.String(), "tally claude repair") {
		t.Errorf("output:\n%s", s.out)
	}
}

func TestUninstallStopsWhenPluginUninstallFails(t *testing.T) {
	s := newSetup(t, "supervised")
	ctx := context.Background()
	if err := s.in.Install(ctx); err != nil {
		t.Fatal(err)
	}
	s.in.Plugin = loggedPlugin{Fake: s.plugin, w: s.w, uninstErr: errors.New("claude exploded")}
	s.w.log = nil
	if err := s.in.Uninstall(ctx, true); err == nil {
		t.Fatal("uninstall went on after the plugin uninstall failed")
	}
	if len(s.w.log) != 1 {
		t.Fatalf("did more than try the plugin: %v", s.w.log)
	}
	if _, err := os.Stat(s.in.Paths.Bin); err != nil {
		t.Fatal("binary removed although hooks may still point at it")
	}
}

// The Codex step runs after the plugin step and its MCP notice, and before
// the UI; on uninstall it runs right after the Claude plugin, while the
// binary still exists. Unset (--no-codex) it is skipped.
func TestInstallCodex(t *testing.T) {
	s := newSetup(t, "supervised")
	binThere := func() bool { _, err := os.Stat(s.in.Paths.Bin); return err == nil }
	s.in.MCPNotice = func(context.Context, bool) string { s.w.add("mcp.notice"); return "" }
	s.in.Codex = func(context.Context) {
		s.w.add("codex")
		if !binThere() {
			t.Error("the Codex step ran before the binary was installed")
		}
	}
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	before(t, s.w, "plugin.install", "mcp.notice")
	before(t, s.w, "mcp.notice", "codex")
	before(t, s.w, "codex", "open")

	s.in.CodexUninstall = func(context.Context) {
		s.w.add("codex.uninstall")
		if !binThere() {
			t.Error("the Codex uninstall ran after the binary was removed")
		}
	}
	if err := s.in.Uninstall(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	before(t, s.w, "plugin.uninstall", "codex.uninstall")
	before(t, s.w, "codex.uninstall", "autostart.uninstall")
}

func TestRunningFromInstall(t *testing.T) {
	s := newSetup(t, "supervised")
	if RunningFromInstall(s.in.Paths, s.in.Source) {
		t.Fatal("downloaded copy counted as installed")
	}
	_ = s.in.Install(context.Background())
	if !RunningFromInstall(s.in.Paths, s.in.Paths.Bin) {
		t.Fatal("installed copy not recognised")
	}
	// Installing from the installed copy does not copy onto itself.
	s.in.Source = s.in.Paths.Bin
	s.out.Reset()
	if err := s.in.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.out.String(), "Running from") {
		t.Fatalf("self-copy:\n%s", s.out)
	}
}

func TestUnavailablePlugin(t *testing.T) {
	var m claudeplugin.Manager = UnavailablePlugin{}
	ctx := context.Background()
	if _, err := m.Render(ctx); !errors.Is(err, ErrPluginUnavailable) {
		t.Fatal(err)
	}
	if err := m.Uninstall(ctx); !errors.Is(err, claudeplugin.ErrCLINotFound) {
		t.Fatal(err)
	}
	if m.Install(ctx) == nil || m.Repair(ctx) == nil || m.SetTranscriptRetention(ctx, 1) == nil {
		t.Fatal("should fail")
	}
	if _, err := m.Status(ctx); err == nil {
		t.Fatal("status")
	}
}

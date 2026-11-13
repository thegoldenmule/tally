package claudeplugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin/integrationproj"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

// StatusService must satisfy app.Service. The interface is restated here
// because importing internal/app from this package's tests is an import
// cycle (app -> api -> api/system -> claudeplugin).
var _ interface {
	Name() string
	Start(context.Context) error
	Stop(context.Context) error
} = (*StatusService)(nil)

// fakeClaude simulates the claude plugin CLI of 2.1.317 (C0 shapes),
// including load-in-place: plugin list reports the folder on disk.
type fakeClaude struct {
	mu        sync.Mutex
	mkts      map[string]string // name -> path
	installed bool
	enabled   bool
	version   string // last install/update version
	calls     []string
	failOn    string
	// updateNoop makes `plugin update` report success without changing
	// the recorded version.
	updateNoop bool
}

func newFakeClaude() *fakeClaude { return &fakeClaude{mkts: map[string]string{}} }

func folderVersion(mkt string) string { return renderedVersion(mkt) }

func (f *fakeClaude) run(_ context.Context, env []string, _ string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := strings.Join(args, " ")
	f.calls = append(f.calls, cmd)
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") }) {
		return nil, errors.New("test safety: claude called without CLAUDE_CONFIG_DIR")
	}
	if f.failOn != "" && strings.HasPrefix(cmd, f.failOn) {
		return nil, errors.New("exit status 1: boom")
	}
	j := func(v any) ([]byte, error) { b, err := json.Marshal(v); return append([]byte("banner\n"), b...), err }
	switch {
	case cmd == "--version":
		return []byte("2.1.317 (Claude Code)\n"), nil
	case cmd == "plugin marketplace list --json":
		out := []marketplaceEntry{}
		for n, p := range f.mkts {
			out = append(out, marketplaceEntry{Name: n, Source: "directory", Path: p, InstallLocation: p})
		}
		return j(out)
	case strings.HasPrefix(cmd, "plugin marketplace add "):
		p := args[3]
		if _, err := os.Stat(filepath.Join(p, ".claude-plugin", "marketplace.json")); err != nil {
			return nil, fmt.Errorf("no marketplace at %s", p)
		}
		f.mkts[MarketplaceName] = p
		return []byte("✔ Successfully added marketplace: tally-local (declared in user settings)\n"), nil
	case cmd == "plugin marketplace remove tally-local --scope user":
		delete(f.mkts, MarketplaceName)
		return []byte("✔ Successfully removed marketplace\n"), nil
	case cmd == "plugin install tally@tally-local --scope user -y --json":
		p, ok := f.mkts[MarketplaceName]
		if !ok {
			return nil, errors.New("marketplace not found")
		}
		f.installed, f.enabled, f.version = true, true, folderVersion(p)
		return j(map[string]string{"command": "install", "outcome": "ok"})
	case cmd == "plugin uninstall tally@tally-local -s user -y --json":
		f.installed, f.enabled = false, false
		return j(map[string]string{"command": "uninstall", "outcome": "ok"})
	case cmd == "plugin update tally@tally-local -s user -y --json":
		if !f.updateNoop {
			f.version = folderVersion(f.mkts[MarketplaceName])
		}
		return j(map[string]string{"command": "update", "outcome": "ok"})
	case cmd == "plugin enable tally@tally-local -s user":
		f.enabled = true
		return []byte("✔ enabled\n"), nil
	case cmd == "plugin list --json":
		if !f.installed {
			return j([]listEntry{})
		}
		e := listEntry{ID: PluginID, Version: f.version, Scope: "user", Enabled: f.enabled, InstallPath: "/cache/" + f.version}
		mkt := f.mkts[MarketplaceName]
		if v := folderVersion(mkt); mkt != "" && v != "" {
			e.ReadFromFolder, e.FolderVersion = filepath.Join(mkt, "plugins", "tally"), v
		} else {
			e.Errors = []string{"Marketplace tally-local failed to load: cache-miss"}
			e.ErrorDetails = []PluginErrorDetail{{Type: "marketplace-load-failed", Marketplace: MarketplaceName}}
		}
		return j([]listEntry{e})
	}
	return nil, fmt.Errorf("fake claude: unexpected %q", cmd)
}

func (f *fakeClaude) took(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// harnessAppender appends through the projtest harness, so the integration
// projector sees every event the manager emits.
type harnessAppender struct{ h *projtest.Harness }

func (a harnessAppender) Append(_ context.Context, ds []events.Draft) ([]events.Envelope, error) {
	return a.h.Append(ds...), nil
}

type env struct {
	m      *CLIManager
	claude *fakeClaude
	h      *projtest.Harness
	cfg    Config
	now    time.Time
}

func newEnv(t *testing.T, version string) *env {
	t.Helper()
	root := t.TempDir()
	cli := filepath.Join(root, "bin", "claude")
	touch(t, cli)
	e := &env{claude: newFakeClaude(), h: projtest.New(t, integrationproj.New()), now: time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC)}
	e.cfg = Config{
		DataDir: filepath.Join(root, "data"), Version: version, HookCommand: filepath.Join(root, "data", "bin", "tally"),
		CLI: cli, Env: []string{"PATH=/usr/bin"}, ClaudeConfigDir: filepath.Join(root, "claude-config"),
		ManagedSettingsDir: filepath.Join(root, "managed"), Run: e.claude.run,
		Appender: harnessAppender{e.h}, DB: e.h.DB, Now: func() time.Time { return e.now },
	}
	e.m = e.mk(t, e.cfg)
	return e
}

func (e *env) mk(t *testing.T, c Config) *CLIManager {
	t.Helper()
	m, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) eventTypes(t *testing.T) []string {
	t.Helper()
	envs, err := e.h.Store.ReadStream(context.Background(), events.ClaudeIntegrationStream, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range envs {
		out = append(out, v.Type)
	}
	return out
}

func status(t *testing.T, m Manager) Status {
	t.Helper()
	s, err := m.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestManagerLifecycle(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")

	s := status(t, e.m)
	if s.Health != HealthBroken || s.RenderedVersion != "" || !s.ClaudeCLI.Found || s.ClaudeCLI.Version != "2.1.317" {
		t.Fatalf("fresh %+v", s)
	}

	if err := e.m.Install(ctx); err != nil {
		t.Fatal(err)
	}
	s = status(t, e.m)
	if s.Health != HealthOK || !s.MarketplaceRegistered || !s.Plugin.Installed || !s.Plugin.Enabled ||
		s.Plugin.FolderVersion != "0.3.0" || !samePath(s.Plugin.ReadFromFolder, e.m.PluginFolder()) || s.RenderedVersion != "0.3.0" {
		t.Fatalf("installed %+v", s)
	}
	if len(s.Advice) != 0 {
		t.Errorf("advice on a healthy install: %v", s.Advice)
	}
	status(t, e.m) // unchanged: no new status event
	want := []string{events.TypeClaudeStatusChanged, events.TypeClaudePluginRendered, events.TypeClaudePluginInstalled, events.TypeClaudeStatusChanged}
	if got := e.eventTypes(t); !slices.Equal(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}

	// Install again is idempotent: no second marketplace add.
	if err := e.m.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.claude.took("plugin marketplace add"); n != 1 {
		t.Errorf("marketplace add ran %d times", n)
	}

	// The folder vanishes: Claude reports cache-miss, health is broken, repair fixes it.
	if err := os.RemoveAll(e.m.MarketplaceDir()); err != nil {
		t.Fatal(err)
	}
	s = status(t, e.m)
	if s.Health != HealthBroken || len(s.Plugin.Errors) == 0 || s.Plugin.ReadFromFolder != "" {
		t.Fatalf("missing folder %+v", s)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if s = status(t, e.m); s.Health != HealthOK {
		t.Fatalf("after repair %+v", s)
	}

	// The daemon updates: a re-render bumps the loaded folder version in
	// place; Repair only refreshes the recorded version.
	e.m = e.mk(t, withVersion(e.cfg, "0.4.0"))
	if r, err := e.m.Render(ctx); err != nil || !r.Changed {
		t.Fatalf("render %+v %v", r, err)
	}
	s = status(t, e.m)
	if s.Health != HealthOK || s.Plugin.FolderVersion != "0.4.0" || s.Plugin.Version != "0.3.0" {
		t.Fatalf("after update %+v", s)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if e.claude.took("plugin update") != 1 || status(t, e.m).Plugin.Version != "0.4.0" {
		t.Error("repair did not refresh the recorded version")
	}

	// Disabled in Claude: broken until repaired.
	e.claude.enabled = false
	if s = status(t, e.m); s.Health != HealthBroken {
		t.Fatalf("disabled %+v", s)
	}
	if err := e.m.Repair(ctx); err != nil {
		t.Fatal(err)
	}
	if s = status(t, e.m); s.Health != HealthOK || e.claude.took("plugin enable") != 1 {
		t.Fatalf("re-enabled %+v", s)
	}

	// Uninstall removes plugin, marketplace and the cache dir.
	cache := filepath.Join(e.cfg.ClaudeConfigDir, "plugins", "cache", MarketplaceName, "tally", "0.3.0")
	touch(t, filepath.Join(cache, "x"))
	if err := e.m.Uninstall(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.ClaudeConfigDir, "plugins", "cache", MarketplaceName)); !os.IsNotExist(err) {
		t.Error("plugin cache left behind")
	}
	s = status(t, e.m)
	if s.Plugin.Installed || s.MarketplaceRegistered || s.Health != HealthBroken {
		t.Fatalf("after uninstall %+v", s)
	}
	if got := e.eventTypes(t); !slices.Contains(got, events.TypeClaudePluginUninstalled) {
		t.Errorf("no uninstalled event: %v", got)
	}
	if _, err := os.Stat(e.m.PluginFolder()); err != nil {
		t.Error("uninstall removed the rendered folder")
	}

	// Replay equals incremental for everything the manager emitted.
	before := e.h.Dump("claude_integration")
	e.h.Rebuild()
	if after := e.h.Dump("claude_integration"); !slices.EqualFunc(before, after, slices.Equal) {
		t.Errorf("rebuild %v != %v", after, before)
	}
}

func withVersion(c Config, v string) Config { c.Version = v; return c }

// lastInstalled returns the latest integration.claude_plugin_installed.
func (e *env) lastInstalled(t *testing.T) events.ClaudePluginInstalledV1 {
	t.Helper()
	envs, err := e.h.Store.ReadStream(context.Background(), events.ClaudeIntegrationStream, 0)
	if err != nil {
		t.Fatal(err)
	}
	var last events.ClaudePluginInstalledV1
	for _, v := range envs {
		if v.Type == events.TypeClaudePluginInstalled {
			p, _, err := events.Decode(v)
			if err != nil {
				t.Fatal(err)
			}
			last = p.(events.ClaudePluginInstalledV1)
		}
	}
	return last
}

func TestInstallOverOlderVersion(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")
	if err := e.m.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.mk(t, withVersion(e.cfg, "0.4.0")).Install(ctx); err != nil {
		t.Fatal(err)
	}
	if n := e.claude.took("plugin install"); n != 1 {
		t.Errorf("plugin install ran %d times; an installed plugin must be updated", n)
	}
	if n := e.claude.took("plugin update"); n != 1 {
		t.Errorf("plugin update ran %d times", n)
	}
	if ev := e.lastInstalled(t); ev.Version != "0.4.0" || ev.CLIVersion != "2.1.317" {
		t.Errorf("installed event %+v", ev)
	}

	// The event records what the CLI reports, not the version tally wanted.
	e.claude.updateNoop = true
	if err := e.mk(t, withVersion(e.cfg, "0.5.0")).Install(ctx); err != nil {
		t.Fatal(err)
	}
	if ev := e.lastInstalled(t); ev.Version != "0.4.0" {
		t.Errorf("installed event claims %s, CLI reports 0.4.0", ev.Version)
	}
}

func TestDataDirIsAbsolute(t *testing.T) {
	t.Chdir(t.TempDir())
	m, err := New(Config{DataDir: filepath.Join("rel", "data"), Version: "0.3.0", ClaudeConfigDir: t.TempDir(), Run: newFakeClaude().run})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(m.MarketplaceDir()) {
		t.Errorf("marketplace dir %s", m.MarketplaceDir())
	}
	cmd, _ := filepath.Abs("tally")
	if _, err := RenderFiles(RenderConfig{DataDir: filepath.Join("rel", "data"), Version: "0.3.0", Command: cmd}); err == nil {
		t.Error("RenderFiles accepted a relative data dir")
	}
	if _, err := RenderTo(filepath.Join("rel", "claude-marketplace"), map[string][]byte{"a": nil}); err == nil {
		t.Error("RenderTo accepted a relative dir")
	}
}

func TestManagerErrors(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")
	e.claude.failOn = "plugin install"
	if err := e.m.Install(ctx); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("install error %v", err)
	}
	e.claude.failOn = "plugin list"
	if s := status(t, e.m); s.Health != HealthBroken || !slices.ContainsFunc(s.Advice, func(a string) bool { return strings.Contains(a, "boom") }) {
		t.Errorf("CLI failure not reported: %+v", s)
	}

	noCLI := e.cfg
	noCLI.CLI = filepath.Join(t.TempDir(), "missing-claude")
	m := e.mk(t, noCLI)
	for name, fn := range map[string]func(context.Context) error{"Install": m.Install, "Uninstall": m.Uninstall, "Repair": m.Repair} {
		if err := fn(ctx); !errors.Is(err, ErrCLINotFound) {
			t.Errorf("%s without CLI: %v", name, err)
		}
	}
	if s := status(t, m); s.ClaudeCLI.Found || s.Health != HealthBroken {
		t.Errorf("no CLI %+v", s)
	}
	if _, err := New(Config{DataDir: "/d"}); err == nil {
		t.Error("New without version")
	}
}

func TestStatusObservedSignal(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")
	if err := e.m.Install(ctx); err != nil {
		t.Fatal(err)
	}
	hook := func(session, event, pv string, at time.Time) events.Draft {
		d, err := events.NewDraft(events.SessionStream(session), events.ClaudeHookV1{
			HookEvent: event, SessionID: session, Cwd: "/r", TranscriptPath: "/t",
			HookVersion: pv, PluginVersion: pv, ReceivedAt: at, RawBlob: "b",
		}, events.Meta{Source: events.SourceHook, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	e.h.Append(
		hook("old", "SessionStart", "0.2.4", e.now.Add(-time.Hour)),
		hook("ancient", "SessionStart", "0.1.0", e.now.Add(-30*24*time.Hour)),
		hook("cur", "UserPromptSubmit", "0.3.0", e.now.Add(-time.Minute)),
	)
	s := status(t, e.m)
	if s.LastEvent == nil || s.LastEvent.SessionID != "cur" || s.LastEvent.PluginVersion != "0.3.0" || !s.LastEvent.At.Equal(e.now.Add(-time.Minute)) {
		t.Errorf("last_event %+v", s.LastEvent)
	}
	if len(s.StaleSessions) != 1 || s.StaleSessions[0].SessionID != "old" || s.Health != HealthDegraded {
		t.Errorf("stale %+v health %s", s.StaleSessions, s.Health)
	}
	b, _ := json.Marshal(s)
	for _, k := range []string{`"last_event":{"at":`, `"stale_sessions":[{"session_id":"old"`, `"folder_version":"0.3.0"`, `"read_from_folder":`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("status JSON lacks %s: %s", k, b)
		}
	}

	// Without a CLI, a recent observed event makes it degraded, not broken.
	noCLI := e.cfg
	noCLI.CLI = filepath.Join(t.TempDir(), "missing")
	if s := status(t, e.mk(t, noCLI)); s.Health != HealthDegraded {
		t.Errorf("no CLI but observed: %s %v", s.Health, s.Advice)
	}
}

func TestPolicyBlockers(t *testing.T) {
	root := t.TempDir()
	managed := filepath.Join(root, "managed")
	cfg := filepath.Join(root, "cfg")
	mkt := filepath.Join(root, "data", "claude-marketplace")
	writeJSON := func(p, s string) {
		t.Helper()
		touch(t, p)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := CheckPolicy(cfg, managed, mkt); len(got) != 0 {
		t.Fatalf("no files: %v", got)
	}
	writeJSON(filepath.Join(managed, "managed-settings.json"), `{"allowManagedHooksOnly": true, "strictKnownMarketplaces": [{"source": "github", "repo": "acme/plugins"}]}`)
	writeJSON(filepath.Join(managed, "managed-settings.d", "10-hooks.json"), `{"disableAllHooks": true, "strictPluginOnlyCustomization": ["hooks"], "blockedMarketplaces": [{"source": "directory", "path": "`+filepath.ToSlash(mkt)+`"}]}`)
	writeJSON(filepath.Join(cfg, "settings.json"), `{"enabledPlugins": {"tally@tally-local": false, "x@y": true}, "allowManagedHooksOnly": true}`)
	var got []string
	for _, b := range CheckPolicy(cfg, managed, mkt) {
		got = append(got, b.Setting+"@"+filepath.Base(b.File))
	}
	want := []string{
		"allowManagedHooksOnly@managed-settings.json", "strictKnownMarketplaces@managed-settings.json",
		"disableAllHooks@10-hooks.json", "strictPluginOnlyCustomization@10-hooks.json", "blockedMarketplaces@10-hooks.json",
		"enabledPlugins@settings.json",
	}
	if !slices.Equal(got, want) {
		t.Errorf("blockers %v\nwant %v", got, want)
	}
	// A strict list that names tally-local is not a blocker.
	writeJSON(filepath.Join(managed, "managed-settings.json"), `{"strictKnownMarketplaces": [{"source": "directory", "path": "/elsewhere", "name": "tally-local"}]}`)
	for _, b := range CheckPolicy(cfg, managed, mkt) {
		if b.Setting == "strictKnownMarketplaces" {
			t.Error("allowed marketplace reported as blocked")
		}
	}

	e := newEnv(t, "0.3.0")
	if err := e.m.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	writeJSON(filepath.Join(e.cfg.ManagedSettingsDir, "managed-settings.json"), `{"disableAllHooks": true}`)
	if s := status(t, e.m); s.Health != HealthBroken || len(s.PolicyBlockers) != 1 {
		t.Errorf("policy status %+v", s)
	}
}

func TestTranscriptsAndRetention(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")
	cfg := e.cfg.ClaudeConfigDir
	if tr := Transcripts(cfg); tr.CleanupPeriodDays != DefaultCleanupPeriodDays || tr.OldestAvailable != nil || tr.Root != filepath.Join(cfg, "projects") {
		t.Errorf("empty %+v", tr)
	}
	old := filepath.Join(cfg, "projects", "-Users-me-src-acme-api", "s1.jsonl")
	touch(t, old)
	touch(t, filepath.Join(cfg, "projects", "-Users-me-src-acme-web", "s2.jsonl"))
	when := time.Date(2026, 10, 3, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(old, when, when); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(cfg, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"theme": "dark", "cleanupPeriodDays": 30, "hooks": {"Stop": []}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if tr := Transcripts(cfg); tr.OldestAvailable == nil || tr.OldestAvailable.String() != "2026-10-03" || tr.CleanupPeriodDays != 30 {
		t.Errorf("transcripts %+v", tr)
	}

	if err := e.m.SetTranscriptRetention(ctx, 0); err == nil {
		t.Error("0 days accepted")
	}
	if err := e.m.SetTranscriptRetention(ctx, 365); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(settings)
	if want := "{\n  \"theme\": \"dark\",\n  \"cleanupPeriodDays\": 365,\n  \"hooks\": {\n    \"Stop\": []\n  }\n}\n"; string(b) != want {
		t.Errorf("settings %q", b)
	}
	backups, _ := filepath.Glob(settings + ".tally-backup-*")
	if len(backups) != 1 {
		t.Fatalf("backups %v", backups)
	}
	if bb, _ := os.ReadFile(backups[0]); !strings.Contains(string(bb), `"cleanupPeriodDays": 30`) {
		t.Errorf("backup %s", bb)
	}
	if Transcripts(cfg).CleanupPeriodDays != 365 {
		t.Error("retention not read back")
	}
	// A missing settings.json is created with just the key.
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := e.m.SetTranscriptRetention(ctx, 90); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(settings); string(b) != "{\n  \"cleanupPeriodDays\": 90\n}\n" {
		t.Errorf("new settings %q", b)
	}
}

func TestRetentionBackupsAndSymlinks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0") // e.now is fixed: every edit falls in the same second
	cfg := e.cfg.ClaudeConfigDir
	settings := filepath.Join(cfg, "settings.json")
	if goruntime.GOOS != "windows" {
		target := filepath.Join(t.TempDir(), "dotfiles", "claude-settings.json")
		touch(t, target)
		if err := os.WriteFile(target, []byte(`{"cleanupPeriodDays": 30}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(cfg, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, settings); err != nil {
			t.Fatal(err)
		}
	} else {
		touch(t, settings)
		if err := os.WriteFile(settings, []byte(`{"cleanupPeriodDays": 30}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []int{90, 180} {
		if err := e.m.SetTranscriptRetention(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if goruntime.GOOS != "windows" {
		if fi, err := os.Lstat(settings); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("settings.json is no longer a symlink: %v %v", fi, err)
		}
	}
	if b, _ := os.ReadFile(settings); !strings.Contains(string(b), `"cleanupPeriodDays": 180`) {
		t.Errorf("settings %s", b)
	}
	backups, _ := filepath.Glob(settings + ".tally-backup-*")
	slices.Sort(backups)
	if len(backups) != 2 {
		t.Fatalf("backups %v", backups)
	}
	if b, _ := os.ReadFile(backups[0]); !strings.Contains(string(b), `"cleanupPeriodDays": 30`) {
		t.Errorf("the pristine backup was overwritten: %s", b)
	}
}

func TestStatusService(t *testing.T) {
	e := newEnv(t, "0.3.0")
	got := make(chan Status, 4)
	s := &StatusService{Manager: e.m, Interval: 10 * time.Millisecond, OnStatus: func(st Status, _ error) {
		select {
		case got <- st:
		default:
		}
	}}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-got:
		case <-time.After(5 * time.Second):
			t.Fatal("no status")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Stop(ctx); err != nil {
		t.Fatal("second stop", err)
	}
	if s.Name() == "" {
		t.Error("name")
	}
}

// A stop right after a start (a daemon that shuts down at once) must not
// race with the status goroutine closing its done channel (go test -race).
func TestStatusServiceQuickStop(t *testing.T) {
	e := newEnv(t, "0.3.0")
	s := &StatusService{Manager: e.m, Interval: time.Hour}
	for range 20 {
		if err := s.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := s.Stop(ctx)
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestManagerRenderMCP: the manager renders .mcp.json from the setting it
// reads, and a render that cannot read it (no reader, or a failing one: a
// CLI with no daemon) leaves the file as it is, present or absent.
func TestManagerRenderMCP(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "0.3.0")
	exe := filepath.Join(t.TempDir(), "tally"+exeSuffixForTest())
	touch(t, exe)
	var on, fail atomic.Bool
	cfg := e.cfg
	cfg.Exe = exe
	cfg.MCPEnabled = func(context.Context) (bool, error) {
		if fail.Load() {
			return false, errors.New("no daemon")
		}
		return on.Load(), nil
	}
	m := e.mk(t, cfg)
	noReader := e.cfg
	noReader.Exe = exe
	cli := e.mk(t, noReader) // MCPEnabled nil: always unknown

	render := func(m *CLIManager) RenderResult {
		t.Helper()
		r, err := m.Render(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if m.MCPMode(ctx) != MCPOff || cli.MCPMode(ctx) != MCPUnknown {
		t.Fatalf("modes %s %s", m.MCPMode(ctx), cli.MCPMode(ctx))
	}
	render(m)
	if m.MCPRendered() {
		t.Fatal("off rendered .mcp.json")
	}
	on.Store(true)
	if !render(m).Changed || !m.MCPRendered() {
		t.Fatal("on did not render .mcp.json")
	}
	var f mcpFile
	mustUnmarshal(t, readFileT(t, m.MCPFile()), &f)
	if got := f.MCPServers[MCPServerName]; got.Command != exe || !slices.Equal(got.Args, MCPArgs(m.cfg.DataDir)) {
		t.Errorf(".mcp.json %+v", got)
	}
	// The installed binary wins once it exists.
	installed := filepath.Join(m.cfg.DataDir, "bin", "tally"+exeSuffixForTest())
	touch(t, installed)
	render(m)
	mustUnmarshal(t, readFileT(t, m.MCPFile()), &f)
	if got := f.MCPServers[MCPServerName].Command; got != installed {
		t.Errorf("command %s, want the installed %s", got, installed)
	}

	before := readFileT(t, m.MCPFile())
	for name, mgr := range map[string]*CLIManager{"no reader": cli, "failing reader": m} {
		fail.Store(name == "failing reader")
		if render(mgr).Changed || string(readFileT(t, m.MCPFile())) != string(before) {
			t.Errorf("%s: an unknown render changed .mcp.json", name)
		}
	}
	fail.Store(false)
	on.Store(false)
	if !render(m).Changed || m.MCPRendered() {
		t.Fatal("off did not remove .mcp.json in one render")
	}
	if render(cli).Changed || cli.MCPRendered() {
		t.Fatal("an unknown render brought .mcp.json back")
	}
}

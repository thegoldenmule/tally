package lifecycle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

const (
	v1 = "1.0.0"
	v2 = "1.1.0"
	// probeSchema is the version of the probe migration only v2 carries, so
	// the update migrates the database and the rollback has to undo it.
	probeSchema = 99990
)

// moduleRoot is the repository root (this file is internal/e2e/lifecycle).
func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(wd, "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}
	return root
}

// buildTally builds one tally binary with the tally_e2e tag (a second of
// HealthyAfter, the probe migration) and the test key as its only extra
// trusted update key. The release key is never involved.
func buildTally(t *testing.T, version string, probe bool, key updatetest.Key) []byte {
	t.Helper()
	ld := "-X main.version=" + version + " -X github.com/thegoldenmule/tally/internal/update.TrustedKeys=" + key.PublicLine()
	if probe {
		ld += " -X github.com/thegoldenmule/tally/internal/store/migrations.e2eProbe=1"
	}
	out := filepath.Join(t.TempDir(), "tally"+exeSuffix())
	cmd := exec.Command("go", "build", "-tags", "tally_e2e", "-ldflags", ld, "-o", out, ".")
	cmd.Dir = moduleRoot(t)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", version, err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func waitFor(t *testing.T, what string, timeout time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (s *sandbox) apiClient() *client.Client {
	s.t.Helper()
	c, err := client.Connect(s.paths)
	if err != nil {
		s.t.Fatal(err)
	}
	return c
}

// waitDaemon waits for a healthy daemon on the data dir that satisfies ok.
func (s *sandbox) waitDaemon(what string, ok func(runtime.DaemonInfo) bool) runtime.DaemonInfo {
	s.t.Helper()
	var got runtime.DaemonInfo
	waitFor(s.t, what, 120*time.Second, func() bool {
		info, err := runtime.ReadDaemonInfo(s.paths)
		if err != nil || !ok(info) {
			return false
		}
		c, err := client.Connect(s.paths)
		if err != nil {
			return false
		}
		h, err := c.Health(context.Background())
		if err != nil || h.PID != info.PID {
			return false
		}
		got = info
		return true
	})
	return got
}

// apiEvents returns every event the daemon's audit log holds.
func (s *sandbox) apiEvents() []events.Envelope {
	s.t.Helper()
	var all []events.Envelope
	after := int64(0)
	for {
		var page struct {
			Events       []events.Envelope `json:"events"`
			NextAfterSeq int64             `json:"next_after_seq"`
		}
		if err := s.apiClient().Do(context.Background(), "GET", "/api/events?limit=1000&after_seq="+itoa(after), &page); err != nil {
			s.t.Fatal(err)
		}
		all = append(all, page.Events...)
		if len(page.Events) < 1000 {
			return all
		}
		after = page.NextAfterSeq
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func countType(evs []events.Envelope, typ string) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

func (s *sandbox) schema() int64 {
	s.t.Helper()
	d, err := store.OpenReadOnly(context.Background(), s.paths.DB)
	if err != nil {
		s.t.Fatal(err)
	}
	defer d.Close()
	var v int64
	if err := d.ReadDB().QueryRow(`SELECT MAX(version_id) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func readFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func mustContain(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s: want %q in:\n%s", what, w, got)
		}
	}
}

// pluginVersion reads the rendered marketplace's plugin.json version.
func (s *sandbox) pluginVersion() string {
	s.t.Helper()
	var m struct {
		Version string `json:"version"`
	}
	b := readFile(s.t, filepath.Join(s.paths.ClaudeMarketplace, filepath.FromSlash(claudeplugin.PluginManifestFile)))
	if err := json.Unmarshal(b, &m); err != nil {
		s.t.Fatal(err)
	}
	return m.Version
}

// cleanup stops whatever daemon is left on the data dir, so a failed test
// never leaves a process behind.
func (s *sandbox) cleanup() {
	if info, err := runtime.ReadDaemonInfo(s.paths); err == nil {
		for _, exe := range []string{s.paths.Bin, filepath.Join(s.download, "tally"+exeSuffix())} {
			if exists(exe) {
				cmd := exec.Command(exe, "stop", "--data-dir", s.data)
				cmd.Env = s.env
				_ = cmd.Run()
				break
			}
		}
		if runtime.ProcessAlive(info.PID) {
			waitDeadline := time.Now().Add(15 * time.Second)
			for runtime.ProcessAlive(info.PID) && time.Now().Before(waitDeadline) {
				time.Sleep(100 * time.Millisecond)
			}
			if p, err := os.FindProcess(info.PID); err == nil && runtime.ProcessAlive(info.PID) {
				_ = p.Kill()
			}
		}
	}
}

// TestLifecycle is the whole life of an install: install, daemon, a hook
// event, update (takeover), rollback and uninstall, with the real binaries.
func TestLifecycle(t *testing.T) {
	s := newSandbox(t)
	key := updatetest.NewKey(t)
	bin1 := buildTally(t, v1, false, key)
	bin2 := buildTally(t, v2, true, key)
	t.Cleanup(s.cleanup)

	// The downloaded copy: what the user runs `install` from.
	downloaded := filepath.Join(s.download, "tally"+exeSuffix())
	if err := os.WriteFile(downloaded, bin1, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("install", func(t *testing.T) { s.install(t, bin1) })
	if t.Failed() {
		t.FailNow()
	}
	t.Run("hook", func(t *testing.T) { s.hook(t) })
	t.Run("codex", func(t *testing.T) { s.codex(t) })
	var mcpV1 []byte
	t.Run("mcp", func(t *testing.T) {
		s.mcp(t, v1)
		mcpV1 = readFile(t, s.mcpFile())
	})
	releases := t.TempDir()
	updatetest.Write(t, releases, updatetest.Release{Tag: "v" + v2, Binary: bin2, Key: &key})
	t.Run("update", func(t *testing.T) { s.update(t, releases, bin1, bin2) })
	if t.Failed() {
		t.FailNow()
	}
	// The update replaced <data>/bin/tally by rename: .mcp.json is the same
	// byte for byte, and its command now serves v2.
	t.Run("mcp after update", func(t *testing.T) {
		if got := s.mcpServer(t); !bytes.Equal(got, mcpV1) {
			t.Errorf(".mcp.json changed across the update:\n%s\nwas\n%s", got, mcpV1)
		}
		s.mcp(t, v2)
	})
	t.Run("rollback", func(t *testing.T) { s.rollback(t, bin1) })
	if t.Failed() {
		t.FailNow()
	}
	t.Run("mcp off", func(t *testing.T) { s.mcpOff(t) })
	t.Run("uninstall", func(t *testing.T) { s.uninstall(t, downloaded) })
}

func (s *sandbox) install(t *testing.T, bin1 []byte) {
	downloaded := filepath.Join(s.download, "tally"+exeSuffix())
	r := s.run(false, downloaded, "install", "--claude", "--no-open")
	mustContain(t, "install output", r.out, "Installed "+s.paths.Bin, "Registered autostart", "Rendered the Claude plugin", "Installed the Claude plugin "+claudeplugin.PluginID, "tally is running at",
		// MCP is on with the plugin: the one-line notice, after the plugin step.
		"Claude can read and edit your timesheet through MCP; what you ask about is sent to your Claude model provider. Turn it off with `tally claude mcp off`.")
	if strings.Index(r.out, "through MCP;") < strings.Index(r.out, "Installed the Claude plugin") {
		t.Error("the MCP notice must follow the plugin step")
	}

	// Binary copied into <data>/bin.
	if !bytes.Equal(readFile(t, s.paths.Bin), bin1) {
		t.Fatal("<data>/bin/tally is not the installed binary")
	}

	// PATH change: the ~/.local/bin link on macOS/Linux, the user Path value
	// (dry-run registry) on Windows.
	if goruntime.GOOS == "windows" {
		reg := readFile(t, filepath.Join(s.dryrun, "registry.json"))
		var doc map[string]map[string]struct{ Value string }
		if err := json.Unmarshal(reg, &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc["Environment"]["Path"].Value; !strings.Contains(strings.ToLower(got), strings.ToLower(filepath.Dir(s.paths.Bin))) {
			t.Errorf("user Path %q lacks %s", got, filepath.Dir(s.paths.Bin))
		}
	} else {
		link := filepath.Join(s.home, ".local", "bin", "tally")
		if dest, err := os.Readlink(link); err != nil || dest != s.paths.Bin {
			t.Errorf("%s -> %q (%v), want %s", link, dest, err, s.paths.Bin)
		}
	}

	// Autostart artifact, rendered by the dry-run manager with the real
	// renderer: the installed binary, the data dir, the daemon verb.
	var auto string
	verb := "daemon" // the Windows Run value runs `tally start` (no console window)
	var want []string
	switch goruntime.GOOS {
	case "darwin":
		auto, want = "tally.plist", []string{"KeepAlive", "TALLY_SUPERVISOR"}
	case "windows":
		auto, verb = "tally.runvalue", "start"
	default:
		auto, want = "tally.service", []string{"Restart=on-failure", "TALLY_SUPERVISOR"}
	}
	body := string(readFile(t, filepath.Join(s.dryrun, "autostart", auto)))
	mustContain(t, "autostart artifact "+auto, body, append([]string{s.paths.Bin, s.data, verb}, want...)...)

	// The plugin was rendered, then registered and installed through the
	// (fake) claude CLI, and its hooks run the installed binary.
	calls := strings.Join(s.claudeCalls(), "\n")
	mustContain(t, "claude calls", calls, "plugin marketplace add "+s.paths.ClaudeMarketplace, "rendered=true", "plugin install "+claudeplugin.PluginID)
	if v := s.pluginVersion(); v != v1 {
		t.Errorf("plugin version %q, want %s", v, v1)
	}
	hooks := string(readFile(t, filepath.Join(s.paths.ClaudeMarketplace, "plugins", "tally", "hooks", "hooks.json")))
	mustContain(t, "hooks.json", strings.ReplaceAll(hooks, `\\`, `\`), s.paths.Bin, s.data)
	// A default install renders .mcp.json for the installed binary and data dir.
	s.mcpServer(t)

	// The daemon runs, is the installed binary's version, and keeps its secrets.
	info := s.waitDaemon("the installed daemon", func(i runtime.DaemonInfo) bool { return i.Version == v1 })
	if !runtime.ProcessAlive(info.PID) {
		t.Fatal("daemon pid is not alive")
	}
	for _, f := range []string{s.paths.AuthToken, s.paths.DB} {
		if !exists(f) {
			t.Errorf("missing %s", f)
		}
	}
	// `tally status` agrees.
	st := s.run(false, s.paths.Bin, "status")
	mustContain(t, "status", st.out, v1, "codex:          mcp registered")

	// codex is on PATH: tally's MCP server is registered with it, with the
	// same command and args as .mcp.json, after the plugin step.
	mustContain(t, "install output", r.out, "Registered tally's MCP server with Codex", "Codex can read and edit your timesheet through MCP")
	if strings.Index(r.out, "Registered tally's MCP server with Codex") < strings.Index(r.out, "Installed the Claude plugin") {
		t.Error("the Codex step must follow the plugin step")
	}
	mustContain(t, "codex calls", strings.Join(s.codexCalls(), "\n"), "mcp add tally -- "+s.paths.Bin+" mcp --data-dir "+s.data+" bin=true")
	s.codexRegistered(t, s.codexOurs())
}

// hook feeds one real hook payload through the installed binary, as Claude
// Code would, and waits until the daemon's API shows it.
func (s *sandbox) hook(t *testing.T) {
	payload := readFile(t, filepath.Join(moduleRoot(t), "testdata", "fixtures", "hooks", "SessionStart.startup.interactive.json"))
	cmd := exec.Command(s.paths.Bin, "hook", "--data-dir", s.data, "--plugin-version", v1)
	cmd.Env = s.env
	cmd.Dir = s.home
	cmd.Stdin = bytes.NewReader(payload)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	s.assertIsolated(cmd.Env)
	if err := cmd.Run(); err != nil || out.Len() != 0 {
		t.Fatalf("hook: %v, output %q", err, out.String())
	}
	waitFor(t, "the hook event in /api/events", 30*time.Second, func() bool {
		return countType(s.apiEvents(), events.TypeClaudeHook) > 0
	})
}

func (s *sandbox) setUpdateSource(t *testing.T, source string) {
	var settings map[string]any
	c := s.apiClient()
	if err := c.Do(context.Background(), "GET", "/api/settings", &settings); err != nil {
		t.Fatal(err)
	}
	up, _ := settings["update"].(map[string]any)
	if up == nil {
		t.Fatalf("settings have no update group: %v", settings)
	}
	up["source"] = source
	if err := c.DoJSON(context.Background(), "PUT", "/api/settings", settings, nil); err != nil {
		t.Fatal(err)
	}
}

func (s *sandbox) update(t *testing.T, releases string, bin1, bin2 []byte) {
	old := s.waitDaemon("the v1 daemon", func(i runtime.DaemonInfo) bool { return i.Version == v1 })
	s.setUpdateSource(t, update.FileURL(releases))

	r := s.run(false, s.paths.Bin, "update", "check")
	mustContain(t, "update check", r.out, v2)
	r = s.run(false, s.paths.Bin, "update", "apply")
	mustContain(t, "update apply", r.out, v2)

	// The daemon is not supervised here (the dry-run autostart is not), so
	// the restart is the takeover: v1 hands over to the new binary.
	info := s.waitDaemon("the v2 daemon", func(i runtime.DaemonInfo) bool { return i.Version == v2 && i.PID != old.PID })
	waitFor(t, "update-ok", 60*time.Second, func() bool {
		st, err := update.ReadState(s.paths.UpdateState)
		return err == nil && st.UpdateOK
	})
	st, err := update.ReadState(s.paths.UpdateState)
	if err != nil || st.From != v1 || st.To != v2 || st.PreMigrateBackup == "" {
		t.Fatalf("update state %+v (%v)", st, err)
	}
	if !bytes.Equal(readFile(t, s.paths.Bin), bin2) {
		t.Error("<data>/bin/tally is not v2")
	}
	if !bytes.Equal(readFile(t, s.paths.BinPrev), bin1) {
		t.Error("<data>/bin/tally.prev is not v1")
	}
	if s.schema() != probeSchema {
		t.Errorf("schema %d, want the probe migration %d", s.schema(), probeSchema)
	}
	// The plugin was re-rendered for the new version, and still points at
	// the installed binary (a rename target, so the path never changed).
	waitFor(t, "the plugin re-render", 30*time.Second, func() bool { return s.pluginVersion() == v2 })
	hooks := string(readFile(t, filepath.Join(s.paths.ClaudeMarketplace, "plugins", "tally", "hooks", "hooks.json")))
	mustContain(t, "hooks.json after update", strings.ReplaceAll(hooks, `\\`, `\`), s.paths.Bin)

	evs := s.apiEvents()
	if countType(evs, events.TypeClaudeHook) == 0 {
		t.Error("the hook event did not survive the update")
	}
	var up events.SystemUpdatedV1
	var found bool
	for _, e := range evs {
		if e.Type == events.TypeSystemUpdated && json.Unmarshal(e.Data, &up) == nil && up.To == v2 && !up.RolledBack {
			found = true
		}
	}
	if !found {
		t.Error("no system.updated event for the update")
	}
	// Health through the API and the installed CLI.
	var sys struct {
		Update struct {
			CurrentVersion string `json:"current_version"`
			CanRollback    bool   `json:"can_rollback"`
		} `json:"update"`
	}
	if err := s.apiClient().Do(context.Background(), "GET", "/api/system", &sys); err != nil {
		t.Fatal(err)
	}
	if sys.Update.CurrentVersion != v2 || !sys.Update.CanRollback {
		t.Errorf("/api/system update = %+v", sys.Update)
	}
	mustContain(t, "status", s.run(false, s.paths.Bin, "status").out, info.Version)
}

func (s *sandbox) rollback(t *testing.T, bin1 []byte) {
	before := countType(s.apiEvents(), events.TypeClaudeHook)
	cur := s.waitDaemon("the v2 daemon", func(i runtime.DaemonInfo) bool { return i.Version == v2 })
	r := s.run(false, s.paths.Bin, "update", "rollback")
	mustContain(t, "update rollback", r.out, "Rolling back")

	s.waitDaemon("the rolled-back v1 daemon", func(i runtime.DaemonInfo) bool { return i.Version == v1 && i.PID != cur.PID })
	st, err := update.ReadState(s.paths.UpdateState)
	// A manual rollback: v2 is offered again, not skipped.
	if err != nil || !st.RolledBack || !st.RolledBackManually || slices.Contains(st.SkipVersions, v2) {
		t.Fatalf("update state after rollback %+v (%v)", st, err)
	}
	if !bytes.Equal(readFile(t, s.paths.Bin), bin1) {
		t.Error("<data>/bin/tally is not v1 again")
	}
	if got := s.schema(); got == probeSchema {
		t.Error("the probe migration survived the rollback")
	}
	evs := s.apiEvents()
	var rolled bool
	for _, e := range evs {
		var up events.SystemUpdatedV1
		if e.Type == events.TypeSystemUpdated && json.Unmarshal(e.Data, &up) == nil && up.RolledBack {
			rolled = true
		}
	}
	if !rolled {
		t.Error("no system.updated {rolled_back: true}")
	}
	if got := countType(evs, events.TypeClaudeHook); got < before {
		t.Errorf("hook events %d after rollback, %d before: events were lost", got, before)
	}
	// The v1 daemon re-renders its own plugin version.
	waitFor(t, "the plugin re-render", 30*time.Second, func() bool { return s.pluginVersion() == v1 })
	mustContain(t, "status", s.run(false, s.paths.Bin, "status").out, v1)
}

func (s *sandbox) uninstall(t *testing.T, downloaded string) {
	callsBefore := len(s.claudeCalls())
	codexBefore := len(s.codexCalls())
	r := s.run(false, s.paths.Bin, "uninstall", "--yes")
	mustContain(t, "uninstall output", r.out, "Uninstalled the Claude plugin", "Removed tally's MCP server from Codex", "Removed autostart", "your data stays in "+s.data)
	if strings.Index(r.out, "Uninstalled the Claude plugin") > strings.Index(r.out, "Removed autostart") {
		t.Error("the plugin must be uninstalled before autostart is removed")
	}
	if i := strings.Index(r.out, "Removed tally's MCP server from Codex"); i < strings.Index(r.out, "Uninstalled the Claude plugin") || i > strings.Index(r.out, "Removed autostart") {
		t.Error("the Codex registration must go after the plugin and before autostart")
	}
	// Removed while the binary it runs still existed.
	if !slices.Contains(s.codexCalls()[codexBefore:], "mcp remove tally bin=true") {
		t.Errorf("codex calls %q: no `mcp remove tally` while the binary existed", s.codexCalls()[codexBefore:])
	}
	s.codexRegistered(t, nil)

	// The plugin goes first, while the binary its hooks run still exists.
	for _, c := range s.claudeCalls()[callsBefore:] {
		if strings.HasPrefix(c, "plugin uninstall") || strings.HasPrefix(c, "plugin marketplace remove") {
			if !strings.Contains(c, "bin=true") {
				t.Errorf("claude call %q ran after the binary was gone", c)
			}
		}
	}
	var cs fakeClaudeState
	if err := json.Unmarshal(readFile(t, filepath.Join(s.claudeState, "state.json")), &cs); err != nil || cs.Installed || cs.Marketplace != "" {
		t.Errorf("fake claude state %+v (%v): the plugin or marketplace is still registered", cs, err)
	}

	// Windows deletes the running exe's directory a few seconds after exit.
	waitFor(t, "<data>/bin to be removed", 60*time.Second, func() bool { return !exists(filepath.Dir(s.paths.Bin)) })
	waitFor(t, "the daemon to stop", 30*time.Second, func() bool {
		_, err := runtime.ReadDaemonInfo(s.paths)
		held, herr := lock.Held(s.paths.DaemonLock)
		return errors.Is(err, runtime.ErrNoDaemon) && herr == nil && !held
	})
	if goruntime.GOOS == "windows" {
		var doc map[string]map[string]struct{ Value string }
		if b, err := os.ReadFile(filepath.Join(s.dryrun, "registry.json")); err == nil && json.Unmarshal(b, &doc) == nil {
			if got := doc["Environment"]["Path"].Value; strings.Contains(strings.ToLower(got), strings.ToLower(filepath.Dir(s.paths.Bin))) {
				t.Errorf("user Path still has %s: %q", filepath.Dir(s.paths.Bin), got)
			}
		}
	}

	// Nothing is left behind but what the plan keeps (the data directory,
	// without bin/) and the test's own scaffolding.
	keep := []string{s.fakebin, s.claudeState, s.claudeCfg, s.codexState, s.download, filepath.Join(s.root, "tmp"), filepath.Join(s.dryrun, "registry.json"), s.data}
	var stray []string
	_ = filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		for _, k := range keep {
			if p == k || strings.HasPrefix(p, k+string(filepath.Separator)) {
				return nil
			}
		}
		stray = append(stray, strings.TrimPrefix(p, s.root))
		return nil
	})
	if len(stray) > 0 {
		t.Errorf("files left behind outside the data directory: %v", stray)
	}
	for _, f := range []string{s.paths.DB, s.paths.AuthToken} {
		if !exists(f) {
			t.Errorf("uninstall without --purge-data removed %s", f)
		}
	}
	if exists(filepath.Join(s.data, "bin")) {
		t.Error("<data>/bin is still there")
	}

	// A second uninstall, from the downloaded copy, is idempotent and
	// --purge-data deletes the data directory.
	r = s.run(false, downloaded, "uninstall", "--purge-data", "--yes")
	mustContain(t, "purge output", r.out, "Deleted "+s.data)
	if exists(s.data) {
		t.Errorf("%s survives --purge-data", s.data)
	}
}

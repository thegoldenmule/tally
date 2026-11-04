package claudeplugin

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/spool"
)

// buildTally builds the full tally binary into a temp dir.
func buildTally(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "tally"+exeSuffixForTest())
	out, err := exec.Command("go", "build", "-o", exe, "tally").CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return exe
}

// realClaudeEnv isolates a real claude run: an empty CLAUDE_CONFIG_DIR (never
// the user's ~/.claude), no inherited Claude or Anthropic credentials or
// session variables, no non-essential traffic, and no daemon spawn from the
// hook.
func realClaudeEnv(t *testing.T, configDir string) []string {
	t.Helper()
	home, _ := os.UserHomeDir()
	if configDir == "" || (home != "" && strings.HasPrefix(filepath.Clean(configDir), filepath.Join(home, ".claude"))) {
		t.Fatalf("refusing to run claude with config dir %q", configDir)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "CLAUDECODE" || k == "AI_AGENT" || strings.HasPrefix(k, "CLAUDE_") || strings.HasPrefix(k, "ANTHROPIC_") || strings.HasPrefix(k, "TALLY_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"CLAUDE_CONFIG_DIR="+configDir,
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_TELEMETRY=1", "DISABLE_AUTOUPDATER=1", "DISABLE_ERROR_REPORTING=1",
		"TALLY_HOOK_NO_DAEMON=1",
	)
}

// spoolEvents reads every incoming record, keyed by hook event name.
func spoolEvents(t *testing.T, data string) map[string]*spool.Record {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(data, spool.Dir, spool.IncomingDir, "*.json"))
	out := map[string]*spool.Record{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		r, err := spool.Parse(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		h, _ := r.Header()
		out[h.HookEventName] = r
	}
	return out
}

// runPrint runs `claude <args> -p x` in dir and waits until the four events
// of an unauthenticated print session are in the spool (C0).
func runPrint(t *testing.T, claude, dir, data string, env []string, args ...string) map[string]*spool.Record {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, claude, append(args, "-p", "x")...)
	cmd.Dir, cmd.Env = dir, env
	out, _ := cmd.CombinedOutput() // exits non-zero: not logged in
	want := []string{"SessionStart", "UserPromptSubmit", "StopFailure", "SessionEnd"}
	var got map[string]*spool.Record
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		got = spoolEvents(t, data)
		missing := 0
		for _, w := range want {
			if got[w] == nil {
				missing++
			}
		}
		if missing == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("spool has %v, want %v; claude said: %s", keys(got), want, out)
		}
	}
	var sf struct{ Error string }
	_ = json.Unmarshal(got["StopFailure"].Payload, &sf)
	var se struct{ Reason string }
	_ = json.Unmarshal(got["SessionEnd"].Payload, &se)
	if sf.Error != "authentication_failed" || se.Reason != "other" {
		t.Errorf("StopFailure error %q, SessionEnd reason %q", sf.Error, se.Reason)
	}
	for name, r := range got {
		if r.PluginVersion != "0.3.0" || r.Git == nil || r.Git.Branch != "feature/ABC-123" {
			t.Errorf("%s: plugin %q git %+v", name, r.PluginVersion, r.Git)
		}
		if _, ok := r.Env["CLAUDE_CODE_SESSION_ATTENDED"]; !ok {
			t.Errorf("%s: env %v", name, r.Env)
		}
	}
	if got["UserPromptSubmit"].Text.Prompt != "x" {
		t.Errorf("prompt %q", got["UserPromptSubmit"].Text.Prompt)
	}
	return got
}

func keys(m map[string]*spool.Record) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestRealClaude drives the real claude CLI with an empty config dir (no
// login needed, C0): the rendered plugin via --plugin-dir, then the full
// marketplace install, load-in-place status, a session through the
// installed plugin, and uninstall. It makes real network calls, so it runs
// only with TALLY_REAL_CLAUDE=1 (and `claude` on PATH, and not with -short).
func TestRealClaude(t *testing.T) {
	if os.Getenv("TALLY_REAL_CLAUDE") != "1" {
		t.Skip("set TALLY_REAL_CLAUDE=1 to run the real claude CLI test (makes network calls)")
	}
	claude := claudeCLI(t)
	if testing.Short() {
		t.Skip("-short")
	}
	exe := buildTally(t)
	root := t.TempDir()
	repo := filepath.Join(root, "acme-api")
	touch(t, filepath.Join(repo, ".git", "HEAD"))
	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/feature/ABC-123\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(root, "claude-config")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	env := realClaudeEnv(t, cfgDir)

	newManager := func(data string) *CLIManager {
		m, err := New(Config{
			DataDir: data, Version: "0.3.0", HookCommand: exe, CLI: claude, Env: env,
			ClaudeConfigDir: cfgDir, ManagedSettingsDir: filepath.Join(root, "no-managed"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	t.Run("plugin-dir", func(t *testing.T) {
		data := filepath.Join(root, "data-plugin-dir")
		m := newManager(data)
		if _, err := m.Render(context.Background()); err != nil {
			t.Fatal(err)
		}
		runPrint(t, claude, repo, data, env, "--plugin-dir", m.PluginFolder())
	})

	t.Run("installed", func(t *testing.T) {
		ctx := context.Background()
		data := filepath.Join(root, "data-installed")
		m := newManager(data)
		if err := m.Install(ctx); err != nil {
			t.Fatal(err)
		}
		s, err := m.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !s.MarketplaceRegistered || !s.Plugin.Installed || !s.Plugin.Enabled || s.Plugin.FolderVersion != "0.3.0" ||
			!samePath(s.Plugin.ReadFromFolder, m.PluginFolder()) || s.Health != HealthOK {
			b, _ := json.MarshalIndent(s, "", "  ")
			t.Fatalf("status after install: %s", b)
		}
		runPrint(t, claude, repo, data, env)

		// Load in place: a re-render with a new version shows up as
		// folderVersion without any CLI call.
		m2, err := New(Config{DataDir: data, Version: "0.3.1", HookCommand: exe, CLI: claude, Env: env, ClaudeConfigDir: cfgDir, ManagedSettingsDir: filepath.Join(root, "no-managed")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m2.Render(ctx); err != nil {
			t.Fatal(err)
		}
		if s, _ := m2.Status(ctx); s.Plugin.FolderVersion != "0.3.1" || s.Plugin.Version != "0.3.0" {
			t.Errorf("after re-render: folder %q version %q", s.Plugin.FolderVersion, s.Plugin.Version)
		}
		if err := m2.Repair(ctx); err != nil {
			t.Fatal(err)
		}
		if s, _ := m2.Status(ctx); s.Plugin.Version != "0.3.1" || s.Health != HealthOK {
			t.Errorf("after repair: %+v", s.Plugin)
		}

		if err := m2.Uninstall(ctx); err != nil {
			t.Fatal(err)
		}
		s, _ = m2.Status(ctx)
		if s.Plugin.Installed || s.MarketplaceRegistered {
			t.Errorf("after uninstall: %+v", s)
		}
		if _, err := os.Stat(filepath.Join(cfgDir, "plugins", "cache", MarketplaceName)); !os.IsNotExist(err) {
			t.Errorf("cache left: %v", err)
		}
	})
}

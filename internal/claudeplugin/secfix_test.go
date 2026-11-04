package claudeplugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestLookCLIPrefersExe (L8): on Windows a claude.exe wins over a
// claude.cmd shim that comes first on PATH; the shim is the last resort.
func TestLookCLIPrefersExe(t *testing.T) {
	never := func(string) bool { return false }
	env := func(string) string { return "" }
	path := map[string]string{"claude": `C:\npm\claude.cmd`, "claude.exe": `C:\bin\claude.exe`}
	look := func(name string) (string, error) {
		if p, ok := path[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
	if got := lookCLIWith("windows", look, `C:\Users\me`, env, never); got != `C:\bin\claude.exe` {
		t.Fatalf("exe on PATH: %s", got)
	}
	delete(path, "claude.exe")
	wellKnown := filepath.Join(`C:\Users\me`, ".local", "bin", "claude.exe")
	if got := lookCLIWith("windows", look, `C:\Users\me`, env, func(c string) bool { return c == wellKnown }); got != wellKnown {
		t.Fatalf("well-known exe over a shim: %s", got)
	}
	if got := lookCLIWith("windows", look, `C:\Users\me`, env, never); got != `C:\npm\claude.cmd` {
		t.Fatalf("shim as the last resort: %s", got)
	}
	if got := lookCLIWith("darwin", func(string) (string, error) { return "/usr/local/bin/claude", nil }, "/Users/me", env, never); got != "/usr/local/bin/claude" {
		t.Fatalf("unix: %s", got)
	}
}

// TestNonessentialTrafficDisabled (P-H1): every claude call the daemon makes
// runs with Claude Code's non-essential traffic (telemetry, error
// reporting, auto-update) disabled, whatever environment the daemon has.
func TestNonessentialTrafficDisabled(t *testing.T) {
	var got []string
	m, err := New(Config{DataDir: t.TempDir(), Version: "0.0.1", Env: []string{"PATH=/bin", "DISABLE_TELEMETRY=0"},
		Run: func(_ context.Context, env []string, _ string, _ ...string) ([]byte, error) {
			got = env
			return []byte("2.1.0 (Claude Code)\n"), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.run(context.Background(), "claude", "--version"); err != nil {
		t.Fatal(err)
	}
	for _, kv := range []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_TELEMETRY=1", "DISABLE_ERROR_REPORTING=1", "DISABLE_AUTOUPDATER=1", "PATH=/bin"} {
		if !slices.Contains(got, kv) {
			t.Errorf("env lacks %s: %v", kv, got)
		}
	}
	if slices.Contains(got, "DISABLE_TELEMETRY=0") {
		t.Errorf("the daemon's own DISABLE_TELEMETRY=0 survived: %v", got)
	}
}

// TestCLIVersionCached (P-H1): `claude --version` runs once per binary
// (path, size and mtime), not on every status check.
func TestCLIVersionCached(t *testing.T) {
	resetVersionCache()
	cli := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(cli, []byte("v1"), 0o700); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m, err := New(Config{DataDir: t.TempDir(), Version: "0.0.1", Env: []string{},
		Run: func(context.Context, []string, string, ...string) ([]byte, error) {
			calls++
			return []byte("2.1.0 (Claude Code)\n"), nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if v := m.cliVersion(context.Background(), cli); v != "2.1.0" {
			t.Fatalf("version %q", v)
		}
	}
	if calls != 1 {
		t.Fatalf("--version ran %d times", calls)
	}
	// A new binary (an auto-update) is asked again.
	if err := os.WriteFile(cli, []byte("v2 longer"), 0o700); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Minute)
	_ = os.Chtimes(cli, later, later)
	_ = m.cliVersion(context.Background(), cli)
	if calls != 2 {
		t.Fatalf("--version after a binary change ran %d times in all", calls)
	}
	if !strings.HasPrefix(m.cliVersion(context.Background(), cli), "2.") {
		t.Fatal("cached version lost")
	}
}

package claudeplugin

import (
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"testing"
)

func TestWellKnownCLIPaths(t *testing.T) {
	get := func(k string) string {
		return map[string]string{"APPDATA": `C:\Users\me\AppData\Roaming`, "LOCALAPPDATA": `C:\Users\me\AppData\Local`}[k]
	}
	mac := wellKnownCLIPaths("darwin", "/Users/me", get)
	for _, want := range []string{"/Users/me/.claude/local/claude", "/Users/me/.local/bin/claude", "/opt/homebrew/bin/claude", "/usr/local/bin/claude"} {
		if !slices.Contains(mac, filepath.FromSlash(want)) {
			t.Errorf("darwin list lacks %s: %v", want, mac)
		}
	}
	win := wellKnownCLIPaths("windows", `C:\Users\me`, get)
	if !slices.Contains(win, filepath.Join(`C:\Users\me\AppData\Roaming`, "npm", "claude.exe")) {
		t.Errorf("windows list lacks the npm dir: %v", win)
	}
}

// With an empty PATH (a launchd or systemd daemon) the CLI is still found in
// a well-known location, and a missing one is still ErrCLINotFound.
func TestCLIFoundOutsidePATH(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	m, err := New(Config{DataDir: t.TempDir(), Version: "0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".local", "bin")
	name := "claude"
	if goruntime.GOOS == "windows" {
		dir, name = filepath.Join(home, "AppData", "Roaming", "npm"), "claude.exe"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, name)
	if err := os.WriteFile(want, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := m.cli()
	if err != nil || got != want {
		t.Fatalf("cli() = %q, %v; want %q", got, err, want)
	}
}

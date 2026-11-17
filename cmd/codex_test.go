package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

func init() {
	// Command tests never find, let alone run, the developer's real codex:
	// the default client names a codex that does not exist.
	codexcli.CLIFallback = false
	missing := filepath.Join(os.TempDir(), "tally-cmd-tests-no-codex", "codex")
	newCodexClient = func(runtime.Paths) *codexcli.Client { return codexcli.New(codexcli.Config{CLI: missing}) }
}

// fakeCodexCLI answers `codex mcp get|add|remove` like Codex 0.169.0 from an
// in-memory table.
type fakeCodexCLI struct {
	servers map[string][]string // name → command, args...
	calls   []string
	homes   []string // CODEX_HOME of each call
	// vanish, when set, makes every call fail as if codex was uninstalled
	// after the lookup.
	vanish bool
}

func (f *fakeCodexCLI) run(_ context.Context, env []string, _, _ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	home := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok {
			home = v
		}
	}
	f.homes = append(f.homes, home)
	if f.vanish {
		return nil, codexcli.ErrCLINotFound
	}
	switch {
	case len(args) == 4 && args[1] == "get":
		argv, ok := f.servers[args[2]]
		if !ok {
			return nil, fmt.Errorf("exit status 1: Error: No MCP server named '%s' found.", args[2])
		}
		b, _ := json.Marshal(map[string]any{"name": args[2], "enabled": true, "disabled_reason": nil,
			"transport": map[string]any{"type": "stdio", "command": argv[0], "args": argv[1:], "env": nil, "env_vars": []string{}, "cwd": nil}})
		return b, nil
	case len(args) >= 5 && args[1] == "add" && args[3] == "--":
		f.servers[args[2]] = slices.Clone(args[4:])
		return []byte("Added global MCP server 'tally'.\n"), nil
	case len(args) == 3 && args[1] == "remove":
		delete(f.servers, args[2])
		return []byte("Removed global MCP server 'tally'.\n"), nil
	}
	return nil, fmt.Errorf("exit status 2: unsupported %q", args)
}

// withFakeCodex points the commands at a fake codex and returns it and an
// installed data dir (<data>/bin/tally exists, so it is the MCP command).
func withFakeCodex(t *testing.T) (*fakeCodexCLI, runtime.Paths) {
	t.Helper()
	f := &fakeCodexCLI{servers: map[string][]string{}}
	orig := newCodexClient
	t.Cleanup(func() { newCodexClient = orig })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The production client, with only the executable and the runner faked:
	// the Codex home and the lock are the real ones.
	newCodexClient = func(p runtime.Paths) *codexcli.Client {
		return codexsvc.NewClient(p, codexcli.Config{CLI: self, Run: f.run})
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := runtime.NewPaths(dir, exeSuffix())
	if err := os.MkdirAll(filepath.Dir(p.Bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Bin, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return f, p
}

func ourArgv(p runtime.Paths) []string { return []string{p.Bin, "mcp", "--data-dir", p.DataDir} }

func TestInstallCodex(t *testing.T) {
	ctx := context.Background()
	never := func(string) (bool, error) { t.Fatal("asked about our own entry"); return false, nil }

	t.Run("no codex", func(t *testing.T) {
		_, p := withFakeCodex(t)
		newCodexClient = func(runtime.Paths) *codexcli.Client {
			return codexcli.New(codexcli.Config{CLI: filepath.Join(t.TempDir(), "codex")})
		}
		var out bytes.Buffer
		installCodex(ctx, &out, p, claudeplugin.MCPOn, never)
		if got := out.String(); got != "Codex CLI not found; skipped registering tally's MCP server with Codex (`tally codex mcp on` does it later).\n" {
			t.Errorf("output %q", got)
		}
	})

	t.Run("register, then idempotent", func(t *testing.T) {
		f, p := withFakeCodex(t)
		var out bytes.Buffer
		installCodex(ctx, &out, p, claudeplugin.MCPOn, never)
		want := "mcp add tally -- " + strings.Join(ourArgv(p), " ")
		if !slices.Contains(f.calls, want) || !slices.Equal(f.servers["tally"], ourArgv(p)) {
			t.Fatalf("calls %q, servers %q", f.calls, f.servers)
		}
		if !strings.Contains(out.String(), "Registered tally's MCP server with Codex") || !strings.Contains(out.String(), codexNotice) {
			t.Errorf("output %q", out.String())
		}
		// Unknown mode (no daemon could say) registers too: on is the default.
		n := len(f.calls)
		out.Reset()
		installCodex(ctx, &out, p, claudeplugin.MCPUnknown, never)
		if len(f.calls) != n+1 || out.String() != "tally's MCP server is already registered with Codex.\n" {
			t.Errorf("reinstall: calls %q, output %q", f.calls[n:], out.String())
		}
	})

	t.Run("mcp off", func(t *testing.T) {
		f, p := withFakeCodex(t)
		var out bytes.Buffer
		installCodex(ctx, &out, p, claudeplugin.MCPOff, never)
		if len(f.servers) != 0 || !strings.Contains(out.String(), "so tally's MCP server was not registered with Codex") {
			t.Errorf("servers %q, output %q", f.servers, out.String())
		}
		f.servers["tally"] = ourArgv(p)
		out.Reset()
		installCodex(ctx, &out, p, claudeplugin.MCPOff, never)
		if !slices.Equal(f.servers["tally"], ourArgv(p)) || !strings.Contains(out.String(), "stays registered with Codex") {
			t.Errorf("servers %q, output %q", f.servers, out.String())
		}
	})

	t.Run("older tally command is replaced", func(t *testing.T) {
		f, p := withFakeCodex(t)
		f.servers["tally"] = []string{"/opt/homebrew/bin/tally", "mcp", "--data-dir", p.DataDir}
		var out bytes.Buffer
		installCodex(ctx, &out, p, claudeplugin.MCPOn, never)
		if !slices.Equal(f.servers["tally"], ourArgv(p)) {
			t.Errorf("servers %q, output %q", f.servers, out.String())
		}
	})

	t.Run("another server named tally", func(t *testing.T) {
		f, p := withFakeCodex(t)
		foreign := []string{"/usr/local/bin/other-tally", "serve"}
		f.servers["tally"] = foreign

		var out bytes.Buffer
		installCodex(ctx, &out, p, claudeplugin.MCPOn, nil) // not a terminal
		if !slices.Equal(f.servers["tally"], foreign) || !strings.Contains(out.String(), "Warning: Codex already has an MCP server named tally (/usr/local/bin/other-tally serve); left it as it is.") {
			t.Errorf("non-interactive: servers %q, output %q", f.servers, out.String())
		}

		var asked string
		out.Reset()
		installCodex(ctx, &out, p, claudeplugin.MCPOn, func(q string) (bool, error) { asked = q; return false, nil })
		if !slices.Equal(f.servers["tally"], foreign) || !strings.Contains(asked, "Replace it with tally's ("+p.Bin) || !strings.Contains(out.String(), "Left Codex's MCP server named tally as it is; `tally codex mcp on --replace` replaces it.") {
			t.Errorf("no: servers %q, asked %q, output %q", f.servers, asked, out.String())
		}

		out.Reset()
		installCodex(ctx, &out, p, claudeplugin.MCPOn, func(string) (bool, error) { return true, nil })
		if !slices.Equal(f.servers["tally"], ourArgv(p)) || !strings.Contains(out.String(), "Registered tally's MCP server with Codex") {
			t.Errorf("yes: servers %q, output %q", f.servers, out.String())
		}
	})
}

func TestUninstallCodex(t *testing.T) {
	ctx := context.Background()
	f, p := withFakeCodex(t)
	var out bytes.Buffer
	uninstallCodex(ctx, &out, p)
	if out.String() != "" {
		t.Errorf("absent: %q", out.String())
	}
	f.servers["tally"] = []string{"/usr/local/bin/other-tally", "serve"}
	uninstallCodex(ctx, &out, p)
	if _, ok := f.servers["tally"]; !ok || !strings.Contains(out.String(), "Left Codex's MCP server named tally alone") {
		t.Errorf("foreign: servers %q, output %q", f.servers, out.String())
	}
	f.servers["tally"] = ourArgv(p)
	out.Reset()
	uninstallCodex(ctx, &out, p)
	if _, ok := f.servers["tally"]; ok || out.String() != "Removed tally's MCP server from Codex.\n" {
		t.Errorf("ours: servers %q, output %q", f.servers, out.String())
	}

	newCodexClient = func(runtime.Paths) *codexcli.Client {
		return codexcli.New(codexcli.Config{CLI: filepath.Join(t.TempDir(), "codex")})
	}
	out.Reset()
	uninstallCodex(ctx, &out, p)
	if out.String() != "" {
		t.Errorf("no codex: %q", out.String())
	}
}

// codex found by the lookup but gone when it is run: Registration reports
// StateNoCLI with no server, which uninstall must not dereference.
func TestUninstallCodexVanished(t *testing.T) {
	f, p := withFakeCodex(t)
	f.vanish = true
	var out bytes.Buffer
	uninstallCodex(context.Background(), &out, p)
	if out.String() != "" || len(f.calls) != 1 {
		t.Errorf("output %q, calls %q", out.String(), f.calls)
	}
}

// Every command acts on the Codex home the daemon reads: the codex.home
// setting in the data dir's database, else $CODEX_HOME.
func TestCodexCommandsUseTheDaemonsHome(t *testing.T) {
	envHome := filepath.Join(t.TempDir(), "env-codex")
	t.Setenv("CODEX_HOME", envHome)
	f, p := withFakeCodex(t)
	ctx := context.Background()
	var out bytes.Buffer

	installCodex(ctx, &out, p, claudeplugin.MCPOn, nil)
	if len(f.homes) == 0 || slices.ContainsFunc(f.homes, func(h string) bool { return h != envHome }) {
		t.Fatalf("without the setting: CODEX_HOME %q, want %s", f.homes, envHome)
	}

	setHome := filepath.Join(t.TempDir(), "set-codex")
	storeSetting(t, p, "codex.home", setHome)
	f.homes = nil
	uninstallCodex(ctx, &out, p)
	if _, ok := f.servers["tally"]; ok {
		t.Fatalf("uninstall left the entry: %s", out.String())
	}
	if len(f.homes) == 0 || slices.ContainsFunc(f.homes, func(h string) bool { return h != setHome }) {
		t.Fatalf("with codex.home: CODEX_HOME %q, want %s", f.homes, setHome)
	}
	f.homes = nil
	if _, err := run(t, "codex", "status", "--data-dir", p.DataDir); err != nil {
		t.Fatal(err)
	}
	if len(f.homes) == 0 || f.homes[0] != setHome {
		t.Fatalf("codex status: CODEX_HOME %q, want %s", f.homes, setHome)
	}
	if _, err := os.Stat(codexcli.LockPath(p.DataDir)); err != nil {
		t.Errorf("add and remove did not take the Codex lock: %v", err)
	}
}

// storeSetting writes one setting into p's database, as the daemon would.
func storeSetting(t *testing.T, p runtime.Paths, key string, value any) {
	t.Helper()
	ctx := context.Background()
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, _ := projectors.Registry()
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	v, _ := json.Marshal(value)
	dr, err := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: key, Value: v},
		events.Meta{OccurredAt: time.Now(), Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
}

func TestCodexCommands(t *testing.T) {
	f, p := withFakeCodex(t)
	data := p.DataDir

	out, err := run(t, "codex", "status", "--data-dir", data)
	if err != nil || !strings.Contains(out, "codex:       mcp not registered") || !strings.Contains(out, "`tally codex mcp on` registers it") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	out, err = run(t, "codex", "mcp", "on", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Registered tally's MCP server with Codex ("+p.Bin+" mcp --data-dir "+data+")") || !slices.Equal(f.servers["tally"], ourArgv(p)) {
		t.Fatalf("on: %v %q\n%s", err, f.servers, out)
	}
	out, err = run(t, "codex", "mcp", "on", "--data-dir", data)
	if err != nil || !strings.Contains(out, "already registered") {
		t.Fatalf("on again: %v\n%s", err, out)
	}
	out, err = run(t, "codex", "status", "--json", "--data-dir", data)
	var st struct {
		State   string `json:"state"`
		Ours    bool   `json:"ours"`
		Command string `json:"command"`
		CLI     string `json:"cli"`
	}
	if err != nil || json.Unmarshal([]byte(out), &st) != nil || st.State != "registered" || !st.Ours || st.Command != p.Bin || st.CLI == "" {
		t.Fatalf("status --json: %v %+v\n%s", err, st, out)
	}
	out, err = run(t, "status", "--data-dir", data)
	if err != nil || !strings.Contains(out, "codex:          mcp registered\n") {
		t.Fatalf("tally status: %v\n%s", err, out)
	}
	out, err = run(t, "status", "--json", "--data-dir", data)
	if err != nil || !strings.Contains(out, `"codex_mcp": "registered"`) {
		t.Fatalf("tally status --json: %v\n%s", err, out)
	}
	out, err = run(t, "codex", "mcp", "off", "--data-dir", data)
	if _, ok := f.servers["tally"]; err != nil || ok || !strings.Contains(out, "Removed tally's MCP server from Codex") {
		t.Fatalf("off: %v\n%s", err, out)
	}

	// Somebody else's server named tally needs --replace, both ways.
	foreign := []string{"/usr/local/bin/other-tally", "serve"}
	f.servers["tally"] = foreign
	if _, err := run(t, "codex", "mcp", "on", "--data-dir", data); err == nil || !strings.Contains(err.Error(), "--replace") || !slices.Equal(f.servers["tally"], foreign) {
		t.Fatalf("on over a foreign server: %v", err)
	}
	if _, err := run(t, "codex", "mcp", "off", "--data-dir", data); err == nil || !slices.Equal(f.servers["tally"], foreign) {
		t.Fatalf("off on a foreign server: %v", err)
	}
	if _, err := run(t, "codex", "mcp", "on", "--replace", "--data-dir", data); err != nil || !slices.Equal(f.servers["tally"], ourArgv(p)) {
		t.Fatalf("on --replace: %v %q", err, f.servers)
	}

	// No codex at all.
	newCodexClient = func(runtime.Paths) *codexcli.Client {
		return codexcli.New(codexcli.Config{CLI: filepath.Join(t.TempDir(), "codex")})
	}
	if _, err := run(t, "codex", "mcp", "on", "--data-dir", data); !errors.Is(err, codexcli.ErrCLINotFound) {
		t.Fatalf("on without codex: %v", err)
	}
	out, err = run(t, "status", "--data-dir", data)
	if err != nil || !strings.Contains(out, "codex:          codex not found\n") {
		t.Fatalf("tally status without codex: %v\n%s", err, out)
	}
}

package install

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

// The fake claude CLI is this test binary copied to <dir>/claude(.exe): when
// the process is started under that name, init runs the emulator instead of
// the tests. It works the same on every OS (no shell scripts, no go build).
// State lives in the directory named by fakeClaudeStateEnv: argv.log records
// one line per call, state.json holds the marketplace and plugin.

const (
	fakeClaudeStateEnv = "TALLY_FAKE_CLAUDE_STATE"
	fakeClaudeBinEnv   = "TALLY_FAKE_CLAUDE_BIN"
)

func init() {
	base := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if base == "claude" && os.Getenv(fakeClaudeStateEnv) != "" {
		os.Exit(fakeClaude(os.Args[1:], os.Stdout, os.Stderr))
	}
}

type fakeClaudeState struct {
	Marketplace string `json:"marketplace"`
	Installed   bool   `json:"installed"`
	Enabled     bool   `json:"enabled"`
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// fakeClaude emulates the subcommands claudeplugin.CLIManager calls. Each call
// is logged with whether the tally binary existed at that moment.
func fakeClaude(args []string, stdout, stderr io.Writer) int {
	dir := os.Getenv(fakeClaudeStateEnv)
	bin := exists(os.Getenv(fakeClaudeBinEnv))
	line := fmt.Sprintf("%s bin=%t", strings.Join(args, " "), bin)
	if len(args) > 3 && args[0] == "plugin" && args[1] == "marketplace" && args[2] == "add" {
		// The rendered plugin must already be in place when it is registered.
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

// installFakeClaude copies the test binary to <tmp>/claude(.exe), puts that
// directory first on PATH and returns the state directory and a reader of the
// call log. bin is the tally binary whose existence each call records.
func installFakeClaude(t *testing.T, bin string) (state string, calls func() []string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"+exeSuffix()), src, 0o755); err != nil {
		t.Fatal(err)
	}
	state = t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(fakeClaudeStateEnv, state)
	t.Setenv(fakeClaudeBinEnv, bin)
	return state, func() []string {
		b, _ := os.ReadFile(filepath.Join(state, "argv.log"))
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

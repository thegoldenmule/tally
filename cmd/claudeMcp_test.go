package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// `tally claude mcp on|off|status` drive mcp.enabled through the daemon's
// settings API and report the rendered .mcp.json. The test daemon's plugin
// manager is a fake that renders nothing, so the test lays the file out
// itself where the real daemon would.
func TestClaudeMCPCommands(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data, _, _, db := startTestDaemon(t)
	old := mcpRenderWait
	mcpRenderWait = 100 * time.Millisecond
	t.Cleanup(func() { mcpRenderWait = old })
	p := runtime.NewPaths(data, exeSuffix())
	file := filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile))
	enabled := func() bool {
		t.Helper()
		s, err := settings.Load(context.Background(), db.ReadDB(), "off")
		if err != nil {
			t.Fatal(err)
		}
		return s.MCP.Enabled
	}
	want := func(out string, err error, parts ...string) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, s := range parts {
			if !strings.Contains(out, s) {
				t.Errorf("want %q in:\n%s", s, out)
			}
		}
	}

	out, err := runCLI(t, "claude", "mcp", "status", "--data-dir", data)
	want(out, err, "mcp: on, rendered: no", "MCP is on but .mcp.json is not rendered")

	out, err = runCLI(t, "claude", "mcp", "off", "--data-dir", data)
	want(out, err, "MCP is off: the Claude plugin no longer declares the tally server", "/reload-plugins")
	if enabled() {
		t.Fatal("mcp.enabled still true after off")
	}
	out, err = runCLI(t, "claude", "mcp", "status", "--data-dir", data)
	want(out, err, "mcp: off, rendered: no")

	// on, before the daemon has rendered: said so, not claimed.
	out, err = runCLI(t, "claude", "mcp", "on", "--data-dir", data)
	want(out, err, "has not rendered", "/reload-plugins")
	if !enabled() {
		t.Fatal("mcp.enabled false after on")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI(t, "claude", "mcp", "on", "--data-dir", data)
	want(out, err, "MCP is on: the Claude plugin declares the tally server ("+file+")", "sent to your Claude model provider")
	out, err = runCLI(t, "claude", "mcp", "status", "--data-dir", data)
	want(out, err, "mcp: on, rendered: yes", "file: "+file)

	// The plugin status prints the same line.
	out, _ = runCLI(t, "claude", "status", "--data-dir", data)
	want(out, nil, "mcp: on, rendered: yes")
}

// With no daemon, status reads the setting from the database and the
// CLI's plugin render cannot read it, so it keeps .mcp.json as it is.
func TestClaudeMCPWithoutDaemon(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data := t.TempDir()
	p := runtime.NewPaths(data, exeSuffix())
	out, err := runCLI(t, "claude", "mcp", "status", "--data-dir", data)
	if err != nil || !strings.Contains(out, "mcp: unknown, rendered: no") {
		t.Fatalf("%v\n%s", err, out)
	}
	if mode := mcpModeOf(context.Background(), p); mode != claudeplugin.MCPUnknown {
		t.Fatalf("mode %s", mode)
	}
	if _, err := cliMCPEnabled(p)(context.Background()); err == nil {
		t.Fatal("cliMCPEnabled read a setting with no daemon")
	}
	if got := installMCPNotice(context.Background(), p, true); got != mcpNotice {
		t.Errorf("notice with the setting unknown = %q", got)
	}
	if got := installMCPNotice(context.Background(), p, false); got != "" {
		t.Errorf("notice without the plugin = %q", got)
	}
}

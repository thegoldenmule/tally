package cmd

import (
	"bytes"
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
	// Nothing rendered and nobody to ask: no claim that Claude can read the
	// timesheet yet (`tally claude install` with no daemon).
	if got := installMCPNotice(context.Background(), p, true); got != mcpPendingNotice {
		t.Errorf("notice with the setting unknown, nothing rendered = %q", got)
	}
	if got := installMCPNotice(context.Background(), p, false); got != "" {
		t.Errorf("notice without the plugin = %q", got)
	}
	writeMCPFile(t, p)
	if got := installMCPNotice(context.Background(), p, true); got != mcpNotice {
		t.Errorf("notice with the setting unknown, rendered = %q", got)
	}
}

func writeMCPFile(t *testing.T, p runtime.Paths) string {
	t.Helper()
	file := filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// --no-mcp when the daemon's re-render is slow or fails: the setting is off,
// the install goes on with a warning, the install's own plugin render
// (reading "off" from the daemon) removes .mcp.json, and the line after the
// plugin step warns, with advice, if the file were still there.
func TestInstallNoMCPSlowRerender(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data, _, _, db := startTestDaemon(t) // its fake plugin manager never re-renders
	old := mcpRenderWait
	mcpRenderWait = 100 * time.Millisecond
	t.Cleanup(func() { mcpRenderWait = old })
	p := runtime.NewPaths(data, exeSuffix())
	file := writeMCPFile(t, p)
	ctx := context.Background()

	var out bytes.Buffer
	if err := installMCPOff(ctx, &out, p); err != nil {
		t.Fatalf("a slow re-render failed the install: %v", err)
	}
	if !strings.Contains(out.String(), "Warning: the daemon has not removed "+file) {
		t.Errorf("no warning: %q", out.String())
	}
	if s, err := settings.Load(ctx, db.ReadDB(), "off"); err != nil || s.MCP.Enabled {
		t.Fatalf("mcp.enabled after --no-mcp: %+v %v", s.MCP, err)
	}
	// Had step 4 not removed it, the line after the plugin step says so.
	got := installMCPNotice(ctx, p, true)
	if !strings.Contains(got, mcpOffNotice) || !strings.Contains(got, "Warning: MCP is off but .mcp.json is still rendered: run `tally restart`") {
		t.Errorf("notice with a stale .mcp.json = %q", got)
	}

	// Step 4: the CLI's render reads "off" from the daemon and removes it.
	exe := filepath.Join(t.TempDir(), "tally"+exeSuffix())
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := claudeplugin.New(claudeplugin.Config{DataDir: data, Version: "1.0.0", Exe: exe, MCPEnabled: cliMCPEnabled(p)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Render(ctx); err != nil {
		t.Fatal(err)
	}
	if claudeplugin.MCPRendered(p.ClaudeMarketplace) {
		t.Fatal("the install's render left .mcp.json while mcp.enabled is false")
	}
	if got := installMCPNotice(ctx, p, true); got != mcpOffNotice {
		t.Errorf("notice after the render = %q", got)
	}
	// A refused PUT is still an error.
	if err := installMCPOff(ctx, &out, runtime.NewPaths(t.TempDir(), exeSuffix())); err == nil {
		t.Error("--no-mcp with no daemon succeeded")
	}
}

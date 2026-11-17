/*
Copyright © 2026 tally contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
*/
package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update"
)

// mcpNotice is the line `tally install` prints after the plugin step while
// MCP is on (docs/MCP-PLAN.md §3, §7 item 5).
const mcpNotice = "Claude can read and edit your timesheet through MCP; what you ask about is sent to your Claude model provider. Turn it off with `tally claude mcp off`."

// mcpOffNotice replaces it while MCP is off (an earlier off is kept on
// reinstall).
const mcpOffNotice = "Claude's MCP access to your timesheet is off; turn it on with `tally claude mcp on`."

// mcpPendingNotice replaces it when no daemon could say whether MCP is on
// and nothing is rendered yet.
const mcpPendingNotice = "Claude's MCP access to your timesheet (on by default) takes effect once the tally daemon renders the plugin (`tally start`); what you ask about is then sent to your Claude model provider. Turn it off with `tally claude mcp off`."

// mcpReloadNote says when a changed .mcp.json takes effect.
const mcpReloadNote = "New Claude sessions pick this up; in a running session, run /reload-plugins."

// mcpRenderWait bounds how long on/off wait for the daemon's re-render
// (tests shorten it).
var mcpRenderWait = 10 * time.Second

// claudeMcpCmd groups the MCP switch (docs/MCP-PLAN.md §3): the
// mcp.enabled setting, which decides whether the plugin declares the
// `tally mcp` server (.mcp.json).
var claudeMcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Turn Claude's MCP access to your timesheet on or off",
	Long: "While the mcp.enabled setting is on (the default), the tally plugin declares the `tally mcp`\n" +
		"server, so Claude can read and edit your timesheet; what you ask about is sent to your Claude\n" +
		"model provider. `off` removes the server from the plugin and makes a running server refuse\n" +
		"every tool but status. The same switch is in the UI, under Settings → Integrations.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var claudeMcpOnCmd = &cobra.Command{
	Use:   "on",
	Short: "Let Claude read and edit your timesheet through MCP",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return switchMCP(cmd, true) },
}

var claudeMcpOffCmd = &cobra.Command{
	Use:   "off",
	Short: "Remove the MCP server from the Claude plugin",
	Args:  cobra.NoArgs,
	RunE:  func(cmd *cobra.Command, args []string) error { return switchMCP(cmd, false) },
}

var claudeMcpStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether MCP is on and whether the plugin declares it",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := claudePaths()
		if err != nil {
			return err
		}
		printMCPState(contextOf(cmd), cmd.OutOrStdout(), p, true)
		return nil
	},
}

func init() {
	claudeCmd.AddCommand(claudeMcpCmd)
	claudeMcpCmd.AddCommand(claudeMcpOnCmd, claudeMcpOffCmd, claudeMcpStatusCmd)
}

// switchMCP sets mcp.enabled through the daemon (started when it is not
// running), then waits for the daemon's re-render.
func switchMCP(cmd *cobra.Command, on bool) error {
	p, err := claudePaths()
	if err != nil {
		return err
	}
	ctx := contextOf(cmd)
	if _, err := startDaemon(ctx, p); err != nil {
		return fmt.Errorf("start the daemon: %w", err)
	}
	c, err := client.Connect(p)
	if err != nil {
		return err
	}
	if err := setMCPEnabled(ctx, c, on); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	file := filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile))
	rendered := waitMCPRendered(p.ClaudeMarketplace, on, mcpRenderWait)
	switch {
	case on && rendered:
		fmt.Fprintf(w, "MCP is on: the Claude plugin declares the tally server (%s).\n", file)
		fmt.Fprintln(w, "Claude can read and edit your timesheet; what you ask about is sent to your Claude model provider.")
	case on:
		fmt.Fprintf(w, "MCP is on, but the daemon has not rendered %s yet; check with `tally claude mcp status`.\n", file)
	case !rendered:
		fmt.Fprintln(w, "MCP is off: the Claude plugin no longer declares the tally server.")
		fmt.Fprintln(w, "A running server refuses every tool but status within 30 seconds.")
	default:
		fmt.Fprintf(w, "MCP is off, but the daemon has not removed %s yet; check with `tally claude mcp status`.\n", file)
	}
	fmt.Fprintln(w, mcpReloadNote)
	return nil
}

// setMCPEnabled sends PUT /api/settings {"mcp":{"enabled":on}}.
func setMCPEnabled(ctx context.Context, c *client.Client, on bool) error {
	body := map[string]any{"mcp": map[string]any{"enabled": on}}
	if err := c.DoJSON(ctx, http.MethodPut, "/api/settings", body, nil); err != nil {
		return fmt.Errorf("set mcp.enabled: %w", err)
	}
	return nil
}

// daemonMCPEnabled reads mcp.enabled from the daemon's settings.
func daemonMCPEnabled(ctx context.Context, c *client.Client) (bool, error) {
	var s struct {
		MCP *struct {
			Enabled bool `json:"enabled"`
		} `json:"mcp"`
	}
	if err := c.Do(ctx, http.MethodGet, "/api/settings", &s); err != nil {
		return false, err
	}
	if s.MCP == nil {
		return false, errors.New("the daemon's settings have no mcp group (an older daemon)")
	}
	return s.MCP.Enabled, nil
}

var errNoDaemon = errors.New("the daemon is not running")

// cliMCPEnabled is the plugin manager's MCPEnabled for CLI commands: it
// asks a running daemon and never starts one. With no daemon the render
// is MCPUnknown and leaves .mcp.json as it is (docs/MCP-PLAN.md §3).
func cliMCPEnabled(p runtime.Paths) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		c := daemonFor(ctx, p)
		if c == nil {
			return false, errNoDaemon
		}
		return daemonMCPEnabled(ctx, c)
	}
}

// mcpModeOf reads the setting for display: from a running daemon, else
// from the database (read-only), else unknown.
func mcpModeOf(ctx context.Context, p runtime.Paths) claudeplugin.MCPMode {
	if on, err := cliMCPEnabled(p)(ctx); err == nil {
		return claudeplugin.MCPModeOf(on)
	}
	if _, err := os.Stat(p.DB); err != nil {
		return claudeplugin.MCPUnknown
	}
	d, err := store.OpenReadOnly(ctx, p.DB)
	if err != nil {
		return claudeplugin.MCPUnknown
	}
	defer d.Close()
	s, err := settings.Load(ctx, d.ReadDB(), update.DefaultSource)
	if err != nil {
		return claudeplugin.MCPUnknown
	}
	return claudeplugin.MCPModeOf(s.MCP.Enabled)
}

// printMCPState prints "mcp: on|off|unknown, rendered: yes|no", with the
// file and advice when they disagree.
func printMCPState(ctx context.Context, w io.Writer, p runtime.Paths, withFile bool) {
	mode, rendered := mcpModeOf(ctx, p), claudeplugin.MCPRendered(p.ClaudeMarketplace)
	fmt.Fprintln(w, claudeplugin.MCPSummary(mode, rendered))
	if withFile && rendered {
		fmt.Fprintf(w, "file: %s\n", filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile)))
	}
	if a := claudeplugin.MCPAdvice(mode, rendered); a != "" {
		fmt.Fprintln(w, "  - "+a)
	}
}

// waitMCPRendered waits until .mcp.json under dir is present (want) or
// absent, at most timeout, and reports the final state.
func waitMCPRendered(dir string, want bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		got := claudeplugin.MCPRendered(dir)
		if got == want || time.Now().After(deadline) {
			return got
		}
		time.Sleep(50 * time.Millisecond)
	}
}

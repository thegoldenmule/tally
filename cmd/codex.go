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
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// codexNotice is printed once tally's MCP server is registered with Codex
// (docs/CODEX-PLAN.md §3.6).
const codexNotice = "Codex can read and edit your timesheet through MCP; what you ask about is sent to your Codex model provider. Remove it with `tally codex mcp off`."

// codexStatusTimeout bounds the codex call behind a status line.
const codexStatusTimeout = 10 * time.Second

// newCodexClient returns the codex CLI client the commands use for data
// directory p: it acts on the Codex home the daemon reads (the codex.home
// setting, else $CODEX_HOME, else ~/.codex) and locks MCP changes against
// the daemon (tests replace it, so they never find or run a real codex).
var newCodexClient = func(p runtime.Paths) *codexcli.Client { return codexsvc.NewClient(p, codexcli.Config{}) }

var (
	codexDataDir    string
	codexStatusJSON bool
	codexMcpReplace bool
)

// codexCmd groups tally's Codex commands. Codex activity is read from its
// session files with no setup; the only thing to manage is the MCP
// registration in Codex's own config, which tally changes only through
// `codex mcp add` and `codex mcp remove`.
var codexCmd = &cobra.Command{
	Use:   "codex",
	Short: "Manage tally's MCP server registration with the Codex CLI",
	Long: "tally reads Codex activity from Codex's session files; that needs no setup. These commands manage\n" +
		"the one thing tally adds to Codex: its MCP server, registered as `tally` with `codex mcp add`, which\n" +
		"lets Codex read and edit your timesheet. `tally install` registers it when codex is on PATH\n" +
		"(--no-codex skips it) and `tally uninstall` removes it.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
}

// codexStatusOutput is `tally codex status --json`.
type codexStatusOutput struct {
	CLI        string `json:"cli,omitempty"`
	MCPEnabled string `json:"mcp_enabled"`
	codexcli.Registration
}

var codexStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show whether tally's MCP server is registered with Codex",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := codexPaths()
		if err != nil {
			return err
		}
		ctx := contextOf(cmd)
		c := newCodexClient(p)
		r, err := c.Registration(ctx, p.DataDir, compose.InvokedExe())
		if err != nil {
			return err
		}
		out := codexStatusOutput{MCPEnabled: mcpModeOf(ctx, p).String(), Registration: r}
		out.CLI, _ = c.Path()
		w := cmd.OutOrStdout()
		if codexStatusJSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			return enc.Encode(out)
		}
		if out.CLI == "" {
			fmt.Fprintln(w, "codex CLI:   not found on PATH")
		} else {
			fmt.Fprintf(w, "codex CLI:   %s\n", out.CLI)
		}
		fmt.Fprintf(w, "codex:       %s\n", r.Summary())
		if r.Command != "" {
			fmt.Fprintf(w, "tally's:     %s %s\n", r.Command, joinArgs(r.Args))
		}
		fmt.Fprintf(w, "mcp setting: %s (mcp.enabled, shared with Claude)\n", out.MCPEnabled)
		if a := codexAdvice(r, mcpModeOf(ctx, p)); a != "" {
			fmt.Fprintln(w, "  - "+a)
		}
		return nil
	},
}

var codexMcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Register or remove tally's MCP server in Codex",
	Long: "`on` runs `codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>`, the same server the\n" +
		"Claude plugin declares; `off` runs `codex mcp remove tally`. Neither touches the mcp.enabled\n" +
		"setting, which `tally claude mcp on|off` and the UI's Settings → Integrations change for every\n" +
		"agent.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
}

var codexMcpOnCmd = &cobra.Command{
	Use:   "on",
	Short: "Register tally's MCP server with Codex",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := codexPaths()
		if err != nil {
			return err
		}
		ctx := contextOf(cmd)
		w := cmd.OutOrStdout()
		c := newCodexClient(p)
		r, err := c.Registration(ctx, p.DataDir, compose.InvokedExe())
		if err != nil {
			return err
		}
		switch {
		case r.State == codexcli.StateNoCLI:
			return codexcli.ErrCLINotFound
		case r.State == codexcli.StateRegistered:
			fmt.Fprintln(w, "tally's MCP server is already registered with Codex.")
		case r.State == codexcli.StateOther && !r.Ours && !codexMcpReplace:
			return fmt.Errorf("codex already has an MCP server named %s (%s); rerun with --replace to replace it",
				codexcli.ServerName, r.Server.CommandLine())
		default:
			if err := c.Register(ctx, r); err != nil {
				return err
			}
			fmt.Fprintf(w, "Registered tally's MCP server with Codex (%s %s).\n", r.Command, joinArgs(r.Args))
			fmt.Fprintln(w, codexNotice)
		}
		if mcpModeOf(ctx, p) == claudeplugin.MCPOff {
			fmt.Fprintln(w, codexOffNote)
		}
		fmt.Fprintln(w, "New Codex sessions pick this up.")
		return nil
	},
}

var codexMcpOffCmd = &cobra.Command{
	Use:   "off",
	Short: "Remove tally's MCP server from Codex",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := codexPaths()
		if err != nil {
			return err
		}
		ctx := contextOf(cmd)
		w := cmd.OutOrStdout()
		c := newCodexClient(p)
		r, err := c.Registration(ctx, p.DataDir, compose.InvokedExe())
		if err != nil {
			return err
		}
		switch {
		case r.State == codexcli.StateNoCLI:
			return codexcli.ErrCLINotFound
		case r.State == codexcli.StateAbsent:
			fmt.Fprintln(w, "tally's MCP server is not registered with Codex.")
		case !r.Ours && !codexMcpReplace:
			return fmt.Errorf("codex's MCP server named %s is not this install's (%s); rerun with --replace to remove it anyway",
				codexcli.ServerName, r.Server.CommandLine())
		default:
			if err := c.Unregister(ctx); err != nil {
				return err
			}
			fmt.Fprintln(w, "Removed tally's MCP server from Codex. New Codex sessions no longer load it.")
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(codexCmd)
	codexCmd.PersistentFlags().StringVar(&codexDataDir, "data-dir", "", "tally data directory (default $TALLY_DATA_DIR or the platform data dir)")
	codexCmd.AddCommand(codexStatusCmd, codexMcpCmd)
	codexMcpCmd.AddCommand(codexMcpOnCmd, codexMcpOffCmd)
	codexStatusCmd.Flags().BoolVar(&codexStatusJSON, "json", false, "print the status as JSON")
	for _, c := range []*cobra.Command{codexMcpOnCmd, codexMcpOffCmd} {
		c.Flags().BoolVar(&codexMcpReplace, "replace", false, "also replace or remove a server named tally that is not this install's")
	}
}

// codexPaths resolves the data layout of the codex subcommands; the data
// dir is absolute, since Codex stores it in its config.
func codexPaths() (runtime.Paths, error) {
	dir, err := claudeDataDirAbs(codexDataDir)
	if err != nil {
		return runtime.Paths{}, err
	}
	return runtime.NewPaths(dir, exeSuffix()), nil
}

// codexOffNote says what a Codex registration does while mcp.enabled is off.
const codexOffNote = "MCP access to your timesheet is off (mcp.enabled), so the server refuses every tool but status until `tally claude mcp on`."

// codexAdvice is the hint under `tally codex status`.
func codexAdvice(r codexcli.Registration, mode claudeplugin.MCPMode) string {
	switch {
	case r.State == codexcli.StateNoCLI:
		return "install Codex, then run `tally codex mcp on` to give it MCP access to your timesheet"
	case r.State == codexcli.StateAbsent && mode != claudeplugin.MCPOff:
		return "`tally codex mcp on` registers it"
	case r.State == codexcli.StateOther && r.Ours:
		return "`tally codex mcp on` points it at this install's binary"
	case r.State == codexcli.StateOther:
		return "another server uses the name tally; `tally codex mcp on --replace` replaces it"
	case r.State == codexcli.StateRegistered && mode == claudeplugin.MCPOff:
		return codexOffNote
	}
	return ""
}

// codexStatusLine is the `codex:` line of `tally status`: the registration
// summary, or why it is unknown.
func codexStatusLine(ctx context.Context, p runtime.Paths) (codexcli.State, string) {
	ctx, cancel := context.WithTimeout(ctx, codexStatusTimeout)
	defer cancel()
	r, err := newCodexClient(p).Registration(ctx, p.DataDir, compose.InvokedExe())
	if err != nil {
		return "unknown", fmt.Sprintf("unknown (%v)", err)
	}
	return r.State, r.Summary()
}

// installCodex is `tally install`'s Codex step: register tally's MCP server
// with Codex. mode is the mcp.enabled setting; ask confirms replacing a
// server named tally that is not this install's (nil when stdin is not a
// terminal: then it warns and leaves it). It never fails the install.
func installCodex(ctx context.Context, w io.Writer, p runtime.Paths, mode claudeplugin.MCPMode, ask func(string) (bool, error)) {
	c := newCodexClient(p)
	if !c.Available() {
		fmt.Fprintln(w, "Codex CLI not found; skipped registering tally's MCP server with Codex (`tally codex mcp on` does it later).")
		return
	}
	r, err := c.Registration(ctx, p.DataDir, compose.InvokedExe())
	if err != nil {
		fmt.Fprintf(w, "Warning: could not read Codex's MCP servers: %v\nRun `tally codex mcp on` to retry.\n", err)
		return
	}
	if mode == claudeplugin.MCPOff {
		if r.State == codexcli.StateRegistered || r.Ours {
			fmt.Fprintln(w, "tally's MCP server stays registered with Codex. "+codexOffNote+" `tally codex mcp off` removes it.")
		} else {
			fmt.Fprintln(w, "MCP access to your timesheet is off (mcp.enabled), so tally's MCP server was not registered with Codex; `tally claude mcp on`, then `tally codex mcp on`, registers it.")
		}
		return
	}
	switch {
	case r.State == codexcli.StateRegistered:
		fmt.Fprintln(w, "tally's MCP server is already registered with Codex.")
		return
	case r.State == codexcli.StateOther && !r.Ours:
		q := fmt.Sprintf("Codex already has an MCP server named %s (%s). Replace it with tally's (%s %s)?",
			codexcli.ServerName, r.Server.CommandLine(), r.Command, joinArgs(r.Args))
		if ask == nil {
			fmt.Fprintf(w, "Warning: Codex already has an MCP server named %s (%s); left it as it is. `tally codex mcp on --replace` replaces it.\n",
				codexcli.ServerName, r.Server.CommandLine())
			return
		}
		yes, err := ask(q)
		if err != nil || !yes {
			fmt.Fprintf(w, "Left Codex's MCP server named %s as it is; `tally codex mcp on --replace` replaces it.\n", codexcli.ServerName)
			return
		}
	}
	if err := c.Register(ctx, r); err != nil {
		fmt.Fprintf(w, "Warning: registering tally's MCP server with Codex failed: %v\nRun `tally codex mcp on` to retry.\n", err)
		return
	}
	fmt.Fprintln(w, "Registered tally's MCP server with Codex (codex mcp add "+codexcli.ServerName+").")
	fmt.Fprintln(w, codexNotice)
}

// uninstallCodex is `tally uninstall`'s Codex step: remove tally's MCP
// server from Codex when the entry is this install's. Without codex, or
// without the entry, it prints nothing. It never fails the uninstall.
func uninstallCodex(ctx context.Context, w io.Writer, p runtime.Paths) {
	c := newCodexClient(p)
	if !c.Available() {
		return
	}
	r, err := c.Registration(ctx, p.DataDir, compose.InvokedExe())
	switch {
	case err != nil:
		fmt.Fprintf(w, "Warning: could not read Codex's MCP servers (%v); if tally's is registered, remove it with:\n  codex mcp remove %s\n", err, codexcli.ServerName)
	case r.State == codexcli.StateAbsent, r.State == codexcli.StateNoCLI:
		// No entry, or codex vanished after Available: nothing to remove.
	case !r.Ours:
		fmt.Fprintf(w, "Left Codex's MCP server named %s alone: it runs %s, not this install.\n", codexcli.ServerName, r.Server.CommandLine())
	default:
		if err := c.Unregister(ctx); err != nil {
			fmt.Fprintf(w, "Warning: removing tally's MCP server from Codex failed: %v\nRemove it with:\n  codex mcp remove %s\n", err, codexcli.ServerName)
			return
		}
		fmt.Fprintln(w, "Removed tally's MCP server from Codex.")
	}
}

// joinArgs quotes args that hold spaces, for display.
func joinArgs(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t") {
			a = fmt.Sprintf("%q", a)
		}
		q[i] = a
	}
	return strings.Join(q, " ")
}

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
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
	"github.com/thegoldenmule/tally/internal/runtime/install"
	"github.com/thegoldenmule/tally/internal/runtime/pathenv"
	"github.com/thegoldenmule/tally/internal/runtime/winreg"
)

var (
	installDataDir  string
	installClaude   bool
	installNoClaude bool
	installNoOpen   bool
	installNoMCP    bool
	installNoCodex  bool
)

// newPluginManager returns the Claude plugin manager for a data directory:
// WP A's CLI manager. It emits no events (the CLI holds no store); the
// daemon's own manager re-renders and records status when it starts. The
// hooks run <data>/bin/tally once install has copied it there.
var newPluginManager = func(p runtime.Paths) claudeplugin.Manager {
	m, err := claudeplugin.New(claudeplugin.Config{DataDir: p.DataDir, Version: rootCmd.Version, Exe: compose.InvokedExe(), Actor: events.ActorCLI,
		MCPEnabled: cliMCPEnabled(p)})
	if err != nil {
		return install.UnavailablePlugin{}
	}
	return m
}

// installCmd copies the binary into the data directory, puts it on PATH,
// registers autostart, starts the daemon and sets up the Claude plugin.
var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Install tally: copy binary, register autostart, render the Claude plugin",
	Long: "Install tally for this user (no admin rights):\n" +
		"  1. copy this binary to <data>/bin and put that copy on PATH\n" +
		"     (Windows: user Path; macOS/Linux: ~/.local/bin symlink, or the line to add)\n" +
		"  2. register autostart (launchd agent / systemd user unit / Run key) and start the daemon\n" +
		"  3. render the Claude Code plugin and, if you agree, install it (--claude / --no-claude)\n" +
		"  4. when the codex CLI is on PATH, register the same MCP server with Codex (--no-codex skips it)\n" +
		"  5. open the UI\n" +
		"The plugin also lets Claude read and edit your timesheet through MCP (tally mcp); what you ask\n" +
		"about is sent to your Claude model provider. --no-mcp turns that off; `tally claude mcp on|off`\n" +
		"and the UI's Settings → Integrations change it later. A reinstall keeps an earlier off. While\n" +
		"it is off, the server is not registered with Codex either; `tally codex mcp on|off` manages\n" +
		"that entry.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if installClaude && installNoClaude {
			return errors.New("--claude and --no-claude are mutually exclusive")
		}
		p, err := resolvePaths(installDataDir)
		if err != nil {
			return err
		}
		in, err := newInstaller(cmd, p)
		if err != nil {
			return err
		}
		switch {
		case installClaude:
			in.Claude = install.ClaudeYes
		case installNoClaude:
			in.Claude = install.ClaudeNo
		case !isTerminal(os.Stdin):
			in.Claude = install.ClaudeNo
			fmt.Fprintln(cmd.OutOrStdout(), "Not a terminal: skipping the Claude plugin question (use --claude to install it).")
		}
		if installNoOpen {
			in.Open = nil
		}
		if installNoMCP {
			in.MCPOff = func(ctx context.Context) error { return installMCPOff(ctx, cmd.OutOrStdout(), p) }
		}
		in.MCPNotice = func(ctx context.Context, installed bool) string { return installMCPNotice(ctx, p, installed) }
		if !installNoCodex {
			var ask func(string) (bool, error)
			if isTerminal(os.Stdin) {
				ask = in.Confirm
			}
			in.Codex = func(ctx context.Context) { installCodex(ctx, cmd.OutOrStdout(), p, mcpModeOf(ctx, p), ask) }
		}
		return in.Install(contextOf(cmd))
	},
}

// newInstaller wires the real system into an install.Installer.
func newInstaller(cmd *cobra.Command, p runtime.Paths) (*install.Installer, error) {
	env, err := autostart.DefaultEnv()
	if err != nil {
		return nil, err
	}
	var (
		m      autostart.Manager
		all    []autostart.Manager
		editor pathenv.Editor
	)
	if dir := os.Getenv(install.EnvDryRun); dir != "" {
		// Dry run (lifecycle test, manual rehearsal): render the autostart
		// registration and the Windows Path edit into dir, touch nothing real.
		if m, all, editor, err = install.DryRun(dir, env.Home, os.Getenv("PATH")); err != nil {
			return nil, err
		}
	} else {
		if m, err = autostart.For(env); err != nil {
			return nil, err
		}
		all = autostart.All(env)
		editor = pathenv.Symlink{Home: env.Home, PATH: os.Getenv("PATH")}
		if goruntime.GOOS == "windows" {
			editor = pathenv.Registry{Open: winreg.OpenCurrentUser, Broadcast: winreg.BroadcastEnvironmentChange, Expand: expandWindowsEnv}
		}
	}
	out := cmd.OutOrStdout()
	in := &install.Installer{
		Paths:        p,
		Source:       currentExe(),
		Autostart:    m,
		AutostartAll: all,
		PathEditor:   editor,
		Plugin:       newPluginManager(p),
		Out:          out,
		Running:      func() bool { return install.IsRunning(p) },
		StopDaemon:   func(ctx context.Context) error { return install.StopDaemon(ctx, p) },
		SpawnDaemon:  func(context.Context) error { return install.SpawnDaemon(p, p.Bin) },
		WaitReady:    func(ctx context.Context) (string, error) { return install.WaitReady(ctx, p) },
		Open:         func(ctx context.Context) error { return openUI(ctx, out, p, false, false, 0) },
		Confirm:      func(q string) (bool, error) { return confirm(cmd.InOrStdin(), out, q) },
		RemoveLater:  install.RemoveLater,
		LockPlugin:   func(ctx context.Context) (func(), error) { return lockPluginFile(ctx, p.DataDir) },
	}
	return in, nil
}

// installMCPOff is --no-mcp: the daemon is up at this step, so set
// mcp.enabled to false through it and give its re-render a moment to remove
// .mcp.json. Only a refused PUT is an error. A slow or failed re-render is a
// warning: the setting is off, the install's own render (step 4) reads it
// and removes the file, and installMCPNotice checks the result afterwards.
func installMCPOff(ctx context.Context, w io.Writer, p runtime.Paths) error {
	c := daemonFor(ctx, p)
	if c == nil {
		return errNoDaemon
	}
	if err := setMCPEnabled(ctx, c, false); err != nil {
		return err
	}
	if waitMCPRendered(p.ClaudeMarketplace, false, mcpRenderWait) {
		fmt.Fprintf(w, "Warning: the daemon has not removed %s yet; the plugin render below removes it.\n",
			filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile)))
	}
	return nil
}

// installMCPNotice is what follows the plugin step (and `tally claude
// install`). With the plugin installed: the MCP notice while .mcp.json is
// rendered; how to turn MCP on while it is off (an earlier off is kept on
// reinstall); with the setting unknown and nothing rendered (no daemon),
// that it takes effect once the daemon renders the plugin. In every case a
// warning with advice when the setting and the rendered file disagree.
func installMCPNotice(ctx context.Context, p runtime.Paths, pluginInstalled bool) string {
	mode, rendered := mcpModeOf(ctx, p), claudeplugin.MCPRendered(p.ClaudeMarketplace)
	var lines []string
	if pluginInstalled {
		switch {
		case mode == claudeplugin.MCPOff:
			lines = append(lines, mcpOffNotice)
		case rendered:
			lines = append(lines, mcpNotice)
		case mode == claudeplugin.MCPUnknown:
			lines = append(lines, mcpPendingNotice)
		}
	}
	if a := claudeplugin.MCPAdvice(mode, rendered); a != "" {
		lines = append(lines, "Warning: "+a)
	}
	return strings.Join(lines, "\n")
}

// expandWindowsEnv expands %VAR% references the way the Windows shell does.
func expandWindowsEnv(s string) string {
	var b strings.Builder
	for {
		i := strings.IndexByte(s, '%')
		if i < 0 {
			break
		}
		j := strings.IndexByte(s[i+1:], '%')
		if j < 0 {
			break
		}
		name := s[i+1 : i+1+j]
		b.WriteString(s[:i])
		if v, ok := os.LookupEnv(name); ok && name != "" {
			b.WriteString(v)
		} else {
			b.WriteString(s[i : i+j+2])
		}
		s = s[i+j+2:]
	}
	b.WriteString(s)
	return b.String()
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// confirm asks a yes/no question; anything but y/yes is no.
func confirm(in io.Reader, out io.Writer, q string) (bool, error) {
	fmt.Fprintf(out, "%s [y/N] ", q)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

func init() {
	rootCmd.AddCommand(installCmd)
	addDataDirFlag(installCmd, &installDataDir)
	installCmd.Flags().BoolVar(&installClaude, "claude", false, "install the Claude Code plugin without asking")
	installCmd.Flags().BoolVar(&installNoClaude, "no-claude", false, "do not install the Claude Code plugin (it is still rendered)")
	installCmd.Flags().BoolVar(&installNoOpen, "no-open", false, "do not open the UI at the end")
	installCmd.Flags().BoolVar(&installNoMCP, "no-mcp", false, "turn off Claude's MCP access to your timesheet (sets mcp.enabled to false)")
	installCmd.Flags().BoolVar(&installNoCodex, "no-codex", false, "do not register tally's MCP server with Codex")
}

// Package install implements `tally install` and `tally uninstall`
// (PLAN.md §10.3). Every side effect goes through an injected dependency
// (autostart manager, PATH editor, Claude plugin manager, daemon control,
// browser), so the full round trip is tested with fakes, temp data
// directories and temp homes.
//
// Install:
//  1. stop a daemon that is already running (it may be an unsupervised or
//     older one, and Windows cannot replace a running binary), then copy the
//     running binary to <data>/bin/tally (temp file, then rename);
//  2. put the installed copy on PATH;
//  3. register autostart and start the daemon (through the service manager
//     when it is supervised, otherwise detached); with --no-mcp, turn
//     Claude's MCP access off through it;
//  4. render the Claude plugin (steps 4 and 5 hold claude-plugin.lock; the
//     install question is asked before it is taken);
//  5. install it into Claude Code if the user agrees (or --claude/--no-claude),
//     then print the one-line MCP notice; then register tally's MCP server
//     with Codex when its CLI is on PATH (--no-codex skips it);
//  6. print the UI URL and open it.
//
// Uninstall reverses it, uninstalling the Claude plugin first so hooks never
// point at a missing binary, then removing the Codex registration.
package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/autostart"
	"github.com/thegoldenmule/tally/internal/runtime/pathenv"
)

// ClaudeChoice says whether to install the plugin into Claude Code.
type ClaudeChoice int

// ClaudeChoice values.
const (
	// ClaudeAsk asks through Confirm (interactive).
	ClaudeAsk ClaudeChoice = iota
	// ClaudeYes installs without asking (--claude).
	ClaudeYes
	// ClaudeNo only renders the plugin (--no-claude).
	ClaudeNo
)

// Installer holds the dependencies of install and uninstall.
type Installer struct {
	Paths runtime.Paths
	// Source is the running binary, copied to Paths.Bin.
	Source string
	// Autostart is the mechanism to register.
	Autostart autostart.Manager
	// AutostartAll are every mechanism that may hold a registration, for
	// uninstall (default: just Autostart).
	AutostartAll []autostart.Manager
	PathEditor   pathenv.Editor
	Plugin       claudeplugin.Manager
	Out          io.Writer

	// Running reports whether a daemon for Paths is running.
	Running func() bool
	// StopDaemon stops a running daemon and waits for it to exit.
	StopDaemon func(ctx context.Context) error
	// SpawnDaemon starts the daemon from Paths.Bin, unsupervised.
	SpawnDaemon func(ctx context.Context) error
	// WaitReady waits until the daemon answers and returns its URL.
	WaitReady func(ctx context.Context) (string, error)
	// Open opens the UI in a browser (what `tally open` does); nil skips it.
	Open func(ctx context.Context) error

	Claude  ClaudeChoice
	Confirm func(question string) (bool, error)

	// MCPOff, when set, turns Claude's MCP access off (`--no-mcp`,
	// docs/MCP-PLAN.md §3) once the daemon is up and before the plugin is
	// rendered or installed, so no Claude session ever sees the server. It
	// fails only when the setting could not be changed, and that stops the
	// install there; a slow daemon re-render is the hook's warning to print,
	// since the plugin render below reads the setting and removes the file.
	MCPOff func(ctx context.Context) error
	// MCPNotice, when set, returns the line printed after the plugin step;
	// pluginInstalled says whether this run installed the plugin into
	// Claude Code. "" prints nothing.
	MCPNotice func(ctx context.Context, pluginInstalled bool) string
	// LockPlugin, when set, takes claude-plugin.lock around the plugin
	// render and install (steps 4 and 5), the lock the `tally claude`
	// commands, the daemon's UI actions and its MCP re-render take. It is
	// taken after MCPOff, which waits for that re-render. An error (another
	// plugin action keeps the lock) skips both steps with a warning.
	LockPlugin func(ctx context.Context) (unlock func(), err error)

	// Codex, when set, registers tally's MCP server with Codex after the
	// plugin step (docs/CODEX-PLAN.md §3.6). It prints its own lines and
	// never fails the install: a missing codex CLI is one informational
	// line, a failed registration a warning. Nil skips it (--no-codex).
	Codex func(ctx context.Context)
	// CodexUninstall, when set, removes tally's MCP server from Codex on
	// uninstall, right after the Claude plugin and while the binary it runs
	// still exists. Like Codex it prints its own lines and never fails.
	CodexUninstall func(ctx context.Context)

	// RemoveLater deletes dir after this process exits (Windows cannot
	// delete a running executable). Nil removes immediately.
	RemoveLater func(dir string) error
}

func (in *Installer) printf(format string, a ...any) {
	if in.Out != nil {
		fmt.Fprintf(in.Out, format, a...)
	}
}

func (in *Installer) spec() autostart.Spec {
	return autostart.Spec{Exe: in.Paths.Bin, DataDir: in.Paths.DataDir}
}

// Install runs the install steps. It is idempotent: running it again
// refreshes the binary and the registrations.
func (in *Installer) Install(ctx context.Context) error {
	p := in.Paths
	if err := runtime.EnsureDirs(p); err != nil {
		return err
	}
	if _, err := runtime.LoadOrCreateToken(p); err != nil {
		return err
	}

	// 1. Binary.
	if in.Running != nil && in.Running() {
		in.printf("Stopping the running daemon…\n")
		if err := in.StopDaemon(ctx); err != nil {
			return fmt.Errorf("stop the running daemon: %w", err)
		}
	}
	copied, err := copyBinary(in.Source, p.Bin)
	if err != nil {
		return fmt.Errorf("install binary: %w", err)
	}
	if copied {
		in.printf("Installed %s\n", p.Bin)
	} else {
		in.printf("Running from %s already\n", p.Bin)
	}

	// 2. PATH.
	res, err := in.PathEditor.Add(filepath.Dir(p.Bin), p.Bin)
	if err != nil {
		return fmt.Errorf("PATH setup: %w", err)
	}
	in.printf("%s\n", res.Note)

	// 3. Autostart, then start.
	notes, err := in.Autostart.Install(in.spec())
	if err != nil {
		return fmt.Errorf("register autostart (%s): %w", in.Autostart.Kind(), err)
	}
	in.printf("Registered autostart (%s): %s\n", in.Autostart.Kind(), in.Autostart.Location())
	for _, n := range notes {
		in.printf("Note: %s\n", n)
	}
	if in.Autostart.Supervised() {
		err = in.Autostart.Start()
	} else {
		err = in.SpawnDaemon(ctx)
	}
	if err != nil {
		return fmt.Errorf("start the daemon: %w", err)
	}
	url, err := in.WaitReady(ctx)
	if err != nil {
		return err
	}
	if in.MCPOff != nil {
		if err := in.MCPOff(ctx); err != nil {
			return fmt.Errorf("turn off Claude's MCP access (--no-mcp): %w", err)
		}
		in.printf("Turned off Claude's MCP access (mcp.enabled = false)\n")
	}

	// Steps 4 and 5 run under the plugin lock. The question comes first, so
	// the lock is never held while the user thinks.
	yes := in.Claude == ClaudeYes
	if in.Claude == ClaudeAsk && in.Confirm != nil {
		if yes, err = in.Confirm("Install the tally plugin into Claude Code (user scope)?"); err != nil {
			return err
		}
	}
	unlock := func() {}
	if in.LockPlugin != nil {
		u, lerr := in.LockPlugin(ctx)
		if lerr != nil {
			in.printf("Warning: %v\nThe Claude plugin was neither rendered nor installed; run `tally claude repair` when that action finishes.\n", lerr)
			yes, err = false, lerr
		} else {
			unlock = u
		}
	}

	// 4. Render the plugin.
	if err == nil {
		var r claudeplugin.RenderResult
		if r, err = in.Plugin.Render(ctx); err != nil {
			in.printf("Warning: could not render the Claude plugin: %v\n", err)
		} else {
			in.printf("Rendered the Claude plugin %s at %s\n", r.Version, r.Path)
		}
	}

	// 5. Install it into Claude Code.
	installed := false
	if err == nil {
		if yes {
			switch err := in.Plugin.Install(ctx); {
			case errors.Is(err, claudeplugin.ErrCLINotFound):
				in.printf("The claude CLI is not on PATH. Install the plugin later with:\n%s", manualInstall(p))
			case err != nil:
				in.printf("Warning: installing the Claude plugin failed: %v\nRun `tally claude repair` to retry.\n", err)
			default:
				installed = true
				in.printf("Installed the Claude plugin %s\n", claudeplugin.PluginID)
			}
		} else {
			in.printf("Skipped the Claude plugin. Install it later with `tally claude install`.\n")
		}
	}
	unlock()
	if in.MCPNotice != nil {
		if line := in.MCPNotice(ctx, installed); line != "" {
			in.printf("%s\n", line)
		}
	}
	if in.Codex != nil {
		in.Codex(ctx)
	}

	// 6. UI.
	in.printf("tally is running at %s\n", url)
	if in.Open != nil {
		if err := in.Open(ctx); err != nil {
			in.printf("Could not open a browser (%v); run `tally open`.\n", err)
		}
	}
	return nil
}

func manualInstall(p runtime.Paths) string {
	return fmt.Sprintf("  claude plugin marketplace add %q --scope user\n  claude plugin install %s --scope user -y\n", p.ClaudeMarketplace, claudeplugin.PluginID)
}

// Uninstall reverses Install. With purge it also deletes the data directory
// (events, settings, backups); otherwise only <data>/bin goes.
func (in *Installer) Uninstall(ctx context.Context, purge bool) error {
	p := in.Paths

	// 1. Claude plugin first: hooks must never point at a missing binary.
	switch err := in.Plugin.Uninstall(ctx); {
	case errors.Is(err, claudeplugin.ErrCLINotFound):
		in.printf("The claude CLI is not on PATH; if the tally plugin is installed, remove it with:\n  claude plugin uninstall %s -s user -y\n  claude plugin marketplace remove %s --scope user\n", claudeplugin.PluginID, claudeplugin.MarketplaceName)
	case err != nil:
		return fmt.Errorf("uninstall the Claude plugin (nothing else was removed): %w", err)
	default:
		in.printf("Uninstalled the Claude plugin (Claude Code keeps its cache under ~/.claude/plugins/cache/%s).\n", claudeplugin.MarketplaceName)
	}
	if in.CodexUninstall != nil {
		in.CodexUninstall(ctx)
	}

	// 2. Autostart (this also stops a supervised daemon).
	all := in.AutostartAll
	if len(all) == 0 && in.Autostart != nil {
		all = []autostart.Manager{in.Autostart}
	}
	for _, m := range all {
		ok, err := m.Installed()
		if err != nil {
			return fmt.Errorf("check autostart (%s): %w", m.Kind(), err)
		}
		if !ok {
			continue
		}
		if err := m.Uninstall(); err != nil {
			return fmt.Errorf("remove autostart (%s): %w", m.Kind(), err)
		}
		in.printf("Removed autostart (%s)\n", m.Kind())
	}

	// 3. Daemon.
	if in.Running != nil && in.Running() {
		if err := in.StopDaemon(ctx); err != nil {
			return fmt.Errorf("stop the daemon: %w", err)
		}
		in.printf("Stopped the daemon\n")
	}

	// 4. PATH.
	if err := in.PathEditor.Remove(filepath.Dir(p.Bin), p.Bin); err != nil {
		return fmt.Errorf("PATH cleanup: %w", err)
	}

	// 5. Files.
	target := filepath.Dir(p.Bin)
	if purge {
		target = p.DataDir
	}
	if err := in.remove(target); err != nil {
		return err
	}
	if purge {
		in.printf("Deleted %s\n", p.DataDir)
	} else {
		in.printf("Removed %s; your data stays in %s (use --purge-data to delete it).\n", target, p.DataDir)
	}
	return nil
}

// remove deletes dir now, or after exit when the running binary lives in it
// on Windows.
func (in *Installer) remove(dir string) error {
	if goruntime.GOOS == "windows" && in.RemoveLater != nil && inside(in.Source, dir) {
		in.printf("%s will be deleted a few seconds after this command exits.\n", dir)
		return in.RemoveLater(dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("delete %s: %w", dir, err)
	}
	return nil
}

func inside(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// copyBinary copies src to dst via a temp file and rename (never in place:
// on macOS that avoids code-signature kills, PLAN.md §12.3). It reports
// false when src already is dst.
func copyBinary(src, dst string) (bool, error) {
	if same, _ := sameFile(src, dst); same {
		return false, nil
	}
	in, err := os.Open(src)
	if err != nil {
		return false, err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tally-install-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Chmod(0o755); err != nil && goruntime.GOOS != "windows" {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return false, err
	}
	return true, nil
}

func sameFile(a, b string) (bool, error) {
	fa, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	fb, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(fa, fb), nil
}

// RunningFromInstall reports whether exe is the installed binary of p. CLI
// commands warn when it is not: the downloaded copy never self-updates.
func RunningFromInstall(p runtime.Paths, exe string) bool {
	same, err := sameFile(exe, p.Bin)
	return err == nil && same
}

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
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"tally/internal/claudeplugin"
	"tally/internal/events"
	"tally/internal/runtime"
)

// claudeDataDir is the --data-dir flag of the claude subcommands.
var claudeDataDir string

// claudeCmd groups the Claude Code plugin commands (PLAN.md §11). They drive
// the claude CLI directly; with no daemon involved they record no events
// (the daemon's own manager emits integration.* events).
var claudeCmd = &cobra.Command{
	Use:   "claude",
	Short: "Manage the Claude Code plugin",
	Long: "Install, inspect, repair or uninstall tally's Claude Code plugin (tally@tally-local, user scope).\n" +
		"The plugin is a generated local marketplace in <data>/claude-marketplace; Claude Code loads it in place.",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(claudeCmd)
	claudeCmd.PersistentFlags().StringVar(&claudeDataDir, "data-dir", "", "tally data directory (default $TALLY_DATA_DIR or the platform data dir)")
}

// claudeManager builds the real plugin manager for the CLI commands.
func claudeManager() (*claudeplugin.CLIManager, error) {
	dir, err := resolveDataDir(claudeDataDir)
	if err != nil {
		return nil, err
	}
	version := rootCmd.Version
	if version == "" {
		version = "dev"
	}
	return claudeplugin.New(claudeplugin.Config{DataDir: dir, Version: version, Actor: events.ActorCLI})
}

// resolveDataDir returns flag, else $TALLY_DATA_DIR, else the runtime
// default, made absolute: the rendered hooks get it as --data-dir, and a
// relative path would make them write relative to Claude's cwd.
func resolveDataDir(flag string) (string, error) {
	dir, err := rawDataDir(flag)
	if err != nil {
		return "", err
	}
	return filepath.Abs(dir)
}

func rawDataDir(flag string) (dir string, err error) {
	if flag != "" {
		return flag, nil
	}
	if env := os.Getenv(runtime.EnvDataDir); env != "" {
		return env, nil
	}
	defer func() {
		if recover() != nil {
			dir, err = "", errors.New("cannot determine the data directory: pass --data-dir or set TALLY_DATA_DIR")
		}
	}()
	return runtime.ResolveDataDir("")
}

// explainNoCLI prints the manual commands for this action when claude is
// not on PATH.
func explainNoCLI(cmd *cobra.Command, commands []string, err error) error {
	if !errors.Is(err, claudeplugin.ErrCLINotFound) {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), "The claude CLI was not found on PATH. Run these commands yourself:")
	for _, c := range commands {
		fmt.Fprintln(cmd.OutOrStdout(), "  "+c)
	}
	return err
}

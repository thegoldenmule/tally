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

	"github.com/spf13/cobra"
)

var (
	uninstallDataDir string
	uninstallPurge   bool
	uninstallYes     bool
)

// uninstallCmd reverses install, removing the Claude plugin first.
var uninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Reverse install",
	Long: "Reverse `tally install`: uninstall the Claude Code plugin first (so hooks never point at a\n" +
		"missing binary), remove tally's MCP server from Codex, remove autostart, stop the daemon,\n" +
		"undo the PATH setup and delete\n" +
		"<data>/bin. --purge-data also deletes the data directory (all events and settings).",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(uninstallDataDir)
		if err != nil {
			return err
		}
		if uninstallPurge && !uninstallYes {
			ok, err := confirm(cmd.InOrStdin(), cmd.OutOrStdout(), fmt.Sprintf("Delete %s and every event, entry and setting in it?", p.DataDir))
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("uninstall cancelled")
			}
		}
		in, err := newInstaller(cmd, p)
		if err != nil {
			return err
		}
		in.CodexUninstall = func(ctx context.Context) { uninstallCodex(ctx, cmd.OutOrStdout(), p) }
		return in.Uninstall(contextOf(cmd), uninstallPurge)
	},
}

func init() {
	rootCmd.AddCommand(uninstallCmd)
	addDataDirFlag(uninstallCmd, &uninstallDataDir)
	uninstallCmd.Flags().BoolVar(&uninstallPurge, "purge-data", false, "also delete the data directory")
	uninstallCmd.Flags().BoolVarP(&uninstallYes, "yes", "y", false, "do not ask before --purge-data")
}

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
	"fmt"

	"github.com/spf13/cobra"

	"tally/internal/claudeplugin"
)

// claudeInstallCmd renders the marketplace and installs the plugin with the
// claude CLI at user scope (PLAN.md §11.2).
var claudeInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install the Claude plugin",
	RunE: func(cmd *cobra.Command, args []string) error {
		if c := claudeDaemon(cmd); c != nil { // the daemon runs: it owns the plugin lifecycle
			if _, err := claudeAction(cmd, c, "install"); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Installed %s (scope %s).\nNew Claude Code sessions record activity; running sessions pick it up when they restart.\n",
				claudeplugin.PluginID, claudeplugin.Scope)
			return nil
		}
		m, err := claudeManager()
		if err != nil {
			return err
		}
		if err := m.Install(cmd.Context()); err != nil {
			return explainNoCLI(cmd, claudeplugin.ManualInstallCommands(m.MarketplaceDir()), err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Installed %s (scope %s) from %s.\nNew Claude Code sessions record activity; running sessions pick it up when they restart.\n",
			claudeplugin.PluginID, claudeplugin.Scope, m.MarketplaceDir())
		return nil
	},
}

func init() {
	claudeCmd.AddCommand(claudeInstallCmd)
}

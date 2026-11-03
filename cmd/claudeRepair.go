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

// claudeRepairCmd re-renders the plugin, re-adds the marketplace,
// reinstalls when needed and enables the plugin (PLAN.md §11.4).
var claudeRepairCmd = &cobra.Command{
	Use:   "repair",
	Short: "Repair the Claude plugin install",
	RunE: func(cmd *cobra.Command, args []string) error {
		if c := claudeDaemon(cmd); c != nil { // the daemon runs: it owns the plugin lifecycle
			s, err := claudeAction(cmd, c, "repair")
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Repaired; health is %s.\n", s.Health)
			for _, a := range s.Advice {
				fmt.Fprintln(cmd.OutOrStdout(), "  - "+a)
			}
			return nil
		}
		m, err := claudeManager()
		if err != nil {
			return err
		}
		if err := m.Repair(cmd.Context()); err != nil {
			return explainNoCLI(cmd, claudeplugin.ManualRepairCommands(m.MarketplaceDir()), err)
		}
		s, err := m.Status(cmd.Context())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Repaired; health is %s.\n", s.Health)
		for _, a := range s.Advice {
			fmt.Fprintln(cmd.OutOrStdout(), "  - "+a)
		}
		return nil
	},
}

func init() {
	claudeCmd.AddCommand(claudeRepairCmd)
}

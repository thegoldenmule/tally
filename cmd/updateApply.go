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
	"os"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/update"
)

// updateApplyCmd downloads, verifies and installs the newest release.
var updateApplyCmd = &cobra.Command{
	Use:   "apply",
	Short: "Apply an available update",
	Long: "Download the newest release, verify its minisign signature and SHA-256, and replace\n" +
		"<data>/bin/tally by rename (the old binary is kept as bin/tally.prev).",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if c := updateDaemon(cmd); c != nil { // the daemon runs: it downloads, applies and restarts itself
			st, err := updateAction(cmd, c, "apply")
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Update to %s is %s; the daemon restarts itself to finish it (tally status shows the new version).\n",
				st.LatestVersion, st.State)
			return nil
		}
		u, p, err := newUpdater()
		if err != nil {
			return err
		}
		if exe, err := os.Executable(); err == nil && !sameFile(exe, p.Bin) {
			cmd.PrintErrf("note: this command runs from %s, not the installed %s\n", exe, p.Bin)
		}
		st, err := u.Apply(cmd.Context(), update.ApplyOptions{})
		if err != nil {
			return err
		}
		printApplied(cmd, st)
		return nil
	},
}

// sameFile reports whether a and b name the same existing file.
func sameFile(a, b string) bool {
	sa, err := os.Stat(a)
	if err != nil {
		return false
	}
	sb, err := os.Stat(b)
	return err == nil && os.SameFile(sa, sb)
}

func init() {
	updateCmd.AddCommand(updateApplyCmd)
}

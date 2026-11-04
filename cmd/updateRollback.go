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

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/update"
)

var (
	updateRollbackBackup string
	updateRollbackDBOnly bool
)

// updateRollbackCmd swaps bin/tally.prev back and restores the pre-migrate
// database without losing newer events.
var updateRollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "Roll back to the previous binary",
	Long: "Roll back the last update (the daemon must be stopped): bin/tally.prev is swapped back,\n" +
		"the pre-migrate database backup is restored, and every newer event is re-appended\n" +
		"(it is also saved to backups/rollback-<ts>.jsonl). The version rolled back from is\n" +
		"offered again by later checks. While the daemon runs, the rollback is offered until\n" +
		"7 days after the update was confirmed healthy; bin/tally.prev is deleted after that.\n\n" +
		"With --db-only --backup <file> only the database is restored, which is how to recover\n" +
		"when a binary refuses to start because the database schema is newer than it supports.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if !updateRollbackDBOnly {
			if c := updateDaemon(cmd); c != nil { // the daemon runs: it rolls back and restarts itself
				st, err := updateAction(cmd, c, "rollback")
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Rolling back from %s; the daemon restarts itself to finish it.\n", st.CurrentVersion)
				return nil
			}
		}
		p, err := updatePaths()
		if err != nil {
			return err
		}
		unlock, err := update.LockOffline(p)
		if err != nil {
			return err
		}
		defer unlock()
		res, err := update.Rollback(cmd.Context(), update.RollbackOptions{
			Paths: p, Backup: updateRollbackBackup, DBOnly: updateRollbackDBOnly, Actor: events.ActorCLI,
			Manual: true, // the version is offered again by later checks
		})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if !updateRollbackDBOnly {
			fmt.Fprintf(out, "Rolled back from %s to %s.\n", orUnknown(res.From), orUnknown(res.To))
		}
		if res.Backup != "" {
			saved := "(nothing to save)"
			if res.Export != nil {
				saved = res.Export.EventsPath
			}
			fmt.Fprintf(out, "Restored %s; re-appended %d newer events (saved in %s).\n", res.Backup, res.Reappended, saved)
		}
		return nil
	},
}

func orUnknown(s string) string {
	if s == "" {
		return "(unknown)"
	}
	return s
}

func init() {
	updateCmd.AddCommand(updateRollbackCmd)
	updateRollbackCmd.Flags().StringVar(&updateRollbackBackup, "backup", "", "pre-migrate backup to restore (default: the one taken by the update)")
	updateRollbackCmd.Flags().BoolVar(&updateRollbackDBOnly, "db-only", false, "restore --backup but keep the binary")
}

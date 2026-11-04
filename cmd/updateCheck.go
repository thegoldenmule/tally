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
	"encoding/json"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/update"
)

var updateCheckJSON bool

// updateCheckCmd reads release metadata from the update source.
var updateCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check for an update",
	Long:  "Check the update source for a newer release. Only release metadata is read.",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if c := updateDaemon(cmd); c != nil { // the daemon runs: it owns the update state
			return checkViaDaemon(cmd, c)
		}
		u, _, err := newUpdater()
		if err != nil {
			return err
		}
		res, err := u.Check(cmd.Context())
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if updateCheckJSON {
			e := json.NewEncoder(out)
			e.SetIndent("", "  ")
			return e.Encode(res)
		}
		fmt.Fprintf(out, "current  %s\n", res.Current)
		switch {
		case res.Latest == nil:
			fmt.Fprintln(out, "latest   (no release for this platform and channel)")
			return nil
		case res.Latest.PublishedAt.IsZero():
			fmt.Fprintf(out, "latest   %s\n", res.Latest.Version)
		default:
			fmt.Fprintf(out, "latest   %s (published %s)\n", res.Latest.Version, res.Latest.PublishedAt.Format(time.DateOnly))
		}
		switch {
		case res.Available:
			fmt.Fprintln(out, "status   update available: run `tally update apply`")
		case res.Skipped:
			fmt.Fprintln(out, "status   skipped (this version was rolled back)")
		default:
			fmt.Fprintln(out, "status   up to date")
		}
		return nil
	},
}

// checkViaDaemon runs the check in the daemon (its update.source setting)
// and prints its status.
func checkViaDaemon(cmd *cobra.Command, c *client.Client) error {
	st, err := updateAction(cmd, c, "check")
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if updateCheckJSON {
		e := json.NewEncoder(out)
		e.SetIndent("", "  ")
		return e.Encode(st)
	}
	fmt.Fprintf(out, "current  %s\n", st.CurrentVersion)
	if st.State == apitypes.UpdateDisabled {
		fmt.Fprintln(out, "status   updates are off (update.source is off)")
		return update.ErrDisabled
	}
	if st.LatestVersion == "" {
		fmt.Fprintln(out, "latest   (no release for this platform and channel)")
		return nil
	}
	fmt.Fprintf(out, "latest   %s\n", st.LatestVersion)
	if st.State == apitypes.UpdateAvailable {
		fmt.Fprintln(out, "status   update available: run `tally update apply`")
	} else {
		fmt.Fprintln(out, "status   up to date")
	}
	return nil
}

func init() {
	updateCmd.AddCommand(updateCheckCmd)
	updateCheckCmd.Flags().BoolVar(&updateCheckJSON, "json", false, "print the result as JSON")
}

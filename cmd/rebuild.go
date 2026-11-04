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
	"strings"

	"github.com/spf13/cobra"
)

var (
	rebuildDataDir     string
	rebuildProjections []string
)

// rebuildCmd rebuilds projections from the event log (PLAN.md §5.4).
var rebuildCmd = &cobra.Command{
	Use:   "rebuild",
	Short: "Rebuild projections from events",
	Long: "Delete the rows of every projection (or only those named with --projection) and replay the\n" +
		"whole event log into them in one transaction. Run it with the daemon stopped; while the daemon\n" +
		"runs, use POST /api/system/rebuild instead.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if p, err := dataPaths(rebuildDataDir); err == nil {
			if c := daemonFor(contextOf(cmd), p); c != nil { // the daemon holds the lock: ask it
				return rebuildViaDaemon(cmd, longClient(c), rebuildProjections)
			}
		}
		d, err := openStoreRW(cmd.Context(), rebuildDataDir)
		if err != nil {
			return err
		}
		defer d.Close()
		done, err := d.Rebuild(cmd.Context(), rebuildProjections...)
		if err != nil {
			return err
		}
		n, err := d.MaxSeq(cmd.Context())
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "rebuilt %s from %d events\n", strings.Join(done, ", "), n)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(rebuildCmd)
	rebuildCmd.Flags().StringVar(&rebuildDataDir, "data-dir", "", "data directory (default: $TALLY_DATA_DIR or the platform data dir)")
	rebuildCmd.Flags().StringSliceVar(&rebuildProjections, "projection", nil, "projection to rebuild (repeatable; default all)")
}

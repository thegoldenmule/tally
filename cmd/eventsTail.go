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
	"time"

	"github.com/spf13/cobra"
)

var (
	eventsTailN        int
	eventsTailFollow   bool
	eventsTailInterval time.Duration
)

// eventsTailCmd prints the newest events as JSON lines and optionally follows the log.
var eventsTailCmd = &cobra.Command{
	Use:   "tail",
	Short: "Print the newest events (JSON lines); -f follows new ones",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		d, err := openStoreRO(ctx, eventsDataDir)
		if err != nil {
			return err
		}
		defer d.Close()
		last, err := d.MaxSeq(ctx)
		if err != nil {
			return err
		}
		last = max(0, last-int64(max(eventsTailN, 0)))
		enc := json.NewEncoder(cmd.OutOrStdout())
		for {
			envs, err := d.ReadAfter(ctx, last, 1000)
			if err != nil {
				return err
			}
			for _, e := range envs {
				if err := enc.Encode(e); err != nil {
					return err
				}
				last = e.Seq
			}
			if len(envs) == 1000 {
				continue
			}
			if !eventsTailFollow {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(eventsTailInterval):
			}
		}
	},
}

func init() {
	eventsCmd.AddCommand(eventsTailCmd)
	eventsTailCmd.Flags().IntVarP(&eventsTailN, "lines", "n", 20, "number of past events to print first")
	eventsTailCmd.Flags().BoolVarP(&eventsTailFollow, "follow", "f", false, "keep printing new events until interrupted")
	eventsTailCmd.Flags().DurationVar(&eventsTailInterval, "interval", time.Second, "poll interval with --follow")
}

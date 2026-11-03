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
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"
)

var (
	exportEventsDataDir string
	exportEventsFormat  string
	exportEventsOutput  string
)

// exportEventsCmd dumps the whole event log as JSON lines (PLAN.md §5.5).
var exportEventsCmd = &cobra.Command{
	Use:   "export-events",
	Short: "Export the event log as JSON lines",
	Long: "Write every event in seq order, one JSON envelope per line. Free text lives in blobs and\n" +
		"is not exported; events carry only blob ids.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) (err error) {
		if exportEventsFormat != "jsonl" {
			return fmt.Errorf("unknown --format %q (want jsonl)", exportEventsFormat)
		}
		ctx := cmd.Context()
		d, err := openStoreRO(ctx, exportEventsDataDir)
		if err != nil {
			return err
		}
		defer d.Close()
		var out io.Writer = cmd.OutOrStdout()
		if exportEventsOutput != "" && exportEventsOutput != "-" {
			f, err := os.OpenFile(exportEventsOutput, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer func() {
				if cerr := f.Close(); err == nil {
					err = cerr
				}
			}()
			out = f
		}
		bw := bufio.NewWriter(out)
		enc := json.NewEncoder(bw)
		var last int64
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
			if len(envs) < 1000 {
				return bw.Flush()
			}
		}
	},
}

func init() {
	rootCmd.AddCommand(exportEventsCmd)
	exportEventsCmd.Flags().StringVar(&exportEventsDataDir, "data-dir", "", "data directory (default: $TALLY_DATA_DIR or the platform data dir)")
	exportEventsCmd.Flags().StringVar(&exportEventsFormat, "format", "jsonl", "output format (jsonl)")
	exportEventsCmd.Flags().StringVarP(&exportEventsOutput, "output", "o", "-", "output file (- for stdout)")
}

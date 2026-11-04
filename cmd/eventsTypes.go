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
	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/events"
)

var eventsTypesFormat string

// eventsTypesCmd prints the event catalog generated from the events registry.
var eventsTypesCmd = &cobra.Command{
	Use:   "types",
	Short: "Print the event catalog (types, versions, streams, fields)",
	Long: "Print every registered event type with its version, stream pattern and payload fields.\n" +
		"The output is generated from the events registry (internal/events), so it is always current.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return events.Default.WriteDocs(cmd.OutOrStdout(), eventsTypesFormat)
	},
}

func init() {
	eventsCmd.AddCommand(eventsTypesCmd)
	eventsTypesCmd.Flags().StringVar(&eventsTypesFormat, "format", "md", "output format: md or json")
}

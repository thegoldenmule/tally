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
	"io"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/hook"
)

// hookCmd is the hook fast path that Claude Code execs on every hook event
// (PLAN.md §4.3). It parses its own arguments (DisableFlagParsing), so an
// unknown flag from a newer hooks.json can never make cobra print an error
// or exit non-zero, and it overrides any root PersistentPreRun so no CLI
// warning is ever written to stdout or stderr.
var hookCmd = &cobra.Command{
	Use:                "hook",
	Short:              "Record a Claude Code hook event (fast path; always exits 0, never prints)",
	DisableFlagParsing: true,
	PersistentPreRun:   func(*cobra.Command, []string) {},
	PersistentPostRun:  func(*cobra.Command, []string) {},
	Run: func(cmd *cobra.Command, args []string) {
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		hook.Main(args, rootCmd.Version)
	},
}

func init() {
	rootCmd.AddCommand(hookCmd)
}

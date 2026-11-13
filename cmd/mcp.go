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
	"context"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/mcpserver"
)

var mcpDataDir string

// mcpCmd serves MCP over stdin and stdout for the user's Claude
// (docs/MCP-PLAN.md §2). stdout is the protocol: nothing else may be
// written there. Logs go to stderr at warn level and never carry tool
// arguments.
var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Serve tally to Claude over MCP (stdio)",
	Long: "Run the MCP server that lets Claude read and edit your timesheet. It speaks MCP\n" +
		"(JSON-RPC) on stdin and stdout and is a client of the local daemon, which it starts\n" +
		"when it is not running. The tally Claude plugin starts it; other MCP clients can run\n" +
		"`tally mcp` themselves. The mcp.enabled setting turns it off.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(mcpDataDir)
		if err != nil {
			return err
		}
		// Everything SDK-related is built here, never at package level, so
		// `tally hook` does not pay for it (docs/MCP-PLAN.md §4).
		logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), &slog.HandlerOptions{Level: slog.LevelWarn}))
		srv := mcpserver.New(mcpserver.Options{
			Paths:   p,
			Version: rootCmd.Version,
			EnsureDaemon: func(ctx context.Context) error {
				_, err := startDaemon(ctx, p)
				return err
			},
			Logger: logger,
		})
		return srv.Run(contextOf(cmd), &mcp.StdioTransport{})
	},
}

func init() {
	rootCmd.AddCommand(mcpCmd)
	addDataDirFlag(mcpCmd, &mcpDataDir)
}

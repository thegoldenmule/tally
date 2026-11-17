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
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/install"
)

var (
	statusDataDir string
	statusJSON    bool
)

// statusOutput is `tally status --json`.
type statusOutput struct {
	DataDir          string     `json:"data_dir"`
	Running          bool       `json:"running"`
	Healthy          bool       `json:"healthy"`
	PID              int        `json:"pid,omitempty"`
	URL              string     `json:"url,omitempty"`
	Version          string     `json:"version,omitempty"`
	StartedAt        *time.Time `json:"started_at,omitempty"`
	CLIVersion       string     `json:"cli_version"`
	Autostart        string     `json:"autostart"`
	AutostartAt      string     `json:"autostart_location,omitempty"`
	Installed        bool       `json:"installed"`
	RunningInstalled bool       `json:"running_installed_binary"`
	// CodexMCP is tally's MCP registration in Codex: registered,
	// not_registered, other, codex_not_found or unknown.
	CodexMCP string `json:"codex_mcp"`
	Error    string `json:"error,omitempty"`
}

// statusCmd reports whether the daemon runs and how it is installed.
var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show daemon status",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(statusDataDir)
		if err != nil {
			return err
		}
		if !statusJSON {
			warnNotInstalled(cmd.ErrOrStderr(), p)
		}
		out := statusOutput{DataDir: p.DataDir, CLIVersion: rootCmd.Version, Autostart: "none",
			RunningInstalled: install.RunningFromInstall(p, currentExe())}
		if _, err := os.Stat(p.Bin); err == nil {
			out.Installed = true
		}
		_, all := autostartManagers()
		for _, m := range all {
			if ok, _ := m.Installed(); ok {
				out.Autostart, out.AutostartAt = string(m.Kind()), m.Location()
				break
			}
		}
		if info, err := runtime.ReadDaemonInfo(p); err == nil {
			out.Running, out.PID, out.Version = true, info.PID, info.Version
			started := info.StartedAt
			out.StartedAt = &started
			if c, err := client.Connect(p); err == nil {
				out.URL = c.BaseURL()
				ctx, cancel := context.WithTimeout(contextOf(cmd), 3*time.Second)
				defer cancel()
				if _, err := c.Health(ctx); err == nil {
					out.Healthy = true
				} else {
					out.Error = err.Error()
				}
			} else {
				out.Error = err.Error()
			}
		}
		state, codexLine := codexStatusLine(contextOf(cmd), p)
		out.CodexMCP = string(state)
		w := cmd.OutOrStdout()
		if statusJSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(out)
		}
		switch {
		case out.Healthy:
			fmt.Fprintf(w, "tally %s is running at %s (pid %d, since %s)\n", out.Version, out.URL, out.PID, out.StartedAt.Local().Format(time.RFC1123))
		case out.Running:
			fmt.Fprintf(w, "tally (pid %d) is running but not answering: %s\n", out.PID, out.Error)
		default:
			fmt.Fprintln(w, "tally is not running (start it with `tally start`)")
		}
		fmt.Fprintf(w, "data directory: %s\n", out.DataDir)
		if out.Autostart == "none" {
			fmt.Fprintln(w, "autostart:      not registered (`tally install` registers it)")
		} else {
			fmt.Fprintf(w, "autostart:      %s (%s)\n", out.Autostart, out.AutostartAt)
		}
		fmt.Fprintf(w, "codex:          %s\n", codexLine)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(statusCmd)
	addDataDirFlag(statusCmd, &statusDataDir)
	statusCmd.Flags().BoolVar(&statusJSON, "json", false, "print JSON")
}

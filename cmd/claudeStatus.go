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
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"tally/internal/claudeplugin"
)

var claudeStatusJSON bool

// errClaudeBroken makes `tally claude status` exit 1 when health is broken
// (0 for ok and degraded), so scripts can check it.
var errClaudeBroken = errors.New("claude integration health is broken")

// claudeStatusCmd reports the three version signals, policy blockers and
// health (PLAN.md §11.3, §11.4). --json prints the Integrations page model.
// It exits 1 when health is broken.
var claudeStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show Claude plugin status",
	RunE: func(cmd *cobra.Command, args []string) error {
		var s claudeplugin.Status
		if c := claudeDaemon(cmd); c != nil { // the daemon runs: ask it (it also knows the live sessions)
			if err := c.Do(contextOf(cmd), http.MethodGet, "/api/integrations/claude", &s); err != nil {
				return err
			}
		} else {
			m, err := claudeManager()
			if err != nil {
				return err
			}
			if s, err = m.Status(cmd.Context()); err != nil {
				return err
			}
		}
		if claudeStatusJSON {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			if err := enc.Encode(s); err != nil {
				return err
			}
		} else {
			printClaudeStatus(cmd.OutOrStdout(), s)
		}
		if s.Health == claudeplugin.HealthBroken {
			return errClaudeBroken
		}
		return nil
	},
}

func init() {
	claudeCmd.AddCommand(claudeStatusCmd)
	claudeStatusCmd.Flags().BoolVar(&claudeStatusJSON, "json", false, "print the status as JSON")
}

func printClaudeStatus(w io.Writer, s claudeplugin.Status) {
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	fmt.Fprintf(w, "health:      %s\n", s.Health)
	if s.ClaudeCLI.Found {
		fmt.Fprintf(w, "claude CLI:  %s (%s)\n", or(s.ClaudeCLI.Version, "unknown version"), s.ClaudeCLI.Path)
	} else {
		fmt.Fprintln(w, "claude CLI:  not found on PATH")
	}
	fmt.Fprintf(w, "marketplace: registered=%v\n", s.MarketplaceRegistered)
	p := s.Plugin
	fmt.Fprintf(w, "plugin:      installed=%v enabled=%v scope=%s version=%s loaded=%s\n", p.Installed, p.Enabled, or(p.Scope, "-"), or(p.Version, "-"), or(p.FolderVersion, "-"))
	if p.ReadFromFolder != "" {
		fmt.Fprintf(w, "loaded from: %s\n", p.ReadFromFolder)
	}
	if len(p.Errors) > 0 {
		fmt.Fprintf(w, "errors:      %s\n", strings.Join(p.Errors, "; "))
	}
	fmt.Fprintf(w, "rendered:    %s (daemon %s)\n", or(s.RenderedVersion, "missing"), s.DaemonVersion)
	if s.LastEvent != nil {
		fmt.Fprintf(w, "last event:  %s (plugin %s)\n", s.LastEvent.At.Local().Format("2006-01-02 15:04:05"), s.LastEvent.PluginVersion)
	}
	for _, b := range s.PolicyBlockers {
		fmt.Fprintf(w, "blocked by:  %s in %s\n", b.Setting, b.File)
	}
	fmt.Fprintf(w, "transcripts: %s (kept %d days)\n", or(s.Transcripts.Root, "-"), s.Transcripts.CleanupPeriodDays)
	for _, a := range s.Advice {
		fmt.Fprintln(w, "  - "+a)
	}
}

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
	"os/exec"
	goruntime "runtime"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/app/doctorchecks"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
)

var (
	doctorDataDir string
	doctorJSON    bool
	doctorBundle  string
)

// errDoctorFailed makes `tally doctor` exit non-zero when a check fails.
var errDoctorFailed = errors.New("doctor found failures")

// doctorCmd runs the diagnostics. Other work packages add checks through
// doctor.Register (see internal/runtime/doctor).
var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Diagnose the installation",
	Long: "Diagnose the installation: data directory, auth token, daemon, lock, autostart,\n" +
		"installed binary and PATH, spool backlog, logs, clock and time zone, database schema\n" +
		"and integrity, settings, ingest counters, calendar secrets, the Claude plugin, and the\n" +
		"Codex session reader and MCP registration.\n" +
		"--bundle writes a local zip with the report and logs; nothing is uploaded.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(doctorDataDir)
		if err != nil {
			return err
		}
		_, all := autostartManagers()
		env := doctor.Env{Paths: p, Version: rootCmd.Version, Exe: currentExe(), GOOS: goruntime.GOOS,
			LookPath: exec.LookPath, Autostart: all, Now: time.Now}
		doctorchecks.Register() // store, settings, ingest, calendar and Claude plugin checks
		r := doctor.Run(contextOf(cmd), env, doctor.Checks())
		w := cmd.OutOrStdout()
		if doctorJSON {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			if err := enc.Encode(r); err != nil {
				return err
			}
		} else {
			r.Print(w)
		}
		if doctorBundle != "" {
			if err := doctor.WriteBundle(doctorBundle, r, env); err != nil {
				return fmt.Errorf("write bundle: %w", err)
			}
			fmt.Fprintln(cmd.ErrOrStderr(), "Wrote", doctorBundle, "(local only; share it yourself if you want help)")
		}
		if !r.OK {
			return errDoctorFailed
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(doctorCmd)
	// codex_mcp asks the same codex client as `tally codex`, for the data
	// dir being checked (tests replace it, so no real codex runs). The
	// daemon runs this too for Settings → System, so it reads the same Codex home
	// as the Codex panel in Settings → Integrations.
	doctorchecks.CodexClient = func(env doctor.Env) *codexcli.Client { return newCodexClient(env.Paths) }
	addDataDirFlag(doctorCmd, &doctorDataDir)
	doctorCmd.Flags().BoolVar(&doctorJSON, "json", false, "print the report as JSON")
	doctorCmd.Flags().StringVar(&doctorBundle, "bundle", "", "also write a zip with the report and logs to this path")
}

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
	"os"
	goruntime "runtime"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/update"
)

var (
	updateDataDir  string
	updateSource   string
	updateChannel  string
	updateFromFile string
)

// updateCmd groups the self-update commands (PLAN.md §12.3 step 7). With
// --from-file it installs a local release archive.
var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Check for and apply updates",
	Long: "Check for and apply signed tally releases (PLAN.md §12).\n\n" +
		"These commands work on the data directory directly. `tally update apply` and\n" +
		"`--from-file` replace <data>/bin/tally (keeping bin/tally.prev); restart the daemon\n" +
		"afterwards. `tally update rollback` needs the daemon to be stopped.\n\n" +
		"`tally update --from-file <archive>` installs a downloaded release archive. The\n" +
		"release's checksums.txt and checksums.txt.minisig must sit next to it; the archive\n" +
		"is verified exactly like a download.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if updateFromFile == "" {
			return cmd.Help()
		}
		p, err := updatePaths()
		if err != nil {
			return err
		}
		st, err := update.ApplyFile(cmd.Context(), update.Options{Paths: p, CurrentVersion: rootCmd.Version}, updateFromFile)
		if err != nil {
			return err
		}
		printApplied(cmd, st)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(updateCmd)
	updateCmd.PersistentFlags().StringVar(&updateDataDir, "data-dir", "", "data directory (env "+runtime.EnvDataDir+")")
	updateCmd.PersistentFlags().StringVar(&updateSource, "source", "", "update source (github://owner/repo, https://host/path/, file:///abs/dir); default: the build's default ("+update.DefaultSource+")")
	updateCmd.PersistentFlags().StringVar(&updateChannel, "channel", string(model.ChannelStable), "release channel: stable or beta")
	updateCmd.Flags().StringVar(&updateFromFile, "from-file", "", "install this release archive (checksums.txt and checksums.txt.minisig must be next to it)")
}

// updatePaths resolves the data directory: --data-dir, $TALLY_DATA_DIR,
// then the platform default.
func updatePaths() (runtime.Paths, error) {
	dir := updateDataDir
	if dir == "" {
		dir = os.Getenv(runtime.EnvDataDir)
	}
	if dir == "" {
		var err error
		if dir, err = runtime.ResolveDataDir(""); err != nil {
			return runtime.Paths{}, err
		}
	}
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	return runtime.NewPaths(dir, suffix), nil
}

// newUpdater builds an updater from the flags.
func newUpdater() (*update.Updater, runtime.Paths, error) {
	p, err := updatePaths()
	if err != nil {
		return nil, p, err
	}
	switch model.UpdateChannel(updateChannel) {
	case model.ChannelStable, model.ChannelBeta:
	default:
		return nil, p, fmt.Errorf("unknown channel %q (want stable or beta)", updateChannel)
	}
	spec := updateSource
	if spec == "" {
		spec = update.DefaultSource
	}
	src, err := update.ParseSource(spec, update.SourceOptions{UserAgent: "tally/" + rootCmd.Version})
	if err != nil {
		return nil, p, err
	}
	u, err := update.New(update.Options{
		Paths: p, CurrentVersion: rootCmd.Version, Source: src, Channel: model.UpdateChannel(updateChannel),
	})
	return u, p, err
}

func printApplied(cmd *cobra.Command, st update.State) {
	fmt.Fprintf(cmd.OutOrStdout(), "Installed tally %s (was %s); the previous binary is kept for rollback.\n", st.To, st.From)
	fmt.Fprintln(cmd.OutOrStdout(), "Restart the daemon to finish the update: tally restart")
}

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
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"tally/internal/api/server"
	"tally/internal/runtime"
	"tally/internal/runtime/client"
)

var (
	openDataDir string
	openPrint   bool
	openDev     bool
	openVite    int
)

// openBrowser is replaced in tests.
var openBrowser = client.OpenBrowser

// openCmd signs the browser in with a one-time code and opens the UI.
var openCmd = &cobra.Command{
	Use:   "open",
	Short: "Open the web UI in a browser",
	Long: "Open the web UI. The daemon is started if needed; the browser gets a one-time\n" +
		"sign-in link (valid 60 seconds) that sets a 30-day session cookie.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		p, err := resolvePaths(openDataDir)
		if err != nil {
			return err
		}
		warnNotInstalled(cmd.ErrOrStderr(), p)
		vite, err := flagOrEnvInt(cmd, "vite-port", openVite, "VITE_PORT")
		if err != nil {
			return err
		}
		return openUI(contextOf(cmd), cmd.OutOrStdout(), p, openPrint, openDev, vite)
	},
}

// openUI starts the daemon if needed, gets a one-time code and opens (or
// prints) the sign-in URL.
func openUI(ctx context.Context, w io.Writer, p runtime.Paths, printOnly, dev bool, vitePort int) error {
	if _, err := startDaemon(ctx, p); err != nil {
		return err
	}
	c, err := client.Connect(p)
	if err != nil {
		return err
	}
	code, err := c.AuthCode(ctx)
	if err != nil {
		return err
	}
	base := c.BaseURL()
	if dev {
		base = "http://localhost:" + strconv.Itoa(vitePort)
	}
	url := base + code.Path
	if printOnly {
		fmt.Fprintln(w, url)
		return nil
	}
	if err := openBrowser(url); err != nil {
		fmt.Fprintf(w, "Open this link within 60 seconds:\n%s\n", url)
		return nil
	}
	fmt.Fprintln(w, "Opened", base)
	return nil
}

func init() {
	rootCmd.AddCommand(openCmd)
	addDataDirFlag(openCmd, &openDataDir)
	openCmd.Flags().BoolVar(&openPrint, "print", false, "print the one-time sign-in link instead of opening a browser")
	openCmd.Flags().BoolVar(&openDev, "dev", false, "open through the Vite dev server (http://localhost:<vite-port>)")
	openCmd.Flags().IntVar(&openVite, "vite-port", server.DefaultVitePort, "Vite dev server port for --dev (env VITE_PORT)")
}

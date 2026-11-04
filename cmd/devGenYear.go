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
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/app/perf"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

var (
	genYearDataDir string
	genYearSeed    uint64
	genYearDays    int
	genYearFrom    string
	genYearZone    string
	genYearSpool   int
)

// devGenYearCmd writes a deterministic synthetic year into a new data
// directory (internal/app/perf), for performance runs and manual testing.
var devGenYearCmd = &cobra.Command{
	Use:   "gen-year",
	Short: "Generate a synthetic year of events into a new data directory",
	Long: "Create a database in --data-dir (which must not have one yet) and fill it with a deterministic\n" +
		"synthetic year: about 600k events of Claude hook activity across 4 repos, meetings, commits,\n" +
		"entries, approvals, settings, catalog and rules, written through the store as the daemon would.\n" +
		"--spool N also leaves N further hook records in spool/incoming for the ingester.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if genYearDataDir == "" {
			return errors.New("--data-dir is required (gen-year never writes to the default data directory)")
		}
		opts := perf.Options{Seed: genYearSeed, Days: genYearDays, Zone: genYearZone}
		if genYearFrom != "" {
			d, err := model.ParseLocalDate(genYearFrom)
			if err != nil {
				return fmt.Errorf("--from: %w", err)
			}
			opts.From = d
		}
		g, err := perf.New(opts)
		if err != nil {
			return err
		}
		p := runtime.NewPaths(genYearDataDir, exeSuffix())
		if _, err := os.Stat(p.DB); err == nil {
			return fmt.Errorf("%s already exists; gen-year only fills a new data directory", p.DB)
		}
		if err := runtime.EnsureDirs(p); err != nil {
			return err
		}
		reg, err := projectors.Registry()
		if err != nil {
			return err
		}
		ctx := cmd.Context()
		d, err := store.Open(ctx, p.DB, g.StoreOptions(store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)}))
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		o := g.Options()
		rep, err := g.Run(ctx, d)
		if cerr := d.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
		if genYearSpool > 0 {
			for _, rec := range g.SpoolRecords(genYearSpool) {
				if _, err := spool.Write(p.Spool, rec); err != nil {
					return err
				}
			}
		}
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(p.DataDir, perf.ReportFile), b, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "generated %d events (%d days from %s, seed %d, %s) into %s\n", rep.Events, o.Days, o.From, o.Seed, o.Zone, p.DB)
		fmt.Fprintf(out, "busiest day %s (%d hook events), mid-year day %s; report in %s\n",
			rep.Busiest, rep.HookEvents[rep.Busiest], rep.Mid, perf.ReportFile)
		if genYearSpool > 0 {
			fmt.Fprintf(out, "%d hook records waiting in %s\n", genYearSpool, filepath.Join(p.Spool, spool.IncomingDir))
		}
		return nil
	},
}

func init() {
	devCmd.AddCommand(devGenYearCmd)
	f := devGenYearCmd.Flags()
	f.StringVar(&genYearDataDir, "data-dir", "", "new data directory to fill (required)")
	f.Uint64Var(&genYearSeed, "seed", perf.DefaultSeed, "data set seed")
	f.IntVar(&genYearDays, "days", perf.DefaultDays, "number of days")
	f.StringVar(&genYearFrom, "from", perf.DefaultFrom.String(), "first day (YYYY-MM-DD)")
	f.StringVar(&genYearZone, "zone", perf.DefaultZone, "IANA time zone (also written as the timezone setting)")
	f.IntVar(&genYearSpool, "spool", 0, "also leave this many hook records (after the year) in spool/incoming")
}

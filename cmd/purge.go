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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/update"
)

var (
	purgeDataDir string
	purgeKinds   []string
	purgeBefore  string
)

// purgeCmd deletes stored free text (blobs) older than a date (PLAN.md §5.5).
var purgeCmd = &cobra.Command{
	Use:   "purge",
	Short: "Purge stored free text (prompts, commands, ...) older than a date",
	Long: "Delete blobs of the given kinds whose event happened before --before. Events stay and keep\n" +
		"a dangling blob id. Kinds: " + strings.Join(blobKindNames(), ", ") + ", or \"text\" for every\n" +
		"kind (hook_payload, the redacted hook payload, can still hold free text). --before is a date\n" +
		"(YYYY-MM-DD: its midnight in the timezone setting) or an RFC 3339 instant, not in the future.\n" +
		"Rollback exports and moved-aside databases in backups/ (rollback-*, failed-*) from before the\n" +
		"cutoff are deleted too, whatever the kinds: they hold text of every kind.",
	Example: "  tally purge --kind prompt --before 2026-10-01\n  tally purge --kind text --before 2026-11-01T00:00:00Z",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if _, err := purgeCutoff(purgeBefore, time.Local); err != nil {
			return err
		}
		kinds, err := purgeKindsOf(purgeKinds)
		if err != nil {
			return err
		}
		if p, err := dataPaths(purgeDataDir); err == nil {
			if c := daemonFor(contextOf(cmd), p); c != nil { // the daemon holds the lock: ask it
				before, err := purgeCutoff(purgeBefore, daemonZone(cmd, c))
				if err != nil {
					return err
				}
				return purgeViaDaemon(cmd, longClient(c), kinds, before)
			}
		}
		d, err := openStoreRW(cmd.Context(), purgeDataDir)
		if err != nil {
			return err
		}
		defer d.Close()
		loc := time.Local
		if s, err := settings.Load(cmd.Context(), d.ReadDB(), update.DefaultSource); err == nil {
			loc = zoneOf(s.Timezone)
		}
		before, err := purgeCutoff(purgeBefore, loc)
		if err != nil {
			return err
		}
		rec, err := store.Purge(cmd.Context(), d, kinds, before, store.PurgeUser)
		if err != nil {
			return err
		}
		names := make([]string, len(kinds))
		for i, k := range kinds {
			names[i] = string(k)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "purged %d blobs (%s) created before %s\n", rec.Deleted, strings.Join(names, ", "), before.Format(time.RFC3339))
		if rec.Artifacts > 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "deleted %d rollback backup files from before the cutoff\n", rec.Artifacts)
		}
		return nil
	},
}

// blobKindNames lists the kinds --kind accepts besides "text".
func blobKindNames() []string {
	var out []string
	for _, k := range store.TextBlobKinds {
		out = append(out, string(k))
	}
	return out
}

// purgeKindsOf maps --kind values to blob kinds; "text" expands to every text kind.
func purgeKindsOf(names []string) ([]store.BlobKind, error) {
	var out []store.BlobKind
	add := func(k store.BlobKind) {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	for _, n := range names {
		if n == "text" {
			for _, k := range store.TextBlobKinds {
				add(k)
			}
			continue
		}
		if !slices.Contains(blobKindNames(), n) {
			return nil, fmt.Errorf("unknown --kind %q (want %s or text)", n, strings.Join(blobKindNames(), ", "))
		}
		add(store.BlobKind(n))
	}
	if len(out) == 0 {
		return nil, errors.New("--kind is required")
	}
	return out, nil
}

// zoneOf resolves the timezone setting; a system zone with no IANA name
// (Windows without TZ) falls back to the OS local zone.
func zoneOf(tz string) *time.Location {
	if loc, err := engine.ResolveZone(tz); err == nil {
		return loc
	}
	return time.Local
}

// purgeCutoff is [parseBefore] bounded by [store.CheckPurgeCutoff]: a
// cutoff in the future is refused.
func purgeCutoff(s string, loc *time.Location) (time.Time, error) {
	t, err := parseBefore(s, loc)
	if err != nil {
		return t, err
	}
	if t, err = store.CheckPurgeCutoff(t, time.Now()); err != nil {
		return t, fmt.Errorf("--before %q is in the future", s)
	}
	return t, nil
}

// parseBefore accepts YYYY-MM-DD (midnight in loc, the settings time zone)
// or RFC 3339.
func parseBefore(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, errors.New("--before is required")
	}
	if d, err := model.ParseLocalDate(s); err == nil {
		return d.Start(loc), nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("--before %q: want YYYY-MM-DD or RFC 3339", s)
	}
	return t, nil
}

func init() {
	rootCmd.AddCommand(purgeCmd)
	purgeCmd.Flags().StringVar(&purgeDataDir, "data-dir", "", "data directory (default: $TALLY_DATA_DIR or the platform data dir)")
	purgeCmd.Flags().StringSliceVar(&purgeKinds, "kind", nil, "blob kind to purge (repeatable), or text for every free-text kind")
	purgeCmd.Flags().StringVar(&purgeBefore, "before", "", "purge blobs whose event happened before this date or instant")
}

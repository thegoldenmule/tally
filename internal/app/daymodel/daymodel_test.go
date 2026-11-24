package daymodel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/store"
)

// load builds a database from a scenario the way the daemon would: the
// non-hook inputs as events, then the spool records through the real
// ingester.
func load(t *testing.T, sc scenario.Scenario) *store.DB {
	t.Helper()
	ctx := context.Background()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	d, err := store.Open(ctx, filepath.Join(dir, "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	drafts, err := sc.Drafts()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, drafts); err != nil {
		t.Fatal(err)
	}
	spoolDir := filepath.Join(dir, "spool")
	if err := os.MkdirAll(filepath.Join(spoolDir, "incoming"), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := sc.SpoolFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(spoolDir, "incoming", rec.ID+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ing := claude.New(claude.Options{Store: d, Spool: spoolDir, Settle: -1,
		GitInfo: func(context.Context, string) claude.GitInfo { return claude.GitInfo{} }})
	st, err := ing.IngestOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Quarantined != 0 {
		t.Fatalf("quarantined %d records", st.Quarantined)
	}
	return d
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestScenariosFromProjections checks, for every C5 day scenario, that the
// inputs read back from the projections equal inputs.json (commits
// included, from the commits projection) and that the DayModel equals the
// engine's output on them and the golden expected.json, byte for byte.
func TestScenariosFromProjections(t *testing.T) {
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	all, err := scenario.All(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 18 {
		t.Fatalf("only %d scenarios", len(all))
	}
	for _, sc := range all {
		t.Run(sc.Name, func(t *testing.T) {
			t.Parallel()
			d := load(t, sc)
			b := &daymodel.Builder{DB: d.ReadDB(), UpdateSource: model.UpdateSourceOff,
				Now: func() time.Time { return sc.Date.AddDays(-1).Start(time.UTC) }}
			ctx := context.Background()
			snap, err := b.Snapshot(ctx, sc.Date)
			if err != nil {
				t.Fatal(err)
			}
			want := sc.Inputs
			loc, _ := sc.Zone()
			if h := engine.InputsHash(sc.Date, loc, want, sc.Settings); h != snap.Hash {
				t.Fatalf("inputs differ from inputs.json (hash %s, want %s): %s", snap.Hash, h, fieldDiff(t, sc.Date, loc, snap.Inputs, want, sc.Settings))
			}
			if g, w := marshal(t, snap.Settings), marshal(t, sc.Settings); !bytes.Equal(g, w) {
				t.Fatalf("settings differ:\n%s", diff(g, w))
			}
			got, err := b.Day(ctx, sc.Date)
			if err != nil {
				t.Fatal(err)
			}
			if got.EntriesHash != daymodel.EntriesHash(sc.Date, got.Entries) {
				t.Fatalf("entries_hash %q, want the digest of the entries", got.EntriesHash)
			}
			got.EntriesHash = "" // set by the builder, not part of the engine output
			exp := engine.Propose(sc.Date, loc, want, sc.Settings)
			if g, w := marshal(t, got), marshal(t, exp); !bytes.Equal(g, w) {
				t.Fatalf("day model differs:\n%s", diff(g, w))
			}
			golden, err := sc.ExpectedJSON()
			if err != nil {
				t.Fatal(err)
			}
			var gm model.DayModel
			if err := json.Unmarshal(golden, &gm); err != nil {
				t.Fatal(err)
			}
			if g, w := marshal(t, got), marshal(t, gm); !bytes.Equal(g, w) {
				t.Fatalf("day model differs from expected.json:\n%s", diff(g, w))
			}
			// The cache returns the same model; ReadyForReview follows the clock.
			b.Now = func() time.Time { return sc.Date.AddDays(1).Start(time.UTC) }
			again, err := b.Day(ctx, sc.Date)
			if err != nil {
				t.Fatal(err)
			}
			if !again.ReadyForReview || again.InputsHash != got.InputsHash {
				t.Fatalf("ready %v hash %s vs %s", again.ReadyForReview, again.InputsHash, got.InputsHash)
			}
		})
	}
}

func diff(a, b []byte) string {
	al, bl := bytes.Split(a, []byte("\n")), bytes.Split(b, []byte("\n"))
	for i := 0; i < len(al) && i < len(bl); i++ {
		if !bytes.Equal(al[i], bl[i]) {
			lo := max(0, i-3)
			return "at line " + itoa(i+1) + "\n--- got\n" + string(bytes.Join(al[lo:min(len(al), i+4)], []byte("\n"))) +
				"\n--- want\n" + string(bytes.Join(bl[lo:min(len(bl), i+4)], []byte("\n")))
		}
	}
	return "lengths differ: " + itoa(len(al)) + " vs " + itoa(len(bl))
}

func itoa(n int) string { return strconv.Itoa(n) }

// fieldDiff names the Inputs fields whose order-independent hash differs.
func fieldDiff(t *testing.T, d model.LocalDate, loc *time.Location, got, want model.Inputs, s model.Settings) string {
	out := ""
	gv, wv := reflect.ValueOf(got), reflect.ValueOf(want)
	for i := 0; i < gv.NumField(); i++ {
		var g1, w1 model.Inputs
		reflect.ValueOf(&g1).Elem().Field(i).Set(gv.Field(i))
		reflect.ValueOf(&w1).Elem().Field(i).Set(wv.Field(i))
		if engine.InputsHash(d, loc, g1, s) != engine.InputsHash(d, loc, w1, s) {
			out += "\n" + gv.Type().Field(i).Name + ":\n got " + string(marshal(t, gv.Field(i).Interface())) +
				"\nwant " + string(marshal(t, wv.Field(i).Interface()))
		}
	}
	return out
}

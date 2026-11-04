package export_test

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/export"
	"github.com/thegoldenmule/tally/internal/model"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func sample(t *testing.T) []export.ApprovedEntry {
	t.Helper()
	day := model.DateOf(time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC))
	at := func(h, m int) time.Time { return time.Date(2026, 11, 2, h, m, 0, 0, time.UTC) }
	return []export.ApprovedEntry{
		{ID: "01A", Date: day, ClientCode: "ACME", ProjectCode: "WEB", TaskCode: "DEV", Description: "Fix the \"login\" bug, again", Start: at(9, 0), End: at(10, 30), Billable: true,
			ExternalRefs: map[string]string{"bizinta": "p-7", "other": "x"}},
		{ID: "01B", Date: day, ProjectCode: "ADMIN", Description: "=SUM(A1) looks like a formula", Start: at(10, 30), End: time.Date(2026, 11, 2, 10, 50, 7, 0, time.UTC)},
		// Not on a minute: durations are exported as stored, never rounded.
		{ID: "01C", Date: day, Description: "", Start: at(13, 0), End: time.Date(2026, 11, 2, 13, 7, 30, 500_000_000, time.UTC)},
	}
}

func TestExportersGolden(t *testing.T) {
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	for _, tc := range []struct {
		exp    export.Exporter
		golden string
	}{
		{export.CSV{}, "testdata/export.csv"},
		{export.JSON{}, "testdata/export.json"},
	} {
		t.Run(tc.exp.Name(), func(t *testing.T) {
			dir := t.TempDir()
			now := time.Date(2026, 11, 9, 8, 30, 0, 0, time.UTC)
			res, err := tc.exp.Export(context.Background(), sample(t), export.Options{
				From: model.DateOf(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)), To: model.DateOf(time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)),
				Dir: dir, Location: loc, Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if want := "tally-2026-11-02_2026-11-08-20261109T083000Z." + tc.exp.Name(); filepath.Base(res.Artifact) != want || !filepath.IsAbs(res.Artifact) {
				t.Fatalf("artifact %q, want .../%s", res.Artifact, want)
			}
			if res.Exporter != tc.exp.Name() || len(res.EntryIDs) != 3 || res.EntryIDs[0] != "01A" {
				t.Fatalf("result %+v", res)
			}
			got, err := os.ReadFile(res.Artifact)
			if err != nil {
				t.Fatal(err)
			}
			if *update {
				if err := os.WriteFile(tc.golden, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(tc.golden)
			if err != nil {
				t.Fatal(err)
			}
			if strings.ReplaceAll(string(got), "\r\n", "\n") != strings.ReplaceAll(string(want), "\r\n", "\n") {
				t.Fatalf("%s differs from %s (run with -update):\n%s", res.Artifact, tc.golden, got)
			}
			// A second export in the same second gets its own file.
			res2, err := tc.exp.Export(context.Background(), sample(t), export.Options{From: model.DateOf(now), To: model.DateOf(now), Dir: dir, Now: now})
			if err != nil || res2.Artifact == res.Artifact {
				t.Fatalf("second export: %v %q", err, res2.Artifact)
			}
		})
	}
}

func TestExportNeedsDir(t *testing.T) {
	if _, err := (export.CSV{}).Export(context.Background(), nil, export.Options{}); err == nil {
		t.Fatal("no dir: want an error")
	}
}

func TestCapabilities(t *testing.T) {
	for _, e := range []export.Exporter{export.CSV{}, export.JSON{}} {
		if c := e.Capabilities(); !c.WritesFile || c.SupportsDrafts || c.SupportsUpdate {
			t.Fatalf("%s: %+v", e.Name(), c)
		}
	}
}

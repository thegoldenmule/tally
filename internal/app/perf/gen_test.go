package perf

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

// generate runs a generator over opts into a fresh store in dir.
func generate(t *testing.T, dir string, opts Options) (*store.DB, Report) {
	t.Helper()
	g, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	d, err := store.Open(ctx, filepath.Join(dir, "tally.db"), g.StoreOptions(store.Options{
		Projections: reg, Logger: slog.New(slog.DiscardHandler), UnsafeFastTestIO: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	rep, err := g.Run(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	return d, rep
}

// digest hashes every stored event (ids, times, data) in seq order.
func digest(t *testing.T, d *store.DB) string {
	t.Helper()
	envs, err := d.ReadAfter(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	for _, e := range envs {
		h.Write([]byte(e.ID + e.Stream + e.Type + e.OccurredAt.String() + e.RecordedAt.String()))
		h.Write(e.Data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// TestGenerateDeterministic generates two workdays twice: the logs must be
// identical, every hook record valid, and the week shaped like the year.
func TestGenerateDeterministic(t *testing.T) {
	opts := Options{From: model.MustParseLocalDate("2026-03-02"), Days: 2}
	d1, r1 := generate(t, t.TempDir(), opts)
	d2, r2 := generate(t, t.TempDir(), opts)
	if a, b := digest(t, d1), digest(t, d2); a != b || r1.Events != r2.Events {
		t.Fatalf("not deterministic: %s/%d vs %s/%d", a, r1.Events, b, r2.Events)
	}
	work := 0
	for d, n := range r1.HookEvents {
		if wd := d.Weekday(); wd >= 1 && wd <= 5 {
			work++
			if n < 300 {
				t.Errorf("%s: only %d hook events", d, n)
			}
		}
	}
	if work != 2 {
		t.Errorf("%d workdays with hook events, want 2", work)
	}
	for _, typ := range []string{"claude.hook", "calendar.event_upserted", "git.commit_seen", "entry.created", "day.approved",
		"system.suspended", "repo.discovered", "settings.changed", "rule.created", "project.created"} {
		if r1.ByType[typ] == 0 {
			t.Errorf("no %s events", typ)
		}
	}
	g, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range g.SpoolRecords(500) {
		if err := rec.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d events, %d sessions, %d turns, by type %v", r1.Events, r1.Sessions, r1.Turns, r1.ByType)
}

// Short ranges (gen-year --days 7) still get a mid-year day: another
// active day when there is no Wednesday to take, the busiest day when it
// is the only active one, the middle day when nothing is active.
func TestMidDaySmallRanges(t *testing.T) {
	from := model.MustParseLocalDate("2026-03-02") // a Monday
	mid := func(active map[string]int, busiest string) model.LocalDate {
		g, err := New(Options{From: from, Days: 7})
		if err != nil {
			t.Fatal(err)
		}
		for d, n := range active {
			g.rep.HookEvents[model.MustParseLocalDate(d)] = n
		}
		if busiest != "" {
			g.rep.Busiest = model.MustParseLocalDate(busiest)
		}
		return g.midDay()
	}
	for _, c := range []struct {
		active  map[string]int
		busiest string
		want    string
	}{
		{map[string]int{"2026-03-02": 900, "2026-03-03": 800, "2026-03-04": 700, "2026-03-05": 600}, "2026-03-02", "2026-03-04"},
		{map[string]int{"2026-03-02": 900, "2026-03-03": 800}, "2026-03-02", "2026-03-03"},
		{map[string]int{"2026-03-02": 900}, "2026-03-02", "2026-03-02"},
		{map[string]int{}, "", "2026-03-05"},
	} {
		if got := mid(c.active, c.busiest); got.String() != c.want {
			t.Errorf("active %v busiest %s: mid %s, want %s", c.active, c.busiest, got, c.want)
		}
	}
}

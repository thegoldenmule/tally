package day_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	daycmd "github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/builtin"
	"github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/store"
)

// TestCommandSequencesKeepVersions runs random command sequences (valid
// and invalid, with undo and redo) and checks after every step that each
// entry row's version equals its stream version, that the projected row
// equals the entry state folded from its stream, and that every day row's
// version equals the day stream's.
func TestCommandSequencesKeepVersions(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			runSequence(t, seed, 120)
		})
	}
}

func runSequence(t *testing.T, seed uint64, steps int) {
	ctx := context.Background()
	reg, err := builtin.Registry()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	appendOne(t, st, events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"UTC"`)})
	appendOne(t, st, events.CatalogStream("p1"), events.ProjectCreatedV1{Code: "P1", Name: "P1", BillableDefault: true})
	svc := &daycmd.Service{Store: st}
	rng := rand.New(rand.NewPCG(seed, 99))
	dates := []model.LocalDate{model.MustParseLocalDate("2026-11-02"), model.MustParseLocalDate("2026-11-03")}

	var ids, cids []string
	known := map[string]bool{}
	ok := map[int]int{} // successful commands per op
	version := func(id string) int64 {
		r, ok, err := entries.Get(ctx, st.ReadDB(), id)
		if err != nil || !ok {
			return 1
		}
		if rng.IntN(10) == 0 {
			return r.Version + 1 // stale on purpose
		}
		return r.Version
	}
	pick := func() string {
		if len(ids) == 0 {
			return "missing"
		}
		return ids[rng.IntN(len(ids))]
	}
	pickN := func(n int) ([]string, map[string]int64) {
		out, ev := []string{}, map[string]int64{}
		for range n {
			id := pick()
			if _, dup := ev[id]; dup {
				continue
			}
			out = append(out, id)
			ev[id] = version(id)
		}
		return out, ev
	}
	minute := func(d model.LocalDate) time.Time {
		return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC).Add(time.Duration(rng.IntN(24*60)) * time.Minute)
	}

	for step := range steps {
		var r daycmd.Result
		var err error
		d := dates[rng.IntN(len(dates))]
		op := rng.IntN(11)
		switch op {
		case 0, 1:
			s := minute(d)
			r, err = svc.Create(ctx, daycmd.NewEntry{Start: s, End: s.Add(time.Duration(15+rng.IntN(300)) * time.Minute)})
		case 2:
			id := pick()
			s := minute(d)
			desc := fmt.Sprint("d", step)
			r, err = svc.Patch(ctx, id, daycmd.Patch{ExpectedVersion: version(id), Start: &s, End: ptr(s.Add(30 * time.Minute)), Description: &desc})
		case 3:
			l, ev := pickN(1 + rng.IntN(3))
			r, err = svc.Delete(ctx, l, ev)
		case 4:
			id := pick()
			row, _, _ := entries.Get(ctx, st.ReadDB(), id)
			r, err = svc.Split(ctx, id, version(id), row.Start.Add(time.Duration(1+rng.IntN(60))*time.Minute))
		case 5:
			l, ev := pickN(2 + rng.IntN(2))
			r, err = svc.Merge(ctx, l, ev)
		case 6:
			l, ev := pickN(1 + rng.IntN(3))
			r, err = svc.Shift(ctx, l, time.Duration(rng.IntN(121)-60)*time.Minute, ev)
		case 7:
			l, ev := pickN(1 + rng.IntN(3))
			r, err = svc.Snap(ctx, l, []int{0, 15, 30}[rng.IntN(3)], ev)
		case 8, 9:
			if len(cids) > 0 {
				c := cids[rng.IntN(len(cids))]
				if op == 8 {
					r, err = svc.Undo(ctx, c)
				} else {
					r, err = svc.Redo(ctx, c)
				}
			}
		case 10:
			s := minute(d)
			r, err = svc.MarkGap(ctx, d, s, s.Add(time.Minute), model.GapBreak)
		}
		if err != nil && !expected(err) {
			t.Fatalf("step %d: unexpected error %v", step, err)
		}
		if r.CorrelationID != "" {
			ok[op]++
			if op != 8 && op != 9 {
				cids = append(cids, r.CorrelationID)
			}
		}
		for _, e := range r.Entries {
			if !known[e.ID] {
				known[e.ID] = true
				ids = append(ids, e.ID)
			}
		}
		checkVersions(t, step, st, ids, dates)
	}
	// The sequence must exercise the commands, not only their refusals.
	if ok[0]+ok[1] == 0 || ok[2]+ok[3]+ok[4]+ok[5]+ok[6] < 5 || ok[8]+ok[9] == 0 {
		t.Fatalf("too few successful commands: %v", ok)
	}
	t.Logf("successes per op: %v", ok)
}

// expected reports the typed errors random commands produce.
func expected(err error) bool {
	var inv *daycmd.InvalidError
	var nf *daycmd.NotFoundError
	var lk *daycmd.LockedError
	return errors.As(err, &inv) || errors.As(err, &nf) || errors.As(err, &lk) || daycmd.IsConflict(err)
}

func checkVersions(t *testing.T, step int, st *store.DB, ids []string, dates []model.LocalDate) {
	t.Helper()
	ctx := context.Background()
	for _, id := range ids {
		row, ok, err := entries.Get(ctx, st.ReadDB(), id)
		if err != nil || !ok {
			t.Fatalf("step %d: entry %s: %v %v", step, id, ok, err)
		}
		sv, err := st.StreamVersion(ctx, events.EntryStream(id))
		if err != nil {
			t.Fatal(err)
		}
		if row.Version != sv {
			t.Fatalf("step %d: entry %s row version %d, stream version %d", step, id, row.Version, sv)
		}
		envs, err := st.ReadStream(ctx, events.EntryStream(id), 0)
		if err != nil {
			t.Fatal(err)
		}
		f := daycmd.FoldEntryForTest(envs)
		if f.ID != row.ID || f.Version != row.Version || f.Deleted != row.Deleted || !f.Start.Equal(row.Start) ||
			!f.End.Equal(row.End) || f.Date != row.Date || f.Description != row.Description || f.ProjectID != row.ProjectID ||
			f.Billable != row.Billable {
			t.Fatalf("step %d: fold %+v != row %+v", step, f, row)
		}
		if !row.Start.Before(row.End) {
			t.Fatalf("step %d: entry %s has an empty range", step, id)
		}
	}
	for _, d := range dates {
		ds, err := days.Load(ctx, st.ReadDB(), d)
		if err != nil {
			t.Fatal(err)
		}
		sv, err := st.StreamVersion(ctx, events.DayStream(d))
		if err != nil {
			t.Fatal(err)
		}
		if ds.Version != sv {
			t.Fatalf("step %d: day %s row version %d, stream version %d", step, d, ds.Version, sv)
		}
	}
}

func appendOne(t *testing.T, st *store.DB, stream string, payload any) {
	t.Helper()
	d, err := events.NewDraft(stream, payload, events.Meta{Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Append(context.Background(), []events.Draft{d}); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

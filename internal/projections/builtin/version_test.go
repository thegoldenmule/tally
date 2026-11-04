package builtin

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/catalog"
	"github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/store"
)

// Row versions equal stream versions for every event on the stream: types
// this binary does not know, unknown versions and undo/redo markers too.
func TestRowVersionFollowsStream(t *testing.T) {
	reg, err := Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	day := model.MustParseLocalDate("2026-11-02")
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	mk := func(stream string, v any) events.Draft {
		dr, err := events.NewDraft(stream, v, events.Meta{Source: events.SourceUser})
		if err != nil {
			t.Fatal(err)
		}
		return dr
	}
	alien := func(stream string) events.Draft {
		return events.Draft{Stream: stream, Type: "entry.teleported", TypeVersion: 1, Source: events.SourceUser, Data: json.RawMessage(`{}`)}
	}
	future := mk(events.EntryStream("e1"), events.EntryDeletedV1{})
	future.TypeVersion = 9
	if _, err := d.Append(ctx, []events.Draft{
		mk(events.EntryStream("e1"), events.EntryCreatedV1{Date: day, Start: at, End: at.Add(time.Hour), Origin: model.OriginUser}),
		alien(events.EntryStream("e1")),
		future,
		mk(events.EntryStream("e1"), events.UndoAppliedV1{TargetCorrelationID: "c"}),
		alien(events.DayStream(day)),
		mk(events.CatalogStream("k1"), events.ClientCreatedV1{Code: "C", Name: "c"}),
		mk(events.CatalogStream("k1"), events.UndoAppliedV1{TargetCorrelationID: "c"}),
		alien(events.CatalogStream("k1")),
	}); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		e, ok, err := entries.Get(ctx, d.ReadDB(), "e1")
		if err != nil || !ok || e.Version != 4 || e.Deleted {
			t.Fatalf("entry %+v %v", e, err)
		}
		if st, err := days.Load(ctx, d.ReadDB(), day); err != nil || st.Version != 1 || st.Status != model.DayOpen {
			t.Fatalf("day %+v %v", st, err)
		}
		var v int64
		if err := d.ReadDB().QueryRow(`SELECT version FROM clients WHERE id = 'k1'`).Scan(&v); err != nil || v != 3 {
			t.Fatalf("client version %d %v", v, err)
		}
		if c, err := catalog.Load(ctx, d.ReadDB()); err != nil || len(c.Clients) != 1 {
			t.Fatalf("catalog %+v %v", c, err)
		}
	}
	check()
	if _, err := d.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	check()
}

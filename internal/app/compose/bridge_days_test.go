package compose_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
)

// TestBridgeAllDaysEvent: settings, rule, catalog and repo changes publish one
// days.changed (the UI refetches every day and week); an entry change does not.
func TestBridgeAllDaysEvent(t *testing.T) {
	ctx := context.Background()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	hub := live.NewHub(0)
	b := &compose.Bridge{Hub: hub, Builder: &daymodel.Builder{DB: st.ReadDB()}, DB: st.ReadDB()}
	_, ch, cancel := hub.Subscribe(0)
	defer cancel()

	handle := func(stream string, data any) []any {
		t.Helper()
		d, err := events.NewDraft(stream, data, events.Meta{Source: events.SourceUser, OccurredAt: time.Now()})
		if err != nil {
			t.Fatal(err)
		}
		envs, err := st.Append(ctx, []events.Draft{d})
		if err != nil {
			t.Fatal(err)
		}
		b.Handle(ctx, envs)
		var got []any
		for {
			select {
			case ev := <-ch:
				got = append(got, ev.Data)
			default:
				return got
			}
		}
	}
	every := func(got []any) bool {
		for _, g := range got {
			if _, ok := g.(apitypes.DaysChangedEvent); ok {
				return true
			}
		}
		return false
	}

	for name, tc := range map[string]struct {
		stream string
		data   any
	}{
		"client":   {events.CatalogStream("c1"), events.ClientCreatedV1{Code: "A", Name: "A"}},
		"rule":     {events.RuleStream("r1"), events.RuleDeletedV1{}},
		"settings": {events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"UTC"`)}},
	} {
		if !every(handle(tc.stream, tc.data)) {
			t.Fatalf("%s change: no days.changed", name)
		}
	}
	if every(handle(events.EntryStream("e1"), events.EntryDeletedV1{Reason: "user"})) {
		t.Fatal("an entry change published days.changed")
	}
}

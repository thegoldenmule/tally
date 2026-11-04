package projector_test

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
	"github.com/thegoldenmule/tally/internal/sources/calendar/projector"
)

// CCR K-1: allow_private follows added/updated (an absent field is false)
// and survives a rebuild.
func TestProjectorAllowPrivate(t *testing.T) {
	h := projtest.New(t, projector.New())
	stream := events.CalendarStream("nas")
	h.Append(
		draft(t, stream, events.CalendarSourceAddedV1{Kind: model.CalendarCalDAV, DisplayName: "NAS", SecretRef: "calendar/nas", Host: "nas.example.com", AllowPrivate: true}),
		draft(t, events.CalendarStream("old"), events.CalendarSourceAddedV1{Kind: model.CalendarICSURL, DisplayName: "Old", SecretRef: "calendar/old", Host: "x.example.com"}),
	)
	get := func(id string) int {
		t.Helper()
		var v int
		if err := h.DB.QueryRow(`SELECT allow_private FROM calendar_sources WHERE id = ?`, id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if get("nas") != 1 || get("old") != 0 {
		t.Fatalf("allow_private %d %d", get("nas"), get("old"))
	}
	h.Rebuild()
	if get("nas") != 1 || get("old") != 0 {
		t.Fatalf("after rebuild %d %d", get("nas"), get("old"))
	}
	h.Append(draft(t, stream, events.CalendarSourceUpdatedV1{Kind: model.CalendarCalDAV, DisplayName: "NAS", SecretRef: "calendar/nas", Host: "nas.example.com"}))
	if get("nas") != 0 {
		t.Fatal("an update without allow_private must turn it off")
	}
}

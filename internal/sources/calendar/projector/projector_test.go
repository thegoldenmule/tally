package projector_test

import (
	"reflect"
	"testing"
	"time"

	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections"
	"tally/internal/projections/projtest"
	"tally/internal/sources/calendar/projector"
)

func draft(t *testing.T, stream string, data any) events.Draft {
	t.Helper()
	d, err := events.NewDraft(stream, data, events.Meta{Source: events.SourceCalendar, OccurredAt: time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func occ(key, title string, hour int) model.CalendarOccurrence {
	start := time.Date(2026, 11, 2, hour, 0, 0, 0, time.UTC)
	return model.CalendarOccurrence{
		OccurrenceKey: key, SourceID: "s1", Start: start, End: start.Add(time.Hour), Title: title,
		Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque,
		OrganizerIsMe: true, Organizer: "me@example.com", AttendeeCount: 3, MeetingURL: "https://meet.google.com/x", Hash: "h-" + title,
	}
}

func TestProjectorLifecycleAndRebuild(t *testing.T) {
	h := projtest.New(t, projector.New())
	stream := events.CalendarStream("s1")
	h.Append(
		draft(t, stream, events.CalendarSourceAddedV1{Kind: model.CalendarICSURL, DisplayName: "Work", SecretRef: "calendar/s1", Host: "calendar.google.com", ApprovedHosts: []string{"a.example"}}),
		draft(t, stream, events.CalendarEventUpsertedV1{CalendarOccurrence: occ("e1", "One", 9)}),
		draft(t, stream, events.CalendarEventUpsertedV1{CalendarOccurrence: occ("e2", "Two", 10)}),
		draft(t, stream, events.CalendarEventUpsertedV1{CalendarOccurrence: occ("e1", "One (renamed)", 9)}),
		draft(t, stream, events.CalendarEventRemovedV1{OccurrenceKey: "e2"}),
		draft(t, stream, events.CalendarSourceUpdatedV1{Kind: model.CalendarICSURL, DisplayName: "Work renamed", SecretRef: "calendar/s1", Host: "calendar.google.com"}),
		// Another source's events are separate.
		draft(t, events.CalendarStream("s2"), events.CalendarEventUpsertedV1{CalendarOccurrence: occ("e1", "Other source", 11)}),
	)
	var title, status, rsvp string
	var all, org, att int
	if err := h.DB.QueryRow(`SELECT title, status, my_rsvp, all_day, organizer_is_me, attendee_count FROM calendar_events WHERE source_id='s1' AND occurrence_key='e1'`).
		Scan(&title, &status, &rsvp, &all, &org, &att); err != nil {
		t.Fatal(err)
	}
	if title != "One (renamed)" || status != "confirmed" || rsvp != "accepted" || all != 0 || org != 1 || att != 3 {
		t.Fatalf("row %q %q %q %d %d %d", title, status, rsvp, all, org, att)
	}
	var n int
	_ = h.DB.QueryRow(`SELECT COUNT(*) FROM calendar_events WHERE source_id='s1'`).Scan(&n)
	if n != 1 {
		t.Fatalf("e2 should be removed: %d rows", n)
	}
	var name, approved, added string
	if err := h.DB.QueryRow(`SELECT display_name, approved_hosts_json, added_at FROM calendar_sources WHERE id='s1'`).Scan(&name, &approved, &added); err != nil {
		t.Fatal(err)
	}
	if name != "Work renamed" || approved != "[]" || added != "2026-11-03T12:00:00Z" {
		t.Fatalf("source %q %q %q (updated replaces the configuration, added_at stays)", name, approved, added)
	}

	before := map[string][][]string{"calendar_sources": h.Dump("calendar_sources"), "calendar_events": h.Dump("calendar_events")}
	h.Rebuild()
	for tbl, want := range before {
		if got := h.Dump(tbl); !reflect.DeepEqual(got, want) {
			t.Errorf("rebuild differs for %s:\n got %v\nwant %v", tbl, got, want)
		}
	}

	// Removing the source drops its events (they stay in the log) but not other sources'.
	h.Append(draft(t, stream, events.CalendarSourceRemovedV1{}))
	_ = h.DB.QueryRow(`SELECT COUNT(*) FROM calendar_events`).Scan(&n)
	if n != 1 {
		t.Fatalf("after source removal %d events remain, want the other source's 1", n)
	}
	_ = h.DB.QueryRow(`SELECT COUNT(*) FROM calendar_sources`).Scan(&n)
	if n != 0 {
		t.Fatal("source row remains")
	}
}

func TestProjectorSkipsUnknownVersionsAndBadStreams(t *testing.T) {
	h := projtest.New(t, projector.New())
	d := draft(t, events.CalendarStream("s1"), events.CalendarEventRemovedV1{OccurrenceKey: "x"})
	d.TypeVersion = 99
	h.Append(d)
	bad := draft(t, "settings", events.CalendarEventRemovedV1{OccurrenceKey: "x"})
	h.Append(bad)
	if got := h.Skipped[projections.SkipKey{Projector: "calendar", Type: events.TypeCalendarEventRemoved}]; got != 2 {
		t.Fatalf("skips %d", got)
	}
}

func TestProjectorContract(t *testing.T) {
	p := projector.New()
	if p.Name() != "calendar" || p.SchemaVersion() != projector.SchemaVersion || len(p.Handles()) != 5 {
		t.Fatal("contract")
	}
	for _, tbl := range p.Tables() {
		if tbl == "calendar_sync_state" {
			t.Fatal("sync bookkeeping must survive rebuilds")
		}
	}
}

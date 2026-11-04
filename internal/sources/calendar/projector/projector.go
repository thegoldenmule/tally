// Package projector is the calendar projection (WP F, PLAN.md §5.4). It
// maintains calendar_sources and calendar_events from the calendar.* events;
// both tables are created by the f_calendar migration. The poller's sync
// bookkeeping (calendar_sync_state) is not event-derived and is not touched by
// a rebuild.
package projector

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// SchemaVersion changes when the projection's output for the same events changes.
// Version 2 (CCR K-1) adds calendar_sources.allow_private.
const SchemaVersion = 2

// Projector implements [projections.Projector] for the calendar.
type Projector struct{}

var _ projections.Projector = Projector{}

// New returns the calendar projector.
func New() Projector { return Projector{} }

// Name implements [projections.Projector].
func (Projector) Name() string { return "calendar" }

// SchemaVersion implements [projections.Projector].
func (Projector) SchemaVersion() int { return SchemaVersion }

// Handles implements [projections.Projector].
func (Projector) Handles() []string {
	return []string{
		events.TypeCalendarSourceAdded, events.TypeCalendarSourceUpdated, events.TypeCalendarSourceRemoved,
		events.TypeCalendarEventUpserted, events.TypeCalendarEventRemoved,
	}
}

// Tables implements [projections.Projector]. calendar_sync_state is
// deliberately absent: it is poller bookkeeping.
func (Projector) Tables() []string { return []string{"calendar_sources", "calendar_events"} }

// Apply implements [projections.Projector].
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	q := db.New(tx)
	id, ok := strings.CutPrefix(env.Stream, "calendar:")
	if !ok || id == "" {
		return projections.Skip(sql.ErrNoRows)
	}
	switch env.Type {
	case events.TypeCalendarSourceAdded, events.TypeCalendarSourceUpdated:
		var kind, name, ref, host string
		var approved []string
		var allowPrivate bool
		if env.Type == events.TypeCalendarSourceAdded {
			p, err := events.DecodeAs[events.CalendarSourceAddedV1](events.Default, env)
			if err != nil {
				return projections.Skip(err)
			}
			kind, name, ref, host, approved, allowPrivate = string(p.Kind), p.DisplayName, p.SecretRef, p.Host, p.ApprovedHosts, p.AllowPrivate
		} else {
			p, err := events.DecodeAs[events.CalendarSourceUpdatedV1](events.Default, env)
			if err != nil {
				return projections.Skip(err)
			}
			kind, name, ref, host, approved, allowPrivate = string(p.Kind), p.DisplayName, p.SecretRef, p.Host, p.ApprovedHosts, p.AllowPrivate
		}
		if approved == nil {
			approved = []string{}
		}
		hosts, _ := json.Marshal(approved)
		return q.UpsertCalendarSource(ctx, db.UpsertCalendarSourceParams{
			ID: id, Kind: kind, DisplayName: name, SecretRef: ref, Host: host,
			ApprovedHostsJson: string(hosts), AllowPrivate: b2i(allowPrivate), AddedAt: ts(env.OccurredAt),
		})
	case events.TypeCalendarSourceRemoved:
		if _, err := events.DecodeAs[events.CalendarSourceRemovedV1](events.Default, env); err != nil {
			return projections.Skip(err)
		}
		if err := q.DeleteCalendarEventsBySource(ctx, id); err != nil {
			return err
		}
		if err := q.DeleteCalendarSyncState(ctx, id); err != nil {
			return err
		}
		return q.DeleteCalendarSource(ctx, id)
	case events.TypeCalendarEventUpserted:
		p, err := events.DecodeAs[events.CalendarEventUpsertedV1](events.Default, env)
		if err != nil {
			return projections.Skip(err)
		}
		return q.UpsertCalendarEvent(ctx, db.UpsertCalendarEventParams{
			SourceID: id, OccurrenceKey: p.OccurrenceKey, Start: ts(p.Start), EndAt: ts(p.End),
			AllDay: b2i(p.AllDay), Title: p.Title, Status: string(p.Status), MyRsvp: string(p.MyRSVP),
			Transparency: string(p.Transparency), OrganizerIsMe: b2i(p.OrganizerIsMe), Organizer: p.Organizer,
			AttendeeCount: int64(p.AttendeeCount), MeetingUrl: p.MeetingURL, Hash: p.Hash,
		})
	case events.TypeCalendarEventRemoved:
		p, err := events.DecodeAs[events.CalendarEventRemovedV1](events.Default, env)
		if err != nil {
			return projections.Skip(err)
		}
		return q.DeleteCalendarEvent(ctx, db.DeleteCalendarEventParams{SourceID: id, OccurrenceKey: p.OccurrenceKey})
	}
	return nil
}

// ts stores instants in the fixed-width layout shared by the whole database, so
// string comparison orders them correctly.
func ts(t time.Time) string { return t.UTC().Format(store.TimeLayout) }

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

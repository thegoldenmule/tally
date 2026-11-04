package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// FormatTime formats t for a TEXT column: UTC in [TimeLayout], which sorts
// lexically. The zero time formats as "".
func FormatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(TimeLayout)
}

// ParseTime parses a TEXT instant written by [FormatTime] (any RFC 3339
// precision is accepted). "" parses as the zero time.
func ParseTime(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: bad instant %q: %w", s, err)
	}
	return t.UTC(), nil
}

// EnvelopeFromDB maps a row of the events table to an [events.Envelope].
func EnvelopeFromDB(e db.Event) (events.Envelope, error) {
	occurred, err := ParseTime(e.OccurredAt)
	if err != nil {
		return events.Envelope{}, err
	}
	recorded, err := ParseTime(e.RecordedAt)
	if err != nil {
		return events.Envelope{}, err
	}
	return events.Envelope{
		Seq: e.Seq, ID: e.ID, Stream: e.Stream, StreamVersion: e.StreamVersion,
		Type: e.Type, TypeVersion: int(e.TypeVersion),
		OccurredAt: occurred, RecordedAt: recorded,
		Source: events.Source(e.Source), Actor: events.Actor(e.Actor.String),
		CausationID: e.CausationID.String, CorrelationID: e.CorrelationID.String,
		Data: json.RawMessage(e.Data),
	}, nil
}

// EnvelopesFromDB maps rows with [EnvelopeFromDB].
func EnvelopesFromDB(rows []db.Event) ([]events.Envelope, error) {
	out := make([]events.Envelope, 0, len(rows))
	for _, r := range rows {
		env, err := EnvelopeFromDB(r)
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	return out, nil
}

// InsertParams maps an envelope (without Seq, which the database assigns)
// to the parameters of the InsertEvent query.
func InsertParams(env events.Envelope) db.InsertEventParams {
	return db.InsertEventParams{
		ID: env.ID, Stream: env.Stream, StreamVersion: env.StreamVersion,
		Type: env.Type, TypeVersion: int64(env.TypeVersion),
		OccurredAt: FormatTime(env.OccurredAt), RecordedAt: FormatTime(env.RecordedAt),
		Source: string(env.Source), Actor: nullString(string(env.Actor)),
		CausationID: nullString(env.CausationID), CorrelationID: nullString(env.CorrelationID),
		Data: string(env.Data),
	}
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

package calendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"tally/internal/model"
	"tally/internal/store/db"
)

// Source is a configured calendar source as the poller sees it: the Sources
// page view plus the keyring reference of its secret.
type Source struct {
	model.CalendarSource
	// SecretRef is the key in the [SecretStore].
	SecretRef string
}

// Known is what the projection holds about one occurrence; the poller diffs
// the fetched window against it.
type Known struct {
	Key   string
	Start time.Time
	Hash  string
}

// Repo reads the calendar projection and keeps the poller's sync bookkeeping
// (calendar_sync_state, which a projection rebuild does not clear).
type Repo interface {
	// Sources lists the configured sources with their sync status.
	Sources(ctx context.Context) ([]Source, error)
	// Known lists the occurrences the projection holds for a source.
	Known(ctx context.Context, sourceID string) ([]Known, error)
	// SaveSyncState records the outcome of a sync. last_sync_at only moves on
	// success (errMsg == ""); a failure keeps the previous success time.
	SaveSyncState(ctx context.Context, sourceID string, at time.Time, errMsg string) error
}

type sqlRepo struct{ q *db.Queries }

// NewRepo returns a [Repo] over the application database (a *sql.DB, or a
// transaction inside a Commander function).
func NewRepo(d db.DBTX) Repo { return sqlRepo{db.New(d)} }

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func (r sqlRepo) Sources(ctx context.Context) ([]Source, error) {
	rows, err := r.q.ListCalendarSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Source, 0, len(rows))
	for _, row := range rows {
		s := Source{SecretRef: row.SecretRef}
		s.ID, s.Kind, s.DisplayName, s.Host = row.ID, model.CalendarSourceKind(row.Kind), row.DisplayName, row.Host
		s.ApprovedHosts = []string{}
		if err := json.Unmarshal([]byte(row.ApprovedHostsJson), &s.ApprovedHosts); err != nil {
			return nil, fmt.Errorf("calendar: source %s approved hosts: %w", row.ID, err)
		}
		if st, err := r.q.GetCalendarSyncState(ctx, row.ID); err == nil {
			if st.LastSyncAt.Valid {
				t := parseTime(st.LastSyncAt.String)
				s.LastSyncAt = &t
			}
			s.LastError = st.LastError
		}
		n, err := r.q.CountCalendarEventsBySource(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		s.EventCount = int(n)
		out = append(out, s)
	}
	return out, nil
}

func (r sqlRepo) Known(ctx context.Context, sourceID string) ([]Known, error) {
	rows, err := r.q.ListCalendarEventsBySource(ctx, sourceID)
	if err != nil {
		return nil, err
	}
	out := make([]Known, len(rows))
	for i, row := range rows {
		out[i] = Known{Key: row.OccurrenceKey, Start: parseTime(row.Start), Hash: row.Hash}
	}
	return out, nil
}

func (r sqlRepo) SaveSyncState(ctx context.Context, sourceID string, at time.Time, errMsg string) error {
	var last sql.NullString
	if errMsg == "" {
		last = sql.NullString{String: formatTime(at), Valid: true}
	}
	return r.q.PutCalendarSyncState(ctx, db.PutCalendarSyncStateParams{SourceID: sourceID, LastSyncAt: last, LastError: errMsg})
}

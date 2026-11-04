package calendar

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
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

// Repo reads the calendar projection. It is read-only: back it with the read
// pool.
type Repo interface {
	// Sources lists the configured sources with their sync status.
	Sources(ctx context.Context) ([]Source, error)
	// Known lists the occurrences the projection holds for a source.
	Known(ctx context.Context, sourceID string) ([]Known, error)
}

// SyncStateStore records the outcome of each sync (calendar_sync_state, which
// a projection rebuild does not clear). It writes, so back it with the writer
// connection, not the read pool.
type SyncStateStore interface {
	// SaveSyncState records a sync. last_sync_at only moves on success
	// (errMsg == ""); a failure keeps the previous success time.
	SaveSyncState(ctx context.Context, sourceID string, at time.Time, errMsg string) error
}

type sqlRepo struct{ q *db.Queries }

// NewRepo returns a read-only [Repo] over a read handle (a *sql.DB from the
// read pool, or a transaction).
func NewRepo(d db.DBTX) Repo { return sqlRepo{db.New(d)} }

type sqlSyncState struct{ q *db.Queries }

// NewSyncStateStore returns a [SyncStateStore] over the writer connection.
func NewSyncStateStore(w db.DBTX) SyncStateStore { return sqlSyncState{db.New(w)} }

// parseTime reads a stored instant ([store.TimeLayout]).
func parseTime(s string) time.Time {
	t, err := time.Parse(store.TimeLayout, s)
	if err != nil {
		t, _ = time.Parse(time.RFC3339Nano, s)
	}
	return t
}

// formatTime writes an instant in the fixed-width UTC layout the rest of the
// database uses, so string order equals time order.
func formatTime(t time.Time) string { return t.UTC().Format(store.TimeLayout) }

func (r sqlRepo) Sources(ctx context.Context) ([]Source, error) {
	rows, err := r.q.ListCalendarSources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Source, 0, len(rows))
	for _, row := range rows {
		s := Source{SecretRef: row.SecretRef}
		s.ID, s.Kind, s.DisplayName, s.Host = row.ID, model.CalendarSourceKind(row.Kind), row.DisplayName, row.Host
		s.AllowPrivate = row.AllowPrivate != 0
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

func (r sqlSyncState) SaveSyncState(ctx context.Context, sourceID string, at time.Time, errMsg string) error {
	var last sql.NullString
	if errMsg == "" {
		last = sql.NullString{String: formatTime(at), Valid: true}
	}
	return r.q.PutCalendarSyncState(ctx, db.PutCalendarSyncStateParams{SourceID: sourceID, LastSyncAt: last, LastError: errMsg})
}

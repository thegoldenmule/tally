// Package entries is the entries projector (PLAN.md §5.4): one row per
// timesheet entry, built from the entry:<ulid> stream. Command handlers
// (WP H) validate against it; the engine reads non-deleted entries as pinned
// inputs.
//
// Deletion is soft: entry.deleted sets the deleted flag and keeps every
// field, so entry.restored only clears the flag (a no-op when the entry is
// not deleted). version is always the entry stream's version, including
// undo.applied / redo.applied markers on the stream, so it is what commands
// send back as expected_version.
package entries

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "entries"

// Projector maintains the entries table.
type Projector struct{}

// New returns the entries projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return 1 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{
		events.TypeEntryCreated, events.TypeEntryUpdated, events.TypeEntrySplit, events.TypeEntryMerged,
		events.TypeEntryDeleted, events.TypeEntryRestored, events.TypeUndoApplied, events.TypeRedoApplied,
	}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"entries"} }

// Apply implements projections.Projector.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	if !strings.HasPrefix(env.Stream, "entry:") {
		return nil // undo/redo markers on other streams
	}
	id, err := pjutil.StreamID(env, "entry")
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	v, err := pjutil.Decode(env)
	if err != nil {
		// Keep version equal to the stream version even for events this
		// binary cannot interpret.
		if verr := q.SetEntryVersion(ctx, db.SetEntryVersionParams{ID: id, Version: env.StreamVersion}); verr != nil {
			return verr
		}
		return err
	}
	if c, ok := v.(events.EntryCreatedV1); ok {
		e := db.Entry{
			ID: id, Version: env.StreamVersion, Date: c.Date.String(), StartAt: pjutil.Time(c.Start),
			EndAt: pjutil.Time(c.End), ProjectID: c.ProjectID, TaskID: c.TaskID, Description: c.Description,
			Billable: pjutil.Int(c.Billable), Origin: string(c.Origin),
		}
		if c.ProposalSnapshot != nil {
			e.ProposalID = c.ProposalSnapshot.ProposalID
		}
		return save(ctx, q, e)
	}
	e, err := q.GetEntry(ctx, id)
	if pjutil.NotFound(err) {
		return nil // no entry.created seen (cannot happen through the commands)
	}
	if err != nil {
		return err
	}
	e.Version = env.StreamVersion
	switch p := v.(type) {
	case events.EntryUpdatedV1:
		if p.Date != nil {
			e.Date = p.Date.String()
		}
		if p.Start != nil {
			e.StartAt = pjutil.Time(*p.Start)
		}
		if p.End != nil {
			e.EndAt = pjutil.Time(*p.End)
		}
		if p.ProjectID != nil {
			e.ProjectID = *p.ProjectID
		}
		if p.TaskID != nil {
			e.TaskID = *p.TaskID
		}
		if p.Description != nil {
			e.Description = *p.Description
		}
		if p.Billable != nil {
			e.Billable = pjutil.Int(*p.Billable)
		}
	case events.EntrySplitV1:
		e.EndAt = pjutil.Time(p.At)
	case events.EntryMergedV1:
		e.StartAt, e.EndAt = pjutil.Time(p.Start), pjutil.Time(p.End)
	case events.EntryDeletedV1:
		e.Deleted = 1
	case events.EntryRestoredV1:
		e.Deleted = 0
	}
	return save(ctx, q, e)
}

// StreamPrefixes implements projections.StreamVersioner.
func (Projector) StreamPrefixes() []string { return []string{"entry:"} }

// SetStreamVersion implements projections.StreamVersioner: the entry's
// version follows every event on its stream, including types this binary
// does not handle.
func (Projector) SetStreamVersion(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	id := strings.TrimPrefix(env.Stream, "entry:")
	return projections.Queries(ctx, tx).SetEntryVersion(ctx, db.SetEntryVersionParams{ID: id, Version: env.StreamVersion})
}

func save(ctx context.Context, q *db.Queries, e db.Entry) error {
	return q.UpsertEntry(ctx, db.UpsertEntryParams(e))
}

// Row is an entry with its projection-only fields.
type Row struct {
	model.Entry
	// ProposalID is the proposal the entry was accepted from, if any.
	ProposalID string `json:"proposal_id,omitempty"`
	Deleted    bool   `json:"deleted"`
}

// Get returns one entry, deleted or not; ok is false when it does not exist.
func Get(ctx context.Context, q db.DBTX, id string) (Row, bool, error) {
	r, err := db.New(q).GetEntry(ctx, id)
	if pjutil.NotFound(err) {
		return Row{}, false, nil
	}
	if err != nil {
		return Row{}, false, err
	}
	row, err := toRow(r)
	return row, err == nil, err
}

// ForDate returns the day's non-deleted entries in start order.
func ForDate(ctx context.Context, q db.DBTX, date model.LocalDate) ([]model.Entry, error) {
	rows, err := db.New(q).ListEntriesByDate(ctx, date.String())
	if err != nil {
		return nil, err
	}
	out := make([]model.Entry, 0, len(rows))
	for _, r := range rows {
		row, err := toRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, row.Entry)
	}
	return out, nil
}

func toRow(r db.Entry) (Row, error) {
	var d model.LocalDate
	if err := d.UnmarshalText([]byte(r.Date)); err != nil {
		return Row{}, err
	}
	var start, end time.Time
	var err error
	if start, err = pjutil.ParseTime(r.StartAt); err != nil {
		return Row{}, err
	}
	if end, err = pjutil.ParseTime(r.EndAt); err != nil {
		return Row{}, err
	}
	return Row{
		Entry: model.Entry{
			ID: r.ID, Version: r.Version, Date: d, Start: start, End: end, ProjectID: r.ProjectID,
			TaskID: r.TaskID, Description: r.Description, Billable: pjutil.Bool(r.Billable),
			Origin: model.EntryOrigin(r.Origin),
		},
		ProposalID: r.ProposalID, Deleted: pjutil.Bool(r.Deleted),
	}, nil
}

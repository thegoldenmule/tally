// Package days is the days projector (PLAN.md §5.4): per-day status
// (approved or open), gap marks, dismissed proposals and ignored conflicts,
// all from the day:<YYYY-MM-DD> stream. The engine reads gap marks and the
// dismissed/ignored ids as inputs; command handlers read the status for the
// 423 day lock.
package days

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "days"

// Projector maintains days, gap_marks, dismissed_proposals and ignored_conflicts.
type Projector struct{}

// New returns the days projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return 1 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{
		events.TypeGapMarked, events.TypeGapUnmarked, events.TypeDayApproved, events.TypeDayReopened,
		events.TypeExportCompleted, events.TypeProposalDismissed, events.TypeProposalUndismissed,
		events.TypeConflictIgnored, events.TypeConflictUnignored, events.TypeUndoApplied, events.TypeRedoApplied,
	}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string {
	return []string{"days", "gap_marks", "dismissed_proposals", "ignored_conflicts"}
}

// Apply implements projections.Projector. Every day-stream event updates the
// day row's version (the day stream version); the row is created on the
// first one with status "open".
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	if !strings.HasPrefix(env.Stream, "day:") {
		return nil
	}
	date, err := pjutil.StreamID(env, "day")
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	day, err := q.GetDay(ctx, date)
	switch {
	case pjutil.NotFound(err):
		day = db.Day{Date: date, Status: string(model.DayOpen), ApprovedEntryIdsJson: "[]"}
	case err != nil:
		return err
	}
	day.Version = env.StreamVersion
	v, decErr := pjutil.Decode(env)
	if decErr == nil {
		if err := apply(ctx, q, &day, env, v); err != nil {
			return err
		}
	}
	if err := q.UpsertDay(ctx, db.UpsertDayParams(day)); err != nil {
		return err
	}
	return decErr
}

// StreamPrefixes implements projections.StreamVersioner.
func (Projector) StreamPrefixes() []string { return []string{"day:"} }

// SetStreamVersion implements projections.StreamVersioner: the day row
// (created open if needed) follows every event on the day stream.
func (Projector) SetStreamVersion(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	date := strings.TrimPrefix(env.Stream, "day:")
	return projections.Queries(ctx, tx).SetDayVersion(ctx, db.SetDayVersionParams{Date: date, Version: env.StreamVersion})
}

func apply(ctx context.Context, q *db.Queries, day *db.Day, env events.Envelope, v any) error {
	date := day.Date
	switch p := v.(type) {
	case events.GapMarkedV1:
		return q.UpsertGapMark(ctx, db.UpsertGapMarkParams{
			GapID: p.GapID, Date: date, StartAt: pjutil.Time(p.Start), EndAt: pjutil.Time(p.End), Kind: string(p.Kind),
		})
	case events.GapUnmarkedV1:
		return q.DeleteGapMark(ctx, p.GapID)
	case events.DayApprovedV1:
		at := env.OccurredAt
		day.Status, day.ApprovedAt, day.EntriesHash = string(model.DayApproved), pjutil.NullTime(&at), p.EntriesHash
		day.ApprovedEntryIdsJson = pjutil.JSON(p.EntryIDs, "[]")
	case events.DayReopenedV1:
		day.Status, day.ApprovedAt, day.EntriesHash = string(model.DayOpen), sql.NullString{}, p.EntriesHash
		day.ApprovedEntryIdsJson = "[]"
	case events.ProposalDismissedV1:
		for _, id := range p.ProposalIDs {
			row := db.InsertDismissedProposalParams{Date: date, ProposalID: id}
			for _, r := range p.Ranges {
				if r.ProposalID == id && r.Start.Before(r.End) {
					row.StartAt, row.EndAt, row.ProjectID = pjutil.Time(r.Start), pjutil.Time(r.End), r.ProjectID
					break
				}
			}
			if err := q.InsertDismissedProposal(ctx, row); err != nil {
				return err
			}
		}
	case events.ProposalUndismissedV1:
		for _, id := range p.ProposalIDs {
			if err := q.DeleteDismissedProposal(ctx, db.DeleteDismissedProposalParams{Date: date, ProposalID: id}); err != nil {
				return err
			}
		}
	case events.ConflictIgnoredV1:
		return q.InsertIgnoredConflict(ctx, db.InsertIgnoredConflictParams{Date: date, ConflictID: p.ConflictID})
	case events.ConflictUnignoredV1:
		return q.DeleteIgnoredConflict(ctx, db.DeleteIgnoredConflictParams{Date: date, ConflictID: p.ConflictID})
	}
	return nil
}

// State is the projected state of one day: what the engine inputs and the
// day lock need.
type State struct {
	Status model.DayStatus
	// Version is the day stream version (0 for a day without events).
	Version int64
	// ApprovedAt, EntriesHash and ApprovedEntryIDs describe the current
	// approval; EntriesHash is the reopen-time hash after day.reopened.
	ApprovedAt       *time.Time
	EntriesHash      string
	ApprovedEntryIDs []string
	// GapMarks are the day's gap marks that are not unmarked.
	GapMarks []model.GapMark
	// DismissedProposalIDs and IgnoredConflictIDs are sorted.
	DismissedProposalIDs []string
	IgnoredConflictIDs   []string
	// DismissedRanges are the recorded ranges and projects of the dismissed
	// proposals (dismissals from events without ranges have none), sorted.
	DismissedRanges []model.DismissedRange
}

// Load returns the projected state of date. A day without events is open,
// version 0, with nothing marked.
func Load(ctx context.Context, q db.DBTX, date model.LocalDate) (State, error) {
	qs := db.New(q)
	st := State{Status: model.DayOpen, ApprovedEntryIDs: []string{}, GapMarks: []model.GapMark{},
		DismissedProposalIDs: []string{}, IgnoredConflictIDs: []string{}, DismissedRanges: []model.DismissedRange{}}
	d, err := qs.GetDay(ctx, date.String())
	switch {
	case pjutil.NotFound(err):
	case err != nil:
		return st, err
	default:
		st.Status, st.Version, st.EntriesHash = model.DayStatus(d.Status), d.Version, d.EntriesHash
		if st.ApprovedAt, err = pjutil.ParseNullTime(d.ApprovedAt); err != nil {
			return st, err
		}
		if err := json.Unmarshal([]byte(d.ApprovedEntryIdsJson), &st.ApprovedEntryIDs); err != nil {
			return st, err
		}
	}
	gaps, err := qs.ListGapMarksByDate(ctx, date.String())
	if err != nil {
		return st, err
	}
	for _, g := range gaps {
		m := model.GapMark{GapID: g.GapID, Date: date, Kind: model.GapKind(g.Kind)}
		if m.Start, err = pjutil.ParseTime(g.StartAt); err != nil {
			return st, err
		}
		if m.End, err = pjutil.ParseTime(g.EndAt); err != nil {
			return st, err
		}
		st.GapMarks = append(st.GapMarks, m)
	}
	dismissed, err := qs.ListDismissedProposals(ctx, date.String())
	if err != nil {
		return st, err
	}
	for _, d := range dismissed {
		st.DismissedProposalIDs = append(st.DismissedProposalIDs, d.ProposalID)
		if d.StartAt == "" {
			continue
		}
		iv := model.DismissedRange{ProjectID: d.ProjectID}
		if iv.Start, err = pjutil.ParseTime(d.StartAt); err != nil {
			return st, err
		}
		if iv.End, err = pjutil.ParseTime(d.EndAt); err != nil {
			return st, err
		}
		st.DismissedRanges = append(st.DismissedRanges, iv)
	}
	slices.SortFunc(st.DismissedRanges, func(a, b model.DismissedRange) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.ProjectID, b.ProjectID))
	})
	if ids, err := qs.ListIgnoredConflicts(ctx, date.String()); err != nil {
		return st, err
	} else if ids != nil {
		st.IgnoredConflictIDs = ids
	}
	return st, nil
}

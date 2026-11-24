package day

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Accept turns proposals of date into entries (origin "proposal", with a
// proposal snapshot), under one correlation id. inputsHash is the
// DayModel.inputs_hash the client saw: when the day's inputs changed since,
// the proposals may have changed too, and Accept fails with a
// [*ConflictError] (reason "inputs_hash"). With all, every current proposal
// is accepted; otherwise ids lists them.
func (s *Service) Accept(ctx context.Context, date model.LocalDate, ids []string, all bool, inputsHash string) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if inputsHash == "" {
			return invalid("inputs_hash", "inputs_hash is required")
		}
		if !all && len(ids) == 0 {
			return invalid("proposal_ids", "pass proposal_ids or all")
		}
		if err := c.lock(date); err != nil {
			return err
		}
		b := &daymodel.Builder{DB: c.q, UpdateSource: s.UpdateSource}
		snap, err := b.Snapshot(c.ctx, date)
		if err != nil {
			return err
		}
		if snap.Hash != inputsHash {
			return &ConflictError{Reason: ConflictInputsHash,
				Message: "the suggestions of " + date.String() + " changed since you loaded the day; refetch it and try again"}
		}
		dm := engine.Propose(date, snap.Zone, snap.Inputs, snap.Settings)
		chosen := dm.Proposals
		if !all {
			byID := map[string]model.Proposal{}
			for _, p := range dm.Proposals {
				byID[p.ID] = p
			}
			chosen = nil
			for _, id := range ids {
				p, ok := byID[id]
				if !ok {
					return invalid("proposal_ids", "proposal %s is not a current suggestion of %s", id, date)
				}
				if !slices.ContainsFunc(chosen, func(x model.Proposal) bool { return x.ID == id }) {
					chosen = append(chosen, p)
				}
			}
		}
		if len(chosen) == 0 {
			return invalid("proposal_ids", "%s has no suggestions to accept", date)
		}
		pieces := slices.Clone(dm.Entries)
		accepted := make(map[string]bool, len(chosen))
		for _, p := range chosen {
			pdate, err := c.placed(p.Start, p.End)
			if err != nil {
				return err
			}
			if err := c.lock(pdate); err != nil {
				return err
			}
			id, st := c.newEntry()
			if err := c.emitEntry(id, st, events.EntryCreatedV1{
				Date: pdate, Start: p.Start.UTC(), End: p.End.UTC(), ProjectID: p.Key.ProjectID, TaskID: p.Key.TaskID,
				Description: p.Description, Billable: p.Key.Billable, Origin: model.OriginProposal,
				ProposalSnapshot: &model.ProposalSnapshot{EngineVersion: dm.EngineVersion, ProposalID: p.ID,
					Confidence: p.Confidence, Evidence: slices.Clone(p.Evidence)},
			}); err != nil {
				return err
			}
			pieces = append(pieces, st.entry(id))
			accepted[id] = true
		}
		return c.combineTouching(date, snap.Zone, pieces, accepted)
	})
}

// combineTouching merges every run of same-key entries (project, task,
// billable) that touch or overlap and contain an entry of touched. Runs
// elsewhere are left alone: existing splits are intentional. Accept and
// Patch share it, so the combined result and its single correlation id (one
// undo step) are the same whichever edit made the entries meet.
func (c *tx) combineTouching(date model.LocalDate, zone *time.Location, pieces []model.Entry, touched map[string]bool) error {
	bounds := intervals.DayBounds(date, zone)
	pieces = slices.DeleteFunc(slices.Clone(pieces), func(e model.Entry) bool {
		return e.Date != date || e.Start.Before(bounds.Start) || e.End.After(bounds.End)
	})
	slices.SortStableFunc(pieces, func(a, b model.Entry) int { return a.Start.Compare(b.Start) })
	type key struct {
		project, task string
		billable      bool
	}
	var order []key
	groups := map[key][]model.Entry{}
	for _, e := range pieces {
		k := key{e.ProjectID, e.TaskID, e.Billable}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], e)
	}
	for _, k := range order {
		group := groups[k]
		for len(group) > 0 {
			n, end := 1, group[0].End
			for n < len(group) && !group[n].Start.After(end) {
				if group[n].End.After(end) {
					end = group[n].End
				}
				n++
			}
			run := group[:n]
			group = group[n:]
			if n < 2 || !slices.ContainsFunc(run, func(e model.Entry) bool { return touched[e.ID] }) {
				continue
			}
			if err := c.combineRun(run); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *tx) combineRun(run []model.Entry) error {
	var ids, notes []string
	var states []*entryState
	for _, e := range run {
		st, err := c.entry(e.ID)
		if err != nil {
			return err
		}
		ids = append(ids, e.ID)
		states = append(states, st)
		if e.Description != "" && !slices.Contains(notes, e.Description) {
			notes = append(notes, e.Description)
		}
	}
	if err := c.mergeEntries(ids, states); err != nil {
		return err
	}
	if description := strings.Join(notes, "\n"); description != states[0].Description {
		if err := c.emitEntry(ids[0], states[0], events.EntryUpdatedV1{Description: &description}); err != nil {
			return err
		}
	}
	return nil
}

// Dismiss hides proposals of date (proposal.dismissed). The event records
// the range and project of every id that is a current proposal, so the
// engine keeps that project's suggestions out of that time even after the
// proposal's range changes. An id that is not current is recorded without a range.
func (s *Service) Dismiss(ctx context.Context, date model.LocalDate, ids []string) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		ids = cleanIDs(ids)
		if len(ids) == 0 {
			return invalid("proposal_ids", "no proposal ids")
		}
		if err := c.lock(date); err != nil {
			return err
		}
		b := &daymodel.Builder{DB: c.q, UpdateSource: s.UpdateSource}
		snap, err := b.Snapshot(c.ctx, date)
		if err != nil {
			return err
		}
		var ranges []events.DismissedRange
		for _, p := range engine.Propose(date, snap.Zone, snap.Inputs, snap.Settings).Proposals {
			if slices.Contains(ids, p.ID) {
				ranges = append(ranges, events.DismissedRange{ProposalID: p.ID, ProjectID: p.Key.ProjectID, Start: p.Start.UTC(), End: p.End.UTC()})
			}
		}
		return c.emitDay(date, events.ProposalDismissedV1{ProposalIDs: ids, Ranges: ranges})
	})
}

// Undismiss shows dismissed proposals of date again (proposal.undismissed).
func (s *Service) Undismiss(ctx context.Context, date model.LocalDate, ids []string) (Result, error) {
	return s.proposalIDs(ctx, date, ids, func(ids []string) any { return events.ProposalUndismissedV1{ProposalIDs: ids} })
}

func (s *Service) proposalIDs(ctx context.Context, date model.LocalDate, ids []string, payload func([]string) any) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		ids = cleanIDs(ids)
		if len(ids) == 0 {
			return invalid("proposal_ids", "no proposal ids")
		}
		if err := c.lock(date); err != nil {
			return err
		}
		return c.emitDay(date, payload(ids))
	})
}

// IgnoreConflict hides a conflict of date (conflict.ignored). Ignoring is
// allowed on approved days. An already-ignored conflict needs no new event.
func (s *Service) IgnoreConflict(ctx context.Context, date model.LocalDate, id string) (Result, error) {
	return s.conflict(ctx, date, id, events.ConflictIgnoredV1{ConflictID: id})
}

// UnignoreConflict shows an ignored conflict of date again.
func (s *Service) UnignoreConflict(ctx context.Context, date model.LocalDate, id string) (Result, error) {
	return s.conflict(ctx, date, id, events.ConflictUnignoredV1{ConflictID: id})
}

func (s *Service) conflict(ctx context.Context, date model.LocalDate, id string, payload any) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if strings.TrimSpace(id) == "" {
			return invalid("id", "conflict id is required")
		}
		if _, ignoring := payload.(events.ConflictIgnoredV1); ignoring {
			b := &daymodel.Builder{DB: c.q, UpdateSource: s.UpdateSource}
			snap, err := b.Snapshot(c.ctx, date)
			if err != nil {
				return err
			}
			if slices.Contains(snap.Inputs.IgnoredConflictIDs, id) {
				return nil
			}
			if _, err := currentConflict(snap, id); err != nil {
				return err
			}
		}
		return c.emitDay(date, payload)
	})
}

func cleanIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// MarkGap marks [start, end) of date as a break, personal, non-billable or
// acknowledged-unknown time (gap.marked with a new gap id).
func (s *Service) MarkGap(ctx context.Context, date model.LocalDate, start, end time.Time, kind model.GapKind) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		switch kind {
		case model.GapBreak, model.GapPersonal, model.GapNonBillable, model.GapUnknownAck:
		default:
			return invalid("kind", "unknown gap kind %q", kind)
		}
		if date.IsZero() {
			return invalid("date", "date is required")
		}
		start, end = start.UTC(), end.UTC()
		if !start.Before(end) {
			return invalid("end", "start must be before end")
		}
		_, loc, err := c.cfg()
		if err != nil {
			return err
		}
		if b := intervals.DayBounds(date, loc); start.Before(b.Start) || end.After(b.End) {
			return invalid("start", "the gap must lie within %s", date)
		}
		if err := c.lock(date); err != nil {
			return err
		}
		m := model.GapMark{GapID: s.newID(), Date: date, Start: start, End: end, Kind: kind}
		c.marks = append(c.marks, m)
		return c.emitDay(date, events.GapMarkedV1{GapID: m.GapID, Start: start, End: end, Kind: kind})
	})
}

// UnmarkGap removes a gap mark (gap.unmarked).
func (s *Service) UnmarkGap(ctx context.Context, gapID string) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		g, err := db.New(c.q).GetGapMark(c.ctx, gapID)
		if pjutil.NotFound(err) || (err == nil && g.Deleted != 0) {
			return &NotFoundError{Kind: "gap mark", ID: gapID}
		}
		if err != nil {
			return fmt.Errorf("day: gap mark %s: %w", gapID, err)
		}
		date, err := model.ParseLocalDate(g.Date)
		if err != nil {
			return err
		}
		if err := c.lock(date); err != nil {
			return err
		}
		return c.emitDay(date, events.GapUnmarkedV1{GapID: gapID})
	})
}

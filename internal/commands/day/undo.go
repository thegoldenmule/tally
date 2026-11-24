package day

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Undo reverts the user action with correlation id cid (PLAN.md §8.2):
// each stream it touched gets an undo.applied marker followed by the
// compensating events, all under a new correlation id whose causation id is
// cid. A created entry is deleted, a deleted (or merge-absorbed) entry is
// restored with entry.restored, a patched, split or merged entry gets an
// entry.updated back to its earlier fields, and day-stream changes (gap
// marks, dismissals, ignored conflicts) get their inverse.
//
// Undo is refused with a [*ConflictError] when the action is already undone
// (reason "already_undone"), or when a later change that is not itself
// undone altered what the action did (reason "superseded"): the fields the
// action changed must still hold the values it set. Undoing several actions
// in reverse order therefore works, and so does undo after an unrelated
// edit of another field of the same entry.
func (s *Service) Undo(ctx context.Context, cid string) (Result, error) {
	return s.replay(ctx, cid, true)
}

// Redo re-applies an undone action (the inverse of [Service.Undo]), with
// redo.applied markers. It is refused when the action is not undone
// (reason "not_undone") or the state moved on since the undo ("superseded").
func (s *Service) Redo(ctx context.Context, cid string) (Result, error) {
	return s.replay(ctx, cid, false)
}

// undoable lists the event types undo and redo can compensate.
var undoable = map[string]bool{
	events.TypeEntryCreated: true, events.TypeEntryUpdated: true, events.TypeEntrySplit: true,
	events.TypeEntryMerged: true, events.TypeEntryDeleted: true, events.TypeEntryRestored: true,
	events.TypeGapMarked: true, events.TypeGapUnmarked: true,
	events.TypeProposalDismissed: true, events.TypeProposalUndismissed: true,
	events.TypeConflictIgnored: true, events.TypeConflictUnignored: true,
}

func (s *Service) replay(ctx context.Context, cid string, undo bool) (Result, error) {
	verb := "undo"
	if !undo {
		verb = "redo"
	}
	cid = strings.TrimSpace(cid)
	if cid == "" {
		return Result{}, invalid("correlation_id", "correlation_id is required")
	}
	return s.runCaused(ctx, cid, func(c *tx) error {
		rows, err := db.New(c.q).ListUndoEvents(c.ctx, sql.NullString{String: cid, Valid: true})
		if err != nil {
			return fmt.Errorf("day: %s: %w", verb, err)
		}
		all, err := store.EnvelopesFromDB(rows)
		if err != nil {
			return err
		}
		var action []events.Envelope
		undone := false
		for _, e := range all {
			switch {
			case e.CorrelationID == cid:
				action = append(action, e)
			case e.Type == events.TypeUndoApplied:
				undone = true
			case e.Type == events.TypeRedoApplied:
				undone = false
			}
		}
		if len(action) == 0 {
			return &NotFoundError{Kind: "correlation id", ID: cid}
		}
		for _, e := range action {
			if e.Type == events.TypeUndoApplied || e.Type == events.TypeRedoApplied {
				return invalid("correlation_id", "%s is itself an undo or redo; undo or redo the original action instead", cid)
			}
			if !undoable[e.Type] {
				return invalid("correlation_id", "%s events cannot be undone here", e.Type)
			}
		}
		switch {
		case undo && undone:
			return &ConflictError{Reason: ConflictAlreadyUndone, Message: "this change is already undone"}
		case !undo && !undone:
			return &ConflictError{Reason: ConflictNotUndone, Message: "this change is not undone, so there is nothing to redo"}
		}

		// The streams the action touched, in the order it touched them, and
		// the seq range of its events on each.
		var streams []string
		first, last := map[string]int64{}, map[string]int64{}
		for _, e := range action {
			if _, ok := first[e.Stream]; !ok {
				streams = append(streams, e.Stream)
				first[e.Stream] = e.Seq
			}
			last[e.Stream] = e.Seq
		}
		marker := func(stream string) (events.Draft, error) {
			var p any = events.UndoAppliedV1{TargetCorrelationID: cid}
			if !undo {
				p = events.RedoAppliedV1{TargetCorrelationID: cid}
			}
			return events.NewDraft(stream, p, c.meta(events.ExpectAny))
		}
		var superseded []string
		type plan struct {
			stream string
			apply  func() error
		}
		var plans []plan
		for _, stream := range streams {
			envs, err := c.t.ReadStream(c.ctx, stream, 0)
			if err != nil {
				return err
			}
			var before, after []events.Envelope
			for _, e := range envs {
				if e.Seq < first[stream] {
					before = append(before, e)
				}
				if e.Seq <= last[stream] {
					after = append(after, e)
				}
			}
			switch {
			case strings.HasPrefix(stream, "entry:"):
				id := strings.TrimPrefix(stream, "entry:")
				b, a, cur := foldEntry(before), foldEntry(after), foldEntry(envs)
				from, to := a, b // undo: the state must still be the action's result; go back
				if !undo {
					from, to = b, a
				}
				p, ok, err := c.entryPlan(id, cur, from, to, verb)
				if err != nil {
					return err
				}
				if !ok {
					superseded = append(superseded, stream)
					continue
				}
				plans = append(plans, plan{stream, p})
			case strings.HasPrefix(stream, "day:"):
				date, err := model.ParseLocalDate(strings.TrimPrefix(stream, "day:"))
				if err != nil {
					return err
				}
				b, a, cur := foldDay(date, before), foldDay(date, after), foldDay(date, envs)
				from, to := a, b
				if !undo {
					from, to = b, a
				}
				p, ok := c.dayPlan(date, cur, from, to)
				if !ok {
					superseded = append(superseded, stream)
					continue
				}
				plans = append(plans, plan{stream, p})
			default:
				return invalid("correlation_id", "events on %s cannot be undone here", stream)
			}
		}
		if len(superseded) > 0 {
			return &ConflictError{Reason: ConflictSuperseded, Streams: superseded,
				Message: "a later change altered what this change did, so it can no longer be " + verb + "ne"}
		}
		for _, p := range plans {
			m, err := marker(p.stream)
			if err != nil {
				return err
			}
			c.drafts = append(c.drafts, m)
			if strings.HasPrefix(p.stream, "entry:") {
				st := c.entries[strings.TrimPrefix(p.stream, "entry:")]
				st.Version++
				st.changed = true
			}
			if err := p.apply(); err != nil {
				return err
			}
		}
		return nil
	})
}

// entryPlan checks that the entry's current state matches from on what the
// action changed, and returns the function that appends the events taking
// it to to. ok is false when the entry moved on (superseded).
func (c *tx) entryPlan(id string, cur, from, to *entryState, reason string) (func() error, bool, error) {
	// The tracked state is the folded current one (it carries the version).
	c.entries[id] = cur
	c.order = append(c.order, id)
	// fields are the fields the action changed; only those are compensated,
	// so later edits of other fields survive the undo.
	var fields entryFields
	switch {
	case !from.Exists && !to.Exists:
		return func() error { return nil }, true, nil
	case !to.Exists:
		// The action created the entry: undo deletes it (soft).
		// Accept can create a proposal entry and absorb it in the same action.
		if !cur.Exists || cur.Deleted != from.Deleted || !sameFields(cur, from, allFields) {
			return nil, false, nil
		}
	case !from.Exists:
		// Redo of a creation: the undo deleted it; restore it.
		if !cur.Exists || !cur.Deleted || !sameFields(cur, to, allFields) {
			return nil, false, nil
		}
	default:
		fields = diffFields(from, to)
		if cur.Deleted != from.Deleted || !sameFields(cur, from, fields) {
			return nil, false, nil
		}
	}
	for _, d := range []model.LocalDate{cur.Date, to.Date} {
		if !d.IsZero() {
			if err := c.lock(d); err != nil {
				return nil, false, err
			}
		}
	}
	return func() error {
		emit := func(p any) error {
			d, err := events.NewDraft(events.EntryStream(id), p, c.meta(cur.Version))
			if err != nil {
				return err
			}
			c.drafts = append(c.drafts, d)
			cur.apply(p)
			cur.Version++
			cur.changed = true
			return nil
		}
		wantDeleted := !to.Exists || to.Deleted
		if !wantDeleted && cur.Deleted {
			if err := emit(events.EntryRestoredV1{Reason: reason}); err != nil {
				return err
			}
		}
		if fields.any() {
			if err := emit(patchTo(to, fields)); err != nil {
				return err
			}
		}
		if wantDeleted && !cur.Deleted {
			if err := emit(events.EntryDeletedV1{Reason: reason}); err != nil {
				return err
			}
		}
		return nil
	}, true, nil
}

// dayPlan is [tx.entryPlan] for a day stream.
func (c *tx) dayPlan(date model.LocalDate, cur, from, to *dayState) (func() error, bool) {
	marks := markKeys(from.marks, to.marks)
	for _, id := range marks {
		cm, cok := cur.marks[id]
		fm, fok := from.marks[id]
		if cok != fok || (cok && cm != fm) {
			return nil, false
		}
	}
	dismissed := setDiff(from.dismissed, to.dismissed)
	for _, id := range dismissed {
		if cur.dismissed[id] != from.dismissed[id] {
			return nil, false
		}
	}
	ignored := setDiff(from.ignored, to.ignored)
	for _, id := range ignored {
		if cur.ignored[id] != from.ignored[id] {
			return nil, false
		}
	}
	return func() error {
		if len(marks) > 0 || len(dismissed) > 0 {
			if err := c.lock(date); err != nil {
				return err
			}
		}
		c.dates[date] = true
		for _, id := range marks {
			if _, ok := cur.marks[id]; ok {
				if err := c.emitDay(date, events.GapUnmarkedV1{GapID: id}); err != nil {
					return err
				}
			}
			if m, ok := to.marks[id]; ok {
				if err := c.emitDay(date, events.GapMarkedV1{GapID: m.GapID, Start: m.Start, End: m.End, Kind: m.Kind}); err != nil {
					return err
				}
				c.marks = append(c.marks, m)
			}
		}
		var dis, undis []string
		var ranges []events.DismissedRange
		for _, id := range dismissed {
			if to.dismissed[id] {
				dis = append(dis, id)
				if r, ok := to.ranges[id]; ok {
					ranges = append(ranges, r)
				}
			} else {
				undis = append(undis, id)
			}
		}
		if len(dis) > 0 {
			if err := c.emitDay(date, events.ProposalDismissedV1{ProposalIDs: dis, Ranges: ranges}); err != nil {
				return err
			}
		}
		if len(undis) > 0 {
			if err := c.emitDay(date, events.ProposalUndismissedV1{ProposalIDs: undis}); err != nil {
				return err
			}
		}
		for _, id := range ignored {
			var p any = events.ConflictUnignoredV1{ConflictID: id}
			if to.ignored[id] {
				p = events.ConflictIgnoredV1{ConflictID: id}
			}
			if err := c.emitDay(date, p); err != nil {
				return err
			}
		}
		return nil
	}, true
}

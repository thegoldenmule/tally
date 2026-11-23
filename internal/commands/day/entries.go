package day

import (
	"context"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/catalog"
	"github.com/thegoldenmule/tally/internal/projections/entries"
)

// MaxCreateDays bounds how many local days one created entry may span (it
// is split at every local midnight, PLAN.md §6.3).
const MaxCreateDays = 7

// NewEntry is the input of [Service.Create].
type NewEntry struct {
	Start, End  time.Time
	ProjectID   string
	TaskID      string
	Description string
	// Billable nil means the project's billable_default (false without a
	// project).
	Billable *bool
	// Origin defaults to "user".
	Origin model.EntryOrigin
}

// Patch is the input of [Service.Patch]. Nil fields are unchanged; an
// empty ProjectID or TaskID clears it.
type Patch struct {
	// ExpectedVersion is the entry version the client saw (required).
	ExpectedVersion int64
	Start, End      *time.Time
	ProjectID       *string
	TaskID          *string
	Description     *string
	Billable        *bool
}

// checkRefs validates project and task ids against the catalog: both must
// exist and the task must belong to the project.
func (c *tx) checkRefs(projectID, taskID string) (model.Catalog, error) {
	cat, err := catalog.Load(c.ctx, c.q)
	if err != nil {
		return cat, err
	}
	if projectID != "" && findProject(cat, projectID) == nil {
		return cat, invalid("project_id", "unknown project %s", projectID)
	}
	if taskID != "" {
		if projectID == "" {
			return cat, invalid("task_id", "a task needs a project")
		}
		t := findTask(cat, taskID)
		switch {
		case t == nil:
			return cat, invalid("task_id", "unknown task %s", taskID)
		case t.ProjectID != projectID:
			return cat, invalid("task_id", "task %s belongs to project %s, not %s", taskID, t.ProjectID, projectID)
		}
	}
	return cat, nil
}

func findProject(cat model.Catalog, id string) *model.Project {
	for i := range cat.Projects {
		if cat.Projects[i].ID == id {
			return &cat.Projects[i]
		}
	}
	return nil
}

func findTask(cat model.Catalog, id string) *model.Task {
	for i := range cat.Tasks {
		if cat.Tasks[i].ID == id {
			return &cat.Tasks[i]
		}
	}
	return nil
}

func billableDefault(cat model.Catalog, projectID string) bool {
	if p := findProject(cat, projectID); p != nil {
		return p.BillableDefault
	}
	return false
}

// placed returns the local date of [start, end), which must not cross a
// local midnight (an end exactly at the next day's start is fine).
func (c *tx) placed(start, end time.Time) (model.LocalDate, error) {
	if !start.Before(end) {
		return model.LocalDate{}, invalid("end", "start must be before end")
	}
	_, loc, err := c.cfg()
	if err != nil {
		return model.LocalDate{}, err
	}
	date := model.DateOf(start.In(loc))
	if end.After(intervals.DayBounds(date, loc).End) {
		return model.LocalDate{}, invalid("end", "an entry cannot span local midnight (%s); split it first", date)
	}
	return date, nil
}

// Create creates an entry; one spanning local midnight becomes one entry
// per local day, all under one correlation id.
func (s *Service) Create(ctx context.Context, in NewEntry) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if !in.Start.Before(in.End) {
			return invalid("end", "start must be before end")
		}
		origin := in.Origin
		if origin == "" {
			origin = model.OriginUser
		}
		if origin != model.OriginUser {
			// proposal entries come from Accept (with their snapshot); import
			// is for importers, not the API.
			return invalid("origin", "origin must be %q (accept proposals with POST /api/days/{date}/accept)", model.OriginUser)
		}
		cat, err := c.checkRefs(in.ProjectID, in.TaskID)
		if err != nil {
			return err
		}
		billable := billableDefault(cat, in.ProjectID)
		if in.Billable != nil {
			billable = *in.Billable
		}
		_, loc, err := c.cfg()
		if err != nil {
			return err
		}
		pieces := intervals.SplitDays(intervals.Interval{Start: in.Start.UTC(), End: in.End.UTC()}, loc)
		if len(pieces) > MaxCreateDays {
			return invalid("end", "an entry may span at most %d days", MaxCreateDays)
		}
		for _, p := range pieces {
			date := model.DateOf(p.Start.In(loc))
			if err := c.lock(date); err != nil {
				return err
			}
			id, st := c.newEntry()
			if err := c.emitEntry(id, st, events.EntryCreatedV1{
				Date: date, Start: p.Start, End: p.End, ProjectID: in.ProjectID, TaskID: in.TaskID,
				Description: in.Description, Billable: billable, Origin: origin,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Patch patches one entry (move, resize, project, task, description,
// billable). Changing the project without a billable value applies the new
// project's billable_default.
func (s *Service) Patch(ctx context.Context, id string, p Patch) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		st, err := c.checkVersion(id, p.ExpectedVersion)
		if err != nil {
			return err
		}
		if err := c.lock(st.Date); err != nil {
			return err
		}
		next := *st
		if p.Start != nil {
			next.Start = p.Start.UTC()
		}
		if p.End != nil {
			next.End = p.End.UTC()
		}
		if p.ProjectID != nil {
			next.ProjectID = *p.ProjectID
		}
		if p.TaskID != nil {
			next.TaskID = *p.TaskID
		}
		if p.Description != nil {
			next.Description = *p.Description
		}
		// Only what changes is validated: references that stay as they are
		// are not re-checked against the catalog, and an entry whose range
		// stays as it is keeps its date (a later time zone change must not
		// move it, or make a description edit fail).
		if next.ProjectID != st.ProjectID || next.TaskID != st.TaskID {
			cat, err := c.checkRefs(next.ProjectID, next.TaskID)
			if err != nil {
				return err
			}
			if p.Billable == nil && next.ProjectID != st.ProjectID {
				next.Billable = billableDefault(cat, next.ProjectID)
			}
		}
		if p.Billable != nil {
			next.Billable = *p.Billable
		}
		if !next.Start.Equal(st.Start) || !next.End.Equal(st.End) {
			if next.Date, err = c.placed(next.Start, next.End); err != nil {
				return err
			}
			if err := c.lock(next.Date); err != nil {
				return err
			}
		}
		fs := diffFields(st, &next)
		if !fs.any() {
			return nil // nothing changes: no event, no correlation id
		}
		if err := c.emitEntry(id, st, patchTo(&next, fs)); err != nil {
			return err
		}
		if !fs.start && !fs.end && !fs.project && !fs.task && !fs.billable {
			return nil // a note or a date-only change cannot make entries meet
		}
		// The edited entry may now touch or overlap a matching neighbour
		// (a resize, a move, a project change): combine them like Accept does.
		_, loc, err := c.cfg()
		if err != nil {
			return err
		}
		day, err := entries.ForDate(c.ctx, c.q, next.Date)
		if err != nil {
			return err
		}
		day = slices.DeleteFunc(day, func(e model.Entry) bool { return e.ID == id })
		day = append(day, next.entry(id))
		return c.combineTouching(next.Date, loc, day, map[string]bool{id: true})
	})
}

// Delete deletes entries (soft delete) under one correlation id, so a
// multi-delete is one undo step. expected maps each id to its version.
func (s *Service) Delete(ctx context.Context, ids []string, expected map[string]int64) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if len(ids) == 0 {
			return invalid("entry_ids", "no entries to delete")
		}
		sts, err := c.checkVersions(ids, expected)
		if err != nil {
			return err
		}
		for i, st := range sts {
			if err := c.lock(st.Date); err != nil {
				return err
			}
			if err := c.emitEntry(ids[i], st, events.EntryDeletedV1{Reason: "user"}); err != nil {
				return err
			}
		}
		return nil
	})
}

// Split cuts an entry at at (strictly inside it): the entry ends at at and
// a new entry with the same fields covers the rest.
func (s *Service) Split(ctx context.Context, id string, expected int64, at time.Time) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		st, err := c.checkVersion(id, expected)
		if err != nil {
			return err
		}
		if err := c.lock(st.Date); err != nil {
			return err
		}
		at = at.UTC()
		if !at.After(st.Start) || !at.Before(st.End) {
			return invalid("at", "the split point must be strictly inside the entry")
		}
		end := st.End
		newID, nst := c.newEntry()
		if err := c.emitEntry(id, st, events.EntrySplitV1{At: at, NewEntryID: newID}); err != nil {
			return err
		}
		return c.emitEntry(newID, nst, events.EntryCreatedV1{
			Date: st.Date, Start: at, End: end, ProjectID: st.ProjectID, TaskID: st.TaskID,
			Description: st.Description, Billable: st.Billable, Origin: st.Origin,
		})
	})
}

// Merge merges entries of one day: the earliest-starting entry (the first
// listed on a tie) survives and covers from the earliest start to the
// latest end; the others are deleted with reason "merged".
func (s *Service) Merge(ctx context.Context, ids []string, expected map[string]int64) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if len(ids) < 2 {
			return invalid("entry_ids", "merge needs at least two entries")
		}
		sts, err := c.checkVersions(ids, expected)
		if err != nil {
			return err
		}
		return c.mergeEntries(ids, sts)
	})
}

func (c *tx) mergeEntries(ids []string, sts []*entryState) error {
	survivor := 0
	start, end := sts[0].Start, sts[0].End
	for i, st := range sts {
		if st.Date != sts[0].Date {
			return invalid("entry_ids", "the entries are on different days")
		}
		if st.Start.Before(sts[survivor].Start) {
			survivor = i
		}
		if st.Start.Before(start) {
			start = st.Start
		}
		if st.End.After(end) {
			end = st.End
		}
	}
	if err := c.lock(sts[0].Date); err != nil {
		return err
	}
	// Entries of one stored date can lie on both sides of a local
	// midnight after the timezone setting changed; the merged entry must
	// not cross it (the no-crossing rule of patches and shifts).
	_, loc, err := c.cfg()
	if err != nil {
		return err
	}
	if day := intervals.DayBounds(model.DateOf(start.In(loc)), loc); end.After(day.End) {
		return invalid("entry_ids", "the merged entry would span local midnight in the current time zone; move the entries first")
	}
	var absorbed []string
	for i := range sts {
		if i != survivor {
			absorbed = append(absorbed, ids[i])
		}
	}
	if err := c.emitEntry(ids[survivor], sts[survivor], events.EntryMergedV1{AbsorbedIDs: absorbed, Start: start, End: end}); err != nil {
		return err
	}
	for i, st := range sts {
		if i == survivor {
			continue
		}
		if err := c.emitEntry(ids[i], st, events.EntryDeletedV1{Reason: "merged"}); err != nil {
			return err
		}
	}
	return nil
}

// snapWithinDay snaps both edges of an entry to the nearest grid lines,
// keeping at least one step, and clamped to day, the local day the entry
// lies on: a snap never moves an entry to another date.
func snapWithinDay(st *entryState, day intervals.Interval, loc *time.Location, grid int) entryState {
	next := *st
	start := intervals.Snap(st.Start, loc, grid, intervals.SnapNearest)
	if !start.Before(day.End) {
		start = intervals.Snap(st.Start, loc, grid, intervals.SnapFloor)
	}
	if start.Before(day.Start) {
		start = day.Start
	}
	end := intervals.Snap(st.End, loc, grid, intervals.SnapNearest)
	if step := intervals.Snap(start.Add(time.Nanosecond), loc, grid, intervals.SnapCeil); end.Before(step) {
		end = step
	}
	if end.After(day.End) {
		end = day.End
	}
	if !end.After(start) { // an entry inside the last step of the day
		start = intervals.Snap(end.Add(-time.Nanosecond), loc, grid, intervals.SnapFloor)
	}
	next.Start, next.End = start, end
	return next
}

// snapDay is the local day, in the current zone, that a snap keeps st on:
// the day its start lies on. That is st.Date unless the timezone setting
// changed since the entry was placed; then the entry may lie on another
// local date (or across a local midnight, reported as crosses), and
// clamping it to st.Date's new bounds would move it there (WP P5-time).
func snapDay(st *entryState, loc *time.Location) (date model.LocalDate, day intervals.Interval, crosses bool) {
	date = model.DateOf(st.Start.In(loc))
	day = intervals.DayBounds(date, loc)
	return date, day, st.End.After(day.End)
}

// onGrid reports whether both edges of st are grid lines.
func onGrid(st *entryState, loc *time.Location, grid int) bool {
	return intervals.Snap(st.Start, loc, grid, intervals.SnapFloor).Equal(st.Start) &&
		intervals.Snap(st.End, loc, grid, intervals.SnapFloor).Equal(st.End)
}

// Shift moves entries by delta (negative is earlier), keeping durations.
func (s *Service) Shift(ctx context.Context, ids []string, delta time.Duration, expected map[string]int64) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if len(ids) == 0 {
			return invalid("entry_ids", "no entries to shift")
		}
		if delta == 0 {
			return invalid("delta_seconds", "delta_seconds must not be 0")
		}
		sts, err := c.checkVersions(ids, expected)
		if err != nil {
			return err
		}
		for i, st := range sts {
			if err := c.lock(st.Date); err != nil {
				return err
			}
			next := *st
			next.Start, next.End = st.Start.Add(delta), st.End.Add(delta)
			if next.Date, err = c.placed(next.Start, next.End); err != nil {
				return err
			}
			if err := c.lock(next.Date); err != nil {
				return err
			}
			if err := c.emitEntry(ids[i], st, patchTo(&next, diffFields(st, &next))); err != nil {
				return err
			}
		}
		return nil
	})
}

// Snap moves both edges of each entry to the nearest grid line of
// gridMinutes (0 means the grid_minutes setting); an entry keeps at least
// one grid step. Entries already on the grid get no event. An entry that
// spans local midnight in the current zone (after a timezone change) is
// skipped when several are snapped, and refused (422) when it is the only
// one and off the grid; the result lists only the entries that changed.
func (s *Service) Snap(ctx context.Context, ids []string, gridMinutes int, expected map[string]int64) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		if len(ids) == 0 {
			return invalid("entry_ids", "no entries to snap")
		}
		set, loc, err := c.cfg()
		if err != nil {
			return err
		}
		if gridMinutes == 0 {
			gridMinutes = set.GridMinutes
		}
		if gridMinutes <= 0 || gridMinutes > 24*60 {
			return invalid("grid_minutes", "grid_minutes must be between 1 and 1440")
		}
		sts, err := c.checkVersions(ids, expected)
		if err != nil {
			return err
		}
		for i, st := range sts {
			if err := c.lock(st.Date); err != nil {
				return err
			}
			date, day, crosses := snapDay(st, loc)
			if crosses {
				// An entry across local midnight (possible only after a
				// timezone change) is left as it is: within a selection it
				// is skipped, so the other entries still snap; alone and off
				// the grid it is refused, so the user learns why nothing moved.
				if len(ids) > 1 || onGrid(st, loc, gridMinutes) {
					continue
				}
				return invalid("entry_ids", "entry %s spans local midnight in the current time zone; split it first", ids[i])
			}
			next := snapWithinDay(st, day, loc, gridMinutes)
			if !next.Start.Equal(st.Start) || !next.End.Equal(st.End) {
				// A moved entry is placed in the current zone, as a patch is.
				next.Date = date
				if err := c.lock(next.Date); err != nil {
					return err
				}
			}
			fs := diffFields(st, &next)
			if !fs.any() {
				continue
			}
			if err := c.emitEntry(ids[i], st, patchTo(&next, fs)); err != nil {
				return err
			}
		}
		return nil
	})
}

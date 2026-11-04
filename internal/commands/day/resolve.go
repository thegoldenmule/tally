package day

import (
	"context"
	"slices"
	"strings"
	"time"

	"tally/internal/app/daymodel"
	"tally/internal/engine"
	"tally/internal/events"
	"tally/internal/intervals"
	"tally/internal/model"
)

// ResolutionKind is how [Service.ResolveConflict] settles a conflict.
type ResolutionKind string

// ResolutionKind values.
const (
	// ResolveGive gives the conflict's time to one party.
	ResolveGive ResolutionKind = "give"
	// ResolveSplitEven divides the conflict's time evenly among the parties.
	ResolveSplitEven ResolutionKind = "split_even"
)

// ConflictGone is the [ConflictReason] of a resolution whose conflict is no
// longer one of the day's conflicts (the day changed, or it was ignored).
const ConflictGone ConflictReason = "conflict_gone"

// Resolution is the input of [Service.ResolveConflict].
type Resolution struct {
	Kind ResolutionKind
	// Party is the index of the party that gets the time (ResolveGive): an
	// index into Conflict.EntryIDs for an overlap of entries, else into
	// Conflict.Candidates.
	Party int
}

// ResolveConflict settles conflict id of date in one command, so the whole
// resolution is one correlation id and one undo step (PLAN.md §8.2 conflicts
// drawer). The conflict is looked up in the day's current DayModel inside
// the transaction; when it is not there any more the command fails with a
// [*ConflictError] (reason "conflict_gone"). Approved days are locked (423).
//
// The parties of an overlap conflict are its two entries:
//   - give to A: B loses the overlap (B is trimmed, cut in two when A lies
//     inside it, or deleted when A covers it);
//   - split evenly: the earlier-starting entry keeps the first half of the
//     overlap and the other entry the second half (the cut is on a whole
//     minute).
//
// The parties of every other conflict with candidates (multitasking,
// fragmented, a rule tie) are its candidates. The conflict's time that no
// entry or gap mark covers yet becomes entries:
//   - give to A: entries with A's key over all of it;
//   - split evenly: consecutive equal shares, one per candidate in the
//     order listed (cuts on whole minutes).
//
// Each new entry takes the candidate's label as its description. Conflicts
// with nothing to choose between (needs_project, unattended_cap,
// meeting_unmapped) cannot be resolved this way: ignore them, or edit the
// blocks (422).
func (s *Service) ResolveConflict(ctx context.Context, date model.LocalDate, id string, r Resolution) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		id = strings.TrimSpace(id)
		if id == "" {
			return invalid("id", "conflict id is required")
		}
		if r.Kind != ResolveGive && r.Kind != ResolveSplitEven {
			return invalid("resolution", "resolution must be %q or %q", ResolveGive, ResolveSplitEven)
		}
		if err := c.lock(date); err != nil {
			return err
		}
		b := &daymodel.Builder{DB: c.q, UpdateSource: s.UpdateSource}
		snap, err := b.Snapshot(c.ctx, date)
		if err != nil {
			return err
		}
		dm := engine.Propose(date, snap.Zone, snap.Inputs, snap.Settings)
		i := slices.IndexFunc(dm.Conflicts, func(x model.Conflict) bool { return x.ID == id })
		if i < 0 {
			return &ConflictError{Reason: ConflictGone,
				Message: "conflict " + id + " is no longer a conflict of " + date.String() + "; refetch the day"}
		}
		cf := dm.Conflicts[i]
		switch {
		case cf.Kind == model.ConflictOverlap && len(cf.EntryIDs) == 2:
			return c.resolveOverlap(cf, r)
		case len(cf.Candidates) > 0:
			return c.resolveCandidates(date, cf, snap, r)
		}
		return invalid("id", "a %s conflict has nothing to give its time to; ignore it or edit the blocks", cf.Kind)
	})
}

// party checks r.Party against n parties (give only).
func party(r Resolution, n int) error {
	if r.Kind == ResolveGive && (r.Party < 0 || r.Party >= n) {
		return invalid("party", "party must be between 0 and %d", n-1)
	}
	return nil
}

// resolveOverlap trims the two overlapping entries of cf.
func (c *tx) resolveOverlap(cf model.Conflict, r Resolution) error {
	if err := party(r, 2); err != nil {
		return err
	}
	sts := make([]*entryState, 2)
	for i, id := range cf.EntryIDs {
		st, err := c.entry(id)
		if err != nil {
			return err
		}
		if err := c.lock(st.Date); err != nil {
			return err
		}
		sts[i] = st
	}
	ov := intervals.New(cf.Start, cf.End)
	cut := make([][]intervals.Interval, 2) // what each entry loses
	if r.Kind == ResolveGive {
		cut[1-r.Party] = []intervals.Interval{ov}
	} else {
		first := 0
		if sts[1].Start.Before(sts[0].Start) {
			first = 1
		}
		mid := ov.Start.Add(ov.End.Sub(ov.Start) / 2).Truncate(time.Minute)
		if !mid.After(ov.Start) {
			mid = ov.End // under two minutes of overlap: the later entry gets none of it
		}
		cut[first] = []intervals.Interval{intervals.New(mid, ov.End)}
		cut[1-first] = []intervals.Interval{intervals.New(ov.Start, mid)}
	}
	for i, st := range sts {
		if len(cut[i]) == 0 {
			continue
		}
		left := intervals.Subtract([]intervals.Interval{intervals.New(st.Start, st.End)}, cut[i])
		if err := c.reshape(cf.EntryIDs[i], st, left); err != nil {
			return err
		}
	}
	return nil
}

// reshape makes entry id cover exactly pieces: deleted when there are none,
// patched to the first piece, and a new entry with the same fields for each
// further piece.
func (c *tx) reshape(id string, st *entryState, pieces []intervals.Interval) error {
	if len(pieces) == 0 {
		return c.emitEntry(id, st, events.EntryDeletedV1{Reason: "user"})
	}
	orig := *st
	next := *st
	next.Start, next.End = pieces[0].Start, pieces[0].End
	if fs := diffFields(st, &next); fs.any() {
		if err := c.emitEntry(id, st, patchTo(&next, fs)); err != nil {
			return err
		}
	}
	for _, p := range pieces[1:] {
		nid, nst := c.newEntry()
		if err := c.emitEntry(nid, nst, events.EntryCreatedV1{
			Date: orig.Date, Start: p.Start, End: p.End, ProjectID: orig.ProjectID, TaskID: orig.TaskID,
			Description: orig.Description, Billable: orig.Billable, Origin: orig.Origin,
		}); err != nil {
			return err
		}
	}
	return nil
}

// resolveCandidates turns the free time of cf into entries for its
// candidates.
func (c *tx) resolveCandidates(date model.LocalDate, cf model.Conflict, snap daymodel.Snapshot, r Resolution) error {
	n := len(cf.Candidates)
	if err := party(r, n); err != nil {
		return err
	}
	if r.Kind == ResolveSplitEven && n < 2 {
		return invalid("resolution", "splitting needs at least two candidates")
	}
	var blocked []intervals.Interval
	for _, e := range snap.Inputs.Entries {
		blocked = append(blocked, intervals.New(e.Start, e.End))
	}
	for _, g := range snap.Inputs.GapMarks {
		blocked = append(blocked, intervals.New(g.Start, g.End))
	}
	free := intervals.Subtract([]intervals.Interval{intervals.Clip(intervals.New(cf.Start, cf.End), snap.Bounds)}, blocked)
	if len(free) == 0 {
		return invalid("id", "entries and gap marks already cover the conflict's time")
	}
	shares := make([][]intervals.Interval, n)
	if r.Kind == ResolveGive {
		shares[r.Party] = free
	} else {
		shares = splitEvenly(free, n)
	}
	for i, ivs := range shares {
		if len(ivs) == 0 {
			continue
		}
		cand := cf.Candidates[i]
		if _, err := c.checkRefs(cand.Key.ProjectID, cand.Key.TaskID); err != nil {
			return err
		}
		for _, iv := range ivs {
			pdate, err := c.placed(iv.Start, iv.End)
			if err != nil {
				return err
			}
			if pdate != date {
				return invalid("id", "the conflict's time is not on %s", date)
			}
			id, st := c.newEntry()
			if err := c.emitEntry(id, st, events.EntryCreatedV1{
				Date: date, Start: iv.Start.UTC(), End: iv.End.UTC(), ProjectID: cand.Key.ProjectID, TaskID: cand.Key.TaskID,
				Description: cand.Label, Billable: cand.Key.Billable, Origin: model.OriginUser,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

// splitEvenly divides the (normalized, ordered) intervals free into n
// consecutive shares of equal length, cut on whole minutes where the share
// boundary falls inside an interval. A share may span several intervals;
// the last share takes any rounding remainder.
func splitEvenly(free []intervals.Interval, n int) [][]intervals.Interval {
	out := make([][]intervals.Interval, n)
	total := intervals.Total(free)
	share := total / time.Duration(n)
	k := 0                 // current share
	var used time.Duration // of the current share
	for _, iv := range free {
		cur := iv.Start
		for cur.Before(iv.End) {
			if k == n-1 {
				out[k] = append(out[k], intervals.New(cur, iv.End))
				break
			}
			end := cur.Add(share - used).Truncate(time.Minute)
			if !end.After(cur) {
				end = cur.Add(share - used) // a share under a minute: cut exactly
			}
			if !end.Before(iv.End) {
				out[k] = append(out[k], intervals.New(cur, iv.End))
				used += iv.End.Sub(cur)
				if used >= share {
					k, used = k+1, 0
				}
				break
			}
			out[k] = append(out[k], intervals.New(cur, end))
			k, used, cur = k+1, 0, end
		}
	}
	return out
}

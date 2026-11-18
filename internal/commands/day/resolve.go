package day

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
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

// ConflictReason values of [Service.ResolveConflict].
const (
	// ConflictGone: the conflict is no longer one of the day's conflicts
	// (the day changed, it was resolved, or it was ignored).
	ConflictGone ConflictReason = "conflict_gone"
	// ConflictPartyGone: the selected party is gone or the parties to split changed.
	ConflictPartyGone ConflictReason = "party_gone"
)

// Resolution is the input of [Service.ResolveConflict]. A give names its
// party by value, never by position: the engine orders candidates by their
// seconds, which live capture changes while the conflict id stays the same.
type Resolution struct {
	Kind ResolutionKind
	// EntryID is the entry that gets the time of an overlap conflict (give).
	EntryID string
	// CandidateID names the candidate that gets the time (give).
	CandidateID string
	// CandidateIDs optionally guards split_even with the set shown to the user.
	CandidateIDs []string
	// Key and RuleID are the legacy selector when CandidateID is omitted.
	// An empty RuleID matches any rule. Exactly one candidate must match.
	Key    *model.ProjectKey
	RuleID string
}

// ResolveConflict settles conflict id of date in one command, so the whole
// resolution is one correlation id and one undo step (PLAN.md §8.2 conflicts
// drawer). The conflict is looked up in the day's current DayModel inside
// the transaction; when it is not there any more the command fails with a
// [*ConflictError] (reason "conflict_gone"), and when the named party is not
// one of its parties any more with reason "party_gone". Approved days are
// locked (423).
//
// The parties of an overlap conflict are its two entries (Resolution.EntryID):
//   - give to A: B loses the overlap (B is trimmed, cut in two when A lies
//     inside it, or deleted when A covers it);
//   - split evenly: the earlier-starting entry keeps the first half of the
//     overlap and the other entry the second half.
//
// The parties of every other conflict with candidates (multitasking,
// fragmented, a rule tie) are its candidates (Resolution.CandidateID).
// The conflict's time that no entry or gap mark covers yet becomes entries:
//   - give to A: entries with A's key over all of it;
//   - split evenly: consecutive equal shares, one per candidate in the
//     order listed. If supplied, the candidate ID set must still match.
//
// Cuts fall on the nearest whole minute unless that would leave a share
// empty, which only happens for shares under about a minute; then the cut is
// exact. Each new entry takes the candidate's label as its description.
// Conflicts with nothing to choose between (needs_project, unattended_cap,
// meeting_unmapped) cannot be resolved this way: ignore them, or edit the
// blocks (422).
func (s *Service) ResolveConflict(ctx context.Context, date model.LocalDate, id string, r Resolution) (Result, error) {
	return s.run(ctx, func(c *tx) error {
		id = strings.TrimSpace(id)
		if id == "" {
			return invalid("id", "conflict id is required")
		}
		switch r.Kind {
		case ResolveGive, ResolveSplitEven:
		default:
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
		cf, err := currentConflict(snap, id)
		if err != nil {
			return err
		}
		if r.Kind == ResolveSplitEven && r.CandidateIDs != nil {
			if err := validateSplitCandidates(cf.Candidates, r.CandidateIDs); err != nil {
				return err
			}
		}
		switch {
		case r.Kind == ResolveGive && r.CandidateID != "":
			return c.resolveCandidates(date, cf, snap, r)
		case cf.Kind == model.ConflictOverlap && len(cf.EntryIDs) == 2:
			return c.resolveOverlap(cf, r)
		case len(cf.Candidates) > 0:
			return c.resolveCandidates(date, cf, snap, r)
		}
		return invalid("id", "a %s conflict has nothing to give its time to; ignore it or edit the blocks", cf.Kind)
	})
}

// currentConflict finds the conflict in the day as recomputed inside the write transaction.
func currentConflict(snap daymodel.Snapshot, id string) (model.Conflict, error) {
	dm := engine.Propose(snap.Date, snap.Zone, snap.Inputs, snap.Settings)
	for _, cf := range dm.Conflicts {
		if cf.ID == id {
			return cf, nil
		}
	}
	return model.Conflict{}, &ConflictError{Reason: ConflictGone,
		Message: "conflict " + id + " is no longer a conflict of " + snap.Date.String() + "; refetch the day"}
}

func partyGone(what string) error {
	return &ConflictError{Reason: ConflictPartyGone,
		Message: what + " is no longer a party of the conflict; refetch the day"}
}

// validateSplitCandidates compares the seen and current candidate IDs regardless of order.
func validateSplitCandidates(candidates []model.ConflictCandidate, seen []string) error {
	current := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		current = append(current, candidate.CandidateID)
	}
	slices.Sort(current)
	if !slices.Equal(current, slices.Sorted(slices.Values(seen))) {
		return &ConflictError{Reason: ConflictPartyGone, Message: "the conflict's candidates changed; refetch the day"}
	}
	return nil
}

// resolveOverlap trims the two overlapping entries of cf.
func (c *tx) resolveOverlap(cf model.Conflict, r Resolution) error {
	to := -1
	if r.Kind == ResolveGive {
		if r.EntryID == "" {
			return invalid("entry_id", "give needs the entry_id that gets the time")
		}
		if to = slices.Index(cf.EntryIDs, r.EntryID); to < 0 {
			return partyGone("entry " + r.EntryID)
		}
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
		cut[1-to] = []intervals.Interval{ov}
	} else {
		first := 0
		if sts[1].Start.Before(sts[0].Start) {
			first = 1
		}
		halves := splitEvenly([]intervals.Interval{ov}, 2)
		cut[first] = halves[1]
		cut[1-first] = halves[0]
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

// findCandidate returns the index of the candidate with key and, when
// ruleID is set, that rule; -1 when there is none, -2 when several match
// (a rule tie named without its rule).
func findCandidate(cands []model.ConflictCandidate, key model.ProjectKey, ruleID string) int {
	found := -1
	for i, c := range cands {
		if c.Key != key || (ruleID != "" && c.RuleID != ruleID) {
			continue
		}
		if found >= 0 {
			return -2
		}
		found = i
	}
	return found
}

// resolveCandidates turns the free time of cf into entries for its
// candidates.
func (c *tx) resolveCandidates(date model.LocalDate, cf model.Conflict, snap daymodel.Snapshot, r Resolution) error {
	n := len(cf.Candidates)
	to := -1
	if r.Kind == ResolveGive {
		var err error
		to, err = giveCandidate(cf.Candidates, r)
		if err != nil {
			return err
		}
	} else if n < 2 {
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
		shares[to] = free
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

// giveCandidate selects against the current candidates in the resolve transaction.
func giveCandidate(cands []model.ConflictCandidate, r Resolution) (int, error) {
	if r.CandidateID != "" {
		i := slices.IndexFunc(cands, func(c model.ConflictCandidate) bool { return c.CandidateID == r.CandidateID })
		if i < 0 {
			return -1, partyGone("candidate " + r.CandidateID)
		}
		return i, nil
	}
	if r.Key == nil {
		return -1, invalid("candidate_id", "give needs the candidate_id or key of the candidate that gets the time")
	}
	i := findCandidate(cands, *r.Key, r.RuleID)
	switch i {
	case -1:
		return -1, partyGone("candidate " + keyText(*r.Key))
	case -2:
		return -1, invalid("candidate_id", "several candidates match the legacy selector. Use candidate_id")
	}
	return i, nil
}

func keyText(k model.ProjectKey) string {
	s := k.ProjectID
	if s == "" {
		s = "(no project)"
	}
	if k.TaskID != "" {
		s += "/" + k.TaskID
	}
	return s
}

// splitEvenly divides the normalized, ordered intervals free into n
// consecutive shares of equal length. The cuts are the cumulative targets
// i·total/n (i = 1…n-1) along the free time, each rounded to the nearest
// whole minute; a rounded cut that would leave a share empty (or not move
// past the previous cut) falls back to the exact target. A cut that rounds
// into time between two free intervals is harmless: shares are the free time
// between consecutive cuts.
func splitEvenly(free []intervals.Interval, n int) [][]intervals.Interval {
	out := make([][]intervals.Interval, n)
	if n <= 0 || len(free) == 0 {
		return out
	}
	total := intervals.Total(free)
	end := free[len(free)-1].End
	exact := make([]time.Time, n+1) // exact[0] = start … exact[n] = end
	for i := range exact {
		exact[i] = along(free, total*time.Duration(i)/time.Duration(n))
	}
	exact[n] = end
	freeIn := func(a, b time.Time) bool {
		return a.Before(b) && intervals.Total(intervals.Intersect(free, []intervals.Interval{intervals.New(a, b)})) > 0
	}
	cuts := make([]time.Time, n+1)
	cuts[0], cuts[n] = exact[0], end
	for i := 1; i < n; i++ {
		// Rounded only when both neighbouring shares keep free time: the one
		// it closes, and the next one up to the next exact target (so a later
		// fallback to an exact cut can never leave a share empty).
		cuts[i] = exact[i]
		if r := exact[i].Round(time.Minute); freeIn(cuts[i-1], r) && freeIn(r, exact[i+1]) {
			cuts[i] = r
		}
	}
	for i := 0; i < n; i++ {
		out[i] = intervals.Intersect(free, []intervals.Interval{intervals.New(cuts[i], cuts[i+1])})
	}
	return out
}

// along returns the instant offset d into the free time (d in [0, total]).
func along(free []intervals.Interval, d time.Duration) time.Time {
	for _, iv := range free {
		l := iv.End.Sub(iv.Start)
		if d <= l {
			return iv.Start.Add(d)
		}
		d -= l
	}
	return free[len(free)-1].End
}

package day

import (
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
)

// entryState is an entry as the entries projector builds it, folded from
// the entry stream (undo/redo) or loaded from the projection (commands).
// The fold mirrors internal/projections/entries; the property test checks
// they agree.
type entryState struct {
	Exists, Deleted bool
	Date            model.LocalDate
	Start, End      time.Time
	ProjectID       string
	TaskID          string
	Description     string
	Billable        bool
	Origin          model.EntryOrigin
	Version         int64

	changed bool // the command appended to the stream
}

func fromRow(r entries.Row) *entryState {
	return &entryState{
		Exists: true, Deleted: r.Deleted, Date: r.Date, Start: r.Start.UTC(), End: r.End.UTC(),
		ProjectID: r.ProjectID, TaskID: r.TaskID, Description: r.Description, Billable: r.Billable,
		Origin: r.Origin, Version: r.Version,
	}
}

func (st *entryState) entry(id string) model.Entry {
	return model.Entry{ID: id, Version: st.Version, Date: st.Date, Start: st.Start, End: st.End,
		ProjectID: st.ProjectID, TaskID: st.TaskID, Description: st.Description, Billable: st.Billable, Origin: st.Origin}
}

// apply applies one decoded entry payload (the projector's semantics).
// Unknown payloads change nothing; the caller bumps Version.
func (st *entryState) apply(v any) {
	switch p := v.(type) {
	case events.EntryCreatedV1:
		*st = entryState{Exists: true, Date: p.Date, Start: p.Start.UTC(), End: p.End.UTC(), ProjectID: p.ProjectID,
			TaskID: p.TaskID, Description: p.Description, Billable: p.Billable, Origin: p.Origin,
			Version: st.Version, changed: st.changed}
	case events.EntryUpdatedV1:
		if !st.Exists {
			return
		}
		if p.Date != nil {
			st.Date = *p.Date
		}
		if p.Start != nil {
			st.Start = p.Start.UTC()
		}
		if p.End != nil {
			st.End = p.End.UTC()
		}
		if p.ProjectID != nil {
			st.ProjectID = *p.ProjectID
		}
		if p.TaskID != nil {
			st.TaskID = *p.TaskID
		}
		if p.Description != nil {
			st.Description = *p.Description
		}
		if p.Billable != nil {
			st.Billable = *p.Billable
		}
	case events.EntrySplitV1:
		if st.Exists {
			st.End = p.At.UTC()
		}
	case events.EntryMergedV1:
		if st.Exists {
			st.Start, st.End = p.Start.UTC(), p.End.UTC()
		}
	case events.EntryDeletedV1:
		if st.Exists {
			st.Deleted = true
		}
	case events.EntryRestoredV1:
		if st.Exists {
			st.Deleted = false
		}
	}
}

// foldEntry folds envelopes of one entry stream.
func foldEntry(envs []events.Envelope) *entryState {
	st := &entryState{}
	for _, e := range envs {
		if v, err := pjutil.Decode(e); err == nil {
			st.apply(v)
		}
		st.Version = e.StreamVersion
	}
	return st
}

// sameFields reports whether a and b agree on every field in fs.
func sameFields(a, b *entryState, fs entryFields) bool {
	return (!fs.date || a.Date == b.Date) &&
		(!fs.start || a.Start.Equal(b.Start)) &&
		(!fs.end || a.End.Equal(b.End)) &&
		(!fs.project || a.ProjectID == b.ProjectID) &&
		(!fs.task || a.TaskID == b.TaskID) &&
		(!fs.description || a.Description == b.Description) &&
		(!fs.billable || a.Billable == b.Billable)
}

// entryFields selects the patchable fields of an entry.
type entryFields struct{ date, start, end, project, task, description, billable bool }

var allFields = entryFields{true, true, true, true, true, true, true}

func (f entryFields) any() bool {
	return f.date || f.start || f.end || f.project || f.task || f.description || f.billable
}

// diffFields returns the fields on which a and b differ.
func diffFields(a, b *entryState) entryFields {
	return entryFields{
		date: a.Date != b.Date, start: !a.Start.Equal(b.Start), end: !a.End.Equal(b.End),
		project: a.ProjectID != b.ProjectID, task: a.TaskID != b.TaskID,
		description: a.Description != b.Description, billable: a.Billable != b.Billable,
	}
}

// patchTo is the entry.updated that sets the fields fs to target's values.
func patchTo(target *entryState, fs entryFields) events.EntryUpdatedV1 {
	var p events.EntryUpdatedV1
	if fs.date {
		d := target.Date
		p.Date = &d
	}
	if fs.start {
		t := target.Start
		p.Start = &t
	}
	if fs.end {
		t := target.End
		p.End = &t
	}
	if fs.project {
		s := target.ProjectID
		p.ProjectID = &s
	}
	if fs.task {
		s := target.TaskID
		p.TaskID = &s
	}
	if fs.description {
		s := target.Description
		p.Description = &s
	}
	if fs.billable {
		b := target.Billable
		p.Billable = &b
	}
	return p
}

// dayState is what undo/redo needs of a day stream: the gap marks present,
// the dismissed proposals and the ignored conflicts (the days projector's
// semantics).
type dayState struct {
	marks     map[string]model.GapMark
	dismissed map[string]bool
	// ranges are the recorded ranges of dismissed proposals, by id.
	ranges  map[string]events.DismissedRange
	ignored map[string]bool
}

func newDayState() *dayState {
	return &dayState{marks: map[string]model.GapMark{}, dismissed: map[string]bool{},
		ranges: map[string]events.DismissedRange{}, ignored: map[string]bool{}}
}

func (st *dayState) apply(date model.LocalDate, v any) {
	switch p := v.(type) {
	case events.GapMarkedV1:
		st.marks[p.GapID] = model.GapMark{GapID: p.GapID, Date: date, Start: p.Start.UTC(), End: p.End.UTC(), Kind: p.Kind}
	case events.GapUnmarkedV1:
		delete(st.marks, p.GapID)
	case events.ProposalDismissedV1:
		for _, id := range p.ProposalIDs {
			st.dismissed[id] = true
		}
		// Like the projection: a dismissal without a range keeps the one
		// already recorded.
		for _, r := range p.Ranges {
			if slices.Contains(p.ProposalIDs, r.ProposalID) && r.Start.Before(r.End) {
				st.ranges[r.ProposalID] = r
			}
		}
	case events.ProposalUndismissedV1:
		for _, id := range p.ProposalIDs {
			delete(st.dismissed, id)
			delete(st.ranges, id)
		}
	case events.ConflictIgnoredV1:
		st.ignored[p.ConflictID] = true
	case events.ConflictUnignoredV1:
		delete(st.ignored, p.ConflictID)
	}
}

func foldDay(date model.LocalDate, envs []events.Envelope) *dayState {
	st := newDayState()
	for _, e := range envs {
		if v, err := pjutil.Decode(e); err == nil {
			st.apply(date, v)
		}
	}
	return st
}

// setDiff returns the keys whose membership differs between a and b, sorted.
func setDiff(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	for k := range b {
		if !a[k] {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func markKeys(a, b map[string]model.GapMark) []string {
	var out []string
	for k, m := range a {
		if n, ok := b[k]; !ok || n != m {
			out = append(out, k)
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

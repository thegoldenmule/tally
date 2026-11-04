package entries

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

var ctx = context.Background()

func d(t *testing.T, id string, v any) events.Draft {
	t.Helper()
	dr, err := events.NewDraft(events.EntryStream(id), v, events.Meta{Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	return dr
}

func at(h, m int) time.Time { return time.Date(2026, 11, 2, h, m, 0, 0, time.UTC) }

func get(t *testing.T, h *projtest.Harness, id string) Row {
	t.Helper()
	r, ok, err := Get(ctx, h.DB, id)
	if err != nil || !ok {
		t.Fatalf("get %s: %v %v", id, ok, err)
	}
	return r
}

func TestEntryLifecycle(t *testing.T) {
	h := projtest.New(t, New())
	day := model.MustParseLocalDate("2026-11-02")
	create := func(id string, s, e time.Time) events.Draft {
		return d(t, id, events.EntryCreatedV1{Date: day, Start: s, End: e, ProjectID: "p1", Description: "work",
			Billable: true, Origin: model.OriginProposal, ProposalSnapshot: &model.ProposalSnapshot{ProposalID: "prop1"}})
	}
	h.Append(create("a", at(9, 0), at(11, 0)), create("b", at(11, 0), at(12, 0)))
	if r := get(t, h, "a"); r.Version != 1 || r.ProposalID != "prop1" || !r.Billable || r.Origin != model.OriginProposal {
		t.Fatalf("created %+v", r)
	}

	desc, empty, no := "new", "", false
	h.Append(d(t, "a", events.EntryUpdatedV1{Description: &desc, ProjectID: &empty, Billable: &no}))
	if r := get(t, h, "a"); r.Description != "new" || r.ProjectID != "" || r.Billable || r.Version != 2 || !r.Start.Equal(at(9, 0)) {
		t.Fatalf("patched %+v", r)
	}

	// Split a at 10:00: a ends there, c is the remainder.
	h.Append(d(t, "a", events.EntrySplitV1{At: at(10, 0), NewEntryID: "c"}), create("c", at(10, 0), at(11, 0)))
	if r := get(t, h, "a"); !r.End.Equal(at(10, 0)) || r.Version != 3 {
		t.Fatalf("split %+v", r)
	}

	// Merge c and b into a.
	h.Append(d(t, "a", events.EntryMergedV1{AbsorbedIDs: []string{"b", "c"}, Start: at(9, 0), End: at(12, 0)}),
		d(t, "b", events.EntryDeletedV1{Reason: "merged"}), d(t, "c", events.EntryDeletedV1{Reason: "merged"}))
	got, err := ForDate(ctx, h.DB, day)
	if err != nil || len(got) != 1 || got[0].ID != "a" || !got[0].End.Equal(at(12, 0)) {
		t.Fatalf("after merge %+v %v", got, err)
	}
	// Soft delete keeps the fields.
	if r := get(t, h, "b"); !r.Deleted || r.Description != "work" || !r.Start.Equal(at(11, 0)) {
		t.Fatalf("deleted row %+v", r)
	}

	// Undo the merge: start/end back on a, restore b and c.
	s, e := at(9, 0), at(10, 0)
	h.Append(d(t, "a", events.UndoAppliedV1{TargetCorrelationID: "m"}), d(t, "a", events.EntryUpdatedV1{Start: &s, End: &e}),
		d(t, "b", events.EntryRestoredV1{Reason: "undo"}), d(t, "c", events.EntryRestoredV1{Reason: "undo"}))
	got, _ = ForDate(ctx, h.DB, day)
	if len(got) != 3 {
		t.Fatalf("after undo %+v", got)
	}
	if r := get(t, h, "a"); r.Version != 6 {
		t.Fatalf("version must follow the stream (undo marker included): %d", r.Version)
	}
	// Restoring a live entry is a no-op apart from the version.
	h.Append(d(t, "b", events.EntryRestoredV1{Reason: "undo"}))
	if r := get(t, h, "b"); r.Deleted || r.Version != 4 {
		t.Fatalf("restore no-op %+v", r)
	}
	// Unknown versions are skipped but still advance the version.
	fut := d(t, "b", events.EntryDeletedV1{})
	fut.TypeVersion = 9
	h.Append(fut)
	if r := get(t, h, "b"); r.Deleted || r.Version != 5 {
		t.Fatalf("future event %+v", r)
	}
	if len(h.Skipped) != 1 {
		t.Fatalf("skips %+v", h.Skipped)
	}
	before := h.Dump("entries")
	h.Rebuild()
	if after := h.Dump("entries"); len(after) != len(before) {
		t.Fatal("rebuild changed rows")
	}
	if _, ok, _ := Get(ctx, h.DB, "zzz"); ok {
		t.Fatal("missing entry found")
	}
}

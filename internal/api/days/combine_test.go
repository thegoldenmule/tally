package days_test

import (
	"net/http"
	"testing"
)

func TestPatchCombinesMatchingNeighbours(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"project_id": projAcme, "description": "api"})
	b := h.create(at(tue, 10, 30), at(tue, 11, 0), map[string]any{"project_id": projAcme})
	other := h.create(at(tue, 11, 0), at(tue, 12, 0), map[string]any{"project_id": projInt})

	// Resizing a into b (overlapping it) combines them into one entry.
	r := h.cmd(http.MethodPatch, "/api/entries/"+a.ID, map[string]any{"expected_version": 1, "end": at(tue, 10, 45)})
	es := h.entriesOf(tue)
	if len(es) != 2 || len(r.DeletedEntryIDs) != 1 || r.DeletedEntryIDs[0] != b.ID {
		t.Fatalf("after resize: %+v %+v", es, r)
	}
	if got := es[a.ID]; !got.Start.Equal(at(tue, 9, 0)) || !got.End.Equal(at(tue, 11, 0)) || got.Description != "api" {
		t.Fatalf("combined: %+v", got)
	}
	// The whole operation is one undo step.
	h.undo(r.CorrelationID)
	es = h.entriesOf(tue)
	if len(es) != 3 || !es[a.ID].End.Equal(at(tue, 10, 0)) || !es[b.ID].Start.Equal(at(tue, 10, 30)) {
		t.Fatalf("after undo: %+v", es)
	}

	// Moving an entry flush against a matching one combines.
	h.cmd(http.MethodPatch, "/api/entries/"+b.ID, map[string]any{"expected_version": es[b.ID].Version, "start": at(tue, 10, 0), "end": at(tue, 10, 30)})
	if es = h.entriesOf(tue); len(es) != 2 || !es[a.ID].End.Equal(at(tue, 10, 30)) {
		t.Fatalf("after move: %+v", es)
	}
	// A different project does not combine; changing it to match does.
	h.cmd(http.MethodPatch, "/api/entries/"+other.ID, map[string]any{"expected_version": es[other.ID].Version, "start": at(tue, 10, 30), "end": at(tue, 11, 0)})
	if es = h.entriesOf(tue); len(es) != 2 {
		t.Fatalf("different project must not combine: %+v", es)
	}
	h.cmd(http.MethodPatch, "/api/entries/"+other.ID, map[string]any{"expected_version": es[other.ID].Version, "project_id": projAcme, "billable": es[a.ID].Billable})
	if es = h.entriesOf(tue); len(es) != 1 || !es[a.ID].End.Equal(at(tue, 11, 0)) {
		t.Fatalf("after project change: %+v", es)
	}
}

package days_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// 2026-11-03 is a Tuesday (work hours 08:00–18:00 in Chicago).
const tue = "2026-11-03"

func TestCreatePatchDelete(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	if e.Version != 1 || e.Date.String() != tue || e.Billable || e.Origin != model.OriginUser {
		t.Fatalf("created: %+v", e)
	}
	path := "/api/entries/" + e.ID

	// The project's billable_default applies when billable is not sent.
	r := h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 1, "project_id": projAcme, "task_id": taskDev})
	if got := r.Entries[0]; got.Version != 2 || got.ProjectID != projAcme || got.TaskID != taskDev || !got.Billable {
		t.Fatalf("patched: %+v", got)
	}
	if len(r.Dates) != 1 || r.Dates[0].String() != tue || r.CorrelationID == "" {
		t.Fatalf("result: %+v", r)
	}
	// task_id null clears the task; an absent project_id is unchanged.
	r = h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 2, "task_id": nil})
	if got := r.Entries[0]; got.TaskID != "" || got.ProjectID != projAcme || got.Version != 3 {
		t.Fatalf("task cleared: %+v", got)
	}
	// If-Match works instead of expected_version, and a move is a start/end patch.
	r = h.cmd(http.MethodPatch, path, `If-Match: "3"`, map[string]any{"start": at(tue, 9, 30), "end": at(tue, 11, 0)})
	if got := r.Entries[0]; !got.Start.Equal(at(tue, 9, 30)) || !got.End.Equal(at(tue, 11, 0)) || got.Version != 4 {
		t.Fatalf("moved: %+v", got)
	}
	// A no-op patch appends nothing and has no correlation id.
	if r := h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 4, "description": ""}); r.CorrelationID != "" {
		t.Fatalf("no-op patch: %+v", r)
	}

	// Stale versions: 409 naming the entry and its current version.
	p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPatch, path, map[string]any{"expected_version": 2, "description": "x"}))
	if !p.has("body.expected_versions."+e.ID) || !contains(p.Detail, "version 4") {
		t.Fatalf("409 body: %+v", p)
	}
	// Validation: 422 for a missing version, a bad range, an unknown project,
	// a task of another project, and a range across midnight.
	h.call(http.StatusUnprocessableEntity, http.MethodPatch, path, map[string]any{"description": "x"})
	h.call(http.StatusUnprocessableEntity, http.MethodPatch, path, map[string]any{"expected_version": 4, "end": at(tue, 9, 0)})
	h.call(http.StatusUnprocessableEntity, http.MethodPatch, path, map[string]any{"expected_version": 4, "project_id": "nope"})
	h.call(http.StatusUnprocessableEntity, http.MethodPatch, path, map[string]any{"expected_version": 4, "project_id": projInt, "task_id": taskDev})
	p = decodeProblem(t, h.call(http.StatusUnprocessableEntity, http.MethodPatch, path,
		map[string]any{"expected_version": 4, "start": at(tue, 23, 0), "end": at("2026-11-04", 1, 0)}))
	if !contains(p.Detail, "midnight") {
		t.Fatalf("midnight: %+v", p)
	}
	h.call(http.StatusNotFound, http.MethodPatch, "/api/entries/nope", map[string]any{"expected_version": 1, "description": "x"})

	// Delete: query expected_version; then the entry is gone.
	h.call(http.StatusUnprocessableEntity, http.MethodDelete, path)
	h.call(http.StatusConflict, http.MethodDelete, path+"?expected_version=1")
	r = h.cmd(http.MethodDelete, path+"?expected_version=4")
	if !slices.Equal(r.DeletedEntryIDs, []string{e.ID}) || len(r.Entries) != 0 {
		t.Fatalf("deleted: %+v", r)
	}
	h.call(http.StatusNotFound, http.MethodDelete, path+"?expected_version=5")
	if len(h.day(tue).Entries) != 0 {
		t.Fatal("deleted entry still listed")
	}
}

func TestCreateSplitsAtLocalMidnight(t *testing.T) {
	h := newHarness(t)
	r := h.cmd(http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 23, 0), "end": at("2026-11-04", 1, 30), "project_id": projInt})
	if len(r.Entries) != 2 {
		t.Fatalf("pieces: %+v", r.Entries)
	}
	a, b := r.Entries[0], r.Entries[1]
	if a.Date.String() != tue || !a.End.Equal(at("2026-11-04", 0, 0)) || b.Date.String() != "2026-11-04" || !b.Start.Equal(a.End) {
		t.Fatalf("split at midnight: %+v %+v", a, b)
	}
	if len(r.Dates) != 2 {
		t.Fatalf("dates: %v", r.Dates)
	}
	// One correlation id: one undo removes both pieces.
	u := h.undo(r.CorrelationID)
	if len(u.DeletedEntryIDs) != 2 || len(h.day(tue).Entries) != 0 || len(h.day("2026-11-04").Entries) != 0 {
		t.Fatalf("undo create: %+v", u)
	}
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 10, 0), "end": at(tue, 9, 0)})
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 9, 0), "end": at(tue, 10, 0), "task_id": taskDev})
}

func TestSplitUndoRedo(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 11, 0), map[string]any{"project_id": projAcme, "description": "api"})
	path := "/api/entries/" + e.ID + "/split"
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"expected_version": 1, "at": at(tue, 11, 0)})
	h.call(http.StatusConflict, http.MethodPost, path, map[string]any{"expected_version": 7, "at": at(tue, 10, 0)})
	r := h.cmd(http.MethodPost, path, map[string]any{"expected_version": 1, "at": at(tue, 10, 0)})
	if len(r.Entries) != 2 {
		t.Fatalf("split: %+v", r)
	}
	first, second := r.Entries[0], r.Entries[1]
	if first.ID != e.ID || !first.End.Equal(at(tue, 10, 0)) || first.Version != 2 ||
		second.Version != 1 || !second.Start.Equal(at(tue, 10, 0)) || !second.End.Equal(at(tue, 11, 0)) ||
		second.ProjectID != projAcme || second.Description != "api" {
		t.Fatalf("split pieces: %+v %+v", first, second)
	}

	u := h.undo(r.CorrelationID)
	if !slices.Equal(u.DeletedEntryIDs, []string{second.ID}) || len(u.Entries) != 1 || !u.Entries[0].End.Equal(at(tue, 11, 0)) {
		t.Fatalf("undo split: %+v", u)
	}
	if u.CorrelationID == "" || u.CorrelationID == r.CorrelationID {
		t.Fatalf("undo needs its own correlation id: %+v", u)
	}
	if es := h.entriesOf(tue); len(es) != 1 || !es[e.ID].End.Equal(at(tue, 11, 0)) {
		t.Fatalf("after undo: %+v", es)
	}
	// Undoing twice is a conflict; redo brings the split back.
	h.call(http.StatusConflict, http.MethodPost, "/api/undo", map[string]any{"correlation_id": r.CorrelationID})
	rd := h.redo(r.CorrelationID)
	if len(rd.Entries) != 2 {
		t.Fatalf("redo split: %+v", rd)
	}
	if es := h.entriesOf(tue); len(es) != 2 || !es[e.ID].End.Equal(at(tue, 10, 0)) || !es[second.ID].Start.Equal(at(tue, 10, 0)) {
		t.Fatalf("after redo: %+v", es)
	}
	h.call(http.StatusConflict, http.MethodPost, "/api/redo", map[string]any{"correlation_id": r.CorrelationID})
	// And again: undo after redo works.
	h.undo(r.CorrelationID)
	if len(h.entriesOf(tue)) != 1 {
		t.Fatal("second undo")
	}
}

func TestMergeUndoRedo(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	b := h.create(at(tue, 10, 0), at(tue, 11, 0), nil)
	c := h.create(at(tue, 11, 30), at(tue, 12, 0), nil)
	body := map[string]any{"entry_ids": []string{c.ID, a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 1, b.ID: 1, c.ID: 1}}

	stale := map[string]any{"entry_ids": []string{a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 2, b.ID: 3}}
	p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/entries/merge", stale))
	if !p.has("body.expected_versions."+a.ID) || !p.has("body.expected_versions."+b.ID) {
		t.Fatalf("every stale entry is reported: %+v", p)
	}
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries/merge",
		map[string]any{"entry_ids": []string{a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 1}})

	r := h.cmd(http.MethodPost, "/api/entries/merge", body)
	// The earliest entry survives and spans the earliest start to the latest end.
	if len(r.Entries) != 1 || r.Entries[0].ID != a.ID || !r.Entries[0].Start.Equal(at(tue, 9, 0)) || !r.Entries[0].End.Equal(at(tue, 12, 0)) {
		t.Fatalf("merged: %+v", r)
	}
	if got := slices.Sorted(slices.Values(r.DeletedEntryIDs)); !slices.Equal(got, slices.Sorted(slices.Values([]string{b.ID, c.ID}))) {
		t.Fatalf("absorbed: %v", r.DeletedEntryIDs)
	}
	if len(h.entriesOf(tue)) != 1 {
		t.Fatal("merge left absorbed entries")
	}

	u := h.undo(r.CorrelationID)
	es := h.entriesOf(tue)
	if len(u.Entries) != 3 || len(es) != 3 || !es[a.ID].End.Equal(at(tue, 10, 0)) || !es[c.ID].Start.Equal(at(tue, 11, 30)) {
		t.Fatalf("undo merge: %+v / %+v", u, es)
	}
	h.redo(r.CorrelationID)
	if es := h.entriesOf(tue); len(es) != 1 || !es[a.ID].End.Equal(at(tue, 12, 0)) {
		t.Fatalf("redo merge: %+v", es)
	}
}

func TestDeleteAndMultiDeleteUndoRedo(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"description": "a"})
	b := h.create(at(tue, 10, 0), at(tue, 11, 0), nil)
	c := h.create(at(tue, 13, 0), at(tue, 14, 0), nil)

	// Single delete with If-Match, then undo restores the fields it had.
	r := h.cmd(http.MethodDelete, "/api/entries/"+a.ID, `If-Match: W/"1"`)
	u := h.undo(r.CorrelationID)
	if len(u.Entries) != 1 || u.Entries[0].Description != "a" || u.Entries[0].Version != 4 {
		t.Fatalf("undo delete: %+v", u) // created, deleted, undo marker, restored
	}

	// Multi-delete is one command: one correlation id, one undo step.
	body := map[string]any{"entry_ids": []string{b.ID, c.ID}, "expected_versions": map[string]int64{b.ID: 1, c.ID: 1}}
	r = h.cmd(http.MethodPost, "/api/entries/delete", body)
	if len(r.DeletedEntryIDs) != 2 || len(h.entriesOf(tue)) != 1 {
		t.Fatalf("multi-delete: %+v", r)
	}
	h.undo(r.CorrelationID)
	if len(h.entriesOf(tue)) != 3 {
		t.Fatal("undo multi-delete")
	}
	h.redo(r.CorrelationID)
	if es := h.entriesOf(tue); len(es) != 1 || es[a.ID].ID == "" {
		t.Fatalf("redo multi-delete: %+v", es)
	}
	// All or nothing: one stale version fails the whole batch.
	d := h.create(at(tue, 15, 0), at(tue, 16, 0), nil)
	h.call(http.StatusConflict, http.MethodPost, "/api/entries/delete",
		map[string]any{"entry_ids": []string{a.ID, d.ID}, "expected_versions": map[string]int64{a.ID: 4, d.ID: 9}})
	if len(h.entriesOf(tue)) != 2 {
		t.Fatal("a failed batch deleted something")
	}
}

func TestShiftAndSnap(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	b := h.create(at(tue, 10, 7), at(tue, 10, 52), nil)
	r := h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{
		"entry_ids": []string{a.ID, b.ID}, "delta_seconds": 900, "expected_versions": map[string]int64{a.ID: 1, b.ID: 1}})
	es := h.entriesOf(tue)
	if len(r.Entries) != 2 || !es[a.ID].Start.Equal(at(tue, 9, 15)) || !es[b.ID].End.Equal(at(tue, 11, 7)) {
		t.Fatalf("shift: %+v", es)
	}
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries/shift", map[string]any{
		"entry_ids": []string{a.ID}, "delta_seconds": 0, "expected_versions": map[string]int64{a.ID: 2}})
	// Snap: b (10:22–11:07) → 10:15–11:00; a is on the grid already (no event).
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{
		"entry_ids": []string{a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 2, b.ID: 2}})
	if len(r.Entries) != 1 || r.Entries[0].ID != b.ID || !r.Entries[0].Start.Equal(at(tue, 10, 15)) || !r.Entries[0].End.Equal(at(tue, 11, 0)) {
		t.Fatalf("snap: %+v", r)
	}
	// An explicit grid, and an entry shorter than a step keeps one step.
	c := h.create(at(tue, 14, 2), at(tue, 14, 9), nil)
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{
		"entry_ids": []string{c.ID}, "grid_minutes": 30, "expected_versions": map[string]int64{c.ID: 1}})
	if !r.Entries[0].Start.Equal(at(tue, 14, 0)) || !r.Entries[0].End.Equal(at(tue, 14, 30)) {
		t.Fatalf("snap to 30: %+v", r.Entries[0])
	}
	// A later shift of a alone undoes cleanly.
	shiftCID := h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{
		"entry_ids": []string{a.ID}, "delta_seconds": -900, "expected_versions": map[string]int64{a.ID: 2}}).CorrelationID
	h.undo(shiftCID)
	if !h.entriesOf(tue)[a.ID].Start.Equal(at(tue, 9, 15)) {
		t.Fatal("undo shift")
	}
}

func TestAcceptCodingSuggestionAfterPreferClientToggle(t *testing.T) {
	h := newScenarioHarness(t, "single-repo")
	const date = "2026-11-02"
	review := h.day(date)
	if len(review.Proposals) == 0 {
		t.Fatal("expected a coding suggestion")
	}
	proposal := review.Proposals[0]
	h.append(events.SettingsStream, events.SettingsChangedV1{Key: "conflicts.prefer_client", Value: json.RawMessage("false")})
	if h.day(date).Settings.Conflicts.PreferClient {
		t.Error("cached day still shows the old preference")
	}
	result := h.cmd(http.MethodPost, "/api/days/"+date+"/accept", map[string]any{
		"proposal_ids": []string{proposal.ID}, "inputs_hash": review.InputsHash,
	})
	if len(result.Entries) != 1 || !result.Entries[0].Start.Equal(proposal.Start) || !result.Entries[0].End.Equal(proposal.End) {
		t.Fatalf("accepted entries: %+v", result.Entries)
	}
}

func TestAcceptUndoRedo(t *testing.T) {
	h := newHarness(t)
	h.meeting("m1", at(tue, 10, 0), at(tue, 11, 0))
	h.meeting("m2", at(tue, 14, 0), at(tue, 15, 0))
	dm := h.day(tue)
	if len(dm.Proposals) != 2 {
		t.Fatalf("proposals: %+v", dm.Proposals)
	}
	path := "/api/days/" + tue + "/accept"
	p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, path, map[string]any{"all": true, "inputs_hash": "stale"}))
	if !p.has("reason") {
		t.Fatalf("stale hash: %+v", p)
	}
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"proposal_ids": []string{"nope"}, "inputs_hash": dm.InputsHash})
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"inputs_hash": dm.InputsHash})

	first := dm.Proposals[0]
	r := h.cmd(http.MethodPost, path, map[string]any{"proposal_ids": []string{first.ID}, "inputs_hash": dm.InputsHash})
	if len(r.Entries) != 1 || r.Entries[0].Origin != model.OriginProposal || !r.Entries[0].Start.Equal(first.Start) ||
		r.Entries[0].Description != first.Description {
		t.Fatalf("accept one: %+v", r)
	}
	dm2 := h.day(tue)
	if len(dm2.Proposals) != 1 || len(dm2.Entries) != 1 || dm2.InputsHash == dm.InputsHash {
		t.Fatalf("after accept: %d proposals, %d entries", len(dm2.Proposals), len(dm2.Entries))
	}
	// The old hash is stale now.
	h.call(http.StatusConflict, http.MethodPost, path, map[string]any{"all": true, "inputs_hash": dm.InputsHash})

	u := h.undo(r.CorrelationID)
	if len(u.DeletedEntryIDs) != 1 {
		t.Fatalf("undo accept: %+v", u)
	}
	dm3 := h.day(tue)
	if len(dm3.Proposals) != 2 || len(dm3.Entries) != 0 {
		t.Fatalf("after undo: %d proposals, %d entries", len(dm3.Proposals), len(dm3.Entries))
	}
	h.redo(r.CorrelationID)
	if dm := h.day(tue); len(dm.Entries) != 1 || len(dm.Proposals) != 1 {
		t.Fatal("redo accept")
	}
	// Accept all with the current hash takes the rest in one correlation id.
	dm4 := h.day(tue)
	r = h.cmd(http.MethodPost, path, map[string]any{"all": true, "inputs_hash": dm4.InputsHash})
	if len(r.Entries) != 1 || len(h.day(tue).Proposals) != 0 {
		t.Fatalf("accept all: %+v", r)
	}
}

func TestAcceptBridgesMatchingEntriesAndUndoesAsOneAction(t *testing.T) {
	h := newHarness(t)
	h.meeting("bridge", at(tue, 10, 0), at(tue, 11, 0))
	left := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"description": "Earlier note"})
	right := h.create(at(tue, 11, 0), at(tue, 12, 0), map[string]any{"description": "Later note"})
	other := h.create(at(tue, 12, 0), at(tue, 13, 0), map[string]any{"billable": true})
	day := h.day(tue)
	if len(day.Proposals) != 1 {
		t.Fatalf("expected one suggestion: %+v", day.Proposals)
	}
	p := day.Proposals[0]
	acc := h.cmd(http.MethodPost, "/api/days/"+tue+"/accept", map[string]any{"proposal_ids": []string{p.ID}, "inputs_hash": day.InputsHash})
	check := func() {
		t.Helper()
		entries := h.entriesOf(tue)
		got := entries[left.ID]
		if len(entries) != 2 || got.Start != left.Start || got.End != right.End || got.Description != "Earlier note\n"+p.Description+"\nLater note" || entries[other.ID] != other {
			t.Fatalf("combined timesheet: %+v", entries)
		}
	}
	check()
	if len(acc.Entries) != 1 || acc.Entries[0].ID != left.ID || !slices.Contains(acc.DeletedEntryIDs, right.ID) {
		t.Fatalf("command result: %+v", acc)
	}
	h.undo(acc.CorrelationID)
	es := h.entriesOf(tue)
	if len(es) != 3 || es[left.ID].End != left.End || es[left.ID].Description != left.Description || es[right.ID].Description != right.Description || len(h.day(tue).Proposals) != 1 {
		t.Fatalf("undo accept: %+v", es)
	}
	h.redo(acc.CorrelationID)
	check()
}

func TestDismissIgnoreAndGaps(t *testing.T) {
	h := newHarness(t)
	h.meeting("m1", at(tue, 10, 0), at(tue, 11, 0))
	pid := h.day(tue).Proposals[0].ID
	base := "/api/days/" + tue
	r := h.cmd(http.MethodPost, base+"/dismiss", map[string]any{"proposal_ids": []string{pid}})
	if dm := h.day(tue); len(dm.Proposals) != 0 || !slices.Contains(dm.DismissedProposalIDs, pid) {
		t.Fatalf("dismiss: %+v", dm.DismissedProposalIDs)
	}
	h.undo(r.CorrelationID)
	if len(h.day(tue).Proposals) != 1 {
		t.Fatal("undo dismiss")
	}
	h.redo(r.CorrelationID)
	h.cmd(http.MethodPost, base+"/undismiss", map[string]any{"proposal_ids": []string{pid}})
	if len(h.day(tue).Proposals) != 1 {
		t.Fatal("undismiss")
	}

	id := h.conflictOf(tue, model.ConflictMeetingUnmapped).ID
	conflictPath := base + "/conflicts/" + id
	r = h.cmd(http.MethodPost, conflictPath+"/ignore")
	if dm := h.day(tue); !slices.Contains(dm.IgnoredConflictIDs, id) {
		t.Fatalf("ignore: %+v", dm.IgnoredConflictIDs)
	}
	h.undo(r.CorrelationID)
	if slices.Contains(h.day(tue).IgnoredConflictIDs, id) {
		t.Fatal("undo ignore")
	}
	h.cmd(http.MethodPost, conflictPath+"/ignore")
	h.cmd(http.MethodPost, conflictPath+"/unignore")
	if slices.Contains(h.day(tue).IgnoredConflictIDs, id) {
		t.Fatal("unignore")
	}

	gap := map[string]any{"date": tue, "start": at(tue, 12, 0), "end": at(tue, 13, 0), "kind": "break"}
	r = h.cmd(http.MethodPost, "/api/gaps", gap)
	if len(r.GapMarks) != 1 || r.GapMarks[0].Kind != model.GapBreak {
		t.Fatalf("mark: %+v", r)
	}
	gid := r.GapMarks[0].GapID
	if dm := h.day(tue); len(dm.GapMarks) != 1 {
		t.Fatal("gap mark missing")
	}
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/gaps",
		map[string]any{"date": tue, "start": at(tue, 23, 0), "end": at("2026-11-04", 1, 0), "kind": "break"})
	un := h.cmd(http.MethodDelete, "/api/gaps/"+gid)
	if len(h.day(tue).GapMarks) != 0 {
		t.Fatal("unmark")
	}
	h.call(http.StatusNotFound, http.MethodDelete, "/api/gaps/"+gid)
	// Undo of the unmark re-marks the same gap.
	u := h.undo(un.CorrelationID)
	if len(u.GapMarks) != 1 || u.GapMarks[0].GapID != gid {
		t.Fatalf("undo unmark: %+v", u)
	}
	if dm := h.day(tue); len(dm.GapMarks) != 1 || dm.GapMarks[0].GapID != gid {
		t.Fatal("re-marked gap missing")
	}
	// Undo of the mark is superseded? No: the unmark was undone, so the gap
	// is as the mark left it, and undoing the mark removes it.
	h.undo(r.CorrelationID)
	if len(h.day(tue).GapMarks) != 0 {
		t.Fatal("undo mark")
	}
}

func TestIgnoreConflictTwiceCreatesOneUndoStep(t *testing.T) {
	h := newScenarioHarness(t, "meeting-overlap")
	const date = "2026-11-02"
	id := h.conflictOf(date, model.ConflictMultitasking).ID
	path := "/api/days/" + date + "/conflicts/" + id + "/ignore"
	first := h.cmd(http.MethodPost, path)
	second := h.cmd(http.MethodPost, path)
	if first.CorrelationID == "" || second.CorrelationID != "" {
		t.Fatalf("expected only the first ignore to be undoable: %q, %q", first.CorrelationID, second.CorrelationID)
	}
	h.undo(first.CorrelationID)
	if h.conflictOf(date, model.ConflictMultitasking).ID != id {
		t.Fatal("one undo should restore the conflict")
	}
}

// TestApprovedDayIsLocked checks the 423 lock of every command that changes
// an approved day's entries (or its gap marks and dismissals). The lock is
// read inside the command's own store transaction, so nothing can slip in
// between WP I's approve reading the entries and appending day.approved;
// each refused command appends no event at all.
func TestApprovedDayIsLocked(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	f := h.create(at(tue, 10, 0), at(tue, 11, 0), nil)
	h.meeting("m1", at(tue, 14, 0), at(tue, 15, 0))
	dm := h.day(tue)
	split := h.cmd(http.MethodPost, "/api/entries/"+f.ID+"/split", map[string]any{"expected_version": 1, "at": at(tue, 10, 30)})
	other := h.create(at("2026-11-02", 9, 0), at("2026-11-02", 10, 0), nil)
	h.approve(tue)
	ctx := context.Background()

	locked := func(method, path string, args ...any) {
		t.Helper()
		before, err := h.store.MaxSeq(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p := decodeProblem(t, h.call(http.StatusLocked, method, path, args...))
		if !p.has("date") || !contains(p.Detail, "Reopen") {
			t.Fatalf("%s %s: 423 body %+v", method, path, p)
		}
		if after, _ := h.store.MaxSeq(ctx); after != before {
			t.Fatalf("%s %s: a refused command appended %d events", method, path, after-before)
		}
	}
	both := map[string]int64{e.ID: 1, f.ID: 2}
	locked(http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 11, 0), "end": at(tue, 12, 0)})
	// A create across midnight whose second half lands on the approved day.
	locked(http.MethodPost, "/api/entries", map[string]any{"start": at("2026-11-02", 23, 0), "end": at(tue, 1, 0)})
	locked(http.MethodPatch, "/api/entries/"+e.ID, map[string]any{"expected_version": 1, "description": "x"})
	locked(http.MethodDelete, "/api/entries/"+e.ID+"?expected_version=1")
	locked(http.MethodPost, "/api/entries/delete", map[string]any{"entry_ids": []string{e.ID, f.ID}, "expected_versions": both})
	locked(http.MethodPost, "/api/entries/"+e.ID+"/split", map[string]any{"expected_version": 1, "at": at(tue, 9, 30)})
	locked(http.MethodPost, "/api/entries/merge", map[string]any{"entry_ids": []string{e.ID, f.ID}, "expected_versions": both})
	locked(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{e.ID}, "delta_seconds": 60, "expected_versions": map[string]int64{e.ID: 1}})
	locked(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{e.ID}, "grid_minutes": 30, "expected_versions": map[string]int64{e.ID: 1}})
	locked(http.MethodPost, "/api/days/"+tue+"/accept", map[string]any{"all": true, "inputs_hash": dm.InputsHash})
	locked(http.MethodPost, "/api/days/"+tue+"/dismiss", map[string]any{"proposal_ids": []string{"x"}})
	locked(http.MethodPost, "/api/days/"+tue+"/undismiss", map[string]any{"proposal_ids": []string{"x"}})
	locked(http.MethodPost, "/api/gaps", map[string]any{"date": tue, "start": at(tue, 12, 0), "end": at(tue, 13, 0), "kind": "break"})
	locked(http.MethodPost, "/api/undo", map[string]any{"correlation_id": split.CorrelationID})
	// Moving an entry from an open day onto the approved day is locked too.
	locked(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{other.ID}, "delta_seconds": 86400, "expected_versions": map[string]int64{other.ID: 1}})
	locked(http.MethodPatch, "/api/entries/"+other.ID, map[string]any{"expected_version": 1, "start": at(tue, 9, 0), "end": at(tue, 9, 30)})
	// Ignoring a conflict changes no entry and stays allowed.
	id := h.conflictOf(tue, model.ConflictMeetingUnmapped).ID
	h.cmd(http.MethodPost, "/api/days/"+tue+"/conflicts/"+id+"/ignore")
}

func TestUndoRefusals(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	path := "/api/entries/" + e.ID
	move1 := h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 1, "start": at(tue, 9, 15), "end": at(tue, 10, 15)}).CorrelationID
	move2 := h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 2, "start": at(tue, 9, 30), "end": at(tue, 10, 30)}).CorrelationID

	// Undoing the older move first is superseded by the newer one.
	p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/undo", map[string]any{"correlation_id": move1}))
	if !p.has("stream") {
		t.Fatalf("superseded: %+v", p)
	}
	// In reverse order both undo, and an unrelated field edit in between does not block.
	h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 3, "description": "notes"})
	h.undo(move2)
	h.undo(move1)
	got := h.entriesOf(tue)[e.ID]
	if !got.Start.Equal(at(tue, 9, 0)) || got.Description != "notes" {
		t.Fatalf("undo chain: %+v", got)
	}
	// Redo of move2 is superseded until move1 is redone.
	h.call(http.StatusConflict, http.MethodPost, "/api/redo", map[string]any{"correlation_id": move2})
	h.redo(move1)
	h.redo(move2)
	if got := h.entriesOf(tue)[e.ID]; !got.Start.Equal(at(tue, 9, 30)) {
		t.Fatalf("redo chain: %+v", got)
	}

	h.call(http.StatusNotFound, http.MethodPost, "/api/undo", map[string]any{"correlation_id": "01JUNKNOWN"})
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/undo", map[string]any{"correlation_id": ""})
	// The correlation id of an undo is not itself undoable.
	u := h.undo(move2)
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/undo", map[string]any{"correlation_id": u.CorrelationID})
	// A redo/undo on an approved day is locked.
	h.approve(tue)
	h.call(http.StatusLocked, http.MethodPost, "/api/redo", map[string]any{"correlation_id": move2})
}

func TestCommandsWithoutServiceAre501(t *testing.T) {
	_, api := humatest.New(t)
	days.Register(api, days.Deps{})
	cases := []struct{ method, path string }{
		{http.MethodPost, "/api/entries/delete"}, {http.MethodPost, "/api/undo"}, {http.MethodPost, "/api/redo"},
	}
	bodies := map[string]any{
		"/api/entries/delete": map[string]any{"entry_ids": []string{"a"}, "expected_versions": map[string]int64{"a": 1}},
		"/api/undo":           map[string]any{"correlation_id": "x"},
		"/api/redo":           map[string]any{"correlation_id": "x"},
	}
	for _, c := range cases {
		if resp := api.Post(c.path, bodies[c.path]); resp.Code != http.StatusNotImplemented {
			t.Errorf("%s %s = %d", c.method, c.path, resp.Code)
		}
	}
}

func TestNullableIDJSON(t *testing.T) {
	var b days.PatchEntryBody
	for in, want := range map[string]string{
		`{}`:                       "unset",
		`{"task_id":null}`:         "clear",
		`{"task_id":""}`:           "clear",
		`{"task_id":"t-dev"}`:      "t-dev",
		`{"project_id":"p","x":1}`: "unset",
	} {
		b = days.PatchEntryBody{}
		if err := json.Unmarshal([]byte(in), &b); err != nil {
			t.Fatal(err)
		}
		got := "unset"
		if b.TaskID.Set {
			got = b.TaskID.Value
			if got == "" {
				got = "clear"
			}
		}
		if got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

// A dismissal keeps suggestions out of the dismissed time after the
// suggestion changes shape (and so its id): only new time is suggested.
func TestDismissSticksWhenSuggestionChanges(t *testing.T) {
	h := newHarness(t)
	h.meeting("m1", at(tue, 10, 0), at(tue, 11, 0))
	pid := h.day(tue).Proposals[0].ID
	base := "/api/days/" + tue
	r := h.cmd(http.MethodPost, base+"/dismiss", map[string]any{"proposal_ids": []string{pid}})

	// The meeting runs longer: the old id no longer matches, but its hour stays dismissed.
	h.meeting("m1", at(tue, 9, 30), at(tue, 11, 30))
	spans := func() []string {
		var out []string
		for _, p := range h.day(tue).Proposals {
			out = append(out, p.Start.Format("15:04")+"-"+p.End.Format("15:04"))
		}
		return out
	}
	want := func(step string, w ...string) {
		t.Helper()
		if got := spans(); !slices.Equal(got, w) {
			t.Fatalf("%s: proposals %v, want %v", step, got, w)
		}
	}
	// at() is Chicago local time; proposals are UTC (CST is UTC-6).
	want("extended", "15:30-16:00", "17:00-17:30")
	if dm := h.day(tue); !slices.Contains(dm.DismissedProposalIDs, pid) {
		t.Fatalf("dismissed ids: %v", dm.DismissedProposalIDs)
	}

	// Undo and redo keep the range.
	h.undo(r.CorrelationID)
	want("undo dismiss", "15:30-17:30")
	h.redo(r.CorrelationID)
	want("redo dismiss", "15:30-16:00", "17:00-17:30")

	// Undismissing shows the whole suggestion again; undoing that hides the hour again.
	u := h.cmd(http.MethodPost, base+"/undismiss", map[string]any{"proposal_ids": []string{pid}})
	want("undismiss", "15:30-17:30")
	h.undo(u.CorrelationID)
	want("undo undismiss", "15:30-16:00", "17:00-17:30")
}

package days_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
)

// Review fixes for PR #17.

// Every result carries each changed day's fresh inputs_hash, so an accept
// right after an edit is not stale.
func TestResultCarriesFreshInputsHash(t *testing.T) {
	h := newHarness(t)
	h.meeting("m1", at(tue, 10, 0), at(tue, 11, 0))
	h.meeting("m2", at(tue, 14, 0), at(tue, 15, 0))
	stale := h.day(tue).InputsHash
	r := h.cmd(http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 8, 0), "end": at(tue, 9, 0)})
	if len(r.Days) != 1 || r.Days[0].Date.String() != tue || r.Days[0].InputsHash == stale {
		t.Fatalf("days: %+v", r.Days)
	}
	if got := h.day(tue).InputsHash; got != r.Days[0].InputsHash {
		t.Fatalf("result hash %s, day hash %s", r.Days[0].InputsHash, got)
	}
	// Two accepts in a row, each with the hash the previous result returned.
	pids := []string{}
	for _, p := range h.day(tue).Proposals {
		pids = append(pids, p.ID)
	}
	hash := r.Days[0].InputsHash
	for _, id := range pids {
		r = h.cmd(http.MethodPost, "/api/days/"+tue+"/accept", map[string]any{"proposal_ids": []string{id}, "inputs_hash": hash})
		hash = r.Days[0].InputsHash
	}
	if dm := h.day(tue); len(dm.Proposals) != 0 || len(dm.Entries) != 3 {
		t.Fatalf("after two accepts: %d proposals, %d entries", len(dm.Proposals), len(dm.Entries))
	}
}

// A patch that leaves the range alone keeps the entry's date and does not
// re-validate references that do not change.
func TestPatchKeepsDateAndUnchangedRefs(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 22, 30), at(tue, 23, 30), map[string]any{"project_id": projAcme, "task_id": taskDev})
	// The zone changes: in UTC, 22:30 CST is already the next day.
	h.append(events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"UTC"`)})
	// The task moves to another project afterwards.
	ref := projInt
	h.append(events.CatalogStream(taskDev), events.TaskUpdatedV1{ProjectID: &ref})
	// The day after (in UTC terms) is approved; a description edit must not touch it.
	h.approve("2026-11-04")

	r := h.cmd(http.MethodPatch, "/api/entries/"+e.ID, map[string]any{"expected_version": 1, "description": "notes"})
	got := r.Entries[0]
	if got.Date.String() != tue || got.Description != "notes" || got.TaskID != taskDev {
		t.Fatalf("description patch: %+v", got)
	}
	// Changing the task does validate it against the (unchanged) project.
	h.call(http.StatusUnprocessableEntity, http.MethodPatch, "/api/entries/"+e.ID, map[string]any{"expected_version": 2, "task_id": taskDev + "x"})
}

// Snap never moves an entry to the next day.
func TestSnapStaysOnItsDay(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 23, 53), at(tue, 23, 58), nil)
	r := h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{e.ID}, "expected_versions": map[string]int64{e.ID: 1}})
	got := r.Entries[0]
	if got.Date.String() != tue || !got.Start.Equal(at(tue, 23, 45)) || !got.End.Equal(at("2026-11-04", 0, 0)) {
		t.Fatalf("snap at the end of the day: %+v", got)
	}
}

func TestIfMatchAndOrigin(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	h.call(http.StatusBadRequest, http.MethodPatch, "/api/entries/"+e.ID, `If-Match: "2"`, map[string]any{"expected_version": 1, "description": "x"})
	h.cmd(http.MethodPatch, "/api/entries/"+e.ID, `If-Match: "1"`, map[string]any{"expected_version": 1, "description": "x"})
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 11, 0), "end": at(tue, 12, 0), "origin": "proposal"})
}

// Every 409 names its reason, so the UI can drop undo steps that can never
// apply.
func TestConflictsAlwaysHaveAReason(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	path := "/api/entries/" + e.ID
	c1 := h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 1, "start": at(tue, 9, 15), "end": at(tue, 10, 15)}).CorrelationID
	h.cmd(http.MethodPatch, path, map[string]any{"expected_version": 2, "start": at(tue, 9, 30), "end": at(tue, 10, 30)})
	cases := []struct {
		reason, method, path string
		body                 map[string]any
	}{
		{"superseded", http.MethodPost, "/api/undo", map[string]any{"correlation_id": c1}},
		{"version", http.MethodPatch, path, map[string]any{"expected_version": 1, "description": "x"}},
		{"not_undone", http.MethodPost, "/api/redo", map[string]any{"correlation_id": c1}},
	}
	for _, c := range cases {
		p := decodeProblem(t, h.call(http.StatusConflict, c.method, c.path, c.body))
		ok := false
		for _, e := range p.Errors {
			ok = ok || (e.Location == "reason" && e.Value == c.reason)
		}
		if !ok {
			t.Errorf("%s: no reason detail: %+v", c.reason, p)
		}
	}
}

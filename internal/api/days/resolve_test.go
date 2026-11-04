package days_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"tally/internal/api/apitypes"
	"tally/internal/api/days"
	"tally/internal/app/daymodel"
	"tally/internal/app/projectors"
	"tally/internal/app/scenario"
	daycmd "tally/internal/commands/day"
	"tally/internal/model"
	"tally/internal/sources/claude"
	"tally/internal/store"
)

// WP L: POST /api/days/{date}/conflicts/{id}/resolve settles a conflict in
// one command (one correlation id, so one undo step).

func (h *harness) resolve(date, id, resolution string, party int) apitypes.CommandResult {
	h.t.Helper()
	return h.cmd(http.MethodPost, "/api/days/"+date+"/conflicts/"+id+"/resolve", map[string]any{"resolution": resolution, "party": party})
}

// conflictOf returns the day's only conflict of kind.
func (h *harness) conflictOf(date string, kind model.ConflictKind) model.Conflict {
	h.t.Helper()
	var out []model.Conflict
	for _, c := range h.day(date).Conflicts {
		if c.Kind == kind {
			out = append(out, c)
		}
	}
	if len(out) != 1 {
		h.t.Fatalf("%s conflicts of %s: %+v", kind, date, out)
	}
	return out[0]
}

// spans renders a day's entries as "15:04-15:04 project" in Chicago, sorted.
func (h *harness) spans(date string) []string {
	h.t.Helper()
	var out []string
	for _, e := range h.day(date).Entries {
		out = append(out, e.Start.In(chicago).Format("15:04")+"-"+e.End.In(chicago).Format("15:04")+" "+e.ProjectID)
	}
	slices.Sort(out)
	return out
}

func (h *harness) wantSpans(date string, want ...string) {
	h.t.Helper()
	if got := h.spans(date); !slices.Equal(got, want) {
		h.t.Fatalf("entries of %s: %v, want %v", date, got, want)
	}
}

// party is the index of entry id among an overlap conflict's parties.
func partyOf(t *testing.T, c model.Conflict, id string) int {
	t.Helper()
	i := slices.Index(c.EntryIDs, id)
	if i < 0 {
		t.Fatalf("entry %s is not a party of %+v", id, c)
	}
	return i
}

func TestResolveOverlapEachWayWithUndo(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"project_id": projAcme})
	b := h.create(at(tue, 9, 30), at(tue, 11, 0), map[string]any{"project_id": projInt})
	before := []string{"09:00-10:00 " + projAcme, "09:30-11:00 " + projInt}
	h.wantSpans(tue, before...)

	cases := []struct {
		name, resolution string
		to               string // the entry that gets the time (give)
		want             []string
	}{
		{"give to A", "give", a.ID, []string{"09:00-10:00 " + projAcme, "10:00-11:00 " + projInt}},
		{"give to B", "give", b.ID, []string{"09:00-09:30 " + projAcme, "09:30-11:00 " + projInt}},
		{"split evenly", "split_even", "", []string{"09:00-09:45 " + projAcme, "09:45-11:00 " + projInt}},
	}
	for _, tc := range cases {
		c := h.conflictOf(tue, model.ConflictOverlap)
		p := 0
		if tc.to != "" {
			p = partyOf(t, c, tc.to)
		}
		r := h.resolve(tue, c.ID, tc.resolution, p)
		if r.CorrelationID == "" || len(r.Days) != 1 {
			t.Fatalf("%s: result %+v", tc.name, r)
		}
		h.wantSpans(tue, tc.want...)
		for _, x := range h.day(tue).Conflicts {
			if x.Kind == model.ConflictOverlap {
				t.Fatalf("%s: the overlap is still there: %+v", tc.name, x)
			}
		}
		// One undo step restores both entries and the conflict.
		h.undo(r.CorrelationID)
		h.wantSpans(tue, before...)
		if got := h.conflictOf(tue, model.ConflictOverlap); got.ID != c.ID {
			t.Fatalf("%s: undo gave conflict %s, want %s", tc.name, got.ID, c.ID)
		}
		h.redo(r.CorrelationID)
		h.wantSpans(tue, tc.want...)
		h.undo(r.CorrelationID)
	}
}

func TestResolveOverlapContainedEntry(t *testing.T) {
	h := newHarness(t)
	outer := h.create(at(tue, 9, 0), at(tue, 12, 0), map[string]any{"project_id": projAcme, "description": "api"})
	inner := h.create(at(tue, 10, 0), at(tue, 11, 0), map[string]any{"project_id": projInt})
	before := []string{"09:00-12:00 " + projAcme, "10:00-11:00 " + projInt}

	// Give the hour to the inner entry: the outer one is cut in two.
	c := h.conflictOf(tue, model.ConflictOverlap)
	r := h.resolve(tue, c.ID, "give", partyOf(t, c, inner.ID))
	h.wantSpans(tue, "09:00-10:00 "+projAcme, "10:00-11:00 "+projInt, "11:00-12:00 "+projAcme)
	for _, e := range h.day(tue).Entries {
		if e.ProjectID == projAcme && (e.Description != "api" || !e.Billable) {
			t.Fatalf("a piece of the cut entry lost its fields: %+v", e)
		}
	}
	h.undo(r.CorrelationID)
	h.wantSpans(tue, before...)

	// Give it to the outer entry: the inner one is deleted.
	c = h.conflictOf(tue, model.ConflictOverlap)
	r = h.resolve(tue, c.ID, "give", partyOf(t, c, outer.ID))
	if !slices.Equal(r.DeletedEntryIDs, []string{inner.ID}) {
		t.Fatalf("deleted: %v", r.DeletedEntryIDs)
	}
	h.wantSpans(tue, "09:00-12:00 "+projAcme)
	h.undo(r.CorrelationID)
	h.wantSpans(tue, before...)

	// Split evenly: the earlier entry keeps 10:00-10:30, the inner one 10:30-11:00.
	c = h.conflictOf(tue, model.ConflictOverlap)
	r = h.resolve(tue, c.ID, "split_even", 0)
	h.wantSpans(tue, "09:00-10:30 "+projAcme, "10:30-11:00 "+projInt, "11:00-12:00 "+projAcme)
	h.undo(r.CorrelationID)
	h.wantSpans(tue, before...)
}

func TestResolveRefusals(t *testing.T) {
	h := newHarness(t)
	h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	h.create(at(tue, 9, 30), at(tue, 11, 0), nil)
	c := h.conflictOf(tue, model.ConflictOverlap)
	path := "/api/days/" + tue + "/conflicts/" + c.ID + "/resolve"

	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"resolution": "give", "party": 2})
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"resolution": "toss"})
	// A conflict that is not (or no longer) current: 409 with reason conflict_gone.
	p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/days/"+tue+"/conflicts/c-nope/resolve", map[string]any{"resolution": "give"}))
	if len(p.Errors) == 0 || p.Errors[0].Location != "reason" || p.Errors[0].Value != string(daycmd.ConflictGone) {
		t.Fatalf("gone: %+v", p)
	}
	// An ignored conflict is gone too.
	ig := h.cmd(http.MethodPost, "/api/days/"+tue+"/conflicts/"+c.ID+"/ignore")
	h.call(http.StatusConflict, http.MethodPost, path, map[string]any{"resolution": "split_even"})
	h.undo(ig.CorrelationID)

	// On an approved day: 423, and nothing is appended.
	h.approve(tue)
	ctx := context.Background()
	before, err := h.store.MaxSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lp := decodeProblem(t, h.call(http.StatusLocked, http.MethodPost, path, map[string]any{"resolution": "give"}))
	if !lp.has("date") {
		t.Fatalf("423 body: %+v", lp)
	}
	if after, _ := h.store.MaxSeq(ctx); after != before {
		t.Fatalf("a refused resolution appended %d events", after-before)
	}
}

// The meeting-overlap scenario has a multitasking conflict (prompting
// Claude in acme-api during the team standup, 09:30–10:00 CST on
// 2026-11-02) with two candidates, and an unmapped meeting with none.
func TestResolveCandidatesWithUndo(t *testing.T) {
	h := newScenarioHarness(t, "meeting-overlap")
	const date = "2026-11-02"
	c := h.conflictOf(date, model.ConflictMultitasking)
	if len(c.Candidates) != 2 {
		t.Fatalf("candidates: %+v", c.Candidates)
	}
	before := h.spans(date)
	at930, at10 := c.Start.In(chicago).Format("15:04"), c.End.In(chicago).Format("15:04")

	for i, cand := range c.Candidates {
		r := h.resolve(date, c.ID, "give", i)
		if len(r.Entries) != 1 {
			t.Fatalf("give %d: %+v", i, r)
		}
		e := r.Entries[0]
		if !e.Start.Equal(c.Start) || !e.End.Equal(c.End) || e.ProjectID != cand.Key.ProjectID || e.TaskID != cand.Key.TaskID ||
			e.Billable != cand.Key.Billable || e.Description != cand.Label || e.Origin != model.OriginUser {
			t.Fatalf("give %d: entry %+v for candidate %+v", i, e, cand)
		}
		for _, x := range h.day(date).Conflicts {
			if x.ID == c.ID {
				t.Fatalf("give %d: the conflict is still there", i)
			}
		}
		h.undo(r.CorrelationID)
		if got := h.spans(date); !slices.Equal(got, before) {
			t.Fatalf("give %d undone: %v, want %v", i, got, before)
		}
	}

	// Split evenly: 15 minutes each, in candidate order, one undo step.
	r := h.resolve(date, c.ID, "split_even", 0)
	mid := c.Start.Add(c.End.Sub(c.Start) / 2).In(chicago).Format("15:04")
	want := append(slices.Clone(before),
		at930+"-"+mid+" "+c.Candidates[0].Key.ProjectID, mid+"-"+at10+" "+c.Candidates[1].Key.ProjectID)
	slices.Sort(want)
	h.wantSpans(date, want...)
	h.undo(r.CorrelationID)
	h.wantSpans(date, before...)

	// The unmapped meeting has no candidates: 422.
	u := h.conflictOf(date, model.ConflictMeetingUnmapped)
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/days/"+date+"/conflicts/"+u.ID+"/resolve", map[string]any{"resolution": "give"})
}

// newScenarioHarness is a harness over a database built from a C5 scenario
// the way the daemon builds it: its non-hook inputs as events, then its
// spool records through the real ingester.
func newScenarioHarness(t *testing.T, name string) *harness {
	t.Helper()
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	d, err := store.Open(ctx, filepath.Join(dir, "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	drafts, err := sc.Drafts()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, drafts); err != nil {
		t.Fatal(err)
	}
	spool := filepath.Join(dir, "spool")
	if err := os.MkdirAll(filepath.Join(spool, "incoming"), 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := sc.SpoolFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var rec struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(spool, "incoming", rec.ID+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ing := claude.New(claude.Options{Store: d, Spool: spool, Settle: -1,
		GitInfo: func(context.Context, string) (string, string) { return "", "" }})
	if _, err := ing.IngestOnce(ctx); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: d, svc: &daycmd.Service{Store: d, Read: d.ReadDB()}}
	_, api := humatest.New(t)
	now := func() time.Time { return sc.Date.Start(time.UTC).Add(48 * time.Hour) }
	days.Register(api, days.Deps{Model: &daymodel.Builder{DB: d.ReadDB(), Now: now}, Commands: h.svc})
	h.api = api
	return h
}

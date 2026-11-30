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

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/days"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	daycmd "github.com/thegoldenmule/tally/internal/commands/day"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/store"
)

// WP L: POST /api/days/{date}/conflicts/{id}/resolve settles a conflict in
// one command (one correlation id, so one undo step).

func (h *harness) resolve(date, id string, body map[string]any) apitypes.CommandResult {
	h.t.Helper()
	return h.cmd(http.MethodPost, "/api/days/"+date+"/conflicts/"+id+"/resolve", body)
}

// giveTo names an overlap party by its entry id.
func giveTo(entryID string) map[string]any {
	return map[string]any{"resolution": "give", "entry_id": entryID}
}

// giveCand names a candidate by value: its key and rule.
func giveCand(c model.ConflictCandidate) map[string]any {
	return map[string]any{"resolution": "give", "key": c.Key, "rule_id": c.RuleID}
}

var split = map[string]any{"resolution": "split_even"}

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

func TestResolveOverlapEachWayWithUndo(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"project_id": projAcme})
	b := h.create(at(tue, 9, 30), at(tue, 11, 0), map[string]any{"project_id": projInt})
	before := []string{"09:00-10:00 " + projAcme, "09:30-11:00 " + projInt}
	h.wantSpans(tue, before...)

	cases := []struct {
		name string
		to   string // the entry that gets the time (give); empty: split evenly
		want []string
	}{
		{"give to A", a.ID, []string{"09:00-10:00 " + projAcme, "10:00-11:00 " + projInt}},
		{"give to B", b.ID, []string{"09:00-09:30 " + projAcme, "09:30-11:00 " + projInt}},
		{"split evenly", "", []string{"09:00-09:45 " + projAcme, "09:45-11:00 " + projInt}},
	}
	for _, tc := range cases {
		c := h.conflictOf(tue, model.ConflictOverlap)
		body := split
		if tc.to != "" {
			body = giveTo(tc.to)
		}
		r := h.resolve(tue, c.ID, body)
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
	r := h.resolve(tue, c.ID, giveTo(inner.ID))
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
	r = h.resolve(tue, c.ID, giveTo(outer.ID))
	if !slices.Equal(r.DeletedEntryIDs, []string{inner.ID}) {
		t.Fatalf("deleted: %v", r.DeletedEntryIDs)
	}
	h.wantSpans(tue, "09:00-12:00 "+projAcme)
	h.undo(r.CorrelationID)
	h.wantSpans(tue, before...)

	// Split evenly: the earlier entry keeps 10:00-10:30, the inner one 10:30-11:00.
	c = h.conflictOf(tue, model.ConflictOverlap)
	r = h.resolve(tue, c.ID, split)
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

	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"resolution": "give"}) // no entry_id
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, map[string]any{"resolution": "toss"})
	// An entry that is not a party of the conflict: 409 with reason party_gone.
	pp := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, path, giveTo("not-a-party")))
	if len(pp.Errors) == 0 || pp.Errors[0].Location != "reason" || pp.Errors[0].Value != string(daycmd.ConflictPartyGone) {
		t.Fatalf("party gone: %+v", pp)
	}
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
	lp := decodeProblem(t, h.call(http.StatusLocked, http.MethodPost, path, split))
	if !lp.has("date") {
		t.Fatalf("423 body: %+v", lp)
	}
	if after, _ := h.store.MaxSeq(ctx); after != before {
		t.Fatalf("a refused resolution appended %d events", after-before)
	}
}

func TestStaleIgnoreAfterResolution(t *testing.T) {
	h := newMultitaskingHarness(t)
	const date = "2026-11-02"
	c := h.conflictOf(date, model.ConflictMultitasking)
	for _, body := range []map[string]any{giveCand(c.Candidates[0]), splitCandidates(c)} {
		resolved := h.resolve(date, c.ID, body)
		p := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/days/"+date+"/conflicts/"+c.ID+"/ignore"))
		if len(p.Errors) == 0 || p.Errors[0].Value != string(daycmd.ConflictGone) {
			t.Fatalf("stale ignore: %+v", p)
		}
		h.undo(resolved.CorrelationID)
		if h.conflictOf(date, model.ConflictMultitasking).ID != c.ID {
			t.Fatal("undo should restore the visible conflict")
		}
	}
}

// Under claude_over_meeting the meeting-overlap scenario has a multitasking
// conflict (prompting Claude in acme-api during the team standup,
// 09:30–10:00 CST on 2026-11-02) with two candidates, and an unmapped meeting
// with none.
func TestResolveCandidatesWithUndo(t *testing.T) {
	h := newMultitaskingHarness(t)
	const date = "2026-11-02"
	c := h.conflictOf(date, model.ConflictMultitasking)
	if len(c.Candidates) != 2 {
		t.Fatalf("candidates: %+v", c.Candidates)
	}
	before := h.spans(date)
	at930, at10 := c.Start.In(chicago).Format("15:04"), c.End.In(chicago).Format("15:04")

	for i, cand := range c.Candidates {
		r := h.resolve(date, c.ID, giveCand(cand))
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

	// Both legacy and guarded splits book 15 minutes each in one undo step.
	mid := c.Start.Add(c.End.Sub(c.Start) / 2).In(chicago).Format("15:04")
	want := append(slices.Clone(before),
		at930+"-"+mid+" "+c.Candidates[0].Key.ProjectID, mid+"-"+at10+" "+c.Candidates[1].Key.ProjectID)
	slices.Sort(want)
	for _, body := range []map[string]any{split, splitCandidates(c)} {
		r := h.resolve(date, c.ID, body)
		h.wantSpans(date, want...)
		h.undo(r.CorrelationID)
		h.wantSpans(date, before...)
	}

	// A key that is not one of the candidates: 409 party_gone, nothing appended.
	gone := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/days/"+date+"/conflicts/"+c.ID+"/resolve",
		map[string]any{"resolution": "give", "key": model.ProjectKey{ProjectID: "prj-nope"}}))
	if gone.Errors[0].Value != string(daycmd.ConflictPartyGone) {
		t.Fatalf("party gone: %+v", gone)
	}
	// Resolving the same conflict twice: the second is 409 conflict_gone.
	r := h.resolve(date, c.ID, giveCand(c.Candidates[1]))
	again := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, "/api/days/"+date+"/conflicts/"+c.ID+"/resolve", giveCand(c.Candidates[1])))
	if again.Errors[0].Value != string(daycmd.ConflictGone) {
		t.Fatalf("twice: %+v", again)
	}
	h.undo(r.CorrelationID)

	// The unmapped meeting has no candidates: 422.
	u := h.conflictOf(date, model.ConflictMeetingUnmapped)
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/days/"+date+"/conflicts/"+u.ID+"/resolve", giveCand(c.Candidates[0]))
}

func TestResolveMergedCheckoutAfterFileAndDirectoryChanges(t *testing.T) {
	h := newMultitaskingHarness(t)
	const date = "2026-11-02"
	const root = "/Users/me/src/acme-api"
	seen := h.conflictOf(date, model.ConflictMultitasking)
	chosen := seen.Candidates[1]
	ev := events.ClaudeHookV1{HookEvent: "PostToolUse", SessionID: seen.SessionIDs[0], PromptID: "3fa41206-b3aa-4227-9b96-b06dcbaed239",
		Cwd: root, RepoRoot: root, RepoID: model.RepoIDForRoot(root), Branch: "feature/ABC-123", FilePaths: []string{root + "/new.go"}}
	appendClaudeHook(h, ev, at(date, 9, 40))
	current := h.conflictOf(date, model.ConflictMultitasking)
	if current.ID != seen.ID || len(current.Candidates) != len(seen.Candidates) ||
		current.Candidates[1].CandidateID != chosen.CandidateID {
		t.Fatalf("a new file changed the claim: %+v / %+v", seen, current)
	}
	// A second turn in a subdirectory contributes to the same checkout claim.
	ev.HookEvent = "UserPromptSubmit"
	ev.PromptID = "another-prompt"
	ev.Cwd = root + "/src"
	ev.FilePaths = nil
	appendClaudeHook(h, ev, at(date, 9, 55))
	ev.HookEvent = "Stop"
	appendClaudeHook(h, ev, at(date, 9, 56))
	current = h.conflictOf(date, model.ConflictMultitasking)
	if current.ID != seen.ID || len(current.Candidates) != 2 || len(current.Candidates[1].Refs) != 2 {
		t.Fatalf("expected one claim for both turns in the checkout: %+v", current)
	}
	if current.Candidates[1].CandidateID != chosen.CandidateID || current.Candidates[1].Seconds != 21*60 {
		t.Fatalf("expected the original candidate to gain coverage: %+v", current.Candidates[1])
	}
	halves := h.resolve(date, seen.ID, splitCandidates(seen))
	if len(halves.Entries) != 2 {
		t.Fatalf("want a meeting share and one coding share: %+v", halves.Entries)
	}
	for i, e := range halves.Entries {
		if e.End.Sub(e.Start) != 15*time.Minute || e.ProjectID != seen.Candidates[i].Key.ProjectID {
			t.Fatalf("unexpected split share: %+v", e)
		}
	}
	h.undo(halves.CorrelationID)
	result := h.resolve(date, seen.ID, map[string]any{"resolution": "give", "candidate_id": chosen.CandidateID})
	if len(result.Entries) != 1 || result.Entries[0].ProjectID != chosen.Key.ProjectID {
		t.Fatalf("give with the original candidate ID: %+v", result.Entries)
	}
}

func TestResolveSplitRejectsChangedCandidateSet(t *testing.T) {
	h := newMultitaskingHarness(t)
	const date = "2026-11-02"
	const root = "/Users/me/src/acme-api"
	seen := h.conflictOf(date, model.ConflictMultitasking)
	// A new branch in the same session adds a claim with the same project and rule.
	ev := events.ClaudeHookV1{HookEvent: "UserPromptSubmit", SessionID: seen.SessionIDs[0], PromptID: "other-prompt",
		Cwd: root, RepoRoot: root, RepoID: model.RepoIDForRoot(root), Branch: "other"}
	appendClaudeHook(h, ev, at(date, 9, 55))
	ev.HookEvent = "Stop"
	appendClaudeHook(h, ev, at(date, 9, 56))
	current := h.conflictOf(date, model.ConflictMultitasking)
	if current.ID != seen.ID || len(seen.Candidates) != 2 || len(current.Candidates) != 3 ||
		current.Candidates[1].Key != current.Candidates[2].Key {
		t.Fatalf("expected an added candidate for the same key and conflict: %+v / %+v", seen, current)
	}
	before := h.spans(date)
	path := "/api/days/" + date + "/conflicts/" + seen.ID + "/resolve"
	// A same-length list containing a duplicate also fails the set check.
	duplicate := []string{current.Candidates[0].CandidateID, current.Candidates[1].CandidateID, current.Candidates[1].CandidateID}
	for _, body := range []map[string]any{splitCandidates(seen),
		{"resolution": "split_even", "candidate_ids": duplicate},
		{"resolution": "split_even", "candidate_ids": []string{}},
	} {
		stale := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, path, body))
		if len(stale.Errors) == 0 || stale.Errors[0].Value != string(daycmd.ConflictPartyGone) {
			t.Fatalf("changed parties: %+v", stale)
		}
	}
	h.wantSpans(date, before...)

	// The set is what matters, regardless of the order in which it was shown.
	slices.Reverse(current.Candidates)
	result := h.resolve(date, current.ID, splitCandidates(current))
	if len(result.Entries) != 3 {
		t.Fatalf("split after refetch: %+v", result.Entries)
	}
}

func splitCandidates(c model.Conflict) map[string]any {
	ids := make([]string, 0, len(c.Candidates))
	for _, candidate := range c.Candidates {
		ids = append(ids, candidate.CandidateID)
	}
	return map[string]any{"resolution": "split_even", "candidate_ids": ids}
}

func appendClaudeHook(h *harness, ev events.ClaudeHookV1, stamp time.Time) {
	h.t.Helper()
	d, err := events.NewDraft(events.SessionStream(ev.SessionID), ev, events.Meta{Source: events.SourceHook, OccurredAt: stamp})
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.store.Append(context.Background(), []events.Draft{d}); err != nil {
		h.t.Fatal(err)
	}
}

func TestResolveGivesEitherSameKeyCandidateAfterReorder(t *testing.T) {
	h := newMultitaskingHarness(t)
	const date = "2026-11-02"
	const root = "/Users/me/src/acme-api"
	ctx := context.Background()
	// A second branch maps through the same repo rule. Its late prompt
	// gives it a smaller share than the activity already in the fixture.
	for _, hook := range []struct {
		name string
		min  int
	}{{"UserPromptSubmit", 55}, {"Stop", 56}} {
		ev := events.ClaudeHookV1{HookEvent: hook.name, SessionID: "second-session", PromptID: "second-prompt",
			Cwd: root, RepoRoot: root, RepoID: model.RepoIDForRoot(root), Branch: "other"}
		d, err := events.NewDraft(events.SessionStream(ev.SessionID), ev, events.Meta{Source: events.SourceHook, OccurredAt: at(date, 9, hook.min)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.Append(ctx, []events.Draft{d}); err != nil {
			t.Fatal(err)
		}
	}
	seen := h.conflictOf(date, model.ConflictMultitasking)
	if len(seen.Candidates) != 3 {
		t.Fatalf("want two activity candidates: %+v", seen.Candidates)
	}
	a, b := seen.Candidates[1], seen.Candidates[2]
	if a.Key != b.Key || a.RuleID != b.RuleID || a.Label == b.Label || a.CandidateID == "" || b.CandidateID == "" || a.CandidateID == b.CandidateID {
		t.Fatalf("want distinct claims for the same key and rule: %+v / %+v", a, b)
	}

	// Blocking part of the longer claim reverses their order while both
	// claims and the conflict remain current.
	h.cmd(http.MethodPost, "/api/gaps", map[string]any{"date": date, "start": at(date, 9, 35), "end": at(date, 9, 52), "kind": "personal"})
	current := h.conflictOf(date, model.ConflictMultitasking)
	if current.ID != seen.ID || len(current.Candidates) != 3 || current.Candidates[1].CandidateID != b.CandidateID || current.Candidates[2].CandidateID != a.CandidateID {
		t.Fatalf("want reordered candidates with the same identities: %+v / %+v", seen, current)
	}

	path := "/api/days/" + date + "/conflicts/" + seen.ID + "/resolve"
	before := h.spans(date)
	h.call(http.StatusUnprocessableEntity, http.MethodPost, path, giveCand(a))
	stale := giveCand(seen.Candidates[0]) // valid legacy selector must not override a stale ID
	stale["candidate_id"] = "cc-obsolete"
	pp := decodeProblem(t, h.call(http.StatusConflict, http.MethodPost, path, stale))
	if len(pp.Errors) == 0 || pp.Errors[0].Value != string(daycmd.ConflictPartyGone) {
		t.Fatalf("stale candidate: %+v", pp)
	}
	h.wantSpans(date, before...)

	for _, want := range []model.ConflictCandidate{a, b} {
		r := h.resolve(date, seen.ID, map[string]any{"resolution": "give", "candidate_id": want.CandidateID})
		if len(r.Entries) != 2 {
			t.Fatalf("want an entry on either side of the gap: %+v", r.Entries)
		}
		for _, e := range r.Entries {
			if e.ProjectID != want.Key.ProjectID || e.TaskID != want.Key.TaskID || e.Billable != want.Key.Billable || e.Description != want.Label {
				t.Fatalf("booked %+v, wanted %+v", e, want)
			}
		}
		h.undo(r.CorrelationID)
		h.wantSpans(date, before...)
	}
}

// Three chained entries make two overlaps; each resolves (and undoes) on
// its own, in either order.
func TestResolveThreeEntryChain(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"project_id": projAcme})
	b := h.create(at(tue, 9, 30), at(tue, 11, 0), map[string]any{"project_id": projInt})
	h.create(at(tue, 10, 30), at(tue, 12, 0), nil)
	before := h.spans(tue)
	var overlaps []model.Conflict
	for _, c := range h.day(tue).Conflicts {
		if c.Kind == model.ConflictOverlap {
			overlaps = append(overlaps, c)
		}
	}
	if len(overlaps) != 2 {
		t.Fatalf("overlaps: %+v", overlaps)
	}
	ab, bc := overlaps[0], overlaps[1] // sorted by start
	r1 := h.resolve(tue, ab.ID, giveTo(a.ID))
	h.wantSpans(tue, "09:00-10:00 "+projAcme, "10:00-11:00 "+projInt, "10:30-12:00 ")
	// B–C's range and entries did not change, so its id is the same.
	r2 := h.resolve(tue, bc.ID, giveTo(b.ID))
	h.wantSpans(tue, "09:00-10:00 "+projAcme, "10:00-11:00 "+projInt, "11:00-12:00 ")
	if n := len(h.day(tue).Conflicts); n != 0 {
		t.Fatalf("conflicts left: %d", n)
	}
	h.undo(r2.CorrelationID)
	h.undo(r1.CorrelationID)
	h.wantSpans(tue, before...)
}

// Entries off the minute grid: the cut rounds to the nearest whole minute.
func TestResolveOddSecondOverlap(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0).Add(30*time.Second), at(tue, 10, 0).Add(10*time.Second), nil)
	b := h.create(at(tue, 9, 30).Add(20*time.Second), at(tue, 11, 0), nil)
	c := h.conflictOf(tue, model.ConflictOverlap)
	h.resolve(tue, c.ID, split) // overlap 09:30:20–10:00:10, midpoint 09:45:15
	es := h.entriesOf(tue)
	cut := at(tue, 9, 45)
	if !es[a.ID].End.Equal(cut) || !es[b.ID].Start.Equal(cut) {
		t.Fatalf("cut: a ends %s, b starts %s, want %s", es[a.ID].End, es[b.ID].Start, cut)
	}
	if !es[a.ID].Start.Equal(a.Start) || !es[b.ID].End.Equal(b.End) {
		t.Fatalf("outer edges moved: %+v %+v", es[a.ID], es[b.ID])
	}
}

// fragmented-cell has three keys competing in one cell: split evenly gives
// each a third, in candidate order, as one undo step.
func TestResolveSplitAmongThreeCandidates(t *testing.T) {
	h := newScenarioHarness(t, "fragmented-cell")
	const date = "2026-11-03"
	c := h.conflictOf(date, model.ConflictFragmented)
	if len(c.Candidates) != 3 {
		t.Fatalf("candidates: %+v", c.Candidates)
	}
	r := h.resolve(date, c.ID, splitCandidates(c))
	if len(r.Entries) != 3 {
		t.Fatalf("entries: %+v", r.Entries)
	}
	third := c.End.Sub(c.Start) / 3
	for i, e := range r.Entries {
		want := c.Candidates[i].Key
		if !e.Start.Equal(c.Start.Add(time.Duration(i)*third)) || !e.End.Equal(c.Start.Add(time.Duration(i+1)*third)) ||
			e.ProjectID != want.ProjectID || e.TaskID != want.TaskID {
			t.Fatalf("share %d: %+v, want key %+v", i, e, want)
		}
	}
	h.undo(r.CorrelationID)
	if n := len(h.day(date).Entries); n != 0 {
		t.Fatalf("undo left %d entries", n)
	}
}

// newScenarioHarness is a harness over a database built from a C5 scenario
// the way the daemon builds it: its non-hook inputs as events, then its
// spool records through the real ingester.
func newScenarioHarness(t *testing.T, name string) *harness {
	t.Helper()
	return newScenarioHarnessWith(t, name, nil)
}

// newMultitaskingHarness serves meeting-overlap under claude_over_meeting:
// the default meeting_over_claude raises no card for the standup prompt.
func newMultitaskingHarness(t *testing.T) *harness {
	t.Helper()
	return newScenarioHarnessWith(t, "meeting-overlap", func(s *model.Settings) { s.MeetingPrecedence = model.ClaudeOverMeeting })
}

func newScenarioHarnessWith(t *testing.T, name string, edit func(*model.Settings)) *harness {
	t.Helper()
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&sc.Settings)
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
		GitInfo: func(context.Context, string) claude.GitInfo { return claude.GitInfo{} }})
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

// Every result carries each changed day's fresh entries_hash next to its
// inputs_hash, so an approve right after the user's own edit is not stale.
func TestResultCarriesFreshEntriesHash(t *testing.T) {
	h := newHarness(t)
	e := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	r := h.cmd(http.MethodPatch, "/api/entries/"+e.ID, map[string]any{"expected_version": 1, "description": "edited"})
	if len(r.Days) != 1 || r.Days[0].EntriesHash == "" || r.Days[0].EntriesHash != h.day(tue).EntriesHash {
		t.Fatalf("days %+v, day entries_hash %s", r.Days, h.day(tue).EntriesHash)
	}
}

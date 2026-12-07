package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	apicatalog "github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// The meeting-overlap day (America/Chicago, UTC−6 on 2026-11-02) in local
// time: work hours 08:00–18:00; a user entry 13:00–14:00 (ACME-API DEV); a
// break mark 12:00–12:45; suggestions 09:00–09:30 ACME-API, 09:30–10:00
// INT-MTG STANDUP (the meeting wins without a card), 10:15–11:00 and
// 14:00–14:30 ACME-API, 15:00–15:30 needing a project (a meeting_unmapped
// conflict); gaps 08:00–09:00, 10:00–10:15, 11:00–12:00, 12:45–13:00,
// 14:30–15:00 and 15:30–18:00.
const day = "2026-11-02"

// dayFixture serves meeting-overlap and connects an MCP session to it.
func dayFixture(t *testing.T) (fixture, *mcp.ClientSession, *Server) {
	t.Helper()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server(composetest.Version)
	return f, session(t, s), s
}

// multitaskingFixture serves meeting-overlap under claude_over_meeting, where
// the standup prompt raises a multitasking card with the meeting and
// ACME-API as candidates (meeting_over_claude raises none).
func multitaskingFixture(t *testing.T) (fixture, *mcp.ClientSession) {
	t.Helper()
	sc := loadScenario(t, "meeting-overlap")
	sc.Settings.MeetingPrecedence = model.ClaudeOverMeeting
	f := serveScenario(t, sc, nil)
	return f, session(t, f.server(composetest.Version))
}

// wrote calls a write tool that must succeed and checks that it appended
// user events, every one with actor mcp (docs/MCP-PLAN.md §12.3).
func wrote[T any](t *testing.T, f fixture, cs *mcp.ClientSession, tool string, args any) T {
	t.Helper()
	before := f.lastSeq(t)
	out := ok[T](t, cs, tool, args)
	var n int
	for _, e := range f.eventsSince(t, before) {
		if e.Source != events.SourceUser {
			continue
		}
		n++
		if e.Actor != events.ActorMCP {
			t.Errorf("%s appended %s with actor %q, want mcp", tool, e.Type, e.Actor)
		}
	}
	if n == 0 {
		t.Errorf("%s appended no user events", tool)
	}
	return out
}

// dayOf reads the day through get_day.
func dayOf(t *testing.T, cs *mcp.ClientSession) dayOut {
	t.Helper()
	return ok[dayOut](t, cs, "get_day", map[string]any{"date": day})
}

func entryIDs(es []entryOut) []string {
	ids := make([]string, len(es))
	for i, e := range es {
		ids[i] = e.ID
	}
	return ids
}

func hasEntry(d dayOut, id string) bool {
	return slices.ContainsFunc(d.Entries, func(e entryOut) bool { return e.ID == id })
}

// suggestionStarting finds the suggestion starting at local HH:MM.
func suggestionStarting(t *testing.T, d dayOut, hhmm string) suggestionOut {
	t.Helper()
	for _, s := range d.Suggestions {
		if strings.Contains(s.Start, "T"+hhmm+":00") {
			return s
		}
	}
	t.Fatalf("no suggestion at %s: %+v", hhmm, d.Suggestions)
	return suggestionOut{}
}

func conflictOfKind(t *testing.T, d dayOut, kind string) conflictOut {
	t.Helper()
	for _, c := range d.Conflicts {
		if c.Kind == kind {
			return c
		}
	}
	t.Fatalf("no %s conflict: %+v", kind, d.Conflicts)
	return conflictOut{}
}

// checkWrite checks the parts every write result has.
func checkWrite(t *testing.T, w writeOut) {
	t.Helper()
	if w.CorrelationID == "" || w.Entries == nil || w.DeletedEntryIDs == nil || len(w.Days) == 0 {
		t.Fatalf("write result %+v", w)
	}
	for _, d := range w.Days {
		if d.Date == "" || d.Status == "" || d.Unresolved == nil {
			t.Fatalf("write result day %+v", d)
		}
	}
	for _, e := range w.Entries {
		if !strings.HasSuffix(e.Start, "-06:00") || e.Version == 0 {
			t.Fatalf("write result entry %+v", e)
		}
	}
}

// TestDayTools drives tools 8–19 against the meeting-overlap day: happy
// paths, the refusals the API words (409 version, 422, 404, 423 with the
// reopen hint), undo of create, merge and fill_gap, and actor mcp on every
// write.
func TestDayTools(t *testing.T) {
	t.Parallel()
	f, cs, _ := dayFixture(t)
	ctx := context.Background()

	t.Run("create, update, split, merge, delete, undo", func(t *testing.T) {
		w := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": day, "start": "08:00", "end": "08:30",
			"project": "acme-api", "task": "dev", "description": "Spec review"})
		checkWrite(t, w)
		e := w.Entries[0]
		if len(w.Entries) != 1 || e.Start != "2026-11-02T08:00:00-06:00" || e.End != "2026-11-02T08:30:00-06:00" || e.Minutes != 30 ||
			e.Project == nil || e.Project.Code != "ACME-API" || e.Task == nil || e.Task.Code != "DEV" || !e.Billable ||
			e.Description != "Spec review" || e.Origin != "user" {
			t.Fatalf("created %+v", w.Entries)
		}
		if w.Days[0].Date != day || w.Days[0].Status != "open" {
			t.Fatalf("days %+v", w.Days)
		}

		// update: reassign the project (the old task is cleared and the new
		// project's billable default applies), then the description.
		u := wrote[writeOut](t, f, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "project": "INT-MTG"})
		checkWrite(t, u)
		if ue := u.Entries[0]; ue.ID != e.ID || ue.Version != e.Version+1 || ue.Project.Code != "INT-MTG" || ue.Task != nil || ue.Billable {
			t.Fatalf("assigned %+v", ue)
		}
		u = wrote[writeOut](t, f, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "expected_version": e.Version + 1,
			"description": "Spec review (internal)", "task": "standup", "end": "08:45"})
		if ue := u.Entries[0]; ue.Description != "Spec review (internal)" || ue.Task == nil || ue.Task.Code != "STANDUP" || ue.Minutes != 45 {
			t.Fatalf("updated %+v", ue)
		}
		v := u.Entries[0].Version

		// 409: a stale expected_version, worded by the API, plus the hint.
		msg := fails(t, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "expected_version": e.Version, "description": "x"})
		if !contains(msg, "version", strconv.FormatInt(v, 10), hintRefetch) {
			t.Fatalf("stale version: %s", msg)
		}
		// Clearing the project and task with "".
		u = wrote[writeOut](t, f, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "project": ""})
		if ue := u.Entries[0]; ue.Project != nil || ue.Task != nil {
			t.Fatalf("cleared %+v", ue)
		}
		u = wrote[writeOut](t, f, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "project": "ACME-API", "task": "DEV"})
		// Nothing to change; a task without a project; an unknown project.
		if msg := fails(t, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID}); !contains(msg, "nothing to change") {
			t.Fatal(msg)
		}
		if msg := fails(t, cs, "update_entry", map[string]any{"date": day, "entry_id": e.ID, "project": "nope"}); !contains(msg, "no active project", "ACME-WEB") {
			t.Fatal(msg)
		}
		if msg := fails(t, cs, "update_entry", map[string]any{"date": day, "entry_id": "01NOPE", "description": "x"}); !contains(msg, "no entry 01NOPE on 2026-11-02") {
			t.Fatal(msg)
		}

		// split at 08:15, then merge the halves back.
		sp := wrote[writeOut](t, f, cs, "split_entry", map[string]any{"date": day, "entry_id": e.ID, "at": "08:15"})
		checkWrite(t, sp)
		if len(sp.Entries) != 2 || sp.Entries[0].Minutes+sp.Entries[1].Minutes != 45 {
			t.Fatalf("split %+v", sp.Entries)
		}
		// 422: a cut outside the entry, worded by the API.
		if msg := fails(t, cs, "split_entry", map[string]any{"date": day, "entry_id": e.ID, "at": "11:00"}); msg != "the split point must be strictly inside the entry" {
			t.Fatalf("split outside: %s", msg)
		}
		// 409: a stale expected_version on split (the entry is at v+1 now).
		if msg := fails(t, cs, "split_entry", map[string]any{"date": day, "entry_id": e.ID, "at": "08:10", "expected_version": v}); !contains(msg, "changed since", "version", hintRefetch) {
			t.Fatalf("split stale: %s", msg)
		}
		halves := entryIDs(sp.Entries)
		m := wrote[writeOut](t, f, cs, "merge_entries", map[string]any{"date": day, "entry_ids": halves})
		checkWrite(t, m)
		if len(m.Entries) != 1 || m.Entries[0].Minutes != 45 || len(m.DeletedEntryIDs) != 1 {
			t.Fatalf("merged %+v", m)
		}
		if msg := fails(t, cs, "merge_entries", map[string]any{"date": day, "entry_ids": []string{m.Entries[0].ID}}); !contains(msg, "at least 2") {
			t.Fatal(msg)
		}
		// undo the merge: both halves are back.
		un := wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": m.CorrelationID})
		checkWrite(t, un)
		d := dayOf(t, cs)
		if !hasEntry(d, halves[0]) || !hasEntry(d, halves[1]) {
			t.Fatalf("undo merge: entries %+v", d.Entries)
		}
		// Undoing twice is the API's 409, passed through without the refetch hint.
		if msg := fails(t, cs, "undo", map[string]any{"correlation_id": m.CorrelationID}); strings.Contains(msg, hintRefetch) || !strings.Contains(strings.ToLower(msg), "undone") {
			t.Fatalf("undo twice: %s", msg)
		}
		// redo merges again; delete the survivor; undo the delete.
		re := wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": m.CorrelationID, "redo": true})
		if len(re.DeletedEntryIDs) != 1 {
			t.Fatalf("redo %+v", re)
		}
		del := wrote[writeOut](t, f, cs, "delete_entries", map[string]any{"date": day, "entry_ids": []string{halves[0]}})
		checkWrite(t, del)
		if !slices.Equal(del.DeletedEntryIDs, []string{halves[0]}) || len(del.Entries) != 0 {
			t.Fatalf("deleted %+v", del)
		}
		if hasEntry(dayOf(t, cs), halves[0]) {
			t.Fatal("deleted entry still on the day")
		}
		if msg := fails(t, cs, "delete_entries", map[string]any{"date": day, "entry_ids": []string{halves[0]}}); !contains(msg, "no entry") {
			t.Fatal(msg)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": del.CorrelationID})
		if !hasEntry(dayOf(t, cs), halves[0]) {
			t.Fatal("undo delete")
		}
		// undo the create: the entry is gone.
		c := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": day, "start": "16:00", "end": "16:30"})
		if c.Entries[0].Project != nil {
			t.Fatalf("no-project entry %+v", c.Entries[0])
		}
		un = wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": c.CorrelationID})
		if !slices.Equal(un.DeletedEntryIDs, []string{c.Entries[0].ID}) || hasEntry(dayOf(t, cs), c.Entries[0].ID) {
			t.Fatalf("undo create: %+v", un)
		}
	})

	t.Run("create refusals and midnight", func(t *testing.T) {
		// 422 from the API: an empty range.
		msg := fails(t, cs, "create_entry", map[string]any{"date": day, "start": "17:00", "end": "16:00"})
		if msg != "start must be before end" {
			t.Fatalf("empty range: %s", msg)
		}
		if msg := fails(t, cs, "create_entry", map[string]any{"date": day, "start": "16:00", "end": "16:30", "task": "DEV"}); !contains(msg, "task needs a project") {
			t.Fatal(msg)
		}
		if msg := fails(t, cs, "create_entry", map[string]any{"date": day, "start": "9am", "end": "16:30"}); !contains(msg, `start "9am" is not a time`) {
			t.Fatal(msg)
		}
		// An entry crossing midnight comes back as two.
		w := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": day, "start": "23:30", "end": "2026-11-03T00:30:00-06:00", "project": "ACME-WEB"})
		if len(w.Entries) != 2 || len(w.Days) != 2 || w.Days[1].Date != "2026-11-03" {
			t.Fatalf("midnight %+v", w)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
	})

	t.Run("fill_gap and unmark_gap", func(t *testing.T) {
		w := wrote[writeOut](t, f, cs, "fill_gap", map[string]any{"date": day, "start": "11:00", "end": "11:30", "as": "break"})
		checkWrite(t, w)
		if len(w.GapMarks) != 1 || w.GapMarks[0].Kind != "break" || w.GapMarks[0].GapID == "" || w.GapMarks[0].Start != "2026-11-02T11:00:00-06:00" {
			t.Fatalf("marked %+v", w)
		}
		gid := w.GapMarks[0].GapID
		un := wrote[writeOut](t, f, cs, "unmark_gap", map[string]any{"gap_id": gid})
		checkWrite(t, un)
		if slices.ContainsFunc(dayOf(t, cs).GapMarks, func(g gapMarkOut) bool { return g.GapID == gid }) {
			t.Fatal("unmarked gap still marked")
		}
		if msg := fails(t, cs, "unmark_gap", map[string]any{"gap_id": gid}); !contains(msg, "does not exist") {
			t.Fatalf("unmark twice: %s", msg)
		}
		// unknown → unknown_ack; undo of fill_gap removes the mark.
		w = wrote[writeOut](t, f, cs, "fill_gap", map[string]any{"date": day, "start": "11:30", "end": "12:00", "as": "unknown"})
		if w.GapMarks[0].Kind != "unknown_ack" {
			t.Fatalf("unknown %+v", w.GapMarks)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
		if slices.ContainsFunc(dayOf(t, cs).GapMarks, func(g gapMarkOut) bool { return g.GapID == w.GapMarks[0].GapID }) {
			t.Fatal("undo fill_gap (mark)")
		}
		// as project books an entry; undo removes it.
		w = wrote[writeOut](t, f, cs, "fill_gap", map[string]any{"date": day, "start": "08:00", "end": "09:00", "as": "project",
			"project": "INT-MTG", "description": "Planning"})
		if len(w.Entries) != 1 || w.Entries[0].Project.Code != "INT-MTG" || w.Entries[0].Description != "Planning" || len(w.GapMarks) != 0 {
			t.Fatalf("fill as project %+v", w)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
		if hasEntry(dayOf(t, cs), w.Entries[0].ID) {
			t.Fatal("undo fill_gap (project)")
		}
		for want, args := range map[string]map[string]any{
			"is not project, break":    {"date": day, "start": "11:00", "end": "11:30", "as": "lunch"},
			"apply only to as project": {"date": day, "start": "11:00", "end": "11:30", "as": "break", "project": "INT-MTG"},
			"as project needs project": {"date": day, "start": "11:00", "end": "11:30", "as": "project"},
		} {
			if msg := fails(t, cs, "fill_gap", args); !strings.Contains(msg, want) {
				t.Fatalf("%v: %s", args, msg)
			}
		}
	})

	t.Run("suggestions", func(t *testing.T) {
		d := dayOf(t, cs)
		p := suggestionStarting(t, d, "09:00")
		w := wrote[writeOut](t, f, cs, "accept_suggestions", map[string]any{"date": day, "suggestion_ids": []string{p.ID}})
		checkWrite(t, w)
		if len(w.Entries) != 1 || w.Entries[0].Origin != "proposal" || w.Entries[0].Start != p.Start || w.Note != "" {
			t.Fatalf("accepted %+v", w)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
		// An id that is not a current suggestion lists the current ones.
		msg := fails(t, cs, "accept_suggestions", map[string]any{"date": day, "suggestion_ids": []string{"p-nope"}})
		if !contains(msg, "p-nope", "nothing was accepted", p.ID, "project ACME-API, task DEV", hintRefetch) {
			t.Fatal(msg)
		}
		if msg := fails(t, cs, "accept_suggestions", map[string]any{"date": day}); !contains(msg, "suggestion_ids") {
			t.Fatal(msg)
		}
		// all accepts every current suggestion.
		w = wrote[writeOut](t, f, cs, "accept_suggestions", map[string]any{"date": day, "all": true})
		if len(w.Entries) != len(d.Suggestions) {
			t.Fatalf("accept all: %d entries, %d suggestions", len(w.Entries), len(d.Suggestions))
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})

		// dismiss and restore.
		q := suggestionStarting(t, d, "10:15")
		wrote[writeOut](t, f, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}})
		checkWrite(t, w)
		d2 := dayOf(t, cs)
		if !slices.Contains(d2.DismissedSuggestionIDs, q.ID) || slices.ContainsFunc(d2.Suggestions, func(s suggestionOut) bool { return s.ID == q.ID }) {
			t.Fatalf("dismissed: %v", d2.DismissedSuggestionIDs)
		}
		wrote[writeOut](t, f, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}, "restore": true})
		if d3 := dayOf(t, cs); slices.Contains(d3.DismissedSuggestionIDs, q.ID) || len(d3.Suggestions) != len(d.Suggestions) {
			t.Fatalf("restored: %v", d3.DismissedSuggestionIDs)
		}

		// The API records any id, so the tool checks them against the day:
		// ids of another day, made-up ids and restoring an id that is
		// neither dismissed nor current are refused, and nothing is appended.
		before := f.lastSeq(t)
		for want, args := range map[string]map[string]any{
			"not current suggestions of 2026-11-03": {"date": "2026-11-03", "suggestion_ids": []string{q.ID}},
			"suggestions p-bogus are not current":   {"date": day, "suggestion_ids": []string{q.ID, "p-bogus"}},
			"are not dismissed on 2026-11-02":       {"date": day, "suggestion_ids": []string{"p-bogus"}, "restore": true},
		} {
			msg := fails(t, cs, "dismiss_suggestions", args)
			if !contains(msg, want, hintRefetch) || !strings.Contains(msg, "nothing was") {
				t.Errorf("%v: %s", args, msg)
			}
		}
		// A refused dismiss lists the current suggestions and says to
		// dismiss (not accept) by their ids.
		msg = fails(t, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{"p-bogus"}})
		if !contains(msg, "nothing was dismissed", q.ID) || !strings.HasSuffix(msg, "\n"+hintRefetch+" and dismiss by the current ids") {
			t.Errorf("bogus dismiss: %s", msg)
		}
		if n := len(f.eventsSince(t, before)); n != 0 {
			t.Fatalf("refused dismissals appended %d events", n)
		}

		// Idempotent: dismissing an id twice, or restoring one that is
		// already shown, does nothing and is not an error.
		wrote[writeOut](t, f, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}})
		before = f.lastSeq(t)
		again := ok[writeOut](t, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}})
		if again.CorrelationID != "" || !contains(again.Note, q.ID, "already dismissed", "nothing to do") || len(again.Days) != 1 || again.Days[0].Status != "open" {
			t.Fatalf("dismiss twice %+v", again)
		}
		// Partly done: only the new id is written, and the note names the other.
		part := wrote[writeOut](t, f, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID, p.ID}})
		if part.CorrelationID == "" || !contains(part.Note, q.ID, "already dismissed") || strings.Contains(part.Note, p.ID) {
			t.Fatalf("dismiss partly done %+v", part)
		}
		if d4 := dayOf(t, cs); !slices.Contains(d4.DismissedSuggestionIDs, p.ID) || !slices.Contains(d4.DismissedSuggestionIDs, q.ID) {
			t.Fatalf("dismissed %v", d4.DismissedSuggestionIDs)
		}
		wrote[writeOut](t, f, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID, p.ID}, "restore": true})
		shown := ok[writeOut](t, cs, "dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}, "restore": true})
		if shown.CorrelationID != "" || !contains(shown.Note, q.ID, "already shown", "nothing to do") {
			t.Fatalf("restore twice %+v", shown)
		}
		if n := len(f.eventsSince(t, before)); n != 2 { // the partial dismiss and the restore; the no-ops wrote nothing
			t.Fatalf("idempotent calls appended %d events, want 2", n)
		}
	})

	t.Run("resolve_conflict", func(t *testing.T) {
		f, cs := multitaskingFixture(t)
		d := dayOf(t, cs)
		mt := conflictOfKind(t, d, "multitasking")
		// give to the meeting's candidate, named by project code only.
		w := wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "give",
			"candidate": map[string]any{"project_id": "int-mtg"}})
		checkWrite(t, w)
		if len(w.Entries) == 0 || w.Entries[0].Project.Code != "INT-MTG" {
			t.Fatalf("give %+v", w)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})

		// Pass the ID copied from get_day straight back to resolve_conflict.
		id := mt.Candidates[1].CandidateID
		if id == "" {
			t.Fatal("get_day omitted candidate_id")
		}
		w = wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "give", "candidate_id": id})
		if len(w.Entries) != 1 || w.Entries[0].Project.Code != mt.Candidates[1].Project.Code {
			t.Fatalf("give by candidate_id: %+v", w)
		}
		wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "give", "candidate_id": "cc-stale"}); !contains(msg, "cc-stale", hintRefetch) {
			t.Fatal(msg)
		}

		// A candidate that matches none lists the candidates.
		msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "give",
			"candidate": map[string]any{"project_id": "ACME-WEB"}})
		if !contains(msg, "matches none", "prj-internal", "prj-acme-api", "rule_id") {
			t.Fatal(msg)
		}
		// A stale reviewed set is refused, even though the conflict still exists.
		split := map[string]any{"date": day, "conflict_id": mt.ID, "action": "split_even",
			"candidate_ids": []string{mt.Candidates[0].CandidateID, "cc-stale"}}
		beforeSplit := f.lastSeq(t)
		if msg := fails(t, cs, "resolve_conflict", split); !contains(msg, "candidates changed", hintRefetch) {
			t.Fatal(msg)
		}
		if f.lastSeq(t) != beforeSplit {
			t.Fatal("stale split appended events")
		}
		split["candidate_ids"] = []string{mt.Candidates[1].CandidateID, mt.Candidates[0].CandidateID}
		for _, args := range []map[string]any{split, {"date": day, "conflict_id": mt.ID, "action": "split_even"}} {
			w = wrote[writeOut](t, f, cs, "resolve_conflict", args)
			if len(w.Entries) != 2 {
				t.Fatalf("split_even %+v", w)
			}
			wrote[writeOut](t, f, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
		}
		// ignore and unignore.
		mu := conflictOfKind(t, d, "meeting_unmapped")
		wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "ignore"})
		if !slices.Contains(dayOf(t, cs).IgnoredConflictIDs, mu.ID) {
			t.Fatal("ignore")
		}
		wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "unignore"})
		if slices.Contains(dayOf(t, cs).IgnoredConflictIDs, mu.ID) {
			t.Fatal("unignore")
		}
		// Made-up ids are refused; ignoring twice, or unignoring a conflict
		// that is shown, does nothing and is not an error. None of these
		// appends an event.
		before := f.lastSeq(t)
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": "c-bogus", "action": "ignore"}); !contains(msg, "c-bogus is not a current conflict", mu.ID, mt.ID, hintRefetch) {
			t.Errorf("ignore bogus: %s", msg)
		}
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": "c-bogus", "action": "unignore"}); !contains(msg, "is not ignored", "Ignored conflicts: none.") {
			t.Errorf("unignore bogus: %s", msg)
		}
		shown := ok[writeOut](t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "unignore"})
		if shown.CorrelationID != "" || !contains(shown.Note, mu.ID, "already shown", "nothing to do") {
			t.Errorf("unignore shown: %+v", shown)
		}
		if n := len(f.eventsSince(t, before)); n != 0 {
			t.Fatalf("refused and no-op ignores appended %d events", n)
		}
		wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "ignore"})
		before = f.lastSeq(t)
		twice := ok[writeOut](t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "ignore"})
		if twice.CorrelationID != "" || !contains(twice.Note, mu.ID, "already ignored", "nothing to do") || len(twice.Days) != 1 {
			t.Errorf("ignore twice: %+v", twice)
		}
		if n := len(f.eventsSince(t, before)); n != 0 {
			t.Fatalf("ignoring twice appended %d events", n)
		}
		wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "unignore"})
		// 422: a conflict with no parties cannot be split.
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mu.ID, "action": "split_even"}); msg != "a meeting_unmapped conflict has nothing to give its time to; ignore it or edit the blocks" {
			t.Fatalf("split meeting_unmapped: %s", msg)
		}
		// 409 conflict_gone, worded by the API, plus the hint.
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": "c-gone", "action": "split_even"}); !contains(msg, hintRefetch) {
			t.Fatalf("gone: %s", msg)
		}
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": "c-gone", "action": "give", "candidate": map[string]any{"project_id": "x"}}); !contains(msg, "not a current conflict", hintRefetch) {
			t.Fatalf("gone (give): %s", msg)
		}
		if msg := fails(t, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "ignore", "entry_id": "x"}); !contains(msg, "only to action give") {
			t.Fatal(msg)
		}
		// An overlap: give it to one of the two entries.
		a := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": day, "start": "16:00", "end": "17:00", "project": "ACME-API"})
		b := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": day, "start": "16:30", "end": "17:30", "project": "INT-MTG"})
		ov := conflictOfKind(t, dayOf(t, cs), "overlap")
		w = wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": ov.ID, "action": "give", "entry_id": a.Entries[0].ID})
		if len(w.Entries) != 1 || w.Entries[0].ID != b.Entries[0].ID || w.Entries[0].Start != "2026-11-02T17:00:00-06:00" {
			t.Fatalf("give overlap %+v", w)
		}
		wrote[writeOut](t, f, cs, "delete_entries", map[string]any{"date": day, "entry_ids": []string{a.Entries[0].ID, b.Entries[0].ID}})
	})

	// Approve the day (as the user would, in the UI), then: export, and
	// 423 with the reopen hint from every tool that changes the day.
	t.Run("approved: export and 423", func(t *testing.T) {
		d0 := dayOf(t, cs)
		if msg := fails(t, cs, "export", map[string]any{"from": day, "to": day, "format": "csv"}); !contains(msg, "no approved days") {
			t.Fatalf("export unapproved: %s", msg)
		}
		var dm model.DayModel
		if err := f.d.Client.Do(ctx, http.MethodGet, "/api/days/"+day, &dm); err != nil {
			t.Fatal(err)
		}
		if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/days/"+day+"/approve", map[string]string{"entries_hash": dm.EntriesHash}, nil); err != nil {
			t.Fatal(err)
		}
		x := wrote[exportOut](t, f, cs, "export", map[string]any{"from": "2026-11-01", "to": "2026-11-03", "format": "csv"})
		if !filepath.IsAbs(x.File) || !strings.HasPrefix(x.File, f.d.Paths.Exports) || !slices.Equal(x.Days, []string{day}) || x.Entries != len(d0.Entries) || x.Reused {
			t.Fatalf("export %+v", x)
		}
		if _, err := os.Stat(x.File); err != nil {
			t.Fatal(err)
		}
		again := ok[exportOut](t, cs, "export", map[string]any{"from": day, "to": day, "format": "CSV"})
		if !again.Reused || again.File != x.File || !slices.Equal(again.AlreadyExported, []string{day}) {
			t.Fatalf("export again %+v", again)
		}
		if msg := fails(t, cs, "export", map[string]any{"from": day, "to": day, "format": "xlsx"}); !contains(msg, "not csv or json") {
			t.Fatal(msg)
		}

		e := d0.Entries[0]
		p := d0.Suggestions[0]
		mark := d0.GapMarks[0]
		mt := conflictOfKind(t, d0, "meeting_unmapped")
		for tool, args := range map[string]map[string]any{
			"accept_suggestions":  {"date": day, "suggestion_ids": []string{p.ID}},
			"dismiss_suggestions": {"date": day, "suggestion_ids": []string{p.ID}},
			"create_entry":        {"date": day, "start": "16:00", "end": "16:30"},
			"update_entry":        {"date": day, "entry_id": e.ID, "description": "x"},
			"split_entry":         {"date": day, "entry_id": e.ID, "at": "13:30"},
			"merge_entries":       {"date": day, "entry_ids": []string{e.ID, d0.Entries[len(d0.Entries)-1].ID, e.ID}},
			"delete_entries":      {"date": day, "entry_ids": []string{e.ID}},
			"fill_gap":            {"date": day, "start": "11:00", "end": "11:30", "as": "personal"},
			"unmark_gap":          {"gap_id": mark.GapID},
			"resolve_conflict":    {"date": day, "conflict_id": mt.ID, "action": "split_even"},
		} {
			if tool == "merge_entries" && len(d0.Entries) < 2 {
				continue
			}
			msg := fails(t, cs, tool, args)
			if !contains(msg, "2026-11-02 is approved", hintLocked) {
				t.Errorf("%s on an approved day: %s", tool, msg)
			}
		}
		// Ignoring a conflict is allowed on an approved day (it changes no entry).
		wrote[writeOut](t, f, cs, "resolve_conflict", map[string]any{"date": day, "conflict_id": mt.ID, "action": "ignore"})
	})
}

// TestUndoAfterApprove: undo of a write on a day approved since is a 423.
func TestUndoAfterApprove(t *testing.T) {
	t.Parallel()
	f, cs, _ := dayFixture(t)
	ctx := context.Background()
	w := ok[writeOut](t, cs, "create_entry", map[string]any{"date": day, "start": "08:00", "end": "08:30", "project": "ACME-API"})
	var dm model.DayModel
	if err := f.d.Client.Do(ctx, http.MethodGet, "/api/days/"+day, &dm); err != nil {
		t.Fatal(err)
	}
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/days/"+day+"/approve", map[string]string{"entries_hash": dm.EntriesHash}, nil); err != nil {
		t.Fatal(err)
	}
	if msg := fails(t, cs, "undo", map[string]any{"correlation_id": w.CorrelationID}); !contains(msg, hintLocked) {
		t.Fatal(msg)
	}
	if day := dayOf(t, cs); day.Status != "approved" || !hasEntry(day, w.Entries[0].ID) {
		t.Fatalf("day %+v", day)
	}
}

// TestCommandDocsMatchAPI: the tools decode the API's own response types
// (apitypes.CommandResult, apicatalog.ExportResult) without loss of anything
// they read.
func TestCommandDocsMatchAPI(t *testing.T) {
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	date := model.DateOf(at)
	cr := apitypes.CommandResult{CorrelationID: "corr",
		Entries:         []model.Entry{{ID: "e1", Version: 3, Date: date, Start: at, End: at.Add(time.Hour), ProjectID: "p", TaskID: "t", Description: "d", Billable: true, Origin: model.OriginUser}},
		DeletedEntryIDs: []string{"e2"},
		GapMarks:        []model.GapMark{{GapID: "g", Date: date, Start: at, End: at.Add(time.Minute), Kind: model.GapBreak}},
		Dates:           []model.LocalDate{date},
		Days:            []apitypes.DayHash{{Date: date, InputsHash: "ih", EntriesHash: "eh"}},
	}
	var doc commandDoc
	b, _ := json.Marshal(cr)
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.CorrelationID != cr.CorrelationID || !reflect.DeepEqual(doc.Entries, cr.Entries) || !slices.Equal(doc.DeletedEntryIDs, cr.DeletedEntryIDs) ||
		!reflect.DeepEqual(doc.GapMarks, cr.GapMarks) || !slices.Equal(doc.Dates, cr.Dates) || len(doc.Days) != 1 || doc.Days[0].Date != date {
		t.Fatalf("CommandResult %s decodes as %+v", b, doc)
	}
	er := apicatalog.ExportResult{Exporter: "csv", Artifact: "/x/exports/a.csv", EntryIDs: []string{"e1"}, Days: []model.LocalDate{date},
		Skipped: []model.LocalDate{date.AddDays(1)}, AlreadyExported: []model.LocalDate{date}, Reused: true, Content: "entry_id\n"}
	var ed exportDoc
	b, _ = json.Marshal(er)
	if err := json.Unmarshal(b, &ed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(apicatalog.ExportResult(ed), er) {
		t.Fatalf("ExportResult %s decodes as %+v", b, ed)
	}
	// No write result field carries a hash (§5.1).
	for _, v := range []any{writeOut{}, exportOut{}} {
		b, _ := json.Marshal(v)
		if strings.Contains(string(b), "hash") {
			t.Fatalf("%T has a hash field: %s", v, b)
		}
	}
}

// TestInputNames: no tool input property uses a key tally's own hook keeps
// from tool_input (docs/MCP-PLAN.md §5.1, PLAN.md §4.3).
func TestInputNames(t *testing.T) {
	t.Parallel()
	cs := session(t, New(Options{Paths: runtime.NewPaths(t.TempDir(), "")}))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{"file_path", "path", "notebook_path", "command", "pattern", "glob", "url"}
	var walk func(tool string, schema any)
	walk = func(tool string, schema any) {
		m, _ := schema.(map[string]any)
		props, _ := m["properties"].(map[string]any)
		for name, sub := range props {
			if slices.Contains(banned, name) {
				t.Errorf("%s: input property %q is a key the hook keeps", tool, name)
			}
			walk(tool, sub)
		}
		if items, ok := m["items"]; ok {
			walk(tool, items)
		}
	}
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		var schema any
		_ = json.Unmarshal(b, &schema)
		walk(tool.Name, schema)
	}
}

// TestExportPrivacy is the privacy canary (docs/MCP-PLAN.md §7) for
// export, which needs an approved day that no MCP tool of this package can
// make (the probes below cover every other write tool).
func TestExportPrivacy(t *testing.T) {
	t.Parallel()
	sc := loadScenario(t, "meeting-overlap")
	for i := range sc.Inputs.Meetings {
		sc.Inputs.Meetings[i].MeetingURL = "https://meet.example/x?pwd=" + canary
	}
	for i := range sc.Inputs.Repos {
		sc.Inputs.Repos[i].UserEmail = canary + "@example.com"
		sc.Inputs.Repos[i].RemoteURL = "git@example.com:" + canary + ".git"
	}
	f := serveScenario(t, sc, func(p runtime.Paths) error { return stageCanarySpool(sc.Dir, p) })
	ctx := context.Background()
	// The canaries are really there (as in TestPrivacyCanary).
	var n int
	if err := f.d.Wired.Store.WriteDB().QueryRowContext(ctx, `SELECT count(*) FROM blobs WHERE CAST(bytes AS TEXT) LIKE '%'||?||'%'`, canary).Scan(&n); err != nil || n == 0 {
		t.Fatalf("no canary blob text stored (%d, %v)", n, err)
	}
	for _, path := range []string{"/api/days/" + day, "/api/repos"} {
		if b := rawGet(t, f, path); !strings.Contains(string(b), canary) {
			t.Fatalf("GET %s has no canary: the test setup is broken", path)
		}
	}
	var dm model.DayModel
	if err := f.d.Client.Do(ctx, http.MethodGet, "/api/days/"+day, &dm); err != nil {
		t.Fatal(err)
	}
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/days/"+day+"/approve", map[string]string{"entries_hash": dm.EntriesHash}, nil); err != nil {
		t.Fatal(err)
	}
	cs := session(t, f.server("v"))
	for _, format := range []string{"csv", "json"} {
		res := call(t, cs, "export", map[string]any{"from": day, "to": day, "format": format})
		b, _ := json.Marshal(res)
		if res.IsError || strings.Contains(string(b), canary) {
			t.Fatalf("export %s: %s", format, b)
		}
	}
}

// TestWriteResultNeverFails: once a write succeeded, its result is
// returned even when nothing can be read back (here: no daemon at all), so
// the model never sees an error for an applied write and repeats it. Names
// fall back to ids, times to UTC, and the note says the write was applied.
func TestWriteResultNeverFails(t *testing.T) {
	t.Parallel()
	s := New(Options{Paths: runtime.NewPaths(t.TempDir(), "")})
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	date := model.DateOf(at)
	doc := commandDoc{CorrelationID: "corr-1", DeletedEntryIDs: []string{"e0"}, Dates: []model.LocalDate{date},
		Entries: []model.Entry{{ID: "e1", Version: 2, Date: date, Start: at, End: at.Add(30 * time.Minute), ProjectID: "prj-x", Origin: model.OriginUser}}}
	w := s.writeResult(context.Background(), doc, "")
	if w.CorrelationID != "corr-1" || len(w.Entries) != 1 || w.Entries[0].Start != "2026-11-02T15:00:00Z" || w.Entries[0].Minutes != 30 ||
		w.Entries[0].Project == nil || w.Entries[0].Project.ID != "prj-x" || !slices.Equal(w.DeletedEntryIDs, []string{"e0"}) ||
		len(w.Days) != 1 || w.Days[0].Status != "" {
		t.Fatalf("result %+v", w)
	}
	if !contains(w.Note, "tally applied the write (correlation_id corr-1)", "ids only", "UTC", "status of 2026-11-02", "Do not repeat the call: call get_day") {
		t.Fatalf("note %q", w.Note)
	}
	// No entries: the catalog is not read, so names are not missing.
	marks := s.writeResult(context.Background(), commandDoc{CorrelationID: "corr-2", Dates: []model.LocalDate{date},
		GapMarks: []model.GapMark{{GapID: "g1", Date: date, Start: at, End: at.Add(time.Hour), Kind: model.GapBreak}}}, "")
	if len(marks.GapMarks) != 1 || strings.Contains(marks.Note, "names") || !contains(marks.Note, "applied the write (correlation_id corr-2)") {
		t.Fatalf("gap marks only %+v", marks)
	}
	// Nothing written (a no-op update): no "applied" claim after "nothing changed".
	noop := s.writeResult(context.Background(), commandDoc{Dates: []model.LocalDate{date}}, "")
	if !strings.HasPrefix(noop.Note, noChange) || strings.Contains(noop.Note, "applied") || strings.Contains(noop.Note, "none") {
		t.Fatalf("no-op note %q", noop.Note)
	}
}

// TestWriteResultNamesNewProjects: a write result names a project created
// after the catalog was cached (catalogCovering). undo resolves no project
// itself, so only writeResult's reload can name it.
func TestWriteResultNamesNewProjects(t *testing.T) {
	t.Parallel()
	f, cs, _ := dayFixture(t)
	ctx := context.Background()
	dayOf(t, cs) // caches the catalog
	var p model.Project
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/projects", map[string]any{"code": "NEW-1", "name": "Brand new"}, &p); err != nil {
		t.Fatal(err)
	}
	var created apitypes.CommandResult
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/entries", map[string]any{"start": "2026-11-02T16:00:00-06:00",
		"end": "2026-11-02T16:30:00-06:00", "project_id": p.ID}, &created); err != nil {
		t.Fatal(err)
	}
	e := created.Entries[0]
	var deleted apitypes.CommandResult
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/entries/delete", map[string]any{"entry_ids": []string{e.ID},
		"expected_versions": map[string]int64{e.ID: e.Version}}, &deleted); err != nil {
		t.Fatal(err)
	}
	w := ok[writeOut](t, cs, "undo", map[string]any{"correlation_id": deleted.CorrelationID})
	if len(w.Entries) != 1 || w.Entries[0].Project == nil || w.Entries[0].Project.Code != "NEW-1" || w.Entries[0].Project.Name != "Brand new" || w.Note != "" {
		t.Fatalf("undo result %+v", w)
	}
}

func TestGiveCandidateBodyFromOlderDaemon(t *testing.T) {
	const dayJSON = `{"conflicts":[{"id":"c","candidates":[{"key":{"project_id":"p","task_id":"t","billable":true},"rule_id":"r"}]}]}`
	var dm model.DayModel
	if err := json.Unmarshal([]byte(dayJSON), &dm); err != nil {
		t.Fatal(err)
	}
	k, err := pickCandidate(newCatalog(model.Catalog{}), dm.Conflicts[0], candidateIn{ProjectID: "p"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"resolution": "give", "key": model.ProjectKey{ProjectID: "p", TaskID: "t", Billable: true}, "rule_id": "r"}
	if got := giveCandidateBody(k); !reflect.DeepEqual(got, want) {
		t.Fatalf("give request = %+v, want %+v", got, want)
	}
}

// TestWriteErr: a 409 that names a reason gets the refetch hint; a 409
// without one (the system zone has no IANA name) and other statuses do not.
func TestWriteErr(t *testing.T) {
	for _, c := range []struct {
		se   *client.StatusError
		hint bool
	}{
		{&client.StatusError{Status: 409, Detail: "The entry changed since you loaded the day.", Messages: []string{"version"}}, true},
		{&client.StatusError{Status: 409, Detail: "The system time zone has no IANA name."}, false},
		{&client.StatusError{Status: 422, Detail: "start must be before end", Messages: []string{"start must be before end"}}, false},
	} {
		got := toolError(writeErr(c.se)).Error()
		if strings.HasSuffix(got, "\n"+hintRefetch) != c.hint || !strings.HasPrefix(got, c.se.Detail) {
			t.Errorf("%d %q: %q", c.se.Status, c.se.Detail, got)
		}
	}
}

// TestCreateEntryDST drives create_entry with HH:MM inputs on both DST
// transition days in America/Chicago: an entry across the change has the
// real elapsed minutes and each end's own offset, and a skipped or repeated
// wall time is refused with the offsets to choose from.
func TestCreateEntryDST(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		scenario, date, start, end, wantStart, wantEnd string
		minutes                                        int64
		bad, badWant                                   string
	}{
		{"dst-spring-forward", "2026-03-08", "01:30", "03:30", "2026-03-08T01:30:00-06:00", "2026-03-08T03:30:00-05:00", 60, "02:30", "does not exist"},
		{"dst-fall-back", "2026-11-01", "00:30", "03:00", "2026-11-01T00:30:00-05:00", "2026-11-01T03:00:00-06:00", 210, "01:30", "happens twice"},
	} {
		t.Run(c.scenario, func(t *testing.T) {
			t.Parallel()
			f := serveScenario(t, loadScenario(t, c.scenario), nil)
			cs := session(t, f.server(composetest.Version))
			w := wrote[writeOut](t, f, cs, "create_entry", map[string]any{"date": c.date, "start": c.start, "end": c.end})
			if len(w.Entries) != 1 || w.Entries[0].Start != c.wantStart || w.Entries[0].End != c.wantEnd || w.Entries[0].Minutes != c.minutes {
				t.Fatalf("created %+v", w.Entries)
			}
			if msg := fails(t, cs, "create_entry", map[string]any{"date": c.date, "start": c.bad, "end": c.end}); !contains(msg, c.badWant, "explicit offset") {
				t.Fatal(msg)
			}
		})
	}
}

// The write tools' privacy probes run on the canary day after the read
// probes. Each writes and then undoes, so the day reads as it did for the
// probes registered after these.
func init() {
	privacyProbes = append(privacyProbes, privacyProbe{"day write tools", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
		var out []*mcp.CallToolResult
		do := func(tool string, args map[string]any) writeOut {
			t.Helper()
			res := call(t, cs, tool, args)
			out = append(out, res)
			var w writeOut
			if !res.IsError {
				_ = json.Unmarshal([]byte(text(t, res)), &w)
			}
			return w
		}
		d := dayOf(t, cs)
		undo := func(w writeOut) { do("undo", map[string]any{"correlation_id": w.CorrelationID}) }

		undo(do("accept_suggestions", map[string]any{"date": day, "all": true}))
		ids := []string{d.Suggestions[0].ID}
		do("dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": ids})
		do("dismiss_suggestions", map[string]any{"date": day, "suggestion_ids": ids, "restore": true})

		c := do("create_entry", map[string]any{"date": day, "start": "16:00", "end": "16:30", "project": "ACME-API", "description": "probe"})
		if len(c.Entries) == 1 {
			id := c.Entries[0].ID
			do("update_entry", map[string]any{"date": day, "entry_id": id, "project": "INT-MTG", "end": "17:00"})
			sp := do("split_entry", map[string]any{"date": day, "entry_id": id, "at": "16:30"})
			do("merge_entries", map[string]any{"date": day, "entry_ids": entryIDs(sp.Entries)})
			del := do("delete_entries", map[string]any{"date": day, "entry_ids": []string{id}})
			undo(del)
			do("delete_entries", map[string]any{"date": day, "entry_ids": []string{id}})
		}

		g := do("fill_gap", map[string]any{"date": day, "start": "11:00", "end": "11:30", "as": "personal"})
		if len(g.GapMarks) == 1 {
			do("unmark_gap", map[string]any{"gap_id": g.GapMarks[0].GapID})
		}
		undo(do("fill_gap", map[string]any{"date": day, "start": "08:00", "end": "09:00", "as": "project", "project": "INT-MTG"}))

		for _, c := range d.Conflicts {
			switch c.Kind {
			case "multitasking":
				undo(do("resolve_conflict", map[string]any{"date": day, "conflict_id": c.ID, "action": "give",
					"candidate": map[string]any{"project_id": c.Candidates[0].Project.ID, "rule_id": c.Candidates[0].RuleID}}))
				undo(do("resolve_conflict", map[string]any{"date": day, "conflict_id": c.ID, "action": "split_even"}))
			case "meeting_unmapped":
				do("resolve_conflict", map[string]any{"date": day, "conflict_id": c.ID, "action": "ignore"})
				do("resolve_conflict", map[string]any{"date": day, "conflict_id": c.ID, "action": "unignore"})
			}
		}
		if after := dayOf(t, cs); len(after.Entries) != len(d.Entries) || len(after.Suggestions) != len(d.Suggestions) ||
			len(after.GapMarks) != len(d.GapMarks) || len(after.Conflicts) != len(d.Conflicts) {
			t.Errorf("the write probes changed the day: %d/%d entries, %d/%d suggestions, %d/%d marks, %d/%d conflicts",
				len(after.Entries), len(d.Entries), len(after.Suggestions), len(d.Suggestions), len(after.GapMarks), len(d.GapMarks),
				len(after.Conflicts), len(d.Conflicts))
		}
		return out
	}})
}

package mcpserver

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
)

// TestAcceptRace is the accept race (docs/MCP-PLAN.md §9, §10): the day's
// inputs change between accept_suggestions' read and its accept. The test
// acts through the "accept_suggestions.before_write" test hook point, which
// runs before each accept request.
func TestAcceptRace(t *testing.T) {
	t.Parallel()
	f, cs, s := dayFixture(t)
	ctx := context.Background()
	d := dayOf(t, cs)
	p := suggestionStarting(t, d, "09:00")
	// n counts the accept attempts; h gets the attempt number (0, then 1
	// for the retry).
	n := 0
	hook := func(t *testing.T, h func(attempt int)) {
		n = 0
		setHook(t, s, "accept_suggestions.before_write", func() { n++; h(n - 1) })
	}
	post := func(path string, body any) {
		if err := f.d.Client.DoJSON(ctx, http.MethodPost, path, body, nil); err != nil {
			t.Error(err)
		}
	}
	// An entry the user creates elsewhere on the day before the first
	// accept changes the inputs hash but leaves the 09:00 suggestion alone.
	elsewhere := func(start, end string) func(int) {
		return func(attempt int) {
			if attempt == 0 {
				post("/api/entries", map[string]any{"start": "2026-11-02T" + start + ":00-06:00", "end": "2026-11-02T" + end + ":00-06:00"})
			}
		}
	}

	t.Run("retried once", func(t *testing.T) {
		hook(t, elsewhere("16:00", "16:15"))
		w := ok[writeOut](t, cs, "accept_suggestions", map[string]any{"date": day, "suggestion_ids": []string{p.ID}})
		if n != 2 || len(w.Entries) != 1 || w.Entries[0].Start != p.Start || w.Entries[0].Origin != "proposal" || !strings.Contains(w.Note, "retried once") {
			t.Fatalf("attempts %d, result %+v", n, w)
		}
		ok[writeOut](t, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
	})

	t.Run("all retried with the ids it read", func(t *testing.T) {
		d := dayOf(t, cs)
		hook(t, elsewhere("16:30", "16:45"))
		w := ok[writeOut](t, cs, "accept_suggestions", map[string]any{"date": day, "all": true})
		if n != 2 || len(w.Entries) != len(d.Suggestions) || w.Note == "" {
			t.Fatalf("attempts %d, %d entries for %d suggestions", n, len(w.Entries), len(d.Suggestions))
		}
		ok[writeOut](t, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
	})

	t.Run("all never takes a suggestion that appeared", func(t *testing.T) {
		// 10:15 is dismissed when the tool reads the day; the user restores
		// it before the first accept, which changes the inputs hash. The
		// retry accepts what was read, not the restored suggestion.
		x := suggestionStarting(t, dayOf(t, cs), "10:15")
		post("/api/days/"+day+"/dismiss", map[string]any{"proposal_ids": []string{x.ID}})
		d := dayOf(t, cs)
		if slices.ContainsFunc(d.Suggestions, func(s suggestionOut) bool { return s.ID == x.ID }) {
			t.Fatal("not dismissed")
		}
		hook(t, func(attempt int) {
			if attempt == 0 {
				post("/api/days/"+day+"/undismiss", map[string]any{"proposal_ids": []string{x.ID}})
			}
		})
		w := ok[writeOut](t, cs, "accept_suggestions", map[string]any{"date": day, "all": true})
		if n != 2 || len(w.Entries) != len(d.Suggestions) || slices.ContainsFunc(w.Entries, func(e entryOut) bool { return e.Start == x.Start }) {
			t.Fatalf("attempts %d, %d entries for %d suggestions read: %+v", n, len(w.Entries), len(d.Suggestions), w.Entries)
		}
		ok[writeOut](t, cs, "undo", map[string]any{"correlation_id": w.CorrelationID})
	})

	t.Run("suggestion changed", func(t *testing.T) {
		// The user books 09:00–09:15: the 09:00 suggestion shrinks to
		// 09:15–09:30, a different suggestion with a different id.
		hook(t, elsewhere("09:00", "09:15"))
		msg := fails(t, cs, "accept_suggestions", map[string]any{"date": day, "suggestion_ids": []string{p.ID}})
		if n != 1 || !contains(msg, p.ID, "gone or changed", "nothing was accepted", "Current suggestions:", "T09:15:00-06:00", hintRefetch) {
			t.Fatalf("attempts %d: %s", n, msg)
		}
		for _, e := range dayOf(t, cs).Entries {
			if e.Origin == "proposal" {
				t.Fatalf("an entry was accepted: %+v", e)
			}
		}
	})

	t.Run("stale twice", func(t *testing.T) {
		// The inputs change before every attempt: one retry, then the
		// API's 409 with the refetch hint.
		q := suggestionStarting(t, dayOf(t, cs), "10:15")
		hook(t, func(attempt int) {
			m := strconv.Itoa(20 + attempt*10)
			post("/api/entries", map[string]any{"start": "2026-11-02T17:" + m + ":00-06:00", "end": "2026-11-02T17:" + m[:1] + "5:00-06:00"})
		})
		msg := fails(t, cs, "accept_suggestions", map[string]any{"date": day, "suggestion_ids": []string{q.ID}})
		if n != 2 || !contains(msg, "changed since you loaded the day", hintRefetch) {
			t.Fatalf("attempts %d: %s", n, msg)
		}
	})
}

// TestChangedProposals: the retry treats an id as changed when it is gone,
// or when its description or confidence differs under the same id.
func TestChangedProposals(t *testing.T) {
	was := model.DayModel{Proposals: []model.Proposal{
		{ID: "a", Description: "x", Confidence: model.ConfidenceHigh},
		{ID: "b", Description: "y", Confidence: model.ConfidenceHigh},
		{ID: "c", Description: "z", Confidence: model.ConfidenceHigh},
		{ID: "d", Description: "w", Confidence: model.ConfidenceLow},
	}}
	cur := model.DayModel{Proposals: []model.Proposal{
		{ID: "a", Description: "x", Confidence: model.ConfidenceHigh},
		{ID: "b", Description: "y, plus a commit subject", Confidence: model.ConfidenceHigh},
		{ID: "c", Description: "z", Confidence: model.ConfidenceMedium},
		{ID: "e", Description: "new"},
	}}
	if got := changedProposals(was, cur, []string{"a", "b", "c", "d"}); !slices.Equal(got, []string{"b", "c", "d"}) {
		t.Fatalf("changed %v", got)
	}
}

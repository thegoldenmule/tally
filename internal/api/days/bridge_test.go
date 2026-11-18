package days_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
)

// TestEveryCommandRefreshesItsDay feeds every command's commit through the
// daemon's SSE bridge and checks that each one publishes day.changed for
// the day it changed (PLAN.md §9: the UI refetches on day.changed). The
// old date of a moved entry is WP V1's (bridge) concern.
func TestEveryCommandRefreshesItsDay(t *testing.T) {
	h := newHarness(t)
	hub := live.NewHub(0)
	_, ch, cancel := hub.Subscribe(0)
	defer cancel()
	b := &compose.Bridge{Hub: hub, Builder: &daymodel.Builder{DB: h.store.ReadDB()}, DB: h.store.ReadDB()}
	ctx := context.Background()
	for _, envs := range h.takeAppended() { // settings (zone) and catalog
		b.Handle(ctx, envs)
	}
	drain := func() []string {
		var out []string
		for {
			select {
			case ev := <-ch:
				if d, ok := ev.Data.(apitypes.DayChangedEvent); ok {
					out = append(out, d.Date.String())
				}
			default:
				return out
			}
		}
	}
	drain()
	expect := func(name string, want ...string) {
		t.Helper()
		commits := h.takeAppended()
		if len(commits) == 0 {
			t.Fatalf("%s: nothing committed", name)
		}
		for _, envs := range commits {
			b.Handle(ctx, envs)
		}
		got := drain()
		for _, w := range want {
			if !slices.Contains(got, w) {
				t.Errorf("%s: day.changed %v, want %s", name, got, w)
			}
		}
	}

	h.meeting("m1", at(tue, 14, 0), at(tue, 15, 0))
	expect("meeting", tue)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)
	expect("create", tue)
	h.cmd(http.MethodPatch, "/api/entries/"+a.ID, map[string]any{"expected_version": 1, "description": "x"})
	expect("patch", tue)
	s := h.cmd(http.MethodPost, "/api/entries/"+a.ID+"/split", map[string]any{"expected_version": 2, "at": at(tue, 9, 30)})
	expect("split", tue)
	b2 := s.Entries[1]
	m := h.cmd(http.MethodPost, "/api/entries/merge", map[string]any{"entry_ids": []string{a.ID, b2.ID}, "expected_versions": map[string]int64{a.ID: 3, b2.ID: 1}})
	expect("merge", tue)
	h.undo(m.CorrelationID)
	expect("undo", tue)
	h.redo(m.CorrelationID)
	expect("redo", tue)
	h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{a.ID}, "delta_seconds": 420, "expected_versions": map[string]int64{a.ID: 8}})
	expect("shift", tue)
	h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{a.ID}, "expected_versions": map[string]int64{a.ID: 9}})
	expect("snap", tue)
	h.cmd(http.MethodPost, "/api/entries/delete", map[string]any{"entry_ids": []string{a.ID}, "expected_versions": map[string]int64{a.ID: 10}})
	expect("delete", tue)
	id := h.conflictOf(tue, model.ConflictMeetingUnmapped).ID
	conflictPath := "/api/days/" + tue + "/conflicts/" + id
	h.cmd(http.MethodPost, conflictPath+"/ignore")
	expect("ignore", tue)
	h.cmd(http.MethodPost, conflictPath+"/unignore")
	expect("unignore", tue)
	dm := h.day(tue)
	h.cmd(http.MethodPost, "/api/days/"+tue+"/accept", map[string]any{"all": true, "inputs_hash": dm.InputsHash})
	expect("accept", tue)
	h.cmd(http.MethodPost, "/api/days/"+tue+"/dismiss", map[string]any{"proposal_ids": []string{"p-x"}})
	expect("dismiss", tue)
	h.cmd(http.MethodPost, "/api/days/"+tue+"/undismiss", map[string]any{"proposal_ids": []string{"p-x"}})
	expect("undismiss", tue)
	g := h.cmd(http.MethodPost, "/api/gaps", map[string]any{"date": tue, "start": at(tue, 12, 0), "end": at(tue, 13, 0), "kind": "personal"})
	expect("mark gap", tue)
	h.cmd(http.MethodDelete, "/api/gaps/"+g.GapMarks[0].GapID)
	expect("unmark gap", tue)
	h.cmd(http.MethodPost, "/api/entries", map[string]any{"start": at(tue, 23, 0), "end": at("2026-11-04", 1, 0)})
	expect("create across midnight", tue, "2026-11-04")
}

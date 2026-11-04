package days

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

var ctx = context.Background()

func TestDayState(t *testing.T) {
	h := projtest.New(t, New())
	day := model.MustParseLocalDate("2026-11-02")
	d := func(v any) events.Draft {
		dr, err := events.NewDraft(events.DayStream(day), v, events.Meta{Source: events.SourceUser,
			OccurredAt: time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)})
		if err != nil {
			t.Fatal(err)
		}
		return dr
	}
	s, e := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), time.Date(2026, 11, 2, 12, 45, 0, 0, time.UTC)
	h.Append(
		d(events.GapMarkedV1{GapID: "g1", Start: s, End: e, Kind: model.GapBreak}),
		d(events.GapMarkedV1{GapID: "g2", Start: e, End: e.Add(time.Hour), Kind: model.GapPersonal}),
		d(events.GapUnmarkedV1{GapID: "g2"}),
		d(events.ProposalDismissedV1{ProposalIDs: []string{"pb", "pa", "pc"}}),
		d(events.ProposalUndismissedV1{ProposalIDs: []string{"pc"}}),
		d(events.ConflictIgnoredV1{ConflictID: "c1"}),
		d(events.ConflictIgnoredV1{ConflictID: "c2"}),
		d(events.ConflictUnignoredV1{ConflictID: "c1"}),
		d(events.DayApprovedV1{EntriesHash: "h1", EntryIDs: []string{"e1", "e2"}}),
	)
	st, err := Load(ctx, h.DB, day)
	if err != nil {
		t.Fatal(err)
	}
	if st.Status != model.DayApproved || st.Version != 9 || st.EntriesHash != "h1" || st.ApprovedAt == nil ||
		!slices.Equal(st.ApprovedEntryIDs, []string{"e1", "e2"}) {
		t.Fatalf("approved %+v", st)
	}
	if len(st.GapMarks) != 1 || st.GapMarks[0].GapID != "g1" || !st.GapMarks[0].End.Equal(e) || st.GapMarks[0].Date != day {
		t.Fatalf("gap marks %+v", st.GapMarks)
	}
	if !slices.Equal(st.DismissedProposalIDs, []string{"pa", "pb"}) || !slices.Equal(st.IgnoredConflictIDs, []string{"c2"}) {
		t.Fatalf("dismissed %v ignored %v", st.DismissedProposalIDs, st.IgnoredConflictIDs)
	}
	h.Append(d(events.DayReopenedV1{EntriesHash: "h2"}), d(events.ExportCompletedV1{Exporter: "csv"}))
	st, _ = Load(ctx, h.DB, day)
	if st.Status != model.DayOpen || st.ApprovedAt != nil || st.Version != 11 || len(st.ApprovedEntryIDs) != 0 {
		t.Fatalf("reopened %+v", st)
	}
	empty, err := Load(ctx, h.DB, day.AddDays(1))
	if err != nil || empty.Status != model.DayOpen || empty.Version != 0 || empty.GapMarks == nil || empty.DismissedProposalIDs == nil {
		t.Fatalf("empty day %+v %v", empty, err)
	}
}

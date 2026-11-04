package daymodel_test

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
)

// Unresolved is the one definition shared by the week view and review mode.
func TestUnresolved(t *testing.T) {
	d := model.MustParseLocalDate("2026-11-03")
	other := model.MustParseLocalDate("2026-11-02")
	dm := model.DayModel{
		Date:      d,
		Gaps:      []model.Gap{{}, {}},
		Conflicts: []model.Conflict{{Kind: model.ConflictOverlap}, {Kind: model.ConflictNeedsProject}},
		Entries: []model.Entry{
			{ID: "a", Date: d, ProjectID: "p"}, // has a project
			{ID: "b", Date: d},                 // needs a project
			{ID: "c", Date: other},             // a neighbouring day's entry: not this day's to settle
		},
		Proposals: []model.Proposal{{Confidence: model.ConfidenceLow}, {Confidence: model.ConfidenceMedium}, {Confidence: model.ConfidenceHigh}},
	}
	if got := daymodel.Unresolved(dm); got != 2+2+1+1 {
		t.Fatalf("Unresolved = %d, want 6", got)
	}
	if got := daymodel.Unresolved(model.DayModel{Date: d}); got != 0 {
		t.Fatalf("empty day: %d", got)
	}
}

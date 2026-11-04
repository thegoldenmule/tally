package catalog_test

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
)

// WP L: the week's unresolved count is daymodel.Unresolved of each day, the
// definition review mode uses; it counts the day's entries without a project.
func TestWeekUnresolvedIsTheReviewDefinition(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	e.entry("2026-11-03", 9, 10, p.ID, "booked")
	e.entry("2026-11-03", 10, 11, "", "needs a project")

	var w model.WeekModel
	e.must(200, "GET", "/api/weeks/2026-W45", nil, &w)
	for _, d := range w.Days {
		dm := e.day(d.Date.String())
		if want := daymodel.Unresolved(dm); d.Unresolved != want {
			t.Fatalf("%s: week unresolved %d, daymodel.Unresolved %d", d.Date, d.Unresolved, want)
		}
	}
	tue := w.Days[1]
	dm := e.day("2026-11-03")
	if want := len(dm.Gaps) + len(dm.Conflicts) + 1; tue.Unresolved != want+lowConfidence(dm) {
		t.Fatalf("2026-11-03: unresolved %d, want %d (gaps, conflicts, 1 entry without a project, low-confidence)", tue.Unresolved, want+lowConfidence(dm))
	}
}

func lowConfidence(dm model.DayModel) int {
	n := 0
	for _, p := range dm.Proposals {
		if p.Confidence == model.ConfidenceLow {
			n++
		}
	}
	return n
}

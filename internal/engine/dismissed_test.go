package engine

import (
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
)

// TestDismissedRanges: a dismissed range keeps proposals of any key out of
// its time; the time next to it is still proposed. Without ranges the
// inputs hash is what it was before ranges existed.
func TestDismissedRanges(t *testing.T) {
	d := model.MustParseLocalDate("2026-11-03")
	loc := mustLoc(t, "America/Chicago")
	s := model.DefaultSettings(model.UpdateSourceOff)
	in := model.Inputs{Meetings: []model.CalendarOccurrence{
		meeting("plan", "Planning", "2026-11-03T15:00:00Z", "2026-11-03T16:30:00Z", nil),
	}}
	spans := func(in model.Inputs) []string {
		var out []string
		for _, p := range Propose(d, loc, in, s).Proposals {
			out = append(out, p.Start.UTC().Format("15:04")+"-"+p.End.UTC().Format("15:04")+" "+p.Key.ProjectID)
		}
		return out
	}
	if got := spans(in); len(got) != 1 || got[0] != "15:00-16:30 " {
		t.Fatalf("baseline: %v", got)
	}
	plain := InputsHash(d, loc, in, s)

	in.DismissedRanges = []model.Interval{{Start: ts3("2026-11-03T15:00:00Z"), End: ts3("2026-11-03T16:00:00Z")}}
	if got := spans(in); len(got) != 1 || got[0] != "16:00-16:30 " {
		t.Fatalf("dismissed: %v", got)
	}
	if InputsHash(d, loc, in, s) == plain {
		t.Error("the inputs hash ignores dismissed ranges")
	}
	// A rule now maps the meeting to a project: still nothing in the dismissed hour.
	in.Rules = []model.Rule{rule("plan", 100, model.MatchCalendarTitleRegex, "Planning", "prj-internal", "")}
	if got := spans(in); len(got) != 1 || got[0] != "16:00-16:30 prj-internal" {
		t.Fatalf("remapped: %v", got)
	}

	in.Rules, in.DismissedRanges = nil, []model.Interval{}
	if InputsHash(d, loc, in, s) != plain {
		t.Error("an empty dismissed_ranges changes the inputs hash")
	}
}

package engine

import (
	"slices"
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
)

// TestDismissedRanges: a dismissed range keeps proposals for its project
// out of its time; the time next to it, and another project's time inside
// it, is still proposed. Without ranges the inputs hash is what it was
// before ranges existed.
func TestDismissedRanges(t *testing.T) {
	d := model.MustParseLocalDate("2026-11-03")
	loc := mustLoc(t, "America/Chicago")
	s := model.DefaultSettings(model.UpdateSourceOff)
	in := model.Inputs{Meetings: []model.CalendarOccurrence{
		meeting("plan", "Planning", "2026-11-03T15:00:00Z", "2026-11-03T16:30:00Z", nil),
	}}
	want := func(step string, in model.Inputs, w ...string) {
		t.Helper()
		var got []string
		for _, p := range Propose(d, loc, in, s).Proposals {
			got = append(got, p.Start.UTC().Format("15:04")+"-"+p.End.UTC().Format("15:04")+" "+p.Key.ProjectID)
		}
		if !slices.Equal(got, w) {
			t.Fatalf("%s: proposals %v, want %v", step, got, w)
		}
	}
	want("baseline", in, "15:00-16:30 ")
	plain := InputsHash(d, loc, in, s)

	hour := func(project string) []model.DismissedRange {
		return []model.DismissedRange{{ProjectID: project, Start: ts3("2026-11-03T15:00:00Z"), End: ts3("2026-11-03T16:00:00Z")}}
	}
	in.DismissedRanges = hour("")
	want("dismissed", in, "16:00-16:30 ")
	if InputsHash(d, loc, in, s) == plain {
		t.Error("the inputs hash ignores dismissed ranges")
	}
	// A rule now maps the meeting to a project: a different suggestion, shown in full.
	in.Rules = []model.Rule{rule("plan", 100, model.MatchCalendarTitleRegex, "Planning", "prj-internal", "")}
	want("remapped", in, "15:00-16:30 prj-internal")
	// Dismissing that project's hour hides it again.
	in.DismissedRanges = append(hour(""), hour("prj-internal")...)
	want("project dismissed", in, "16:00-16:30 prj-internal")
	if InputsHash(d, loc, in, s) == InputsHash(d, loc, model.Inputs{Meetings: in.Meetings, Rules: in.Rules, DismissedRanges: hour("")}, s) {
		t.Error("the inputs hash ignores a dismissed range's project")
	}

	in.Rules, in.DismissedRanges = nil, []model.DismissedRange{}
	if InputsHash(d, loc, in, s) != plain {
		t.Error("an empty dismissed_ranges changes the inputs hash")
	}
}

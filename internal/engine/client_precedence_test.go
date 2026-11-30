package engine

import (
	"bytes"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func clientDay(t *testing.T) (model.Inputs, model.Settings) {
	t.Helper()
	dir := filepath.Join(daysDir, "client-precedence")
	var in model.Inputs
	var sc scenario
	readJSON(t, filepath.Join(dir, "inputs.json"), &in)
	readJSON(t, filepath.Join(dir, "scenario.json"), &sc)
	return in, effectiveSettings(t, sc.Settings)
}

type wantBlock struct{ project, start, end string }

func checkBlocks(t *testing.T, dm model.DayModel, want ...wantBlock) {
	t.Helper()
	if len(dm.Proposals) != len(want) {
		t.Fatalf("got %d proposals, want %d: %+v", len(dm.Proposals), len(want), dm.Proposals)
	}
	for i, w := range want {
		p := dm.Proposals[i]
		if p.Key.ProjectID != w.project || !p.Start.Equal(at(w.start)) || !p.End.Equal(at(w.end)) {
			t.Errorf("proposal %d: %s %s–%s, want %+v", i, p.Key.ProjectID, p.Start, p.End, w)
		}
	}
}

func TestClientPrecedenceBeforeMeetingPolicy(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	for _, mode := range []model.MeetingPrecedence{model.MeetingOverClaude, model.ClaudeOverMeeting, model.MeetingConflict} {
		t.Run(string(mode), func(t *testing.T) {
			s.MeetingPrecedence = mode
			dm := Propose(day, time.UTC, in, s)
			checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"}, wantBlock{"prj-mc", "16:30:00", "17:00:00"})
			if len(dm.Conflicts) != 0 || dm.Proposals[1].Evidence[0].Kind != model.EvidenceTurn || dm.Proposals[1].Evidence[0].Seconds != 120 || dm.Proposals[3].Evidence[0].Kind != model.EvidenceMeeting {
				t.Fatalf("unexpected conflicts or attribution: %+v, %+v", dm.Conflicts, dm.Proposals)
			}
		})
	}
	s.MeetingPrecedence = model.MeetingOverClaude
	on := InputsHash(day, time.UTC, in, s)
	s.Conflicts.PreferClient = false
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:30:00"}, wantBlock{"prj-mc", "16:30:00", "17:00:00"})
	if dm.InputsHash == on || len(dm.Conflicts) != 0 {
		t.Fatalf("disabled precedence should keep both meetings without a card and change the hash: %+v", dm.Conflicts)
	}
	// The default raises no card; the legacy claims show where one is raised.
	s.MeetingPrecedence = model.ClaudeOverMeeting
	dm = Propose(day, time.UTC, in, s)
	if len(dm.Conflicts) != 2 || len(dm.Conflicts[0].Candidates) != 3 || dm.Conflicts[0].Candidates[2].Seconds != 120 {
		t.Fatalf("disabled precedence should restore the legacy claims: %+v", dm.Conflicts)
	}
}

func TestClientPrecedenceSubtractsPinnedTimeFirst(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	s.ParallelAttribution = model.AttributionSplitEven
	in.Entries = []model.Entry{{ID: "pinned", Start: at("15:07:15"), End: at("15:07:45")}}
	in.GapMarks = []model.GapMark{{GapID: "break", Start: at("15:08:10"), End: at("15:08:50")}}
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:07:15"}, wantBlock{"prj-mc", "15:07:45", "15:08:10"}, wantBlock{"prj-mc", "15:08:50", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 || dm.Totals.EntrySeconds != 30 || dm.Totals.MarkedSeconds != 40 || dm.Totals.ProposedSeconds != 1730 {
		t.Fatalf("pinned time: %+v %+v", dm.Totals, dm.Conflicts)
	}
}

func checkOrdinaryContest(t *testing.T, in model.Inputs, s model.Settings) {
	t.Helper()
	day := model.MustParseLocalDate("2026-11-03")
	policies := []model.MeetingPrecedence{s.MeetingPrecedence}
	if s.MeetingPrecedence == model.MeetingOverClaude {
		// The default raises no card, so also probe the contest where one is raised.
		policies = append(policies, model.ClaudeOverMeeting)
	}
	for _, policy := range policies {
		s.MeetingPrecedence = policy
		s.Conflicts.PreferClient = false
		base := Propose(day, time.UTC, in, s)
		card := slices.ContainsFunc(base.Conflicts, func(c model.Conflict) bool { return c.Kind == model.ConflictMultitasking })
		if card != (policy != model.MeetingOverClaude) {
			t.Fatalf("%s: multitasking card present = %v", policy, card)
		}
		s.Conflicts.PreferClient = true
		got, want := marshal(t, Propose(day, time.UTC, in, s)), marshal(t, base)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: %s", policy, firstDiff(got, want))
		}
	}
}

func TestClientPrecedenceInternalMeetingClaims(t *testing.T) {
	for _, test := range []struct {
		name                 string
		booked, otherProject bool
	}{
		{"accepted client suggestion", true, false},
		{"booked client and competing internal project", true, true},
		{"free client and competing internal project", false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			in, s := clientDay(t)
			in.Meetings = in.Meetings[:1]
			in.Interactions = nil
			in.Turns = in.Turns[:2]
			s.MeetingPrecedence = model.ClaudeOverMeeting
			internal, client := &in.Turns[0], &in.Turns[1]
			internal.PromptAt, internal.Segments[0].At, internal.EndedAt = at("15:15:00"), at("15:15:00"), &in.Meetings[0].End
			end := at("15:05:00")
			client.PromptAt, client.Segments[0].At, client.EndedAt = at("15:00:00"), at("15:00:00"), &end
			if test.booked {
				in.Entries = []model.Entry{{ID: "accepted", Date: model.MustParseLocalDate("2026-11-03"), Start: client.PromptAt, End: end, ProjectID: "prj-mc", Billable: true}}
			}
			if test.otherProject {
				in.Catalog.Projects = append(in.Catalog.Projects, model.Project{ID: "other"})
				for i := range in.Rules {
					if in.Rules[i].Match.Value == internal.Segments[0].RepoID {
						in.Rules[i].Then.ProjectID = "other"
					}
				}
			}
			checkOrdinaryContest(t, in, s)
		})
	}
}

func TestClientMeetingRequiresOneInternalCodingKey(t *testing.T) {
	for _, competing := range []string{"another internal task", "client coding"} {
		t.Run(competing, func(t *testing.T) {
			in, s := clientDay(t)
			in.Meetings = in.Meetings[1:]
			for i := range in.Rules {
				rule := &in.Rules[i]
				if rule.Match.Value == in.Turns[3].Segments[0].RepoID {
					if competing == "client coding" {
						rule.Then.ProjectID = "prj-mc"
					} else {
						rule.Then.TaskID = "other"
					}
				}
			}
			checkOrdinaryContest(t, in, s)
		})
	}
}

func TestClientPrecedenceAmbiguousClaims(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	in, s := clientDay(t)
	// Two distinct billable tasks on the same project still require a choice.
	for i := range in.Rules {
		r := &in.Rules[i]
		if r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci" {
			r.Then.ProjectID = "prj-mc"
			r.Then.TaskID = "second-task"
		}
	}
	dm := Propose(day, time.UTC, in, s)
	if dm.Proposals[0].Key.ProjectID != "prj-oci" {
		t.Fatal("ambiguous contest should follow meeting precedence")
	}

	s.Conflicts.PreferClient = false
	off := Propose(day, time.UTC, in, s)
	if !reflect.DeepEqual(dm.Conflicts, off.Conflicts) || !reflect.DeepEqual(dm.Proposals, off.Proposals) || dm.InputsHash != off.InputsHash {
		t.Fatal("ambiguous contest changed with the preference")
	}
}

func TestClientPrecedenceRequiresClientAndBillableKey(t *testing.T) {
	for _, change := range []string{"billable without client", "nonbillable with client", "missing catalog client", "unmapped meeting"} {
		t.Run(change, func(t *testing.T) {
			in, s := clientDay(t)
			switch change {
			case "billable without client":
				in.Catalog.Projects[0].ClientID = ""
			case "nonbillable with client":
				for i := range in.Rules {
					if in.Rules[i].Then.ProjectID == "prj-mc" {
						in.Rules[i].Then.Billable = boolPtr(false)
					}
				}
			case "missing catalog client":
				in.Catalog.Clients = nil
			case "unmapped meeting":
				in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool { return r.Match.Kind == model.MatchCalendarTitleRegex })
			}
			dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
			if dm.Proposals[0].End != at("15:30:00") {
				t.Fatalf("unexpected precedence: %+v %+v", dm.Conflicts, dm.Proposals)
			}
		})
	}
}

func TestClientPrecedenceConcurrentMeetings(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	for _, title := range []string{"Sync", "Planning"} {
		in.Meetings = append(in.Meetings, meeting(title, title, "2026-11-03T15:01:00Z", "2026-11-03T15:20:00Z", nil))
		in.Rules = append(in.Rules, rule("client/"+title, 100, model.MatchCalendarTitleRegex, title, "prj-oci", ""))
	}
	in.Turns = in.Turns[:2]
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 {
		t.Fatalf("settled concurrent meetings: %+v", dm.Conflicts)
	}

	// A distinct internal task on a concurrent occurrence also keeps the
	// ordinary card, even when both occurrences map to the same project.
	last := &in.Rules[len(in.Rules)-1]
	last.Then.TaskID = "planning"
	checkOrdinaryContest(t, in, s)
	last.Then.TaskID = ""

	// An unmapped meeting joins the contest after the client turn has ended.
	in.Meetings = append(in.Meetings, meeting("unmapped", "Unmapped", "2026-11-03T15:18:00Z", "2026-11-03T15:20:00Z", nil))
	on := Propose(day, time.UTC, in, s)
	s.Conflicts.PreferClient = false
	off := Propose(day, time.UTC, in, s)
	if !reflect.DeepEqual(on.Conflicts, off.Conflicts) || !reflect.DeepEqual(on.Proposals, off.Proposals) || on.InputsHash != off.InputsHash {
		t.Fatal("unmapped meeting changed an overlapping contest")
	}
}

func TestClientPrecedenceUnmappedClaimKeepsWholeContest(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool {
		return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci"
	})
	// meeting_over_claude raises no card; the policies below do.
	for _, policy := range []model.MeetingPrecedence{model.ClaudeOverMeeting, model.MeetingConflict} {
		t.Run(string(policy), func(t *testing.T) {
			s.MeetingPrecedence = policy
			s.Conflicts.PreferClient = false
			in.IgnoredConflictIDs = nil
			base := Propose(day, time.UTC, in, s)
			i := slices.IndexFunc(base.Conflicts, func(c model.Conflict) bool { return c.Kind == model.ConflictMultitasking })
			if i < 0 || !base.Conflicts[i].Start.Equal(in.Meetings[0].Start) || !base.Conflicts[i].End.Equal(in.Meetings[0].End) {
				t.Fatalf("missing whole meeting conflict: %+v", base.Conflicts)
			}
			s.Conflicts.PreferClient = true
			got := Propose(day, time.UTC, in, s)
			if !reflect.DeepEqual(got.Proposals, base.Proposals) || !reflect.DeepEqual(got.Conflicts, base.Conflicts) || got.InputsHash != base.InputsHash {
				t.Fatal("unmapped contest changed with the preference")
			}
			in.IgnoredConflictIDs = []string{base.Conflicts[i].ID}
			if slices.ContainsFunc(Propose(day, time.UTC, in, s).Conflicts, func(c model.Conflict) bool { return c.Kind == model.ConflictMultitasking }) {
				t.Fatal("persisted Ignore did not hide the whole contest")
			}
		})
	}
}

func TestClientPrecedenceDuplicateOccurrences(t *testing.T) {
	in, s := clientDay(t)
	in.Turns = in.Turns[1:2]
	duplicate := in.Meetings[0]
	duplicate.OccurrenceKey += "-duplicate"
	in.Meetings = []model.CalendarOccurrence{in.Meetings[0], duplicate}
	dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 {
		t.Fatalf("duplicate occurrence can reclaim settled time: %+v", dm.Conflicts)
	}
}

func TestClientPrecedenceHashWithoutContest(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	in, s := clientDay(t)
	in.Turns = in.Turns[1:2]
	for _, meetings := range [][]model.CalendarOccurrence{nil, in.Meetings[1:]} {
		in.Meetings = meetings
		s.Conflicts.PreferClient = true
		before := Propose(day, time.UTC, in, s)
		s.Conflicts.PreferClient = false
		after := Propose(day, time.UTC, in, s)
		if before.InputsHash != after.InputsHash || InputsHash(day, time.UTC, in, s) != before.InputsHash {
			t.Errorf("unchanged review with %d meetings has a stale hash", len(meetings))
		}
	}
}

func TestClientPrecedenceConcurrentTurnUnion(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	s.ParallelAttribution = model.AttributionSplitEven
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[1:2]
	mt := in.Meetings[0]
	turn := in.Turns[0]
	turn.PromptAt, turn.EndedAt = mt.Start, &mt.End
	turn.Segments[0].At = mt.Start
	in.Turns = nil
	for i := range 11 { // 11 does not divide fullWeight
		turn.SessionID = fmt.Sprintf("client-%d", i)
		in.Turns = append(in.Turns, turn)
	}
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-mc", "15:00:00", "15:30:00"})
	var seconds int64
	for _, ev := range dm.Proposals[0].Evidence {
		seconds += ev.Seconds
	}
	if seconds != 1800 || dm.Totals.ProposedSeconds != 1800 || len(dm.Conflicts) != 0 {
		t.Fatalf("union produced %d evidence seconds, totals %+v, conflicts %+v", seconds, dm.Totals, dm.Conflicts)
	}
}

func TestClientPrecedenceHashFollowsVisibleResult(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[1:] // Mastercard DSU already wins under ordinary precedence, without a card.
	s.Conflicts.PreferClient = false
	off := Propose(day, time.UTC, in, s)
	s.Conflicts.PreferClient = true
	on := Propose(day, time.UTC, in, s)
	if len(off.Conflicts) != 0 || !reflect.DeepEqual(on.Proposals, off.Proposals) || !reflect.DeepEqual(on.Conflicts, off.Conflicts) ||
		on.InputsHash != off.InputsHash || InputsHash(day, time.UTC, in, s) != on.InputsHash {
		t.Errorf("unchanged result must keep its hash: on %s off %s, conflicts %+v", on.InputsHash, off.InputsHash, off.Conflicts)
	}
}

func TestClientPrecedenceKeepsNeighbouringMeetingCard(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	s.MeetingPrecedence = model.MeetingConflict
	first := &in.Meetings[0]
	first.End = at("15:08:00")
	second := meeting("unmapped", "Unmapped", "2026-11-03T15:08:00Z", "2026-11-03T15:12:00Z", nil)
	in.Meetings = []model.CalendarOccurrence{*first, second}
	in.Interactions = nil
	in.Turns = in.Turns[1:2]
	turn := &in.Turns[0]
	end := at("15:08:30")
	turn.PromptAt, turn.Segments[0].At, turn.EndedAt = first.Start, first.Start, &end

	card := func(dm model.DayModel) model.Conflict {
		t.Helper()
		for _, c := range dm.Conflicts {
			if c.Kind == model.ConflictMultitasking && slices.Contains(c.OccurrenceKeys, second.OccurrenceKey) {
				c.ProposalIDs = nil // links reflect the visible suggestions
				return c
			}
		}
		t.Fatal("missing neighbouring meeting's ordinary conflict")
		return model.Conflict{}
	}
	s.Conflicts.PreferClient = false
	base := card(Propose(day, time.UTC, in, s))
	s.Conflicts.PreferClient = true
	if got := card(Propose(day, time.UTC, in, s)); !reflect.DeepEqual(got, base) {
		t.Fatalf("neighbouring meeting card changed: %+v, want %+v", got, base)
	}
}

func TestClientPrecedenceKeepsFragmentedCard(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	s.GridMinutes = 15
	in.Meetings = in.Meetings[:1]
	in.Meetings[0].End = at("15:05:00")
	in.Interactions = nil
	in.Turns = in.Turns[1:2]
	turn := &in.Turns[0]
	turn.PromptAt, turn.Segments[0].At, turn.EndedAt = at("15:00:00"), at("15:00:00"), &in.Meetings[0].End
	for _, title := range []string{"Sync", "Planning", "Review"} {
		in.Meetings = append(in.Meetings, meeting(title, title, "2026-11-03T15:05:00Z", "2026-11-03T15:15:00Z", nil))
		in.Rules = append(in.Rules, rule(title, 100, model.MatchCalendarTitleRegex, title, "prj-oci", title))
	}
	card := func(dm model.DayModel) model.Conflict {
		t.Helper()
		for _, c := range dm.Conflicts {
			if c.Kind == model.ConflictFragmented {
				return c
			}
		}
		t.Fatal("missing fragmented conflict")
		return model.Conflict{}
	}
	s.Conflicts.PreferClient = false
	ordinary := Propose(day, time.UTC, in, s)
	base := card(ordinary)
	s.Conflicts.PreferClient = true
	dm := Propose(day, time.UTC, in, s)
	if !base.Start.Equal(at("15:00:00")) || !base.End.Equal(at("15:15:00")) || !reflect.DeepEqual(base, card(dm)) {
		t.Fatalf("fragmented conflict changed: got %+v, want %+v", card(dm), base)
	}
	if !bytes.Equal(marshal(t, dm), marshal(t, ordinary)) {
		t.Fatal("the fragmented card can still book the entire cell, so its contest must use ordinary precedence")
	}
	in.IgnoredConflictIDs = []string{base.ID}
	if got := Propose(day, time.UTC, in, s); slices.ContainsFunc(got.Conflicts, func(c model.Conflict) bool { return c.ID == base.ID }) {
		t.Fatalf("ignored fragmented conflict resurfaced: %+v", got.Conflicts)
	}
}

func TestClientPrecedenceFractionalSplitTotals(t *testing.T) {
	in, s := clientDay(t)
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[1:2]
	in.Interactions = nil
	turn := &in.Turns[0]
	start, end := at("15:07:00.500"), at("15:09:00.500")
	turn.PromptAt, turn.Segments[0].At, turn.EndedAt = start, start, &end
	// An ordinary meeting on the same day still truncates its 1798.5 seconds.
	ordinary := meeting("other", "Other", "2026-11-03T18:00:00Z", "2026-11-03T18:30:00Z", nil)
	in.Meetings = append(in.Meetings, ordinary)
	in.Catalog.Projects = append(in.Catalog.Projects, model.Project{ID: "other"})
	in.Rules = append(in.Rules, rule("other", 100, model.MatchCalendarTitleRegex, "Other", "other", ""))
	in.GapMarks = []model.GapMark{
		{Start: ordinary.Start, End: at("18:00:00.750")},
		{Start: at("18:29:59.250"), End: ordinary.End},
	}
	day := model.MustParseLocalDate("2026-11-03")
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm,
		wantBlock{"prj-oci", "15:00:00", "15:07:00.500"},
		wantBlock{"prj-mc", "15:07:00.500", "15:09:00.500"},
		wantBlock{"prj-oci", "15:09:00.500", "15:30:00"},
		wantBlock{"other", "18:00:00.750", "18:29:59.250"},
	)
	want := []model.ProjectTotal{
		{ProjectID: "other", ProposedSeconds: 1798},
		{ProjectID: "prj-mc", ProposedSeconds: 120},
		{ProjectID: "prj-oci", ProposedSeconds: 1680},
	}
	if dm.Totals.ProposedSeconds != 3598 || !reflect.DeepEqual(dm.Totals.ByProject, want) {
		t.Fatalf("fractional split totals: %+v", dm.Totals)
	}
}

func TestClientPrecedencePreservesOrdinaryCellWinner(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Meetings[0].End = at("15:08:00")
	in.Interactions = nil
	in.Turns = in.Turns[:2]
	client, other := &in.Turns[1], &in.Turns[0]
	clientEnd := at("15:04:00")
	client.PromptAt, client.Segments[0].At, client.EndedAt = at("15:03:00"), at("15:03:00"), &clientEnd
	otherEnd := at("15:12:00")
	other.PromptAt, other.Segments[0].At, other.EndedAt = at("15:09:00"), at("15:09:00"), &otherEnd
	for i, r := range in.Rules {
		if r.Match.Value == other.Segments[0].RepoID {
			in.Rules[i].Then.ProjectID = "other"
		}
	}
	s.Conflicts.PreferClient = false
	checkBlocks(t, Propose(day, time.UTC, in, s), wantBlock{"prj-oci", "15:00:00", "15:15:00"})
	s.Conflicts.PreferClient = true
	checkBlocks(t, Propose(day, time.UTC, in, s),
		wantBlock{"prj-oci", "15:00:00", "15:03:00"},
		wantBlock{"prj-mc", "15:03:00", "15:04:00"},
		wantBlock{"prj-oci", "15:04:00", "15:15:00"})
}

func TestClientPrecedenceFractionalUnion(t *testing.T) {
	in, s := clientDay(t)
	in.Meetings = in.Meetings[:1]
	in.Interactions = nil
	template := in.Turns[1]
	in.Turns = nil
	for i, span := range [][2]string{{"15:01:00.750", "15:02:02.250"}, {"15:20:00.750", "15:21:02.250"}} {
		turn := template
		turn.Segments = slices.Clone(turn.Segments)
		turn.SessionID = fmt.Sprintf("client-%d", i)
		start, end := at(span[0]), at(span[1])
		turn.PromptAt, turn.Segments[0].At, turn.EndedAt = start, start, &end
		in.Turns = append(in.Turns, turn)
	}
	dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	want := []model.ProjectTotal{{ProjectID: "prj-mc", ProposedSeconds: 123}, {ProjectID: "prj-oci", ProposedSeconds: 1677}}
	var clientEvidence int64
	for _, p := range dm.Proposals {
		if p.Key.ProjectID == "prj-mc" {
			for _, e := range p.Evidence {
				clientEvidence += e.Seconds
			}
		}
	}
	if clientEvidence != 123 {
		t.Errorf("client evidence = %d seconds, want 123", clientEvidence)
	}
	if dm.Totals.ProposedSeconds != 1800 || !reflect.DeepEqual(dm.Totals.ByProject, want) {
		t.Fatalf("two 61.5-second intervals: got %+v, want %+v", dm.Totals, want)
	}
}

func TestClientPrecedenceLeavesUnrelatedWinningTimeIntact(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings[0].Start = at("15:12:00")
	in.Meetings[1].Start, in.Meetings[1].End = at("15:33:00"), at("15:42:00")
	in.Interactions = nil
	in.Turns = in.Turns[:2]
	other, client := &in.Turns[0], &in.Turns[1]
	other.PromptAt, other.Segments[0].At, other.EndedAt = at("15:00:00"), at("15:00:00"), &in.Meetings[0].Start
	clientEnd := at("15:17:00")
	client.PromptAt, client.Segments[0].At, client.EndedAt = at("15:14:00"), at("15:14:00"), &clientEnd
	for i, r := range in.Rules {
		if r.Match.Value == other.Segments[0].RepoID {
			in.Rules[i].Then.ProjectID = "other"
		}
	}

	s.Conflicts.PreferClient = false
	base := Propose(day, time.UTC, in, s)
	checkBlocks(t, base, wantBlock{"other", "15:00:00", "15:15:00"},
		wantBlock{"prj-oci", "15:15:00", "15:30:00"}, wantBlock{"prj-mc", "15:30:00", "15:45:00"})
	s.Conflicts.PreferClient = true
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"other", "15:00:00", "15:15:00"},
		wantBlock{"prj-mc", "15:15:00", "15:17:00"}, wantBlock{"prj-oci", "15:17:00", "15:30:00"},
		wantBlock{"prj-mc", "15:30:00", "15:45:00"})
	if !reflect.DeepEqual(base.Proposals[2], dm.Proposals[3]) {
		t.Fatalf("proposal outside the contest changed: %+v, want %+v", dm.Proposals[3], base.Proposals[2])
	}

	// The other project owns the entire first cell. Keep the ordinary card
	// when the client has no whole second left beyond that reservation.
	client.PromptAt, client.Segments[0].At = at("15:13:00"), at("15:13:00")
	for _, tc := range []struct{ name, end string }{
		{"fully reserved", "15:14:00"},
		{"half a second left", "15:15:00.500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientEnd = at(tc.end)
			checkOrdinaryContest(t, in, s)
		})
	}
}

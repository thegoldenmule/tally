package engine

import (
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
	if dm.InputsHash == on || len(dm.Conflicts) != 2 || len(dm.Conflicts[0].Candidates) != 3 || dm.Conflicts[0].Candidates[2].Seconds != 120 {
		t.Fatalf("disabled precedence should restore the legacy claims and change the hash: %+v", dm.Conflicts)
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

// Reviewing one suggestion at a time must converge on the original split.
func TestClientPrecedenceAfterAccept(t *testing.T) {
	for _, mode := range []model.ParallelAttribution{model.AttributionLastPrompt, model.AttributionSplitEven} {
		t.Run(string(mode), func(t *testing.T) {
			in, s := clientDay(t)
			day := model.MustParseLocalDate("2026-11-03")
			s.ParallelAttribution = mode
			before := Propose(day, time.UTC, in, s)
			accepted := before.Proposals[1]
			if accepted.Key.ProjectID != "prj-mc" {
				t.Fatalf("expected client coding block: %+v", accepted)
			}
			in.Entries = []model.Entry{{ID: "accepted", Start: accepted.Start, End: accepted.End, ProjectID: accepted.Key.ProjectID, Billable: true}}
			after := Propose(day, time.UTC, in, s)
			if len(after.Conflicts) != 0 || len(after.Proposals) != len(before.Proposals)-1 {
				t.Fatalf("after accepting: %+v %+v", after.Conflicts, after.Proposals)
			}
			for _, p := range after.Proposals {
				if !slices.ContainsFunc(before.Proposals, func(prev model.Proposal) bool { return prev.ID == p.ID }) {
					t.Errorf("unexpected proposal after accepting %s: %+v", accepted.ID, p)
				}
			}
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
	if len(dm.Conflicts) != 2 || len(dm.Conflicts[0].Candidates) != 3 || !dm.Conflicts[0].End.Equal(at("15:30:00")) {
		t.Fatalf("competing client keys: %+v", dm.Conflicts)
	}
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
			if len(dm.Conflicts) < 2 || dm.Proposals[0].End != at("15:30:00") {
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
		in.Rules = append(in.Rules, rule("client/"+title, 100, model.MatchCalendarTitleRegex, title, "prj-oci", title))
	}
	in.Turns = in.Turns[:2]
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 {
		t.Fatalf("settled concurrent meetings: %+v", dm.Conflicts)
	}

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
	for _, policy := range []model.MeetingPrecedence{model.MeetingOverClaude, model.ClaudeOverMeeting, model.MeetingConflict} {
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
	in.Meetings = in.Meetings[1:] // Mastercard DSU already wins under ordinary precedence.
	s.Conflicts.PreferClient = false
	base := Propose(day, time.UTC, in, s)
	if len(base.Conflicts) != 1 {
		t.Fatalf("expected the DSU conflict: %+v", base.Conflicts)
	}
	for _, ignored := range [][]string{nil, {base.Conflicts[0].ID}} {
		in.IgnoredConflictIDs = ignored
		s.Conflicts.PreferClient = false
		off := Propose(day, time.UTC, in, s)
		s.Conflicts.PreferClient = true
		on := Propose(day, time.UTC, in, s)
		different := !reflect.DeepEqual(on.Proposals, off.Proposals) || !reflect.DeepEqual(on.Conflicts, off.Conflicts)
		if different != (len(ignored) == 0) || different != (on.InputsHash != off.InputsHash) || InputsHash(day, time.UTC, in, s) != on.InputsHash {
			t.Errorf("ignore %v: result changed %v, hash on %s off %s", ignored, different, on.InputsHash, off.InputsHash)
		}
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

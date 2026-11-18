package engine

import (
	"path/filepath"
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
			checkBlocks(t, dm, wantBlock{"prj-nw", "15:00:00", "15:07:00"}, wantBlock{"prj-ini", "15:07:00", "15:09:00"}, wantBlock{"prj-nw", "15:09:00", "15:30:00"}, wantBlock{"prj-ini", "16:30:00", "17:00:00"})
			if len(dm.Conflicts) != 0 || dm.Proposals[1].Evidence[0].Kind != model.EvidenceTurn || dm.Proposals[1].Evidence[0].Seconds != 120 || dm.Proposals[3].Evidence[0].Kind != model.EvidenceMeeting {
				t.Fatalf("unexpected conflicts or attribution: %+v, %+v", dm.Conflicts, dm.Proposals)
			}
		})
	}
	s.MeetingPrecedence = model.MeetingOverClaude
	on := InputsHash(day, time.UTC, in, s)
	s.Conflicts.PreferClient = false
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-nw", "15:00:00", "15:30:00"}, wantBlock{"prj-ini", "16:30:00", "17:00:00"})
	if dm.InputsHash == on || len(dm.Conflicts) != 2 || len(dm.Conflicts[0].Candidates) != 3 || dm.Conflicts[0].Candidates[2].Seconds != 120 {
		t.Fatalf("disabled precedence should restore the legacy claims and change the hash: %+v", dm.Conflicts)
	}
}

func TestClientPrecedencePinnedAndWeighted(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	in.Entries = []model.Entry{{ID: "pinned", Start: at("15:07:15"), End: at("15:07:45")}}
	in.GapMarks = []model.GapMark{{GapID: "break", Start: at("15:08:10"), End: at("15:08:50")}}
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-nw", "15:00:00", "15:07:00"}, wantBlock{"prj-ini", "15:07:00", "15:07:15"}, wantBlock{"prj-ini", "15:07:45", "15:08:10"}, wantBlock{"prj-ini", "15:08:50", "15:09:00"}, wantBlock{"prj-nw", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 || dm.Totals.EntrySeconds != 30 || dm.Totals.MarkedSeconds != 40 {
		t.Fatalf("pinned time: %+v %+v", dm.Totals, dm.Conflicts)
	}
	in.Entries, in.GapMarks = nil, nil
	s.ParallelAttribution = model.AttributionSplitEven
	dm = Propose(day, time.UTC, in, s)
	var clientSeconds int64
	for _, p := range dm.Proposals {
		if p.Key.ProjectID == "prj-ini" {
			if p.Start.Before(at("15:07:00")) || p.End.After(at("15:09:00")) {
				t.Fatalf("client outside attention: %+v", p)
			}
			clientSeconds += int64(p.End.Sub(p.Start) / time.Second)
		}
	}
	if clientSeconds != 60 || dm.Totals.ProposedSeconds != 1800 || len(dm.Conflicts) != 0 {
		t.Fatalf("weighted coverage: client %d, total %+v, conflicts %+v", clientSeconds, dm.Totals, dm.Conflicts)
	}
}

// Reviewing one suggestion at a time must converge on the original split.
// In particular, accepting a weighted client share cannot create another one.
func TestClientPrecedenceAfterAccept(t *testing.T) {
	for _, mode := range []model.ParallelAttribution{model.AttributionLastPrompt, model.AttributionSplitEven} {
		t.Run(string(mode), func(t *testing.T) {
			in, s := clientDay(t)
			day := model.MustParseLocalDate("2026-11-03")
			s.ParallelAttribution = mode
			before := Propose(day, time.UTC, in, s)
			accepted := before.Proposals[1]
			if accepted.Key.ProjectID != "prj-ini" {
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
		if r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-nw" {
			r.Then.ProjectID = "prj-ini"
			r.Then.TaskID = "second-task"
		}
	}
	dm := Propose(day, time.UTC, in, s)
	if len(dm.Conflicts) != 2 || len(dm.Conflicts[0].Candidates) != 3 || !dm.Conflicts[0].End.Equal(at("15:30:00")) {
		t.Fatalf("competing client keys: %+v", dm.Conflicts)
	}
	if dm.Proposals[0].Key.ProjectID != "prj-nw" {
		t.Fatal("ambiguous contest should follow meeting precedence")
	}

	in, s = clientDay(t)
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool { return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-nw" })
	dm = Propose(day, time.UTC, in, s)
	if len(dm.Conflicts) != 3 {
		t.Fatalf("want two residual unmapped ranges and the DSU conflict: %+v", dm.Conflicts)
	}
	for i, w := range [][2]string{{"15:02:00", "15:07:00"}, {"15:09:00", "15:14:00"}, {"16:30:00", "17:00:00"}} {
		c := dm.Conflicts[i]
		if c.Kind != model.ConflictMultitasking || !c.Start.Equal(at(w[0])) || !c.End.Equal(at(w[1])) || !slices.ContainsFunc(c.Candidates, func(cc model.ConflictCandidate) bool { return cc.Key.ProjectID == "" }) {
			t.Errorf("unmapped range %d: %+v", i, c)
		}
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
					if in.Rules[i].Then.ProjectID == "prj-ini" {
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
	second := meeting("internal-sync", "Internal sync", "2026-11-03T15:07:00Z", "2026-11-03T15:09:00Z", nil)
	in.Meetings = append(in.Meetings, second)
	in.Rules = append(in.Rules, rule("client/concurrent", 100, model.MatchCalendarTitleRegex, "Internal sync", "prj-nw", "different-task"))
	dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	if len(dm.Conflicts) != 0 || len(dm.Proposals) != 4 || dm.Proposals[1].Key.ProjectID != "prj-ini" || dm.Proposals[1].End.Sub(dm.Proposals[1].Start) != 2*time.Minute {
		t.Fatalf("single client across concurrent internal meetings: %+v, %+v", dm.Conflicts, dm.Proposals)
	}
}

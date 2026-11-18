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

func TestClientPrecedencePinnedAndWeighted(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	in.Entries = []model.Entry{{ID: "pinned", Start: at("15:07:15"), End: at("15:07:45")}}
	in.GapMarks = []model.GapMark{{GapID: "break", Start: at("15:08:10"), End: at("15:08:50")}}
	dm := Propose(day, time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:07:15"}, wantBlock{"prj-mc", "15:07:45", "15:08:10"}, wantBlock{"prj-mc", "15:08:50", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 || dm.Totals.EntrySeconds != 30 || dm.Totals.MarkedSeconds != 40 {
		t.Fatalf("pinned time: %+v %+v", dm.Totals, dm.Conflicts)
	}
	in.Entries, in.GapMarks = nil, nil
	s.ParallelAttribution = model.AttributionSplitEven
	dm = Propose(day, time.UTC, in, s)
	var clientSeconds int64
	for _, p := range dm.Proposals {
		if p.Key.ProjectID == "prj-mc" {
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

	in, s = clientDay(t)
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool { return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci" })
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
	second := meeting("internal-sync", "Internal sync", "2026-11-03T15:07:00Z", "2026-11-03T15:09:00Z", nil)
	in.Meetings = append(in.Meetings, second)
	in.Rules = append(in.Rules, rule("client/concurrent", 100, model.MatchCalendarTitleRegex, "Internal sync", "prj-oci", "different-task"))
	dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	if len(dm.Conflicts) != 0 || len(dm.Proposals) != 4 || dm.Proposals[1].Key.ProjectID != "prj-mc" || dm.Proposals[1].End.Sub(dm.Proposals[1].Start) != 2*time.Minute {
		t.Fatalf("single client across concurrent internal meetings: %+v, %+v", dm.Conflicts, dm.Proposals)
	}
}

func TestClientPrecedenceUnmappedShare(t *testing.T) {
	in, s := clientDay(t)
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	in.Interactions = nil
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool {
		return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci"
	})
	mt := in.Meetings[0]
	for i := range in.Turns {
		turn := &in.Turns[i]
		turn.PromptAt, turn.LastHeartbeatAt, turn.Segments[0].At = mt.Start, mt.Start, mt.Start
		turn.EndedAt = &mt.End
	}
	s.ParallelAttribution = model.AttributionSplitEven
	for _, policy := range []model.MeetingPrecedence{model.MeetingOverClaude, model.ClaudeOverMeeting, model.MeetingConflict} {
		t.Run(string(policy), func(t *testing.T) {
			s.MeetingPrecedence = policy
			dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
			want := []wantBlock{{"prj-mc", "15:00:00", "15:15:00"}}
			if policy != model.MeetingConflict {
				project := ""
				if policy == model.MeetingOverClaude {
					project = "prj-oci"
				}
				want = append(want, wantBlock{project, "15:15:00", "15:30:00"})
			}
			checkBlocks(t, dm, want...)
			found := false
			for _, c := range dm.Conflicts {
				if c.Kind == model.ConflictMultitasking {
					found = true
					if !c.Start.Equal(at("15:15:00")) || !c.End.Equal(mt.End) || len(c.Candidates) != 2 ||
						c.Candidates[1].Key.ProjectID != "" || c.Candidates[1].Seconds != 900 {
						t.Errorf("unmapped dispute: %+v", c)
					}
				}
			}
			if !found {
				t.Error("missing unmapped dispute")
			}
		})
	}
}

func TestClientPrecedenceDuplicateOccurrences(t *testing.T) {
	in, s := clientDay(t)
	unmapped := in.Turns[0]
	in.Turns = in.Turns[1:2]
	duplicate := in.Meetings[0]
	duplicate.OccurrenceKey += "-duplicate"
	in.Meetings = []model.CalendarOccurrence{in.Meetings[0], duplicate}
	dm := Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	checkBlocks(t, dm, wantBlock{"prj-oci", "15:00:00", "15:07:00"}, wantBlock{"prj-mc", "15:07:00", "15:09:00"}, wantBlock{"prj-oci", "15:09:00", "15:30:00"})
	if len(dm.Conflicts) != 0 {
		t.Fatalf("duplicate occurrence can reclaim settled time: %+v", dm.Conflicts)
	}

	// A partially overlapping duplicate still offers its own unresolved
	// time. Its action must stop at the client block on both sides.
	s.MeetingPrecedence = model.MeetingConflict
	in.Meetings[1].Start, in.Meetings[1].End = at("15:06:00"), at("15:12:00")
	in.Turns = append(in.Turns, unmapped)
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool {
		return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci"
	})
	dm = Propose(model.MustParseLocalDate("2026-11-03"), time.UTC, in, s)
	var duplicateRanges []model.Interval
	for _, c := range dm.Conflicts {
		if slices.Contains(c.OccurrenceKeys, duplicate.OccurrenceKey) {
			duplicateRanges = append(duplicateRanges, model.Interval{Start: c.Start, End: c.End})
		}
	}
	want := []model.Interval{{Start: at("15:06:00"), End: at("15:07:00")}, {Start: at("15:09:00"), End: at("15:12:00")}}
	if !slices.Equal(duplicateRanges, want) {
		t.Fatalf("duplicate disputes: got %v, want %v", duplicateRanges, want)
	}
}

func TestClientPrecedencePreservesIgnoredContest(t *testing.T) {
	in, s := clientDay(t)
	day := model.MustParseLocalDate("2026-11-03")
	in.Meetings = in.Meetings[:1]
	in.Turns = in.Turns[:2]
	in.Rules = slices.DeleteFunc(in.Rules, func(r model.Rule) bool {
		return r.Match.Kind == model.MatchRepo && r.Then.ProjectID == "prj-oci"
	})
	for i, stop := range []time.Time{at("15:07:00"), at("15:14:00")} {
		// Ending before the client prompt leaves one disputed range. A turn
		// that continues past the client prompt leaves a range on each side.
		wantRanges := i + 1
		in.Turns[0].EndedAt = &stop
		in.IgnoredConflictIDs = nil
		s.Conflicts.PreferClient = false
		old := Propose(day, time.UTC, in, s).Conflicts
		if len(old) != 1 {
			t.Fatalf("original contest: %+v", old)
		}
		s.Conflicts.PreferClient = true
		narrow := Propose(day, time.UTC, in, s).Conflicts
		if len(narrow) != wantRanges || narrow[0].ID != old[0].ID || narrow[0].End != at("15:07:00") || len(narrow[0].Candidates) != 2 {
			t.Fatalf("want %d ranges and original id %s, got %+v", wantRanges, old[0].ID, narrow)
		}
		// Reviews opened with range-based IDs could ignore just the first card.
		first := narrow[0]
		refs := slices.Concat(first.SessionIDs, first.OccurrenceKeys)
		for _, candidate := range first.Candidates {
			refs = append(refs, "key:"+keyString(candidate.Key))
		}
		in.IgnoredConflictIDs = []string{ConflictID(first.Kind, first.Start, first.End, refs)}
		if got := Propose(day, time.UTC, in, s).Conflicts; len(got) != wantRanges-1 {
			t.Errorf("range-specific Ignore hid the wrong cards: %+v", got)
		}
		in.IgnoredConflictIDs = []string{old[0].ID}
		if got := Propose(day, time.UTC, in, s).Conflicts; len(got) != 0 {
			t.Errorf("ignored contest reappeared at %s: %+v", stop, got)
		}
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

package engine

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// Regression tests for the review of PR #11.

var reviewDay = model.MustParseLocalDate("2026-11-03")

func reviewSettings() model.Settings {
	s := model.DefaultSettings(model.UpdateSourceOff)
	s.Timezone = "UTC"
	s.MaxUnattendedTurn = model.Duration(4 * time.Hour)
	return s
}

// stopTurn is a turn of session sid, in root, that ends with a Stop.
func stopTurn(sid, pid, root, prompt, stop string) model.Turn {
	e := at(stop)
	return model.Turn{SessionID: sid, PromptID: pid, PromptAt: at(prompt), EndedAt: &e, EndKind: model.TurnEndStop, LastHeartbeatAt: e,
		Segments: []model.TurnSegment{{At: at(prompt), Cwd: root, RepoID: model.RepoIDForRoot(root), RepoRoot: root}}}
}

func promptsOf(turns ...model.Turn) []model.Interaction {
	var out []model.Interaction
	for _, t := range turns {
		out = append(out, model.Interaction{SessionID: t.SessionID, At: t.PromptAt, Kind: model.InteractionPrompt, PromptID: t.PromptID})
	}
	return out
}

func reviewRules() []model.Rule {
	return []model.Rule{
		{ID: "api", Priority: 100, Enabled: true, Match: model.RuleMatch{Kind: model.MatchRepo, Value: model.RepoIDForRoot(apiRoot)}, Then: model.RuleThen{ProjectID: "prj-api"}},
		{ID: "web", Priority: 100, Enabled: true, Match: model.RuleMatch{Kind: model.MatchRepo, Value: model.RepoIDForRoot(webRoot)}, Then: model.RuleThen{ProjectID: "prj-web"}},
	}
}

// Finding 1: on a tie in coverage, the key whose evidence starts earliest
// wins, even when both keys cover the whole cell (split_even).
func TestTieGoesToEarliestStartingEvidence(t *testing.T) {
	s := reviewSettings()
	s.ParallelAttribution = model.AttributionSplitEven
	s.LeadIn, s.TailAfterStop = 0, 0
	web := stopTurn("w", "w1", webRoot, "09:00:00", "10:00:00")
	api := stopTurn("a", "a1", apiRoot, "09:10:00", "10:00:00")
	in := model.Inputs{Turns: []model.Turn{web, api}, Interactions: promptsOf(web, api), Rules: reviewRules()}
	dm := Propose(reviewDay, time.UTC, in, s)
	var webIvs []intervals.Interval
	for _, p := range dm.Proposals {
		if p.Key.ProjectID == "prj-web" {
			webIvs = append(webIvs, intervals.New(p.Start, p.End))
		} else if p.Key.ProjectID == "prj-api" {
			t.Errorf("api won %v–%v; the earlier-starting web session must win the shared cells", p.Start, p.End)
		}
	}
	if got := intervals.Union(webIvs); len(got) != 1 || !got[0].Start.Equal(at("09:00:00")) || !got[0].End.Equal(at("10:00:00")) {
		t.Errorf("web proposals %v, want 09:00–10:00", got)
	}

	// The same for two overlapping meetings with different keys.
	m1 := model.CalendarOccurrence{OccurrenceKey: "zz-early", Start: at("09:00:00"), End: at("10:00:00"), Title: "Early", Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}
	m2 := model.CalendarOccurrence{OccurrenceKey: "aa-late", Start: at("09:10:00"), End: at("10:00:00"), Title: "Late", Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}
	rules := []model.Rule{
		{ID: "early", Priority: 10, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "^Early$"}, Then: model.RuleThen{ProjectID: "prj-z"}},
		{ID: "late", Priority: 10, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "^Late$"}, Then: model.RuleThen{ProjectID: "prj-a"}},
	}
	dm = Propose(reviewDay, time.UTC, model.Inputs{Meetings: []model.CalendarOccurrence{m2, m1}, Rules: rules}, s)
	for _, p := range dm.Proposals {
		if p.Key.ProjectID != "prj-z" {
			t.Errorf("meeting %s won %v–%v; the earlier meeting must win the shared cells", p.Key.ProjectID, p.Start, p.End)
		}
	}
}

// Finding 2: claims for multitasking must see every turn item, even when
// subtracting entries reorders them.
func TestMultitaskingClaimsSeeReorderedItems(t *testing.T) {
	s := reviewSettings()
	s.MeetingPrecedence = model.ClaudeOverMeeting // meeting_over_claude raises no card
	s.ParallelAttribution = model.AttributionSplitEven
	a := stopTurn("a", "a1", apiRoot, "09:02:00", "09:57:00") // 09:00–10:00
	b := stopTurn("b", "b1", apiRoot, "09:12:00", "09:47:00") // 09:10–09:50, prompted during the meeting
	in := model.Inputs{
		Turns: []model.Turn{a, b}, Interactions: promptsOf(a, b), Rules: reviewRules(),
		Meetings: []model.CalendarOccurrence{{OccurrenceKey: "m", Start: at("09:10:00"), End: at("09:20:00"), Title: "Sync",
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}},
		Entries: []model.Entry{
			{ID: "e1", Date: reviewDay, Start: at("09:00:00"), End: at("09:05:00")},
			{ID: "e2", Date: reviewDay, Start: at("09:15:00"), End: at("09:30:00")},
		},
	}
	dm := Propose(reviewDay, time.UTC, in, s)
	var turnSeconds int64
	found := false
	for _, c := range dm.Conflicts {
		if c.Kind != model.ConflictMultitasking {
			continue
		}
		found = true
		for _, cd := range c.Candidates {
			if cd.Source == model.EvidenceTurn {
				turnSeconds += cd.Seconds
			}
		}
	}
	// Free meeting time is 09:10–09:15; both sessions hold half of it.
	if !found || turnSeconds != 300 {
		t.Errorf("multitasking found=%v, Claude candidate seconds %d, want 300", found, turnSeconds)
	}
}

func TestMultitaskingCandidateIDsSurviveReordering(t *testing.T) {
	s := reviewSettings()
	s.MeetingPrecedence = model.ClaudeOverMeeting // meeting_over_claude raises no card
	s.LeadIn, s.TailAfterStop = 0, 0
	turn := stopTurn("session", "prompt", apiRoot, "09:00:00", "09:20:00")
	// Two separate non-repository lanes match the same directory rule and label.
	first := model.TurnSegment{At: turn.PromptAt, Cwd: "/work/one/api"}
	second := model.TurnSegment{At: at("09:15:00"), Cwd: "/work/two/api"}
	turn.Segments = []model.TurnSegment{first, second}
	in := model.Inputs{
		Turns: []model.Turn{turn},
		Rules: []model.Rule{{ID: "work", Enabled: true, Match: model.RuleMatch{Kind: model.MatchDir, Value: "/work"}, Then: model.RuleThen{ProjectID: "p"}}},
		Meetings: []model.CalendarOccurrence{{
			OccurrenceKey: "sync", Start: at("09:00:00"), End: at("09:20:00"), Title: "Sync",
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque,
		}},
	}
	getConflict := func() model.Conflict {
		for _, c := range Propose(reviewDay, time.UTC, in, s).Conflicts {
			if c.Kind == model.ConflictMultitasking && len(c.Candidates) == 3 {
				return c
			}
		}
		t.Fatal("want one meeting candidate and two activity claims")
		return model.Conflict{}
	}
	before := getConflict()
	a, b := before.Candidates[1], before.Candidates[2]
	if a.Key != b.Key || a.RuleID != b.RuleID || a.Label != b.Label || a.Refs[0] != b.Refs[0] {
		t.Fatalf("want matching displayed claims from the same turn: %+v / %+v", a, b)
	}
	if a.CandidateID == "" || b.CandidateID == "" || a.CandidateID == b.CandidateID {
		t.Fatalf("want distinct candidate IDs: %+v / %+v", a, b)
	}

	// Live capture moves the cwd transition and updates the turn ref. The same
	// mapping claims remain, but their relative coverage and order reverse.
	in.Turns[0].Segments[1].At = at("09:05:00")
	in.Turns[0].PromptID = "new-prompt-ref"
	after := getConflict()
	if before.ID != after.ID || before.Candidates[0].CandidateID == "" ||
		before.Candidates[0].CandidateID != after.Candidates[0].CandidateID ||
		a.CandidateID != after.Candidates[2].CandidateID || b.CandidateID != after.Candidates[1].CandidateID {
		t.Fatalf("candidate identities changed across recompute: %+v / %+v", before, after)
	}
	in.Meetings[0].OccurrenceKey = "other-sync"
	other := getConflict()
	if after.Candidates[0].CandidateID == other.Candidates[0].CandidateID {
		t.Fatal("a different meeting occurrence reused the meeting candidate ID")
	}
	if a.CandidateID != other.Candidates[2].CandidateID || b.CandidateID != other.Candidates[1].CandidateID {
		t.Fatal("the same coding lanes should retain their identities")
	}
}

func TestMultitaskingRoundsCoverageAfterGrouping(t *testing.T) {
	s := reviewSettings()
	s.MeetingPrecedence = model.ClaudeOverMeeting // meeting_over_claude raises no card
	s.LeadIn, s.TailAfterStop = 0, 0
	s.ParallelAttribution = model.AttributionSplitEven
	a := stopTurn("a", "1", apiRoot, "09:00:00", "09:00:01")
	b := stopTurn("b", "2", apiRoot, "09:00:00", "09:00:01")
	b.Segments[0].Cwd += "/src"
	c := stopTurn("c", "3", apiRoot, "09:00:00", "09:00:01")
	c.Segments[0].Branch = "other"
	d := stopTurn("d", "4", webRoot, "09:00:00", "09:00:01")
	in := model.Inputs{Turns: []model.Turn{a, b, c, d}, Rules: reviewRules(), Meetings: []model.CalendarOccurrence{{
		OccurrenceKey: "sync", Start: a.PromptAt, End: at("09:30:00"), Status: model.MeetingConfirmed,
	}}}
	// Main hashed all project keys, including d's quarter-second claim.
	const persistedID = "c-ce0dbcd6ab33cd6a93ca9028a1c1f396"
	for _, cf := range Propose(reviewDay, time.UTC, in, s).Conflicts {
		if cf.Kind == model.ConflictMultitasking {
			if cf.ID != persistedID {
				t.Errorf("multitasking ID = %s, want %s", cf.ID, persistedID)
			}
			if len(cf.Candidates) != 2 {
				t.Fatalf("expected meeting and merged checkout after rounding: %+v", cf.Candidates)
			}
			coding := cf.Candidates[1]
			if coding.Seconds != 1 || !slices.Equal(coding.Refs, []string{"a/1", "b/2"}) || !slices.Equal(cf.SessionIDs, []string{"a", "b", "c", "d"}) {
				t.Fatalf("lost coverage or provenance: %+v", cf)
			}
			in.IgnoredConflictIDs = []string{persistedID}
			for _, remaining := range Propose(reviewDay, time.UTC, in, s).Conflicts {
				if remaining.Kind == model.ConflictMultitasking {
					t.Fatalf("ignored conflict reappeared as %s", remaining.ID)
				}
			}
			return
		}
	}
	t.Fatal("missing multitasking conflict")
}

// Finding 3: a free piece of a winning cell that the winner does not cover
// is not proposed.
func TestNoEvidencelessPartialPiece(t *testing.T) {
	s := reviewSettings()
	s.TailAfterStop = 0
	tu := stopTurn("a", "a1", apiRoot, "09:12:00", "09:15:00") // engaged 09:10–09:15
	in := model.Inputs{Turns: []model.Turn{tu}, Interactions: promptsOf(tu), Rules: reviewRules(),
		Entries: []model.Entry{{ID: "e", Date: reviewDay, Start: at("09:05:00"), End: at("09:10:00")}}}
	dm := Propose(reviewDay, time.UTC, in, s)
	if len(dm.Proposals) != 1 || !dm.Proposals[0].Start.Equal(at("09:10:00")) || !dm.Proposals[0].End.Equal(at("09:15:00")) {
		for _, p := range dm.Proposals {
			t.Logf("proposal %v–%v evidence %v", p.Start, p.End, p.Evidence)
		}
		t.Fatalf("got %d proposals, want exactly 09:10–09:15", len(dm.Proposals))
	}
}

// A cap is evidence only. meeting_unmapped is not raised for time the
// user already covered with entries or gap marks.
func TestNoConflictsOnPinnedTime(t *testing.T) {
	s := reviewSettings()
	s.MaxUnattendedTurn = model.Duration(30 * time.Minute)
	tu := stopTurn("a", "a1", apiRoot, "13:02:00", "13:50:00") // capped: engaged 13:00–13:35
	in := model.Inputs{Turns: []model.Turn{tu}, Interactions: promptsOf(tu), Rules: reviewRules(),
		Meetings: []model.CalendarOccurrence{{OccurrenceKey: "m", Start: at("15:00:00"), End: at("15:30:00"), Title: "Unmapped",
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}}}
	kinds := func(dm model.DayModel) map[model.ConflictKind]int {
		k := map[model.ConflictKind]int{}
		for _, c := range dm.Conflicts {
			k[c.Kind]++
		}
		return k
	}
	if k := kinds(Propose(reviewDay, time.UTC, in, s)); k[model.ConflictUnattendedCap] != 0 || k[model.ConflictMeetingUnmapped] != 1 {
		t.Fatalf("without entries: %v", k)
	}
	in.Entries = []model.Entry{{ID: "e1", Date: reviewDay, Start: at("12:55:00"), End: at("13:40:00"), ProjectID: "prj-api"}}
	in.GapMarks = []model.GapMark{{GapID: "g", Date: reviewDay, Start: at("15:00:00"), End: at("15:30:00"), Kind: model.GapPersonal}}
	if k := kinds(Propose(reviewDay, time.UTC, in, s)); k[model.ConflictUnattendedCap] != 0 || k[model.ConflictMeetingUnmapped] != 0 {
		t.Errorf("pinned time still raises conflicts: %v", k)
	}
}

// Finding 6: ResolveZone never yields "Local".
func TestResolveZone(t *testing.T) {
	loc, err := ResolveZone("America/Chicago")
	if err != nil || loc.String() != "America/Chicago" {
		t.Fatalf("ResolveZone(America/Chicago) = %v, %v", loc, err)
	}
	if _, err := ResolveZone("Local"); err == nil {
		t.Error(`ResolveZone("Local") must fail`)
	}
	if _, err := ResolveZone("Not/AZone"); err == nil {
		t.Error("an unknown zone must fail")
	}
	for _, tz := range []string{"Asia/Kolkata", ":Asia/Kolkata", "/usr/share/zoneinfo/Asia/Kolkata"} {
		t.Setenv("TZ", tz)
		loc, err := ResolveZone(model.TimezoneSystem)
		if err != nil || loc.String() != "Asia/Kolkata" {
			t.Errorf("TZ=%s: ResolveZone(system) = %v, %v", tz, loc, err)
		}
	}
	t.Setenv("TZ", "")
	if loc, err := ResolveZone(""); err != nil && !errors.Is(err, ErrSystemZoneUnknown) || err == nil && loc.String() == "Local" {
		t.Errorf("ResolveZone(system) without TZ = %v, %v", loc, err)
	}
}

// Nit: an average cell coverage of exactly 0.8 is high confidence.
func TestConfidenceAtExactlyPointEight(t *testing.T) {
	free := 15 * time.Minute
	unit := int64(free) * fullWeight / 10 // a tenth of the cell
	r := &run{cells: []cellInfo{{freeLen: free, winUnits: 7 * unit}, {freeLen: free, winUnits: 9 * unit}}}
	p := &prop{cells: []int{0, 1}}
	out := model.Proposal{Key: model.ProjectKey{ProjectID: "p"}, ConflictIDs: []string{}}
	if got := r.confidenceOf(p, out, 1, 0, false); got != model.ConfidenceHigh {
		t.Errorf("average 0.8 gives %s, want high", got)
	}
	r.cells[1].winUnits--
	if got := r.confidenceOf(p, out, 1, 0, false); got != model.ConfidenceMedium {
		t.Errorf("just under 0.8 gives %s, want medium", got)
	}
}

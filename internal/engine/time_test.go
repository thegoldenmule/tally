package engine

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// Phase 5 time correctness (WP P5-time): the engine across DST transitions,
// odd offsets, the date line, historical offset changes, midnight, leap days
// and clock skew.

// timeDays pairs zones with the local dates that stress them.
var timeDays = []struct {
	zone  string
	dates []string
}{
	// DST spring-forward (23 h) and fall-back (25 h).
	{"America/Chicago", []string{"2026-03-08", "2026-11-01", "2028-02-29"}},
	{"Europe/London", []string{"2026-03-29", "2026-10-25", "2026-12-31", "2027-01-01"}},
	// 30-minute DST: 23.5 h and 24.5 h days.
	{"Australia/Lord_Howe", []string{"2026-04-05", "2026-10-04"}},
	// Half-hour and 45-minute offsets.
	{"Asia/Kolkata", []string{"2026-11-03", "2028-02-29"}},
	{"Asia/Kathmandu", []string{"2026-11-03", "2100-02-28", "2100-03-01"}},
	{"Australia/Eucla", []string{"2026-11-03"}},
	// UTC+14 and UTC−12 (the two sides of the date line); Kiritimati skipped
	// 1994-12-31 when it moved from −10 to +14.
	{"Pacific/Kiritimati", []string{"2026-11-03", "1994-12-30", "1994-12-31", "1995-01-01"}},
	{"Etc/GMT+12", []string{"2026-11-03", "2026-12-31"}},
	// Samoa skipped 2011-12-30 (−10 to +14).
	{"Pacific/Apia", []string{"2011-12-29", "2011-12-30", "2011-12-31"}},
	// Moscow moved to permanent +4 in 2011 and back to +3 (a 25 h day) in 2014.
	{"Europe/Moscow", []string{"2011-03-27", "2014-10-26"}},
	// Santiago's DST jump skips midnight.
	{"America/Santiago", []string{"2026-09-06", "2026-04-05"}},
}

// TestTimeMatrixProperties runs random days in every zone and date above
// through the engine and checks the PLAN.md §16 properties (proposal edges
// on grid lines or entry edges, nothing outside the day, no overlap with
// entries, totals within the day) and determinism.
func TestTimeMatrixProperties(t *testing.T) {
	n := 0
	for _, zd := range timeDays {
		loc := mustLoc(t, zd.zone)
		for _, ds := range zd.dates {
			date := model.MustParseLocalDate(ds)
			for i := 0; i < 12; i++ {
				rng := rand.New(rand.NewPCG(uint64(i), uint64(n)))
				n++
				s := model.DefaultSettings(model.UpdateSourceOff)
				s.GridMinutes = model.GridMinuteOptions[rng.IntN(len(model.GridMinuteOptions))]
				s.ParallelAttribution = []model.ParallelAttribution{model.AttributionLastPrompt, model.AttributionSplitEven, model.AttributionLongest}[rng.IntN(3)]
				s.MeetingPrecedence = []model.MeetingPrecedence{model.MeetingOverClaude, model.ClaudeOverMeeting, model.MeetingConflict}[rng.IntN(3)]
				every := []model.ClockRange{{Start: "00:00", End: "24:00"}}
				s.WorkHours = model.WorkHours{Mon: every, Tue: every, Wed: every, Thu: every, Fri: every, Sat: every, Sun: every}
				s.Timezone = zd.zone
				in := randomInputs(rng, date, loc, 1+rng.IntN(4), 2+rng.IntN(20))
				l := loaded{sc: scenario{Name: fmt.Sprintf("%s/%s/%d", zd.zone, ds, i), Date: date, Timezone: zd.zone}, loc: loc, in: in, settings: s}
				dm := Propose(date, loc, in, s)
				if err := checkProperties(l, dm); err != nil {
					t.Errorf("%s: %v", l.sc.Name, err)
				}
				if dm.Timezone != zd.zone {
					t.Errorf("%s: timezone %q", l.sc.Name, dm.Timezone)
				}
				day := intervals.DayBounds(date, loc)
				if !dm.Start.Equal(day.Start) || !dm.End.Equal(day.End) {
					t.Errorf("%s: day %v–%v, want %v–%v", l.sc.Name, dm.Start, dm.End, day.Start, day.End)
				}
				// Work hours 00:00–24:00 cover exactly the local day, whatever its length.
				if intervals.Len(day) > 0 && (len(dm.WorkHours) != 1 || !dm.WorkHours[0].Start.Equal(day.Start) || !dm.WorkHours[0].End.Equal(day.End)) {
					t.Errorf("%s: work hours %v, want the whole day %v", l.sc.Name, dm.WorkHours, day)
				}
				if again := Propose(date, loc, shuffled(in, rng), s); !bytes.Equal(marshal(t, dm), marshal(t, again)) {
					t.Errorf("%s: not deterministic", l.sc.Name)
				}
			}
		}
	}
}

// TestSkippedDayIsEmpty: a local date that does not exist in the zone
// (Samoa 2011-12-30, Kiritimati 1994-12-31) is an empty day: no cells,
// proposals, gaps or work hours, even with activity around it.
func TestSkippedDayIsEmpty(t *testing.T) {
	for _, c := range []struct{ zone, date string }{{"Pacific/Apia", "2011-12-30"}, {"Pacific/Kiritimati", "1994-12-31"}} {
		loc := mustLoc(t, c.zone)
		date := model.MustParseLocalDate(c.date)
		day := intervals.DayBounds(date, loc)
		if !intervals.Empty(day) {
			t.Fatalf("%s %s: day %v is not empty", c.zone, c.date, day)
		}
		s := reviewSettings()
		s.WorkHours.Fri = []model.ClockRange{{Start: "00:00", End: "24:00"}}
		s.WorkHours.Sat = s.WorkHours.Fri
		tu := model.Turn{SessionID: "s", PromptID: "p", PromptAt: day.Start.Add(-20 * time.Minute), LastHeartbeatAt: day.Start.Add(20 * time.Minute),
			Segments: []model.TurnSegment{{At: day.Start.Add(-20 * time.Minute), Cwd: apiRoot, RepoID: model.RepoIDForRoot(apiRoot), RepoRoot: apiRoot}}}
		dm := Propose(date, loc, model.Inputs{Turns: []model.Turn{tu}, Interactions: promptsOf(tu), Rules: reviewRules()}, s)
		if len(dm.Proposals)+len(dm.Gaps)+len(dm.WorkHours) != 0 || dm.Totals.ProposedSeconds != 0 {
			t.Errorf("%s %s: proposals %d gaps %d work %v", c.zone, c.date, len(dm.Proposals), len(dm.Gaps), dm.WorkHours)
		}
	}
}

// localAt is the instant of a wall-clock time in loc; for a repeated time
// second selects the later occurrence (time.Date may return either).
func localAt(t *testing.T, loc *time.Location, date string, hh, mm int, second bool) time.Time {
	t.Helper()
	d := model.MustParseLocalDate(date)
	x := time.Date(d.Year, d.Month, d.Day, hh, mm, 0, 0, loc)
	var hits []time.Time
	for _, c := range []time.Time{x.Add(-time.Hour), x.Add(-30 * time.Minute), x, x.Add(30 * time.Minute), x.Add(time.Hour)} {
		if l := c.In(loc); l.Hour() == hh && l.Minute() == mm && model.DateOf(l) == d {
			hits = append(hits, c.UTC())
		}
	}
	if len(hits) == 0 {
		t.Fatalf("%s %02d:%02d does not exist in %s", date, hh, mm, loc)
	}
	if second {
		if len(hits) < 2 {
			t.Fatalf("%s %02d:%02d is not repeated in %s", date, hh, mm, loc)
		}
		return hits[1]
	}
	return hits[0]
}

// TestDSTDayTotals: an entry or a turn across the skipped or repeated hour
// counts real elapsed time, cells follow the wall clock, and the day and its
// work hours are 23 or 25 hours long.
func TestDSTDayTotals(t *testing.T) {
	type tc struct {
		zone, date string
		dayHours   float64
		// an entry from (h1:m1) to (h2:m2, second occurrence if rep) lasting want
		h1, m1, h2, m2 int
		rep            bool
		want           time.Duration
	}
	cases := []tc{
		{"America/Chicago", "2026-03-08", 23, 1, 30, 3, 30, false, time.Hour},              // 01:30 CST–03:30 CDT
		{"America/Chicago", "2026-11-01", 25, 0, 30, 1, 30, true, 2 * time.Hour},           // 00:30 CDT–01:30 CST
		{"Europe/London", "2026-03-29", 23, 0, 30, 2, 30, false, time.Hour},                // 00:30 GMT–02:30 BST
		{"Europe/London", "2026-10-25", 25, 0, 30, 1, 30, true, 2 * time.Hour},             // 00:30 BST–01:30 GMT
		{"Australia/Lord_Howe", "2026-10-04", 23.5, 1, 45, 2, 45, false, 30 * time.Minute}, // 02:00→02:30
		{"Australia/Lord_Howe", "2026-04-05", 24.5, 1, 0, 1, 45, true, 75 * time.Minute},   // 01:30–02:00 repeats
	}
	for _, c := range cases {
		loc := mustLoc(t, c.zone)
		date := model.MustParseLocalDate(c.date)
		day := intervals.DayBounds(date, loc)
		if got := intervals.Len(day).Hours(); got != c.dayHours {
			t.Errorf("%s %s: day is %vh, want %vh", c.zone, c.date, got, c.dayHours)
		}
		s := reviewSettings()
		s.Timezone = c.zone
		s.WorkHours.Sun = []model.ClockRange{{Start: "00:00", End: "24:00"}}
		start := localAt(t, loc, c.date, c.h1, c.m1, false)
		end := localAt(t, loc, c.date, c.h2, c.m2, c.rep)
		e := model.Entry{ID: "e", Version: 1, Date: date, Start: start, End: end, ProjectID: "prj-api", Origin: model.OriginUser}
		dm := Propose(date, loc, model.Inputs{Entries: []model.Entry{e}}, s)
		if got := time.Duration(dm.Totals.EntrySeconds) * time.Second; got != c.want {
			t.Errorf("%s %s: entry counts %v, want %v", c.zone, c.date, got, c.want)
		}
		if got := intervals.Total(dm.WorkHours); got != intervals.Len(day) {
			t.Errorf("%s %s: work hours %v, want %v", c.zone, c.date, got, intervals.Len(day))
		}
		// Gaps fill the rest of the work day exactly.
		if got := time.Duration(dm.Totals.GapSeconds)*time.Second + c.want; got != intervals.Len(day) {
			t.Errorf("%s %s: gaps + entry = %v, want %v", c.zone, c.date, got, intervals.Len(day))
		}
		// The same span as a turn becomes proposals of the same real length
		// (grid 15 divides every edge used above).
		s.LeadIn, s.TailAfterStop = 0, 0
		stop := end
		tu := model.Turn{SessionID: "s", PromptID: "p", PromptAt: start, EndedAt: &stop, EndKind: model.TurnEndStop, LastHeartbeatAt: stop,
			Segments: []model.TurnSegment{{At: start, Cwd: apiRoot, RepoID: model.RepoIDForRoot(apiRoot), RepoRoot: apiRoot}}}
		dm = Propose(date, loc, model.Inputs{Turns: []model.Turn{tu}, Interactions: promptsOf(tu), Rules: reviewRules()}, s)
		if got := time.Duration(dm.Totals.ProposedSeconds) * time.Second; got != c.want {
			t.Errorf("%s %s: turn proposes %v, want %v (%d proposals)", c.zone, c.date, got, c.want, len(dm.Proposals))
		}
		for _, p := range dm.Proposals {
			for _, edge := range []time.Time{p.Start, p.End} {
				if w := edge.In(loc); w.Minute()%15 != 0 || w.Second() != 0 {
					t.Errorf("%s %s: proposal edge %v is off the wall-clock grid", c.zone, c.date, w)
				}
			}
		}
	}
}

// TestOddOffsetWorkHours: work hours and grid lines follow the local wall
// clock in zones with half-hour and 45-minute offsets and at UTC+14/−12.
func TestOddOffsetWorkHours(t *testing.T) {
	cases := map[string]string{ // zone → 08:00 local on 2026-11-03 (a Tuesday) in UTC
		"Asia/Kolkata":       "2026-11-03T02:30:00Z",
		"Asia/Kathmandu":     "2026-11-03T02:15:00Z",
		"Australia/Eucla":    "2026-11-02T23:15:00Z",
		"Pacific/Kiritimati": "2026-11-02T18:00:00Z",
		"Etc/GMT+12":         "2026-11-03T20:00:00Z",
		"Pacific/Chatham":    "2026-11-02T18:15:00Z", // +13:45 in southern summer
	}
	for zone, want := range cases {
		loc := mustLoc(t, zone)
		s := reviewSettings()
		dm := Propose(reviewDay, loc, model.Inputs{}, s)
		if len(dm.WorkHours) != 1 || !dm.WorkHours[0].Start.Equal(ts3(want)) || dm.WorkHours[0].End.Sub(dm.WorkHours[0].Start) != 10*time.Hour {
			t.Errorf("%s: work hours %v, want 10 h from %s", zone, dm.WorkHours, want)
		}
		for _, g := range dm.Gaps {
			for _, edge := range []time.Time{g.Start, g.End} {
				if edge.In(loc).Minute()%15 != 0 {
					t.Errorf("%s: gap edge %v is off the local grid", zone, edge.In(loc))
				}
			}
		}
	}
}

// TestTurnAcrossMidnight: a turn that starts before local midnight and ends
// after it is split at the day boundary; each day gets its own part, and
// together they cover the whole engaged time once.
func TestTurnAcrossMidnight(t *testing.T) {
	for _, zone := range []string{"America/Chicago", "Asia/Kathmandu", "Pacific/Kiritimati", "Etc/GMT+12"} {
		loc := mustLoc(t, zone)
		s := reviewSettings()
		s.Timezone = zone
		s.LeadIn, s.TailAfterStop = 0, 0
		every := []model.ClockRange{{Start: "00:00", End: "24:00"}}
		s.WorkHours = model.WorkHours{Mon: every, Tue: every, Wed: every, Thu: every, Fri: every, Sat: every, Sun: every}
		d1, d2 := model.MustParseLocalDate("2026-11-03"), model.MustParseLocalDate("2026-11-04")
		start := localAt(t, loc, "2026-11-03", 23, 30, false)
		stop := localAt(t, loc, "2026-11-04", 0, 45, false)
		tu := model.Turn{SessionID: "s", PromptID: "p", PromptAt: start, EndedAt: &stop, EndKind: model.TurnEndStop, LastHeartbeatAt: stop,
			Segments: []model.TurnSegment{{At: start, Cwd: apiRoot, RepoID: model.RepoIDForRoot(apiRoot), RepoRoot: apiRoot}}}
		in := model.Inputs{Turns: []model.Turn{tu}, Interactions: promptsOf(tu), Rules: reviewRules()}
		a, b := Propose(d1, loc, in, s), Propose(d2, loc, in, s)
		mid := d2.Start(loc)
		if len(a.Proposals) != 1 || !a.Proposals[0].Start.Equal(start) || !a.Proposals[0].End.Equal(mid) {
			t.Errorf("%s: day 1 proposals %+v, want %v–%v", zone, a.Proposals, start, mid)
		}
		if len(b.Proposals) != 1 || !b.Proposals[0].Start.Equal(mid) || !b.Proposals[0].End.Equal(stop) {
			t.Errorf("%s: day 2 proposals %+v, want %v–%v", zone, b.Proposals, mid, stop)
		}
		if got := a.Totals.ProposedSeconds + b.Totals.ProposedSeconds; got != int64(stop.Sub(start)/time.Second) {
			t.Errorf("%s: %ds proposed over both days, want %d", zone, got, int64(stop.Sub(start)/time.Second))
		}
		for _, dm := range []model.DayModel{a, b} {
			for _, ln := range dm.Lanes.Agents {
				for _, blk := range ln.Blocks {
					if blk.Start.Before(dm.Start) || blk.End.After(dm.End) {
						t.Errorf("%s %s: activity block %v–%v leaves the day", zone, dm.Date, blk.Start, blk.End)
					}
				}
			}
		}
	}
}

// TestEntriesAtMidnightEdges: entries that start at 00:00 and end at 24:00
// belong to their day only and count fully; the engine proposes nothing over
// them, and the neighbouring day does not count them.
func TestEntriesAtMidnightEdges(t *testing.T) {
	loc := mustLoc(t, "America/Chicago")
	for _, ds := range []string{"2026-03-08", "2026-11-01", "2026-11-03"} {
		d := model.MustParseLocalDate(ds)
		day := intervals.DayBounds(d, loc)
		s := reviewSettings()
		s.Timezone = loc.String()
		first := model.Entry{ID: "a", Version: 1, Date: d, Start: day.Start, End: day.Start.Add(time.Hour), Origin: model.OriginUser}
		last := model.Entry{ID: "b", Version: 1, Date: d, Start: day.End.Add(-time.Hour), End: day.End, Origin: model.OriginUser}
		in := model.Inputs{Entries: []model.Entry{first, last}}
		dm := Propose(d, loc, in, s)
		if dm.Totals.EntrySeconds != 7200 || len(dm.Entries) != 2 {
			t.Errorf("%s: %d entries, %ds", ds, len(dm.Entries), dm.Totals.EntrySeconds)
		}
		for _, nb := range []model.LocalDate{d.AddDays(-1), d.AddDays(1)} {
			if got := Propose(nb, loc, in, s); got.Totals.EntrySeconds != 0 || len(got.Entries) != 0 {
				t.Errorf("%s: neighbour %s shows %d entries", ds, nb, len(got.Entries))
			}
		}
	}
}

// TestRecurringMeetingAcrossDST: a weekly 09:00 meeting keeps its wall-clock
// time across the transition (its UTC instant moves), and the engine places
// its proposal at 09:00 local on both sides.
func TestRecurringMeetingAcrossDST(t *testing.T) {
	loc := mustLoc(t, "America/Chicago")
	s := reviewSettings()
	s.Timezone = loc.String()
	rules := []model.Rule{{ID: "m", Priority: 1, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "Standup"}, Then: model.RuleThen{ProjectID: "prj-mtg"}}}
	for _, ds := range []string{"2026-03-06", "2026-03-09", "2026-10-30", "2026-11-02"} {
		start := localAt(t, loc, ds, 9, 0, false)
		m := model.CalendarOccurrence{OccurrenceKey: "standup/" + ds, Start: start, End: start.Add(15 * time.Minute), Title: "Standup",
			Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}
		dm := Propose(model.MustParseLocalDate(ds), loc, model.Inputs{Meetings: []model.CalendarOccurrence{m}, Rules: rules}, s)
		if len(dm.Proposals) != 1 || dm.Proposals[0].Start.In(loc).Format("15:04") != "09:00" || dm.Proposals[0].End.Sub(dm.Proposals[0].Start) != 15*time.Minute {
			t.Errorf("%s: proposals %+v", ds, dm.Proposals)
		}
	}
}

// TestClockSkewedTurns: hook timestamps out of order or slightly in the
// future never produce empty, inverted or out-of-day proposals: a Stop or
// heartbeat recorded before its prompt closes the turn at the prompt (it
// contributes only lead_in and tail), and a turn whose prompt lies in the
// future relative to the day is outside it.
func TestClockSkewedTurns(t *testing.T) {
	s := reviewSettings()
	day := intervals.DayBounds(reviewDay, time.UTC)
	early := at("09:59:58") // Stop 2 s before the prompt (skewed clock)
	skewed := model.Turn{SessionID: "a", PromptID: "a1", PromptAt: at("10:00:00"), EndedAt: &early, EndKind: model.TurnEndStop,
		LastHeartbeatAt: at("09:59:50"), Segments: []model.TurnSegment{{At: at("10:00:00"), Cwd: apiRoot, RepoID: model.RepoIDForRoot(apiRoot), RepoRoot: apiRoot}}}
	// Heartbeat before the prompt and no Stop: the turn closes at the next
	// prompt, which arrives out of order relative to the first turn's events.
	hb := model.Turn{SessionID: "b", PromptID: "b1", PromptAt: at("11:00:00"), LastHeartbeatAt: at("10:59:00"),
		Segments: []model.TurnSegment{{At: at("11:00:00"), Cwd: webRoot, RepoID: model.RepoIDForRoot(webRoot), RepoRoot: webRoot}}}
	next := stopTurn("b", "b2", webRoot, "11:20:00", "11:40:00")
	// A turn on the next day (a clock that ran ahead) must not leak in.
	future := stopTurn("c", "c1", apiRoot, "10:00:00", "10:30:00")
	future.PromptAt, future.Segments[0].At = future.PromptAt.Add(24*time.Hour), future.Segments[0].At.Add(24*time.Hour)
	e := future.EndedAt.Add(24 * time.Hour)
	future.EndedAt, future.LastHeartbeatAt = &e, e
	in := model.Inputs{Turns: []model.Turn{skewed, hb, next, future}, Interactions: promptsOf(skewed, hb, next, future), Rules: reviewRules()}
	dm := Propose(reviewDay, time.UTC, in, s)
	for _, p := range dm.Proposals {
		if !p.Start.Before(p.End) || p.Start.Before(day.Start) || p.End.After(day.End) {
			t.Errorf("bad proposal %v–%v", p.Start, p.End)
		}
	}
	for _, ln := range dm.Lanes.Agents {
		for _, b := range ln.Blocks {
			if !b.Start.Before(b.End) {
				t.Errorf("empty or inverted activity block %+v", b)
			}
			if b.SessionID == "a" && b.End.After(at("10:03:00")) {
				t.Errorf("the skewed turn runs past prompt + tail: %v", b.End)
			}
		}
	}
	if dm.Totals.ProposedSeconds > int64((90 * time.Minute).Seconds()) {
		t.Errorf("proposed %ds; skewed turns must not invent time", dm.Totals.ProposedSeconds)
	}
}

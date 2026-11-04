package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func mustLoc(t testing.TB, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func utc(y int, m time.Month, d, h, mi int) time.Time {
	return time.Date(y, m, d, h, mi, 0, 0, time.UTC)
}

// ics wraps events (and optional extra components) in a VCALENDAR.
func vcal(parts ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" + strings.Join(parts, "\r\n") + "\r\nEND:VCALENDAR\r\n")
}

func vevent(lines ...string) string {
	return "BEGIN:VEVENT\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT"
}

func expand(t *testing.T, data []byte, from, to time.Time, loc *time.Location, emails ...string) Result {
	t.Helper()
	res, err := Expand(data, ExpandOptions{SourceID: "src", Emails: emails, Location: loc, Window: Window{from, to}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func starts(res Result) []time.Time {
	var out []time.Time
	for _, o := range res.Occurrences {
		out = append(out, o.Start)
	}
	return out
}

func wantStarts(t *testing.T, res Result, want ...time.Time) {
	t.Helper()
	got := starts(res)
	if len(got) != len(want) {
		t.Fatalf("got %d occurrences %v, want %d %v", len(got), got, len(want), want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Errorf("occurrence %d: got %s, want %s", i, got[i], want[i])
		}
	}
}

func TestRRuleSecondTuesday(t *testing.T) {
	data := vcal(vevent(
		"UID:monthly@example.com",
		"DTSTART;TZID=America/Chicago:20260106T100000",
		"DTEND;TZID=America/Chicago:20260106T110000",
		"RRULE:FREQ=MONTHLY;BYDAY=2TU",
		"SUMMARY:Monthly sync",
	))
	res := expand(t, data, utc(2026, 10, 1, 0, 0), utc(2026, 12, 31, 0, 0), time.UTC)
	// Oct 13 is CDT (UTC-5), Nov 10 and Dec 8 are CST (UTC-6).
	wantStarts(t, res, utc(2026, 10, 13, 15, 0), utc(2026, 11, 10, 16, 0), utc(2026, 12, 8, 16, 0))
	if got := res.Occurrences[0].End.Sub(res.Occurrences[0].Start); got != time.Hour {
		t.Errorf("duration %s", got)
	}
	if res.Occurrences[0].OccurrenceKey != "monthly@example.com@20261013T150000Z" {
		t.Errorf("key %q", res.Occurrences[0].OccurrenceKey)
	}
}

func TestCountAndExdate(t *testing.T) {
	data := vcal(vevent(
		"UID:count@example.com",
		"DTSTART:20261102T140000Z",
		"DTEND:20261102T143000Z",
		"RRULE:FREQ=DAILY;COUNT=5",
		"EXDATE:20261104T140000Z",
		"SUMMARY:Standup",
	))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	// COUNT counts the excluded instance, so 4 remain.
	wantStarts(t, res, utc(2026, 11, 2, 14, 0), utc(2026, 11, 3, 14, 0), utc(2026, 11, 5, 14, 0), utc(2026, 11, 6, 14, 0))
}

func TestCommaExdateAndSeparateExdateLines(t *testing.T) {
	data := vcal(vevent(
		"UID:comma@example.com",
		"DTSTART;TZID=Europe/Berlin:20261102T090000",
		"DTEND;TZID=Europe/Berlin:20261102T093000",
		"RRULE:FREQ=DAILY;COUNT=6",
		"EXDATE;TZID=Europe/Berlin:20261103T090000,20261104T090000",
		"EXDATE;TZID=Europe/Berlin:20261106T090000",
		"SUMMARY:Daily",
	))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 2, 8, 0), utc(2026, 11, 5, 8, 0), utc(2026, 11, 7, 8, 0))
}

func TestRecurrenceIDMoveAndCancel(t *testing.T) {
	data := vcal(
		vevent(
			"UID:series@example.com",
			"DTSTART:20261102T150000Z",
			"DTEND:20261102T160000Z",
			"RRULE:FREQ=DAILY;COUNT=4",
			"SUMMARY:Series",
			"SEQUENCE:0",
		),
		vevent( // Nov 3 moved two hours later and renamed
			"UID:series@example.com",
			"RECURRENCE-ID:20261103T150000Z",
			"DTSTART:20261103T170000Z",
			"DTEND:20261103T180000Z",
			"SUMMARY:Series (moved)",
		),
		vevent( // Nov 4 cancelled
			"UID:series@example.com",
			"RECURRENCE-ID:20261104T150000Z",
			"DTSTART:20261104T150000Z",
			"DTEND:20261104T160000Z",
			"STATUS:CANCELLED",
			"SUMMARY:Series",
		),
	)
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 2, 15, 0), utc(2026, 11, 3, 17, 0), utc(2026, 11, 5, 15, 0))
	moved := res.Occurrences[1]
	if moved.Title != "Series (moved)" || moved.OccurrenceKey != "series@example.com@20261103T150000Z" {
		t.Errorf("moved occurrence %+v", moved)
	}
	for _, o := range res.Occurrences {
		if o.Start.Equal(utc(2026, 11, 4, 15, 0)) {
			t.Error("cancelled instance is present")
		}
	}
}

func TestRecurrenceIDMovedOutOfWindow(t *testing.T) {
	data := vcal(
		vevent("UID:s@x", "DTSTART:20261102T150000Z", "DTEND:20261102T160000Z", "RRULE:FREQ=DAILY;COUNT=3", "SUMMARY:S"),
		vevent("UID:s@x", "RECURRENCE-ID:20261103T150000Z", "DTSTART:20261201T150000Z", "DTEND:20261201T160000Z", "SUMMARY:S"),
	)
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 10, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 2, 15, 0), utc(2026, 11, 4, 15, 0))
	if len(res.Outside) != 1 || res.Outside[0].OccurrenceKey != "s@x@20261103T150000Z" {
		t.Errorf("outside %+v", res.Outside)
	}
}

func TestWindowsTZIDWithVTimezone(t *testing.T) {
	data := vcal(
		`BEGIN:VTIMEZONE
TZID:Eastern Standard Time
BEGIN:STANDARD
DTSTART:16010101T020000
TZOFFSETFROM:-0400
TZOFFSETTO:-0500
RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:16010101T020000
TZOFFSETFROM:-0500
TZOFFSETTO:-0400
RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3
END:DAYLIGHT
END:VTIMEZONE`,
		vevent(
			"UID:win@example.com",
			"DTSTART;TZID=Eastern Standard Time:20261014T133000",
			"DTEND;TZID=Eastern Standard Time:20261014T143000",
			"SUMMARY:Windows zone",
		),
		vevent(
			"UID:win2@example.com",
			"DTSTART;TZID=Pacific Standard Time:20261215T090000",
			"DTEND;TZID=Pacific Standard Time:20261215T100000",
			"SUMMARY:Pacific",
		),
	)
	res := expand(t, data, utc(2026, 10, 1, 0, 0), utc(2027, 1, 1, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 10, 14, 17, 30), utc(2026, 12, 15, 17, 0))
}

func TestCustomVTimezoneMatchedByOffsets(t *testing.T) {
	// A made-up TZID with US Eastern rules: matched to an IANA zone by offsets.
	data := vcal(
		`BEGIN:VTIMEZONE
TZID:Corporate HQ Time
BEGIN:STANDARD
DTSTART:19701101T020000
TZOFFSETFROM:-0400
TZOFFSETTO:-0500
RRULE:FREQ=YEARLY;BYMONTH=11;BYDAY=1SU
END:STANDARD
BEGIN:DAYLIGHT
DTSTART:19700308T020000
TZOFFSETFROM:-0500
TZOFFSETTO:-0400
RRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=2SU
END:DAYLIGHT
END:VTIMEZONE`,
		vevent("UID:a@x", "DTSTART;TZID=Corporate HQ Time:20260715T100000", "DTEND;TZID=Corporate HQ Time:20260715T110000", "SUMMARY:Summer"),
		vevent("UID:b@x", "DTSTART;TZID=Corporate HQ Time:20261215T100000", "DTEND;TZID=Corporate HQ Time:20261215T110000", "SUMMARY:Winter"),
	)
	res := expand(t, data, utc(2026, 7, 1, 0, 0), utc(2027, 1, 1, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 7, 15, 14, 0), utc(2026, 12, 15, 15, 0))
}

func TestCustomVTimezoneFixedOffsetFallback(t *testing.T) {
	data := vcal(
		`BEGIN:VTIMEZONE
TZID:Nowhere Standard
BEGIN:STANDARD
DTSTART:19700101T000000
TZOFFSETFROM:+0345
TZOFFSETTO:+0345
END:STANDARD
END:VTIMEZONE`,
		vevent("UID:a@x", "DTSTART;TZID=Nowhere Standard:20261105T120000", "DTEND;TZID=Nowhere Standard:20261105T130000", "SUMMARY:Odd"),
	)
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 11, 5, 8, 15))
}

func TestFloatingTimeUsesConfiguredZone(t *testing.T) {
	data := vcal(vevent("UID:f@x", "DTSTART:20261105T090000", "DTEND:20261105T100000", "SUMMARY:Floating"))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), mustLoc(t, "Asia/Tokyo"))
	wantStarts(t, res, utc(2026, 11, 5, 0, 0))
}

func TestAllDay(t *testing.T) {
	data := vcal(
		vevent("UID:ad@x", "DTSTART;VALUE=DATE:20261105", "DTEND;VALUE=DATE:20261107", "SUMMARY:Offsite"),
		vevent("UID:ad2@x", "DTSTART;VALUE=DATE:20261110", "SUMMARY:Holiday", "RRULE:FREQ=WEEKLY;COUNT=2", "EXDATE;VALUE=DATE:20261117"),
	)
	loc := mustLoc(t, "America/Los_Angeles")
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 12, 1, 0, 0), loc)
	if len(res.Occurrences) != 2 {
		t.Fatalf("%+v", res.Occurrences)
	}
	a := res.Occurrences[0]
	if !a.AllDay || !a.Start.Equal(time.Date(2026, 11, 5, 0, 0, 0, 0, loc)) || a.End.Sub(a.Start) != 48*time.Hour {
		t.Errorf("all-day %+v", a)
	}
	h := res.Occurrences[1]
	if !h.AllDay || h.End.Sub(h.Start) != 24*time.Hour || h.OccurrenceKey != "ad2@x@20261110" {
		t.Errorf("recurring all-day %+v", h)
	}
}

func TestDSTKeepsWallClock(t *testing.T) {
	// Weekly 09:00 New York across the Nov 1, 2026 fall-back.
	data := vcal(vevent(
		"UID:dst@x",
		"DTSTART;TZID=America/New_York:20261019T090000",
		"DTEND;TZID=America/New_York:20261019T100000",
		"RRULE:FREQ=WEEKLY;COUNT=4",
		"SUMMARY:Weekly",
	))
	res := expand(t, data, utc(2026, 10, 1, 0, 0), utc(2026, 12, 1, 0, 0), time.UTC)
	wantStarts(t, res, utc(2026, 10, 19, 13, 0), utc(2026, 10, 26, 13, 0), utc(2026, 11, 2, 14, 0), utc(2026, 11, 9, 14, 0))
	for _, o := range res.Occurrences {
		if o.End.Sub(o.Start) != time.Hour {
			t.Errorf("duration %s", o.End.Sub(o.Start))
		}
	}
}

func TestWindowClampsExpansion(t *testing.T) {
	data := vcal(vevent("UID:inf@x", "DTSTART:20200105T120000Z", "DTEND:20200105T123000Z", "RRULE:FREQ=DAILY", "SUMMARY:Forever"))
	now := utc(2026, 11, 3, 12, 0)
	w := WindowAt(now)
	res := expand(t, data, w.From, w.To, time.UTC)
	if n := len(res.Occurrences); n != 23 && n != 24 {
		t.Fatalf("%d occurrences in a 23-day window", n)
	}
	for _, o := range res.Occurrences {
		if !w.Contains(o.Start) {
			t.Errorf("%s outside window", o.Start)
		}
	}
}

func TestNormalization(t *testing.T) {
	data := vcal(vevent(
		"UID:norm@x",
		"DTSTART:20261105T150000Z",
		"DTEND:20261105T160000Z",
		"SUMMARY:Planning\\, Q4",
		"ORGANIZER;CN=Boss:mailto:Boss@Example.com",
		"ATTENDEE;PARTSTAT=ACCEPTED;CN=Boss:mailto:boss@example.com",
		"ATTENDEE;PARTSTAT=TENTATIVE:MAILTO:Me@Example.com",
		"ATTENDEE;PARTSTAT=DECLINED:mailto:other@example.com",
		"TRANSP:TRANSPARENT",
		"STATUS:TENTATIVE",
		"LOCATION:Room 4",
		"DESCRIPTION:Join: https://acme.zoom.us/j/123456?pwd=abc\\nDial-in below",
	))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC, "me@example.com")
	o := res.Occurrences[0]
	if o.Title != "Planning, Q4" || o.MyRSVP != model.RSVPTentative || o.OrganizerIsMe || o.Organizer != "boss@example.com" ||
		o.AttendeeCount != 3 || o.Transparency != model.Transparent || o.Status != model.MeetingTentative ||
		o.MeetingURL != "https://acme.zoom.us/j/123456?pwd=abc" || o.SourceID != "src" || len(o.Hash) != 32 {
		t.Errorf("%+v", o)
	}
	res2 := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC, "boss@example.com")
	if !res2.Occurrences[0].OrganizerIsMe || res2.Occurrences[0].MyRSVP != model.RSVPAccepted {
		t.Errorf("%+v", res2.Occurrences[0])
	}
	if res2.Occurrences[0].Hash != hashOccurrence(res2.Occurrences[0]) || res2.Occurrences[0].Hash == o.Hash {
		t.Error("hash must be stable and depend on content")
	}
}

func TestBusyStatusFree(t *testing.T) {
	data := vcal(vevent("UID:o@x", "DTSTART:20261105T150000Z", "DTEND:20261105T160000Z", "SUMMARY:Focus",
		"X-MICROSOFT-CDO-BUSYSTATUS:FREE"), vevent("UID:p@x", "DTSTART:20261106T150000Z", "DTEND:20261106T160000Z", "SUMMARY:Busy",
		"X-MICROSOFT-CDO-BUSYSTATUS:BUSY", "TRANSP:OPAQUE"))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	if res.Occurrences[0].Transparency != model.Transparent || res.Occurrences[1].Transparency != model.Opaque {
		t.Errorf("%+v", res.Occurrences)
	}
}

func TestCancelledSingleEventIsAbsent(t *testing.T) {
	data := vcal(vevent("UID:c@x", "DTSTART:20261105T150000Z", "DTEND:20261105T160000Z", "STATUS:CANCELLED", "SUMMARY:Gone"))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	if len(res.Occurrences)+len(res.Outside) != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestDurationAndFoldedLines(t *testing.T) {
	data := vcal(vevent("UID:d@x", "DTSTART:20261105T150000Z", "DURATION:PT1H30M", "SUMMARY:A very long title that is folded across",
		" two physical lines"))
	res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	o := res.Occurrences[0]
	if o.End.Sub(o.Start) != 90*time.Minute || o.Title != "A very long title that is folded acrosstwo physical lines" {
		t.Errorf("%+v", o)
	}
}

func TestParseICSDuration(t *testing.T) {
	cases := map[string]time.Duration{
		"PT1H": time.Hour, "P1D": 24 * time.Hour, "P1W": 7 * 24 * time.Hour, "-PT15M": -15 * time.Minute,
		"P1DT2H30M": 26*time.Hour + 30*time.Minute, "PT30S": 30 * time.Second,
	}
	for in, want := range cases {
		if got, ok := parseICSDuration(in); !ok || got != want {
			t.Errorf("%s = %v %v", in, got, ok)
		}
	}
	if _, ok := parseICSDuration("1H"); ok {
		t.Error("accepted garbage")
	}
}

func TestWindowsZonesTable(t *testing.T) {
	for _, name := range []string{"Eastern Standard Time", "W. Europe Standard Time", "India Standard Time", "Pacific Standard Time"} {
		iana, ok := windowsZones[name]
		if !ok {
			t.Errorf("%s missing", name)
			continue
		}
		if _, err := time.LoadLocation(iana); err != nil {
			t.Errorf("%s -> %s: %v", name, iana, err)
		}
	}
	if windowsZones["W. Europe Standard Time"] != "Europe/Berlin" {
		t.Error(windowsZones["W. Europe Standard Time"])
	}
}

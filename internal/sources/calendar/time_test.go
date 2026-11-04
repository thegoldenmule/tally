package calendar

import (
	"testing"
	"time"
)

// Phase 5 time correctness (WP P5-time): recurrence across DST transitions
// (wall-clock stable), skipped and repeated local times (RFC 5545 §3.3.5),
// odd offsets, Windows zone names for them, leap days and events across
// midnight.

func TestRecurrenceAcrossTransitions(t *testing.T) {
	cases := []struct {
		name, tzid, dtstart string
		rrule               string
		from, to            time.Time
		want                []time.Time
	}{
		{"Chicago weekly 09:00 across spring forward", "America/Chicago", "20260302T090000", "FREQ=WEEKLY;COUNT=3",
			utc(2026, 3, 1, 0, 0), utc(2026, 3, 31, 0, 0),
			[]time.Time{utc(2026, 3, 2, 15, 0), utc(2026, 3, 9, 14, 0), utc(2026, 3, 16, 14, 0)}},
		{"London weekly 09:00 across 2026-03-29", "Europe/London", "20260323T090000", "FREQ=WEEKLY;COUNT=2",
			utc(2026, 3, 1, 0, 0), utc(2026, 4, 30, 0, 0),
			[]time.Time{utc(2026, 3, 23, 9, 0), utc(2026, 3, 30, 8, 0)}},
		{"Lord Howe daily 09:00 across the 30-minute shift", "Australia/Lord_Howe", "20261003T090000", "FREQ=DAILY;COUNT=2",
			utc(2026, 10, 1, 0, 0), utc(2026, 10, 10, 0, 0),
			[]time.Time{utc(2026, 10, 2, 22, 30), utc(2026, 10, 3, 22, 0)}},
		// RFC 5545: a repeated local time means its first occurrence.
		{"Chicago daily 01:30 on the fall-back day", "America/Chicago", "20261031T013000", "FREQ=DAILY;COUNT=3",
			utc(2026, 10, 30, 0, 0), utc(2026, 11, 5, 0, 0),
			[]time.Time{utc(2026, 10, 31, 6, 30), utc(2026, 11, 1, 6, 30), utc(2026, 11, 2, 7, 30)}},
		// RFC 5545: a local time in a gap uses the offset before the gap
		// (02:30 CST = 03:30 CDT).
		{"Chicago daily 02:30 on the spring-forward day", "America/Chicago", "20260307T023000", "FREQ=DAILY;COUNT=3",
			utc(2026, 3, 6, 0, 0), utc(2026, 3, 12, 0, 0),
			[]time.Time{utc(2026, 3, 7, 8, 30), utc(2026, 3, 8, 8, 30), utc(2026, 3, 9, 7, 30)}},
		{"Kathmandu weekly 17:30", "Asia/Kathmandu", "20261103T173000", "FREQ=WEEKLY;COUNT=2",
			utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0),
			[]time.Time{utc(2026, 11, 3, 11, 45), utc(2026, 11, 10, 11, 45)}},
		{"Kiritimati daily 00:30 (UTC+14)", "Pacific/Kiritimati", "20261103T003000", "FREQ=DAILY;COUNT=2",
			utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0),
			[]time.Time{utc(2026, 11, 2, 10, 30), utc(2026, 11, 3, 10, 30)}},
		// A yearly Feb 29 event recurs only in leap years (RFC 5545 ignores
		// invalid dates).
		{"yearly on a leap day", "UTC", "20240229T100000", "FREQ=YEARLY;COUNT=3",
			utc(2024, 1, 1, 0, 0), utc(2033, 1, 1, 0, 0),
			[]time.Time{utc(2024, 2, 29, 10, 0), utc(2028, 2, 29, 10, 0), utc(2032, 2, 29, 10, 0)}},
		{"monthly on the 29th skips February 2100", "UTC", "21000129T100000", "FREQ=MONTHLY;BYMONTHDAY=29;COUNT=2",
			utc(2100, 1, 1, 0, 0), utc(2100, 4, 1, 0, 0),
			[]time.Time{utc(2100, 1, 29, 10, 0), utc(2100, 3, 29, 10, 0)}},
		{"weekly across the year end in ISO week 53", "Europe/London", "20261224T100000", "FREQ=WEEKLY;COUNT=3",
			utc(2026, 12, 1, 0, 0), utc(2027, 1, 31, 0, 0),
			[]time.Time{utc(2026, 12, 24, 10, 0), utc(2026, 12, 31, 10, 0), utc(2027, 1, 7, 10, 0)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			data := vcal(vevent("UID:r@x", "DTSTART;TZID="+c.tzid+":"+c.dtstart, "DURATION:PT30M", "RRULE:"+c.rrule, "SUMMARY:R"))
			res := expand(t, data, c.from, c.to, time.UTC)
			wantStarts(t, res, c.want...)
			loc := mustLoc(t, c.tzid)
			for i, o := range res.Occurrences {
				if o.End.Sub(o.Start) != 30*time.Minute {
					t.Errorf("occurrence %d lasts %v", i, o.End.Sub(o.Start))
				}
				// Wall-clock stable: every occurrence reads the same local
				// time unless it was in a gap.
				if c.name != "Chicago daily 02:30 on the spring-forward day" && o.Start.In(loc).Format("15:04") != res.Occurrences[0].Start.In(loc).Format("15:04") {
					t.Errorf("occurrence %d at %s local, first at %s", i, o.Start.In(loc).Format("15:04"), res.Occurrences[0].Start.In(loc).Format("15:04"))
				}
			}
		})
	}
}

// TestWindowsZonesForOddOffsets: Windows TZIDs without a VTIMEZONE map
// through the CLDR table, also for the half-hour, 45-minute, UTC+14 and
// UTC−12 zones.
func TestWindowsZonesForOddOffsets(t *testing.T) {
	cases := map[string]time.Time{ // TZID → 2026-11-03 09:00 local in UTC
		"India Standard Time":          utc(2026, 11, 3, 3, 30),
		"Nepal Standard Time":          utc(2026, 11, 3, 3, 15),
		"Aus Central W. Standard Time": utc(2026, 11, 3, 0, 15),
		"Line Islands Standard Time":   utc(2026, 11, 2, 19, 0),
		"Dateline Standard Time":       utc(2026, 11, 3, 21, 0),
		"Lord Howe Standard Time":      utc(2026, 11, 2, 22, 0),
	}
	for tzid, want := range cases {
		data := vcal(vevent("UID:w@x", "DTSTART;TZID="+tzid+":20261103T090000", "DURATION:PT1H", "SUMMARY:W"))
		res := expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 10, 0, 0), time.UTC)
		if len(res.Occurrences) != 1 || !res.Occurrences[0].Start.Equal(want) {
			t.Errorf("%s: %v, want %v", tzid, starts(res), want)
		}
	}
}

// TestEventAcrossMidnightKeepsItsLength: an occurrence from 23:00 to 01:00
// local keeps its two hours (the engine clips it per day), also when the
// night is a DST night.
func TestEventAcrossMidnightKeepsItsLength(t *testing.T) {
	data := vcal(
		vevent("UID:n@x", "DTSTART;TZID=America/Chicago:20261031T230000", "DTEND;TZID=America/Chicago:20261101T030000", "SUMMARY:Night"),
		vevent("UID:s@x", "DTSTART;TZID=America/Chicago:20260307T230000", "DTEND;TZID=America/Chicago:20260308T030000", "SUMMARY:Short night"),
	)
	res := expand(t, data, utc(2026, 3, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC)
	got := map[string]time.Duration{}
	for _, o := range res.Occurrences {
		got[o.Title] = o.End.Sub(o.Start)
	}
	if got["Night"] != 5*time.Hour || got["Short night"] != 3*time.Hour {
		t.Errorf("lengths %v (23:00–03:00 is 5 h on the fall-back night, 3 h on the spring-forward night)", got)
	}
}

// TestFromWall: RFC 5545 §3.3.5 in every zone, whichever side of UTC: a
// repeated local time is its first occurrence (Go's time.Date picks the
// second one east of UTC), a skipped one is read with the offset before the
// jump (Go reads it with the one after, west of UTC).
func TestFromWall(t *testing.T) {
	cases := []struct {
		zone string
		wall time.Time
		want time.Time
	}{
		{"America/Chicago", utc(2026, 11, 1, 1, 30), utc(2026, 11, 1, 6, 30)}, // CDT
		{"Europe/Berlin", utc(2026, 10, 25, 2, 30), utc(2026, 10, 25, 0, 30)}, // CEST, not CET
		{"Europe/London", utc(2026, 10, 25, 1, 0), utc(2026, 10, 25, 0, 0)},   // BST
		{"Australia/Lord_Howe", utc(2026, 4, 5, 1, 45), utc(2026, 4, 4, 14, 45)},
		{"America/Chicago", utc(2026, 3, 8, 2, 30), utc(2026, 3, 8, 8, 30)},        // 03:30 CDT
		{"Europe/Berlin", utc(2026, 3, 29, 2, 30), utc(2026, 3, 29, 1, 30)},        // 03:30 CEST
		{"Australia/Lord_Howe", utc(2026, 10, 4, 2, 15), utc(2026, 10, 3, 15, 45)}, // 02:45 +11
		{"America/Santiago", utc(2026, 9, 6, 0, 0), utc(2026, 9, 6, 4, 0)},         // 01:00 −03
		{"Pacific/Apia", utc(2011, 12, 30, 9, 0), utc(2011, 12, 30, 19, 0)},        // the skipped day: 2011-12-31 09:00 +14
		{"Asia/Kathmandu", utc(2026, 11, 3, 9, 0), utc(2026, 11, 3, 3, 15)},
		{"Etc/GMT+12", utc(2026, 11, 3, 9, 0), utc(2026, 11, 3, 21, 0)},
	}
	for _, c := range cases {
		loc := mustLoc(t, c.zone)
		if got := fromWall(c.wall, loc); !got.Equal(c.want) || got.Location() != loc {
			t.Errorf("%s %s: %v (%s), want %v", c.zone, c.wall.Format("2006-01-02 15:04"), got.UTC(), got.Location(), c.want)
		}
	}
}

// TestRepeatedHourEastOfUTCAndUntil: a daily 02:30 Berlin meeting is at the
// first 02:30 on the fall-back day, and an UNTIL instant bounds a series in
// a zone far from UTC by its instant, not its wall reading.
func TestRepeatedHourEastOfUTCAndUntil(t *testing.T) {
	data := vcal(vevent("UID:b@x", "DTSTART;TZID=Europe/Berlin:20261024T023000", "DURATION:PT15M", "RRULE:FREQ=DAILY;COUNT=2", "SUMMARY:B"))
	wantStarts(t, expand(t, data, utc(2026, 10, 1, 0, 0), utc(2026, 11, 1, 0, 0), time.UTC), utc(2026, 10, 24, 0, 30), utc(2026, 10, 25, 0, 30))
	// Kiritimati 09:00 daily until 2026-11-04T19:00Z (= 2026-11-05 09:00 +14).
	data = vcal(vevent("UID:k@x", "DTSTART;TZID=Pacific/Kiritimati:20261103T090000", "DURATION:PT15M", "RRULE:FREQ=DAILY;UNTIL=20261104T190000Z", "SUMMARY:K"))
	wantStarts(t, expand(t, data, utc(2026, 11, 1, 0, 0), utc(2026, 11, 30, 0, 0), time.UTC), utc(2026, 11, 2, 19, 0), utc(2026, 11, 3, 19, 0), utc(2026, 11, 4, 19, 0))
	// An EXDATE in the repeated hour removes that instance.
	data = vcal(vevent("UID:e@x", "DTSTART;TZID=Europe/Berlin:20261024T023000", "DURATION:PT15M", "RRULE:FREQ=DAILY;COUNT=3", "EXDATE;TZID=Europe/Berlin:20261025T023000", "SUMMARY:E"))
	wantStarts(t, expand(t, data, utc(2026, 10, 1, 0, 0), utc(2026, 11, 1, 0, 0), time.UTC), utc(2026, 10, 24, 0, 30), utc(2026, 10, 26, 1, 30))
}

// TestAllDayBeforeASkippedMidnight: Santiago skips 2026-09-06 00:00 (to
// 01:00). An all-day event on 2026-09-05 ends at the start of the 6th
// (01:00 −03), not an hour early, and one on the 6th starts there.
func TestAllDayBeforeASkippedMidnight(t *testing.T) {
	loc := mustLoc(t, "America/Santiago")
	data := vcal(
		vevent("UID:a@x", "DTSTART;VALUE=DATE:20260905", "DTEND;VALUE=DATE:20260906", "SUMMARY:Sat"),
		vevent("UID:b@x", "DTSTART;VALUE=DATE:20260905", "DURATION:P1D", "SUMMARY:SatDur"),
		vevent("UID:c@x", "DTSTART;VALUE=DATE:20260905", "SUMMARY:SatNoEnd"),
		vevent("UID:d@x", "DTSTART;VALUE=DATE:20260906", "SUMMARY:Sun"),
	)
	res := expand(t, data, utc(2026, 9, 1, 0, 0), utc(2026, 9, 10, 0, 0), loc)
	sixth := utc(2026, 9, 6, 4, 0) // 01:00 −03, the first instant of the 6th
	for _, o := range res.Occurrences {
		switch o.Title {
		case "Sat", "SatDur", "SatNoEnd":
			if !o.Start.Equal(utc(2026, 9, 5, 4, 0)) || !o.End.Equal(sixth) || o.End.Sub(o.Start) != 24*time.Hour {
				t.Errorf("%s: %v–%v, want 2026-09-05T04:00Z–%v", o.Title, o.Start, o.End, sixth)
			}
		case "Sun":
			if !o.Start.Equal(sixth) || !o.End.Equal(utc(2026, 9, 7, 3, 0)) {
				t.Errorf("Sun: %v–%v", o.Start, o.End)
			}
		}
	}
	if len(res.Occurrences) != 4 {
		t.Fatalf("%d occurrences", len(res.Occurrences))
	}
}

// TestHourlyAcrossSpringForward documents a known limitation: an hourly
// series across the skipped hour yields one instance for the wall times
// 02:00 (skipped, read as 03:00 CDT) and 03:00, not two. That matches
// RFC 5545 §3.3.10 (instances at nonexistent local times are ignored),
// though the series is not extended to make up the COUNT.
func TestHourlyAcrossSpringForward(t *testing.T) {
	data := vcal(vevent("UID:h@x", "DTSTART;TZID=America/Chicago:20260308T010000", "DURATION:PT15M", "RRULE:FREQ=HOURLY;COUNT=4", "SUMMARY:H"))
	wantStarts(t, expand(t, data, utc(2026, 3, 7, 0, 0), utc(2026, 3, 9, 0, 0), time.UTC),
		utc(2026, 3, 8, 7, 0), utc(2026, 3, 8, 8, 0), utc(2026, 3, 8, 9, 0)) // 01:00 CST, 03:00 CDT, 04:00 CDT
}

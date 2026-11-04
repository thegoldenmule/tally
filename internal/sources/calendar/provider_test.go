package calendar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// fixtureNow is the "current" time of the provider fixtures; the window is
// 2026-10-13T12:00Z .. 2026-11-05T12:00Z.
var fixtureNow = utc(2026, 11, 3, 12, 0)

func readFixture(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	// Fixtures are stored with LF; ICS wants CRLF.
	return []byte(strings.ReplaceAll(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n", "\r\n"))
}

func byTitle(res Result, title string) []model.CalendarOccurrence {
	var out []model.CalendarOccurrence
	for _, o := range res.Occurrences {
		if o.Title == title {
			out = append(out, o)
		}
	}
	return out
}

func TestGoogleICSFixture(t *testing.T) {
	loc := mustLoc(t, "America/New_York")
	res := expand(t, readFixture(t, "google.ics"), WindowAt(fixtureNow).From, WindowAt(fixtureNow).To, loc, "alex@example.com")
	if len(res.Occurrences) != 19 {
		t.Fatalf("%d occurrences", len(res.Occurrences))
	}
	standups := byTitle(res, "Team standup")
	late := byTitle(res, "Team standup (late start)")
	if len(standups) != 13+1 || len(late) != 1 { // 13 regular + Nov 4, 1 moved
		t.Fatalf("standups %d, moved %d", len(standups), len(late))
	}
	for _, s := range standups {
		if s.Start.Equal(utc(2026, 10, 30, 13, 30)) || s.Start.Equal(utc(2026, 11, 2, 14, 30)) {
			t.Errorf("cancelled or excluded standup present: %s", s.Start)
		}
	}
	if !late[0].Start.Equal(utc(2026, 11, 3, 16, 0)) || late[0].End.Sub(late[0].Start) != 15*time.Minute {
		t.Errorf("moved standup %+v", late[0])
	}
	if late[0].OccurrenceKey != "standup-7f3a91c2@google.com@20261103T143000Z" {
		t.Errorf("moved standup key %q", late[0].OccurrenceKey)
	}
	// DST ended on Nov 1: the 09:30 wall clock is 13:30Z before and 14:30Z after.
	if !standups[0].Start.Equal(utc(2026, 10, 13, 13, 30)) || !standups[len(standups)-1].Start.Equal(utc(2026, 11, 4, 14, 30)) {
		t.Errorf("standup range %s .. %s", standups[0].Start, standups[len(standups)-1].Start)
	}
	if standups[0].MeetingURL != "https://meet.google.com/abc-defg-hij" || standups[0].MyRSVP != model.RSVPAccepted ||
		standups[0].AttendeeCount != 3 || standups[0].Organizer != "sam@example.com" || standups[0].OrganizerIsMe {
		t.Errorf("standup %+v", standups[0])
	}

	one := byTitle(res, "1:1 Alex / Casey")[0]
	if one.MyRSVP != model.RSVPNeedsAction || one.MeetingURL != "https://meet.google.com/xyz-wxyz-uvw?authuser=0" {
		t.Errorf("1:1 %+v", one)
	}
	holiday := byTitle(res, "Company offsite day")[0]
	if !holiday.AllDay || holiday.Transparency != model.Transparent || holiday.End.Sub(holiday.Start) != 24*time.Hour {
		t.Errorf("all-day %+v", holiday)
	}
	review := byTitle(res, "Design review")[0]
	if review.MyRSVP != model.RSVPDeclined || review.Status != model.MeetingTentative || !review.Start.Equal(utc(2026, 11, 4, 19, 0)) {
		t.Errorf("review %+v", review)
	}
	focus := byTitle(res, "Focus time")[0]
	if !focus.OrganizerIsMe || focus.Transparency != model.Transparent || focus.MyRSVP != model.RSVPNone {
		t.Errorf("focus %+v", focus)
	}
}

func TestOutlookICSFixture(t *testing.T) {
	w := WindowAt(fixtureNow)
	res := expand(t, readFixture(t, "outlook.ics"), w.From, w.To, time.UTC, "taylor.smith@contoso.example")
	// The all-hands series has an override on Oct 13 (14:00 -> 15:00 EDT); the
	// other instances (Sep 8, Dec 8 excluded; Nov 10 later) are not in the window.
	hands := byTitle(res, "Monthly all-hands")
	if len(hands) != 1 || !hands[0].Start.Equal(utc(2026, 10, 13, 19, 0)) || hands[0].End.Sub(hands[0].Start) != 90*time.Minute {
		t.Fatalf("all-hands %+v", hands)
	}
	if hands[0].MyRSVP != model.RSVPAccepted || hands[0].Organizer != "morgan.fox@contoso.example" || hands[0].OrganizerIsMe {
		t.Errorf("all-hands %+v", hands[0])
	}

	arch := byTitle(res, "Architecture sync (Berlin team)")[0]
	// Nov 4 16:00 in W. Europe is CET (UTC+1) after the Oct 25 change.
	if !arch.Start.Equal(utc(2026, 11, 4, 15, 0)) || !arch.OrganizerIsMe || arch.AttendeeCount != 2 ||
		arch.MeetingURL != "https://acme.zoom.us/j/98765432100?pwd=ZmFrZQ" {
		t.Errorf("architecture sync %+v", arch)
	}

	ooo := byTitle(res, "Out of office")[0]
	if !ooo.AllDay || ooo.Transparency != model.Transparent || ooo.End.Sub(ooo.Start) != 72*time.Hour {
		t.Errorf("out of office %+v", ooo)
	}
	lunch := byTitle(res, "Lunch")[0]
	if lunch.Transparency != model.Transparent || !lunch.Start.Equal(utc(2026, 11, 3, 17, 0)) {
		t.Errorf("lunch %+v", lunch)
	}

	// The Teams link of the series sits inside a description in angle brackets;
	// it is found on the series master when its instance is in the window.
	later := expand(t, readFixture(t, "outlook.ics"), utc(2026, 11, 9, 0, 0), utc(2026, 11, 12, 0, 0), time.UTC, "taylor.smith@contoso.example")
	nov := byTitle(later, "Monthly all-hands")
	if len(nov) != 1 || !nov[0].Start.Equal(utc(2026, 11, 10, 19, 0)) ||
		!strings.HasPrefix(nov[0].MeetingURL, "https://teams.microsoft.com/l/meetup-join/19%3ameeting_ZmFrZWlk%40thread.v2/0") ||
		strings.ContainsAny(nov[0].MeetingURL, "<> ") || nov[0].MyRSVP != model.RSVPAccepted {
		t.Errorf("november all-hands %+v", nov)
	}
	// Comma EXDATE: Dec 8 is excluded, Sep 8 too.
	dec := expand(t, readFixture(t, "outlook.ics"), utc(2026, 12, 7, 0, 0), utc(2026, 12, 10, 0, 0), time.UTC)
	if len(dec.Occurrences) != 0 {
		t.Errorf("excluded December instance present: %+v", dec.Occurrences)
	}
}

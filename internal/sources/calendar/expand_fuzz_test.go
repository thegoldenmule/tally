package calendar

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FuzzExpand feeds arbitrary ICS documents to Expand: it must never panic or
// hang, and the instances it returns are bounded by the window.
func FuzzExpand(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "*.ics"))
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	for _, rule := range []string{
		"FREQ=SECONDLY", "FREQ=SECONDLY;INTERVAL=2147483647", "FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=30",
		"FREQ=DAILY;INTERVAL=99999999999999999999", "FREQ=MINUTELY;BYSECOND=0,1,2,3,4,5;BYMINUTE=0,1,2,3",
		"FREQ=YEARLY;BYWEEKNO=1,2,3,4,5,6,7,8;BYDAY=MO,TU,WE,TH,FR;BYYEARDAY=1,100,200;BYSETPOS=1,-1",
		"FREQ=DAILY;COUNT=9223372036854775807", "FREQ=MONTHLY;BYDAY=5FR;UNTIL=00010101T000000Z", "FREQ=BOGUS",
	} {
		f.Add(vcal(vevent("UID:a", "DTSTART:20260101T090000Z", "DTEND:20260101T100000Z", "RRULE:"+rule,
			"EXDATE:20260102T090000Z,garbage", "RDATE:20260105T090000Z")))
	}
	f.Add(vcal("BEGIN:VTIMEZONE\r\nTZID:X\r\nBEGIN:STANDARD\r\nDTSTART:garbage\r\nTZOFFSETTO:+9999\r\nEND:STANDARD\r\nEND:VTIMEZONE",
		vevent("UID:z", "DTSTART;TZID=Nowhere/Land:20260101T090000", "DTEND;TZID=X:20260101T100000")))
	f.Add(vcal(vevent("UID:o", "DTSTART:20260101T090000Z", "RRULE:FREQ=DAILY"),
		vevent("UID:o", "RECURRENCE-ID:20260102T090000Z", "DTSTART:20260103T090000Z", "STATUS:CANCELLED")))
	f.Add([]byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n" + strings.Repeat("X-A:b\r\n ", 1000)))
	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	w := WindowAt(now)
	f.Fuzz(func(t *testing.T, data []byte) {
		type out struct {
			res Result
			err error
		}
		done := make(chan out, 1)
		go func() {
			res, err := Expand(data, ExpandOptions{SourceID: "s", Emails: []string{"me@example.com"},
				Location: time.UTC, Window: w})
			done <- out{res, err}
		}()
		select {
		case o := <-done:
			if o.err != nil {
				return
			}
			for _, oc := range o.res.Occurrences {
				if !w.Contains(oc.Start) {
					t.Errorf("occurrence %s outside window: %v", oc.OccurrenceKey, oc.Start)
				}
			}
		case <-time.After(8 * time.Second):
			t.Fatal("Expand hung")
		}
	})
}

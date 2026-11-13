package mcpserver

import (
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func TestParseTimeOn(t *testing.T) {
	ny, err := loadZone("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	day := model.MustParseLocalDate("2026-11-12")
	spring := model.MustParseLocalDate("2026-03-08") // 02:00 → 03:00
	fall := model.MustParseLocalDate("2026-11-01")   // 02:00 → 01:00
	for _, c := range []struct {
		in   string
		date model.LocalDate
		want string // RFC 3339 in New York, or an error substring prefixed "!"
	}{
		{"09:00", day, "2026-11-12T09:00:00-05:00"},
		{"00:00", day, "2026-11-12T00:00:00-05:00"},
		{"23:59", day, "2026-11-12T23:59:00-05:00"},
		{"24:00", day, "2026-11-13T00:00:00-05:00"},
		{" 13:15 ", day, "2026-11-12T13:15:00-05:00"},
		{"2026-11-12T09:00:00-06:00", day, "2026-11-12T10:00:00-05:00"},
		{"2026-11-12T15:00:00Z", day, "2026-11-12T10:00:00-05:00"},
		{"01:59", spring, "2026-03-08T01:59:00-05:00"},
		{"03:00", spring, "2026-03-08T03:00:00-04:00"},
		{"02:30", spring, "!does not exist on 2026-03-08 in America/New_York"},
		{"00:59", fall, "2026-11-01T00:59:00-04:00"},
		{"02:00", fall, "2026-11-01T02:00:00-05:00"},
		{"01:30", fall, "!happens twice on 2026-11-01 in America/New_York (a DST change repeats it); give it with an explicit offset: 2026-11-01T01:30:00-04:00 or 2026-11-01T01:30:00-05:00"},
		{"2026-11-01T01:30:00-05:00", fall, "2026-11-01T01:30:00-05:00"},
		{"9:00", day, "!is not a time"},
		{"24:30", day, "!the latest is 24:00"},
		{"25:00", day, "!is not a time"},
		{"noon", day, "!is not a time"},
	} {
		got, err := parseTimeOn("start", c.in, c.date, ny)
		if strings.HasPrefix(c.want, "!") {
			if err == nil || !strings.Contains(err.Error(), c.want[1:]) {
				t.Errorf("%q on %s: %v, want error %q", c.in, c.date, err, c.want[1:])
			}
			continue
		}
		if err != nil || fmtTime(got, ny) != c.want {
			t.Errorf("%q on %s: %s %v, want %s", c.in, c.date, fmtTime(got, ny), err, c.want)
		}
	}
}

func TestTimeOutputs(t *testing.T) {
	chi, _ := loadZone("America/Chicago")
	at := time.Date(2026, 11, 12, 15, 0, 0, 0, time.UTC)
	if got := fmtTime(at, chi); got != "2026-11-12T09:00:00-06:00" {
		t.Fatalf("fmtTime %s", got)
	}
	for secs, want := range map[int64]int64{0: 0, -5: 0, 29: 0, 30: 1, 89: 1, 90: 2, 3600: 60} {
		if got := minutesOf(secs); got != want {
			t.Errorf("minutesOf(%d) = %d, want %d", secs, got, want)
		}
	}
	if got := spanMinutes(at, at.Add(14*time.Minute+31*time.Second)); got != 15 {
		t.Fatalf("spanMinutes %d", got)
	}
	if got := todayIn(time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC), chi); got.String() != "2026-11-12" {
		t.Fatalf("todayIn %s", got)
	}
	if _, err := parseDate("date", "2026-13-01"); err == nil || !strings.Contains(err.Error(), "use YYYY-MM-DD") {
		t.Fatalf("parseDate: %v", err)
	}
}

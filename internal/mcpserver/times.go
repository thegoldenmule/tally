package mcpserver

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// Time conventions (docs/MCP-PLAN.md §5.1 "Times"): outputs are RFC 3339
// with the local offset of the day's zone plus integer minutes; inputs are
// RFC 3339 or HH:MM, an HH:MM being resolved on the tool's date in the
// day's zone. A wall time that DST skips or repeats is an error that asks
// for an explicit offset, never a silent guess.

var zones sync.Map // IANA name → *time.Location

// loadZone is time.LoadLocation, cached (it reads tzdata on every call).
func loadZone(name string) (*time.Location, error) {
	if v, ok := zones.Load(name); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, err
	}
	zones.Store(name, loc)
	return loc, nil
}

// fmtTime formats t as RFC 3339 in loc (second precision, local offset).
func fmtTime(t time.Time, loc *time.Location) string {
	return t.In(loc).Format(time.RFC3339)
}

// minutesOf rounds seconds to whole minutes (half up).
func minutesOf(seconds int64) int64 {
	if seconds <= 0 {
		return 0
	}
	return (seconds + 30) / 60
}

// spanMinutes is the length of [start, end) in whole minutes.
func spanMinutes(start, end time.Time) int64 {
	return minutesOf(int64(end.Sub(start).Round(time.Second) / time.Second))
}

// parseDate parses a YYYY-MM-DD tool input.
func parseDate(field, s string) (model.LocalDate, error) {
	d, err := model.ParseLocalDate(strings.TrimSpace(s))
	if err != nil {
		return model.LocalDate{}, errorf(fmt.Sprintf("%s %q is not a date; use YYYY-MM-DD", field, s))
	}
	return d, nil
}

var clockRE = regexp.MustCompile(`^([01]\d|2[0-4]):([0-5]\d)$`)

// parseTimeOn parses a time input: RFC 3339 (any offset), or HH:MM on date
// in loc. "24:00" is the end of the day (the next day's start). A wall time
// that DST skips or repeats on date is an error naming the offsets to
// choose from.
func parseTimeOn(field, s string, date model.LocalDate, loc *time.Location) (time.Time, error) {
	s = strings.TrimSpace(s)
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	m := clockRE.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, errorf(fmt.Sprintf("%s %q is not a time; use HH:MM (local, on %s) or RFC 3339 with an offset", field, s, date))
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	if h == 24 {
		if mi != 0 {
			return time.Time{}, errorf(fmt.Sprintf("%s %q is not a time; the latest is 24:00", field, s))
		}
		return date.AddDays(1).Start(loc), nil
	}
	hits := wallTimes(date, h, mi, loc)
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return time.Time{}, errorf(fmt.Sprintf("%s %s does not exist on %s in %s (a DST change skips it); give the time in RFC 3339 with an explicit offset",
			field, s, date, loc))
	default:
		alts := make([]string, len(hits))
		for i, t := range hits {
			alts[i] = fmtTime(t, loc)
		}
		return time.Time{}, errorf(fmt.Sprintf("%s %s happens twice on %s in %s (a DST change repeats it); give it with an explicit offset: %s",
			field, s, date, loc, strings.Join(alts, " or ")))
	}
}

// wallTimes returns every instant whose wall clock in loc reads date h:mi,
// in time order: none when DST skips it, two when DST repeats it.
func wallTimes(date model.LocalDate, h, mi int, loc *time.Location) []time.Time {
	naive := time.Date(date.Year, date.Month, date.Day, h, mi, 0, 0, time.UTC)
	offsets := map[int]bool{}
	for k := -26; k <= 26; k++ {
		_, off := naive.Add(time.Duration(k) * time.Hour).In(loc).Zone()
		offsets[off] = true
	}
	var hits []time.Time
	for off := range offsets {
		t := naive.Add(-time.Duration(off) * time.Second)
		l := t.In(loc)
		if y, mo, d := l.Date(); y == date.Year && mo == date.Month && d == date.Day && l.Hour() == h && l.Minute() == mi {
			hits = append(hits, t)
		}
	}
	slices.SortFunc(hits, time.Time.Compare)
	return hits
}

// todayIn is the local date of now in loc.
func todayIn(now time.Time, loc *time.Location) model.LocalDate {
	return model.DateOf(now.In(loc))
}

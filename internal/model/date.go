package model

import (
	"fmt"
	"time"
)

// LocalDate is a calendar day without a time zone, such as 2026-11-02. It
// marshals as the string "YYYY-MM-DD" (JSON, text, OpenAPI `string`).
//
// The zero value is not a valid date; use [ParseLocalDate] or [DateOf].
type LocalDate struct {
	Year  int
	Month time.Month
	Day   int
}

// LocalDateLayout is the textual layout of a [LocalDate].
const LocalDateLayout = "2006-01-02"

// ParseLocalDate parses "YYYY-MM-DD". It rejects out-of-range days such as
// 2026-02-30.
func ParseLocalDate(s string) (LocalDate, error) {
	t, err := time.Parse(LocalDateLayout, s)
	if err != nil {
		return LocalDate{}, fmt.Errorf("model: invalid local date %q: %w", s, err)
	}
	return DateOf(t), nil
}

// MustParseLocalDate is [ParseLocalDate] for constants in tests; it panics on error.
func MustParseLocalDate(s string) LocalDate {
	d, err := ParseLocalDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

// DateOf returns the calendar day of t in t's own location.
func DateOf(t time.Time) LocalDate {
	y, m, d := t.Date()
	return LocalDate{Year: y, Month: m, Day: d}
}

// IsZero reports whether d is the zero value.
func (d LocalDate) IsZero() bool { return d == LocalDate{} }

// String returns "YYYY-MM-DD".
func (d LocalDate) String() string {
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, d.Month, d.Day)
}

// Start returns local midnight at the start of d in loc. On a DST day the
// local day is 23 or 25 hours long, so callers must compute the end as
// d.AddDays(1).Start(loc), never Start + 24h (PLAN.md §6.3).
func (d LocalDate) Start(loc *time.Location) time.Time {
	return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, loc)
}

// AddDays returns the date n days after d (n may be negative).
func (d LocalDate) AddDays(n int) LocalDate {
	return DateOf(time.Date(d.Year, d.Month, d.Day+n, 12, 0, 0, 0, time.UTC))
}

// Weekday returns the day of the week of d.
func (d LocalDate) Weekday() time.Weekday {
	return time.Date(d.Year, d.Month, d.Day, 12, 0, 0, 0, time.UTC).Weekday()
}

// Before reports whether d is earlier than o.
func (d LocalDate) Before(o LocalDate) bool { return d.String() < o.String() }

// MarshalText implements [encoding.TextMarshaler].
func (d LocalDate) MarshalText() ([]byte, error) {
	if d.IsZero() {
		return nil, fmt.Errorf("model: cannot marshal zero LocalDate")
	}
	return []byte(d.String()), nil
}

// UnmarshalText implements [encoding.TextUnmarshaler].
func (d *LocalDate) UnmarshalText(b []byte) error {
	v, err := ParseLocalDate(string(b))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

// ISOWeek identifies an ISO 8601 week such as "2026-W45". It is used by
// GET /api/weeks/{isoWeek}.
type ISOWeek struct {
	Year int
	Week int
}

// ParseISOWeek parses "YYYY-Www".
func ParseISOWeek(s string) (ISOWeek, error) {
	var w ISOWeek
	if _, err := fmt.Sscanf(s, "%4d-W%2d", &w.Year, &w.Week); err != nil || len(s) != 8 {
		return ISOWeek{}, fmt.Errorf("model: invalid ISO week %q", s)
	}
	if w.Week < 1 || w.Week > 53 || w.Monday().ISOWeekOf() != w {
		return ISOWeek{}, fmt.Errorf("model: ISO week %q does not exist", s)
	}
	return w, nil
}

// ISOWeekOf returns the ISO week that contains d.
func (d LocalDate) ISOWeekOf() ISOWeek {
	y, w := time.Date(d.Year, d.Month, d.Day, 12, 0, 0, 0, time.UTC).ISOWeek()
	return ISOWeek{Year: y, Week: w}
}

// Monday returns the first day (Monday) of w.
func (w ISOWeek) Monday() LocalDate {
	// January 4th is always in ISO week 1.
	jan4 := time.Date(w.Year, time.January, 4, 12, 0, 0, 0, time.UTC)
	offset := (int(jan4.Weekday()) + 6) % 7 // days since Monday
	return DateOf(jan4).AddDays(-offset + (w.Week-1)*7)
}

// String returns "YYYY-Www".
func (w ISOWeek) String() string { return fmt.Sprintf("%04d-W%02d", w.Year, w.Week) }

// MarshalText implements [encoding.TextMarshaler].
func (w ISOWeek) MarshalText() ([]byte, error) { return []byte(w.String()), nil }

// UnmarshalText implements [encoding.TextUnmarshaler].
func (w *ISOWeek) UnmarshalText(b []byte) error {
	v, err := ParseISOWeek(string(b))
	if err != nil {
		return err
	}
	*w = v
	return nil
}

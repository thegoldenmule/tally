package model

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Duration is a settings duration that marshals as a short Go duration string
// such as "2m", "1h30m" or "24h". Unmarshalling also accepts a whole number of
// days with a "d" suffix ("7d").
type Duration time.Duration

// Std returns d as a [time.Duration].
func (d Duration) Std() time.Duration { return time.Duration(d) }

// String formats d without zero components: 2m, 1h30m, 24h, 90s.
func (d Duration) String() string {
	v := time.Duration(d)
	if v == 0 {
		return "0s"
	}
	s := v.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// ParseDuration parses a Go duration string or "<n>d".
func ParseDuration(s string) (Duration, error) {
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil {
			return 0, fmt.Errorf("model: invalid duration %q", s)
		}
		return Duration(time.Duration(days) * 24 * time.Hour), nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("model: invalid duration %q: %w", s, err)
	}
	return Duration(v), nil
}

// MarshalText implements [encoding.TextMarshaler].
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText implements [encoding.TextUnmarshaler].
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

// ClockTime is a local wall-clock time "HH:MM" (24 h), used for work hours and
// review_time. "24:00" is allowed only as the end of a [ClockRange].
type ClockTime string

// Minutes returns the minutes since local midnight (0–1440).
func (c ClockTime) Minutes() (int, error) {
	s := string(c)
	if len(s) != 5 || s[2] != ':' {
		return 0, fmt.Errorf("model: invalid clock time %q (want HH:MM)", s)
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || m < 0 || m > 59 || h > 24 || (h == 24 && m != 0) {
		return 0, fmt.Errorf("model: invalid clock time %q", s)
	}
	return h*60 + m, nil
}

// ClockRange is a half-open local wall-clock range [Start, End).
type ClockRange struct {
	Start ClockTime `json:"start" doc:"Local start time, HH:MM"`
	End   ClockTime `json:"end" doc:"Local end time, HH:MM (24:00 allowed)"`
}

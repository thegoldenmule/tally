package engine

import (
	"errors"
	"os"
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
)

// fakeZone replaces the system zone sources for one test.
func fakeZone(t *testing.T, env map[string]string, link string, local string) {
	t.Helper()
	old := sysZone
	t.Cleanup(func() { sysZone = old })
	sysZone = zoneSources{
		lookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok },
		readlink: func(string) (string, error) {
			if link == "" {
				return "", os.ErrNotExist
			}
			return link, nil
		},
		local: func() string { return local },
	}
}

// TestResolveZoneFallbacks unit-tests the "system" fallback chain (TZ, the
// /etc/localtime link, time.Local's name) on simulated machines, including
// Windows without an IANA name, which must end at ErrSystemZoneUnknown (the
// API's 409), never at "Local" or an opaque error.
func TestResolveZoneFallbacks(t *testing.T) {
	cases := []struct {
		name  string
		env   map[string]string
		link  string
		local string
		want  string // "" = ErrSystemZoneUnknown
	}{
		{"windows: no TZ, no link, Local", nil, "", "Local", ""},
		{"windows: empty TZ", map[string]string{"TZ": ""}, "", "Local", ""},
		{"windows: POSIX TZ rule that does not load", map[string]string{"TZ": "EST+5"}, "", "Local", ""},
		{"windows: TZ names a zone", map[string]string{"TZ": "Asia/Kathmandu"}, "", "Local", "Asia/Kathmandu"},
		{"windows: Go knows the IANA name", nil, "", "Europe/London", "Europe/London"},
		{"macOS link", nil, "/var/db/timezone/zoneinfo/Australia/Lord_Howe", "Local", "Australia/Lord_Howe"},
		{"linux link", nil, "/usr/share/zoneinfo/Pacific/Kiritimati", "Local", "Pacific/Kiritimati"},
		{"relative link", nil, "../usr/share/zoneinfo/America/Chicago", "Local", "America/Chicago"},
		{"link outside zoneinfo falls through", nil, "/etc/mytz", "Local", ""},
		{"link to an unknown zone falls through to Local's name", nil, "/usr/share/zoneinfo/Mars/Olympus", "Asia/Kolkata", "Asia/Kolkata"},
		{"TZ wins over the link", map[string]string{"TZ": ":Etc/GMT+12"}, "/usr/share/zoneinfo/America/Chicago", "Local", "Etc/GMT+12"},
		// A set TZ decides: one that does not load never falls through to
		// another zone (it would silently track the wrong one).
		{"bad TZ does not fall through to the link", map[string]string{"TZ": "Not/AZone"}, "/usr/share/zoneinfo/America/Chicago", "Local", ""},
		{"POSIX TZ rule on macOS/Linux is unknown", map[string]string{"TZ": "EST+5"}, "/var/db/timezone/zoneinfo/America/Chicago", "UTC", ""},
		{"TZ file path resolves through its link", map[string]string{"TZ": ":/etc/localtime"}, "/usr/share/zoneinfo/Europe/London", "UTC", "Europe/London"},
		{"TZ file path without a zoneinfo link is unknown", map[string]string{"TZ": "/etc/mytz"}, "", "UTC", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fakeZone(t, c.env, c.link, c.local)
			for _, setting := range []string{model.TimezoneSystem, ""} {
				loc, err := ResolveZone(setting)
				switch {
				case c.want == "" && !errors.Is(err, ErrSystemZoneUnknown):
					t.Errorf("%q: %v, %v; want ErrSystemZoneUnknown", setting, loc, err)
				case c.want != "" && (err != nil || loc.String() != c.want):
					t.Errorf("%q: %v, %v; want %s", setting, loc, err, c.want)
				}
			}
			// An explicit setting never consults the system.
			if loc, err := ResolveZone("Pacific/Chatham"); err != nil || loc.String() != "Pacific/Chatham" {
				t.Errorf("explicit: %v, %v", loc, err)
			}
		})
	}
}

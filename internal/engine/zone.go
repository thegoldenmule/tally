package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tally/internal/model"
)

// ErrSystemZoneUnknown is returned by [ResolveZone] when settings.timezone
// is "system" and the operating system's zone has no discoverable IANA
// name (typically Windows without TZ set). Callers should ask the user to
// set the timezone setting rather than fall back to time.Local.
var ErrSystemZoneUnknown = errors.New("engine: the system time zone has no IANA name; set the timezone setting")

// ResolveZone turns the timezone setting into the named *time.Location that
// [Propose] needs. An IANA name is loaded with time.LoadLocation. "system"
// (or empty) resolves to the system zone's IANA name, from, in order:
//  1. the TZ environment variable (":Area/City" and zoneinfo paths accepted);
//  2. the target of the /etc/localtime symlink (…/zoneinfo/Area/City);
//  3. time.Local, when Go already knows it by an IANA name.
//
// It never returns a location named "Local": that name would make the
// DayModel's timezone and inputs hash depend on the machine instead of the
// setting. It reads the environment and the filesystem, so it belongs to
// the caller's I/O layer; Propose itself stays pure.
func ResolveZone(setting string) (*time.Location, error) {
	switch setting {
	case "", model.TimezoneSystem:
		name, ok := systemZoneName()
		if !ok {
			return nil, ErrSystemZoneUnknown
		}
		return loadNamed(name)
	case "Local":
		return nil, fmt.Errorf("engine: timezone %q is not an IANA name", setting)
	}
	return loadNamed(setting)
}

func loadNamed(name string) (*time.Location, error) {
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("engine: timezone %q: %w", name, err)
	}
	if loc.String() == "Local" {
		return nil, fmt.Errorf("engine: timezone %q resolved to Local", name)
	}
	return loc, nil
}

// systemZoneName finds the IANA name of the system zone.
func systemZoneName() (string, bool) {
	if tz, ok := os.LookupEnv("TZ"); ok && tz != "" {
		if name := zoneFromPath(strings.TrimPrefix(tz, ":")); name != "" {
			return name, true
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if name := zoneFromPath(target); name != "" && strings.Contains(filepath.ToSlash(target), "zoneinfo/") {
			return name, true
		}
	}
	if n := time.Local.String(); n != "Local" && n != "" {
		return n, true
	}
	return "", false
}

// zoneFromPath returns "Area/City" for a zoneinfo path, or s itself when it
// is already a zone name.
func zoneFromPath(s string) string {
	s = filepath.ToSlash(s)
	if i := strings.LastIndex(s, "zoneinfo/"); i >= 0 {
		return s[i+len("zoneinfo/"):]
	}
	if strings.HasPrefix(s, "/") {
		return "" // a TZ file path outside zoneinfo has no name
	}
	return s
}

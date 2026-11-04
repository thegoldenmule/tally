package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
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

// zoneSources are where [systemZoneName] looks for the system zone; tests
// replace them to simulate other machines (Windows without TZ, a POSIX TZ
// rule, a copied /etc/localtime).
type zoneSources struct {
	lookupEnv func(string) (string, bool)
	readlink  func(string) (string, error)
	local     func() string // time.Local's name
}

var sysZone = zoneSources{
	lookupEnv: os.LookupEnv,
	readlink:  os.Readlink,
	local:     func() string { return time.Local.String() },
}

// systemZoneName finds the IANA name of the system zone. When TZ is set
// and non-empty it decides: a value that does not name a loadable zone (a
// POSIX rule such as TZ="EST+5", an unknown name) makes the zone unknown,
// so the caller ends at [ErrSystemZoneUnknown] (the API's 409 asking for
// the setting) instead of silently using /etc/localtime or time.Local.
// Without TZ, a link or time.Local name that does not load is skipped.
func systemZoneName() (string, bool) {
	loads := func(name string) bool {
		if name == "" || name == "Local" {
			return false
		}
		_, err := time.LoadLocation(name)
		return err == nil
	}
	if tz, ok := sysZone.lookupEnv("TZ"); ok && tz != "" {
		// TZ set and non-empty is what the system uses: if it does not name
		// a zone this build can load, the zone is unknown. Falling through
		// to /etc/localtime or time.Local would silently pick another zone.
		// A TZ file path outside zoneinfo (":/etc/localtime" in many
		// containers) names the zone its symlink points at.
		p := strings.TrimPrefix(tz, ":")
		name := zoneFromPath(p)
		if name == "" && strings.HasPrefix(filepath.ToSlash(p), "/") {
			if target, err := sysZone.readlink(p); err == nil && strings.Contains(filepath.ToSlash(target), "zoneinfo/") {
				name = zoneFromPath(target)
			}
		}
		if loads(name) {
			return name, true
		}
		return "", false
	}
	if target, err := sysZone.readlink("/etc/localtime"); err == nil {
		if name := zoneFromPath(target); strings.Contains(filepath.ToSlash(target), "zoneinfo/") && loads(name) {
			return name, true
		}
	}
	if n := sysZone.local(); loads(n) {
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

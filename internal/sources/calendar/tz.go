package calendar

import (
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // Windows has no zoneinfo database; embed one.

	ics "github.com/arran4/golang-ical"
)

// zoneResolver maps iCalendar TZIDs to *time.Location (PLAN.md §7.3):
//
//  1. an IANA name ("Europe/Berlin"), also with a Mozilla-style prefix
//     ("/mozilla.org/20050126_1/Europe/Berlin");
//  2. a Windows name through the generated CLDR windowsZones table;
//  3. a custom VTIMEZONE of the file, matched to an IANA zone by its
//     STANDARD/DAYLIGHT offsets (and transition months), else a fixed offset;
//  4. otherwise the configured local zone.
type zoneResolver struct {
	local  *time.Location
	custom map[string]*vtimezone
	cache  map[string]*time.Location
}

// vtimezone is the part of a VTIMEZONE the resolver uses.
type vtimezone struct {
	std, dst       int  // offsets from UTC in seconds
	hasDST         bool // a DAYLIGHT observance exists
	stdMon, dstMon int  // BYMONTH of the observances' RRULEs; 0 if unknown
}

func newZoneResolver(cal *ics.Calendar, local *time.Location) *zoneResolver {
	if local == nil {
		local = time.UTC
	}
	z := &zoneResolver{local: local, custom: map[string]*vtimezone{}, cache: map[string]*time.Location{}}
	if cal == nil {
		return z
	}
	for _, c := range cal.Components {
		tz, ok := c.(*ics.VTimezone)
		if !ok {
			continue
		}
		id := ""
		if p := getProp(&tz.ComponentBase, "TZID"); p != nil {
			id = p.Value
		}
		if id == "" {
			continue
		}
		if v := parseVTimezone(tz); v != nil {
			z.custom[id] = v
		}
	}
	return z
}

func parseVTimezone(tz *ics.VTimezone) *vtimezone {
	v := &vtimezone{}
	var haveStd bool
	var latestStd, latestDst string // DTSTART of the newest observance: lexical order of local times
	for _, sc := range tz.SubComponents() {
		var cb *ics.ComponentBase
		var isDST bool
		switch o := sc.(type) {
		case *ics.Standard:
			cb = &o.ComponentBase
		case *ics.Daylight:
			cb, isDST = &o.ComponentBase, true
		default:
			continue
		}
		p := getProp(cb, "TZOFFSETTO")
		if p == nil {
			continue
		}
		off, ok := parseUTCOffset(p.Value)
		if !ok {
			continue
		}
		start := ""
		if d := getProp(cb, "DTSTART"); d != nil {
			start = d.Value
		}
		mon := 0
		if r := getProp(cb, "RRULE"); r != nil {
			for _, part := range strings.Split(r.Value, ";") {
				if m, ok := strings.CutPrefix(part, "BYMONTH="); ok {
					mon, _ = strconv.Atoi(strings.Split(m, ",")[0])
				}
			}
		}
		if isDST {
			if !v.hasDST || start >= latestDst {
				v.hasDST, v.dst, v.dstMon, latestDst = true, off, mon, start
			}
		} else if !haveStd || start >= latestStd {
			haveStd, v.std, v.stdMon, latestStd = true, off, mon, start
		}
	}
	if !haveStd {
		if !v.hasDST {
			return nil
		}
		v.std = v.dst
	}
	return v
}

// parseUTCOffset parses "+HHMM" or "-HHMMSS".
func parseUTCOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) < 5 || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	h, e1 := strconv.Atoi(s[1:3])
	m, e2 := strconv.Atoi(s[3:5])
	sec := 0
	var e3 error
	if len(s) >= 7 {
		sec, e3 = strconv.Atoi(s[5:7])
	}
	if e1 != nil || e2 != nil || e3 != nil {
		return 0, false
	}
	off := h*3600 + m*60 + sec
	if s[0] == '-' {
		off = -off
	}
	return off, true
}

// loc resolves tzid. An empty tzid is floating time and gives the local zone.
func (z *zoneResolver) loc(tzid string) *time.Location {
	tzid = strings.Trim(strings.TrimSpace(tzid), `"`)
	if tzid == "" {
		return z.local
	}
	if l, ok := z.cache[tzid]; ok {
		return l
	}
	l := z.resolve(tzid)
	z.cache[tzid] = l
	return l
}

func (z *zoneResolver) resolve(tzid string) *time.Location {
	if iana, ok := windowsZones[tzid]; ok {
		if l, err := time.LoadLocation(iana); err == nil {
			return l
		}
	}
	if l := loadIANA(tzid); l != nil {
		return l
	}
	if v, ok := z.custom[tzid]; ok {
		if l := matchVTimezone(v); l != nil {
			return l
		}
		return time.FixedZone(tzid, v.std)
	}
	return z.local
}

// loadIANA loads an IANA name, tolerating path prefixes such as
// "/mozilla.org/20050126_1/Europe/Berlin" and "/softwarestudio.org/Tzfile/...".
func loadIANA(id string) *time.Location {
	for id != "" {
		if l, err := time.LoadLocation(id); err == nil && (strings.Contains(id, "/") || isSimpleIANA(id)) {
			return l
		}
		_, rest, ok := strings.Cut(strings.TrimPrefix(id, "/"), "/")
		if !ok {
			return nil
		}
		id = rest
	}
	return nil
}

// isSimpleIANA accepts the slash-less names that are real zones, so that a
// tzid like "UTC" resolves but arbitrary strings fall through.
func isSimpleIANA(id string) bool {
	switch id {
	case "UTC", "GMT", "UCT", "Zulu", "Universal", "EST", "MST", "HST", "EST5EDT", "CST6CDT", "MST7MDT", "PST8PDT", "CET", "EET", "MET", "WET":
		return true
	}
	return false
}

var (
	candidateOnce sync.Once
	candidateLocs []*time.Location
)

// matchVTimezone finds the first IANA candidate whose 2025 offsets (and, when
// the VTIMEZONE says so, transition months) agree with v.
func matchVTimezone(v *vtimezone) *time.Location {
	candidateOnce.Do(func() {
		for _, id := range ianaCandidates {
			if l, err := time.LoadLocation(id); err == nil {
				candidateLocs = append(candidateLocs, l)
			}
		}
	})
	for _, l := range candidateLocs {
		if zoneMatches(l, v) {
			return l
		}
	}
	return nil
}

func zoneMatches(l *time.Location, v *vtimezone) bool {
	// Scan 2025 day by day (noon local) for the offsets and transitions.
	lo, hi := int(^uint(0)>>1), -int(^uint(0)>>1)
	startMon, endMon := 0, 0
	prev := 0
	var offs []int
	days := make([]time.Time, 0, 365)
	for d := time.Date(2025, 1, 1, 12, 0, 0, 0, l); d.Year() == 2025; d = d.AddDate(0, 0, 1) {
		days = append(days, d)
		_, o := d.Zone()
		offs = append(offs, o)
		lo, hi = min(lo, o), max(hi, o)
	}
	if !v.hasDST || v.dst == v.std {
		return lo == hi && lo == v.std
	}
	if lo != min(v.std, v.dst) || hi != max(v.std, v.dst) {
		return false
	}
	if v.stdMon == 0 || v.dstMon == 0 {
		return true
	}
	for i, o := range offs {
		if i > 0 && o != prev {
			if o == hi {
				startMon = int(days[i].Month())
			} else {
				endMon = int(days[i].Month())
			}
		}
		prev = o
	}
	return startMon == v.dstMon && endMon == v.stdMon
}

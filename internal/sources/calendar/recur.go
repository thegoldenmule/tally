package calendar

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	ics "github.com/arran4/golang-ical"
	"github.com/teambition/rrule-go"

	"github.com/thegoldenmule/tally/internal/model"
)

// Window is the span a poll covers (PLAN.md §7.3): only occurrences whose
// start is in [From, To) are produced or can be removed.
type Window struct{ From, To time.Time }

// Contains reports whether t is inside the window.
func (w Window) Contains(t time.Time) bool { return !t.Before(w.From) && t.Before(w.To) }

// WindowAt returns the standard window around now: -21 days to +2 days.
func WindowAt(now time.Time) Window {
	return Window{From: now.AddDate(0, 0, -21), To: now.AddDate(0, 0, 2)}
}

// ExpandOptions configures [Expand].
type ExpandOptions struct {
	// SourceID is copied into every occurrence.
	SourceID string
	// Emails are the user's addresses (identity.emails), matched against
	// ORGANIZER and ATTENDEE case-insensitively.
	Emails []string
	// Location is the zone for floating times and all-day dates (default UTC).
	Location *time.Location
	// Window clamps the expansion.
	Window Window
}

// Result is the outcome of expanding one ICS document.
type Result struct {
	// Occurrences are the non-cancelled occurrences starting inside the
	// window. Cancelled instances (STATUS:CANCELLED, or EXDATE) are absent,
	// which makes them removals in the window-scoped diff.
	Occurrences []model.CalendarOccurrence
	// Outside holds single events and RECURRENCE-ID overrides whose start is
	// outside the window. The diff uses them to turn "moved out of the
	// window" into an update instead of a removal. Infinite recurrences are
	// not enumerated here.
	Outside []model.CalendarOccurrence
}

// Merge appends other to r.
func (r *Result) Merge(other Result) {
	r.Occurrences = append(r.Occurrences, other.Occurrences...)
	r.Outside = append(r.Outside, other.Outside...)
}

// Expand parses one ICS document and expands it over opt.Window: RRULE and
// RDATE expansion, EXDATE (including comma lists) removal, RECURRENCE-ID
// overrides merged by UID plus original start, STATUS:CANCELLED removal, and
// normalization to [model.CalendarOccurrence]. Occurrence keys are the UID for
// single events and UID@original-start for recurring instances (a moved
// instance keeps the key of its original start). The result is sorted.
func Expand(data []byte, opt ExpandOptions) (Result, error) {
	cal, err := ics.ParseCalendar(strings.NewReader(string(data)))
	if err != nil {
		return Result{}, fmt.Errorf("calendar: parse ics: %w", err)
	}
	if opt.Location == nil {
		opt.Location = time.UTC
	}
	e := &expander{
		opt:    opt,
		zones:  newZoneResolver(cal, opt.Location),
		emails: map[string]bool{},
	}
	for _, m := range opt.Emails {
		e.emails[strings.ToLower(strings.TrimSpace(m))] = true
	}
	type group struct {
		masters   []*ics.VEvent
		overrides []*ics.VEvent
	}
	groups := map[string]*group{}
	var order []string
	for _, c := range cal.Components {
		ev, ok := c.(*ics.VEvent)
		if !ok {
			continue
		}
		uid := textProp(&ev.ComponentBase, "UID")
		if uid == "" {
			uid = "nouid-" + shortHash(textProp(&ev.ComponentBase, "SUMMARY")+"|"+propValue(&ev.ComponentBase, "DTSTART"))
		}
		g := groups[uid]
		if g == nil {
			g = &group{}
			groups[uid] = g
			order = append(order, uid)
		}
		if getProp(&ev.ComponentBase, "RECURRENCE-ID") != nil {
			g.overrides = append(g.overrides, ev)
		} else {
			g.masters = append(g.masters, ev)
		}
	}
	var res Result
	for _, uid := range order {
		g := groups[uid]
		overridden := map[string]bool{}
		for _, ov := range g.overrides {
			rid, ok := e.timeProp(getProp(&ov.ComponentBase, "RECURRENCE-ID"))
			if !ok {
				continue
			}
			overridden[instantKey(rid, e.opt.Location)] = true
			e.emit(&res, uid, ov, rid, nil, "")
		}
		for _, m := range g.masters {
			e.expandMaster(&res, uid, m, overridden)
		}
	}
	sortOccurrences(res.Occurrences)
	sortOccurrences(res.Outside)
	return res, nil
}

func sortOccurrences(o []model.CalendarOccurrence) {
	sort.Slice(o, func(i, j int) bool {
		if !o[i].Start.Equal(o[j].Start) {
			return o[i].Start.Before(o[j].Start)
		}
		return o[i].OccurrenceKey < o[j].OccurrenceKey
	})
}

type expander struct {
	opt    ExpandOptions
	zones  *zoneResolver
	emails map[string]bool
}

// icsTime is a parsed DATE or DATE-TIME.
type icsTime struct {
	t    time.Time
	date bool
}

// Guards against pathological rules (FREQ=SECONDLY from years ago): at most
// maxExpand instances inside the window per rule, and maxIterations steps of
// the rule in total.
const (
	maxExpand     = 5000
	maxIterations = 500000
)

func (e *expander) expandMaster(res *Result, uid string, ev *ics.VEvent, overridden map[string]bool) {
	cb := &ev.ComponentBase
	start, ok := e.timeProp(getProp(cb, "DTSTART"))
	if !ok {
		return
	}
	var rules, rdates []*ics.IANAProperty
	rules = getProps(cb, "RRULE")
	rdates = getProps(cb, "RDATE")
	if len(rules) == 0 && len(rdates) == 0 {
		e.emit(res, uid, ev, start, &start, "")
		return
	}
	excluded := map[string]bool{}
	for _, p := range getProps(cb, "EXDATE") {
		for _, t := range e.timeList(p) {
			excluded[instantKey(t, e.opt.Location)] = true
		}
	}
	instances := map[string]icsTime{}
	add := func(t icsTime) {
		k := instantKey(t, e.opt.Location)
		if excluded[k] || overridden[k] {
			return
		}
		instances[k] = t
	}
	// Window bounds in the instance's own zone arithmetic.
	from, to := e.opt.Window.From, e.opt.Window.To
	brokenRule := false
	// Rules are expanded on wall times (held in UTC) of DTSTART's zone, and
	// each instance is then mapped to an instant (see fromWall), so a series
	// keeps its local time across DST changes in every zone. The window is
	// widened by the largest UTC offset; instances outside it are dropped
	// by emit.
	loc := start.t.Location()
	const maxOffset = 15 * time.Hour
	for _, p := range rules {
		opt, err := rrule.StrToROptionInLocation(p.Value, time.UTC)
		if err != nil {
			continue
		}
		opt.Dtstart = wallOf(start.t, loc)
		if start.date { // a DATE series recurs at midnight, even from a day whose midnight is skipped
			opt.Dtstart = time.Date(opt.Dtstart.Year(), opt.Dtstart.Month(), opt.Dtstart.Day(), 0, 0, 0, 0, time.UTC)
		}
		if !opt.Until.IsZero() && untilUTCRe.MatchString(p.Value) {
			opt.Until = wallOf(opt.Until, loc)
		}
		rr, err := rrule.NewRRule(*opt)
		if err != nil {
			continue
		}
		// Iterate (not Between) so that sub-daily rules are capped: at most
		// maxIterations steps in total and maxExpand instances in the window.
		if !iterateRule(rr, from.Add(-maxOffset), to.Add(maxOffset), func(w time.Time) { add(icsTime{fromWall(w, loc), start.date}) }) {
			brokenRule = true
		}
	}
	for _, p := range rdates {
		for _, t := range e.timeList(p) {
			add(t)
		}
	}
	// A rule that failed to parse still yields the base instance.
	if len(rules) > 0 && len(instances) == 0 && (brokenRule || !e.anyRuleParses(rules, start)) {
		add(start)
	}
	// RDATE/RRULE series may include DTSTART itself; RFC 5545 says DTSTART is
	// always the first instance, which Between already returns for RRULE.
	if len(rules) == 0 {
		add(start)
	}
	keys := make([]string, 0, len(instances))
	for k := range instances {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := instances[k]
		e.emit(res, uid, ev, t, &start, k)
	}
}

// iterateRule calls add for the instances of rr inside [from, to), capped at
// maxIterations steps and maxExpand instances. rrule-go panics on some rules
// it accepts (for example BYDAY=8FR, found by FuzzExpand); that is recovered
// and reported as ok == false so one bad feed cannot crash the daemon.
func iterateRule(rr *rrule.RRule, from, to time.Time, add func(time.Time)) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	next := rr.Iterator()
	inWindow := 0
	for i := 0; i < maxIterations && inWindow < maxExpand; i++ {
		t, more := next()
		if !more || !t.Before(to) {
			break
		}
		if t.Before(from) {
			continue
		}
		inWindow++
		add(t)
	}
	return true
}

func (e *expander) anyRuleParses(rules []*ics.IANAProperty, start icsTime) bool {
	for _, p := range rules {
		if _, err := rrule.StrToROptionInLocation(p.Value, start.t.Location()); err == nil {
			return true
		}
	}
	return false
}

// emit normalizes one instance. orig is the instance's original start (the
// recurrence id for overrides, the expanded start for masters); masterStart is
// nil for overrides. For a master the effective start is the original; for an
// override it comes from the override's own DTSTART.
func (e *expander) emit(res *Result, uid string, ev *ics.VEvent, orig icsTime, masterStart *icsTime, key string) {
	cb := &ev.ComponentBase
	status := model.MeetingConfirmed
	switch strings.ToUpper(strings.TrimSpace(propValue(cb, "STATUS"))) {
	case "CANCELLED":
		return
	case "TENTATIVE":
		status = model.MeetingTentative
	}
	start := orig
	if masterStart == nil { // override: its own DTSTART, defaulting to the original
		if s, ok := e.timeProp(getProp(cb, "DTSTART")); ok {
			start = s
		}
	}
	end := e.endOf(cb, start, masterStart != nil && key != "")
	// Single events use the UID alone; recurring instances and overrides
	// UID@original start.
	occKey := uid
	switch {
	case masterStart == nil:
		occKey = uid + "@" + instantKey(orig, e.opt.Location)
	case key != "":
		occKey = uid + "@" + key
	}
	occ := e.normalize(cb, occKey, start, end, status)
	if e.opt.Window.Contains(occ.Start) {
		res.Occurrences = append(res.Occurrences, occ)
	} else if masterStart == nil || key == "" {
		res.Outside = append(res.Outside, occ)
	}
}

// endOf returns the end of an instance starting at start: DTEND, else
// start+DURATION, else a day for all-day and zero length otherwise. For
// recurring masters DTEND/DURATION are a length applied to every instance.
func (e *expander) endOf(cb *ics.ComponentBase, start icsTime, recurring bool) icsTime {
	masterStart := start
	if recurring {
		if s, ok := e.timeProp(getProp(cb, "DTSTART")); ok {
			masterStart = s
		}
	}
	var length time.Duration
	have := false
	if p := getProp(cb, "DTEND"); p != nil {
		if t, ok := e.timeProp(p); ok {
			have = true
			if t.date || masterStart.date {
				// Whole days, computed on the calendar so DST does not skew them.
				days := int(t.t.Sub(masterStart.t).Round(time.Hour*12) / (24 * time.Hour))
				return icsTime{addWallDays(start, days), start.date}
			}
			length = t.t.Sub(masterStart.t)
		}
	}
	if !have {
		if p := getProp(cb, "DURATION"); p != nil {
			if d, ok := parseICSDuration(p.Value); ok {
				have = true
				if masterStart.date {
					return icsTime{addWallDays(start, int(d/(24*time.Hour))), true}
				}
				length = d
			}
		}
	}
	if !have && start.date {
		return icsTime{addWallDays(start, 1), true}
	}
	if length < 0 {
		length = 0
	}
	return icsTime{start.t.Add(length), start.date}
}

var meetingURLRe = regexp.MustCompile(`(?i)https?://[a-z0-9.-]*(?:zoom\.us|zoomgov\.com|teams\.microsoft\.com|teams\.live\.com|meet\.google\.com|webex\.com|gotomeeting\.com|gotomeet\.me|whereby\.com|bluejeans\.com|chime\.aws|meet\.jit\.si|around\.co|slack\.com/huddle)[^\s<>"')\]\\]*`)

func (e *expander) normalize(cb *ics.ComponentBase, key string, start, end icsTime, status model.MeetingStatus) model.CalendarOccurrence {
	occ := model.CalendarOccurrence{
		OccurrenceKey: key,
		SourceID:      e.opt.SourceID,
		Start:         start.t.UTC(),
		End:           end.t.UTC(),
		AllDay:        start.date,
		Title:         strings.TrimSpace(textProp(cb, "SUMMARY")),
		Status:        status,
		MyRSVP:        model.RSVPNone,
		Transparency:  model.Opaque,
	}
	if strings.EqualFold(strings.TrimSpace(propValue(cb, "TRANSP")), "TRANSPARENT") ||
		strings.EqualFold(strings.TrimSpace(propValue(cb, "X-MICROSOFT-CDO-BUSYSTATUS")), "FREE") {
		occ.Transparency = model.Transparent
	}
	if p := getProp(cb, "ORGANIZER"); p != nil {
		occ.Organizer = mailto(p.Value)
		occ.OrganizerIsMe = occ.Organizer != "" && e.emails[occ.Organizer]
	}
	for _, p := range getProps(cb, "ATTENDEE") {
		occ.AttendeeCount++
		addr := mailto(p.Value)
		if addr == "" || !e.emails[addr] {
			continue
		}
		switch strings.ToUpper(param(p, "PARTSTAT")) {
		case "ACCEPTED":
			occ.MyRSVP = model.RSVPAccepted
		case "TENTATIVE":
			occ.MyRSVP = model.RSVPTentative
		case "DECLINED":
			occ.MyRSVP = model.RSVPDeclined
		default: // NEEDS-ACTION, DELEGATED, absent
			occ.MyRSVP = model.RSVPNeedsAction
		}
	}
	occ.MeetingURL = findMeetingURL(cb)
	occ.Hash = hashOccurrence(occ)
	return occ
}

func findMeetingURL(cb *ics.ComponentBase) string {
	for _, src := range []string{
		propValue(cb, "X-GOOGLE-CONFERENCE"),
		textProp(cb, "LOCATION"),
		textProp(cb, "DESCRIPTION"),
		propValue(cb, "URL"),
	} {
		if m := meetingURLRe.FindString(src); m != "" {
			return strings.TrimRight(m, ".,;:")
		}
	}
	return ""
}

func hashOccurrence(o model.CalendarOccurrence) string {
	o.Hash = ""
	b, _ := json.Marshal(o) // times are UTC, so the encoding is canonical
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

// instantKey identifies an instance by its original start: a UTC timestamp,
// or the date for all-day instances.
func instantKey(t icsTime, loc *time.Location) string {
	if t.date {
		return t.t.In(loc).Format("20060102")
	}
	return t.t.UTC().Format("20060102T150405Z")
}

// --- property helpers (case-insensitive, no reliance on the library's typed getters) ---

func getProp(cb *ics.ComponentBase, name string) *ics.IANAProperty {
	for i := range cb.Properties {
		if strings.EqualFold(cb.Properties[i].IANAToken, name) {
			return &cb.Properties[i]
		}
	}
	return nil
}

func getProps(cb *ics.ComponentBase, name string) []*ics.IANAProperty {
	var out []*ics.IANAProperty
	for i := range cb.Properties {
		if strings.EqualFold(cb.Properties[i].IANAToken, name) {
			out = append(out, &cb.Properties[i])
		}
	}
	return out
}

func propValue(cb *ics.ComponentBase, name string) string {
	if p := getProp(cb, name); p != nil {
		return p.Value
	}
	return ""
}

// textProp returns a TEXT property with escapes resolved.
func textProp(cb *ics.ComponentBase, name string) string {
	return ics.FromText(propValue(cb, name))
}

func param(p *ics.IANAProperty, name string) string {
	for k, v := range p.ICalParameters {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return strings.Trim(v[0], `"`)
		}
	}
	return ""
}

// mailto extracts a lower-case address from "mailto:a@b" (any case).
func mailto(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 7 && strings.EqualFold(v[:7], "mailto:") {
		v = v[7:]
	}
	if !strings.Contains(v, "@") {
		return ""
	}
	return strings.ToLower(v)
}

// timeProp parses a DATE or DATE-TIME property.
func (e *expander) timeProp(p *ics.IANAProperty) (icsTime, bool) {
	if p == nil {
		return icsTime{}, false
	}
	return e.parseTime(strings.TrimSpace(p.Value), p)
}

// timeList parses a comma-separated EXDATE/RDATE value (RDATE periods keep
// only their start).
func (e *expander) timeList(p *ics.IANAProperty) []icsTime {
	var out []icsTime
	for _, part := range strings.Split(p.Value, ",") {
		part = strings.TrimSpace(part)
		if i := strings.Index(part, "/"); i > 0 {
			part = part[:i]
		}
		if part == "" {
			continue
		}
		if t, ok := e.parseTime(part, p); ok {
			out = append(out, t)
		}
	}
	return out
}

func (e *expander) parseTime(v string, p *ics.IANAProperty) (icsTime, bool) {
	if strings.EqualFold(param(p, "VALUE"), "DATE") || len(v) == 8 {
		t, err := time.Parse("20060102", v)
		return icsTime{fromWall(t, e.opt.Location), true}, err == nil
	}
	if strings.HasSuffix(v, "Z") || strings.HasSuffix(v, "z") {
		t, err := time.Parse("20060102T150405Z", strings.ToUpper(v))
		return icsTime{t, false}, err == nil
	}
	loc := e.zones.loc(param(p, "TZID"))
	layout := "20060102T150405"
	if len(v) == 13 {
		layout = "20060102T1504"
	}
	// A local time: its wall clock in loc, mapped per RFC 5545 §3.3.5.
	t, err := time.Parse(layout, v)
	return icsTime{fromWall(t, loc), false}, err == nil
}

// parseICSDuration parses an RFC 5545 DURATION such as "PT1H30M", "P1D", "-PT15M", "P1W".
func parseICSDuration(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	neg := false
	switch {
	case strings.HasPrefix(s, "-"):
		neg, s = true, s[1:]
	case strings.HasPrefix(s, "+"):
		s = s[1:]
	}
	if !strings.HasPrefix(s, "P") {
		return 0, false
	}
	s = s[1:]
	var total time.Duration
	inTime := false
	num := ""
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			num += string(r)
		case r == 'T':
			inTime = true
		default:
			n, err := strconv.Atoi(num)
			if err != nil {
				return 0, false
			}
			num = ""
			switch {
			case r == 'W' && !inTime:
				total += time.Duration(n) * 7 * 24 * time.Hour
			case r == 'D' && !inTime:
				total += time.Duration(n) * 24 * time.Hour
			case r == 'H' && inTime:
				total += time.Duration(n) * time.Hour
			case r == 'M' && inTime:
				total += time.Duration(n) * time.Minute
			case r == 'S' && inTime:
				total += time.Duration(n) * time.Second
			default:
				return 0, false
			}
		}
	}
	if neg {
		total = -total
	}
	return total, true
}

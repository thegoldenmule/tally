package perf

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// plannedMeeting is one occurrence as first synced, plus what happens to
// it later: moved (a second upsert the day before) or removed.
type plannedMeeting struct {
	occ     model.CalendarOccurrence
	moved   *model.CalendarOccurrence
	removed bool
}

var adhocTitles = []string{
	"ABC design review", "Globex weekly", "Customer call: Globex", "Sprint planning", "Retro",
	"Hiring loop: backend", "Architecture review", "Acme roadmap", "Incident review", "Coffee chat",
}

// plannedMeetings returns the meetings of day idx (deterministic, so any
// day can plan any other day's meetings).
func (g *Generator) plannedMeetings(idx int) []plannedMeeting {
	d := g.opts.From.AddDays(idx)
	kind := g.kindOf(idx, d)
	if kind != dayWork && kind != dayCrunch {
		return nil
	}
	r := g.dayRNG(idx, 2)
	var out []plannedMeeting
	occ := func(key, title string, startMin, minutes int, organizer string, attendees int) model.CalendarOccurrence {
		s := g.wall(d, float64(startMin))
		return model.CalendarOccurrence{
			OccurrenceKey: key + "@" + d.String(), SourceID: calendarSource, Start: s.UTC(), End: s.Add(time.Duration(minutes) * time.Minute).UTC(),
			Title: title, Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque,
			Organizer: organizer, AttendeeCount: attendees, MeetingURL: "https://meet.example.com/" + key,
		}
	}
	out = append(out, plannedMeeting{occ: occ("standup", "Daily standup", 9*60+30, 15, "lead@acme.example", 8)})
	switch d.Weekday() {
	case time.Tuesday:
		out = append(out, plannedMeeting{occ: occ("team-sync", "Team sync", 14*60, 60, "lead@acme.example", 12)})
	case time.Thursday:
		out = append(out, plannedMeeting{occ: occ("one-on-one", "1:1 with Sam", 11*60, 30, "sam@acme.example", 2)})
	case time.Friday:
		if d.Day%14 < 7 {
			o := occ("freeze", "Release freeze", 0, 24*60, "release@acme.example", 40)
			o.AllDay, o.Transparency = true, model.Transparent
			out = append(out, plannedMeeting{occ: o})
		}
	}
	for k, n := 0, 1+r.IntN(3); k < n; k++ {
		title := adhocTitles[r.IntN(len(adhocTitles))]
		start := 10*60 + 15*r.IntN(26) // 10:00–16:15
		o := occ(hexOf(r), title, start, 30*(1+r.IntN(2)), []string{"pm@acme.example", "ops@globex.example", "me@example.com"}[r.IntN(3)], 2+r.IntN(8))
		o.OrganizerIsMe = o.Organizer == "me@example.com"
		switch x := r.Float64(); {
		case x < 0.12:
			o.Status, o.MyRSVP = model.MeetingTentative, model.RSVPTentative
		case x < 0.2:
			o.MyRSVP = model.RSVPDeclined
		case x < 0.24:
			o.Transparency = model.Transparent
		}
		pm := plannedMeeting{occ: o}
		switch x := r.Float64(); {
		case x < 0.1:
			m := o
			m.Start, m.End = o.Start.Add(30*time.Minute), o.End.Add(30*time.Minute)
			pm.moved = &m
		case x < 0.13:
			pm.removed = true
		}
		out = append(out, pm)
	}
	for i := range out {
		out[i].occ.Hash = occHash(out[i].occ)
		if m := out[i].moved; m != nil {
			m.Hash = occHash(*m)
		}
	}
	return out
}

// finalMeetings are the occurrences of day idx as they stand at the end.
func (g *Generator) finalMeetings(idx int, _ model.LocalDate) []model.CalendarOccurrence {
	var out []model.CalendarOccurrence
	for _, pm := range g.plannedMeetings(idx) {
		switch {
		case pm.removed:
		case pm.moved != nil:
			out = append(out, *pm.moved)
		default:
			out = append(out, pm.occ)
		}
	}
	return out
}

// calendarSync is the calendar poller's output on day idx: upserts of the
// occurrences calendarAhead days ahead (and of the first week on day 0),
// moves of tomorrow's moved occurrences and removals two days ahead.
func (g *Generator) calendarSync(idx int, d model.LocalDate) ([]item, error) {
	at := g.wall(d, 7*60+5)
	var out []item
	add := func(data any) error {
		it, err := draft(events.CalendarStream(calendarSource), data, at, events.SourceCalendar, events.ActorDaemon)
		if err == nil {
			out = append(out, it)
			at = at.Add(10 * time.Millisecond)
		}
		return err
	}
	ahead := []int{idx + calendarAhead}
	if idx == 0 {
		ahead = nil
		for k := 0; k <= calendarAhead; k++ {
			ahead = append(ahead, k)
		}
	}
	for _, k := range ahead {
		if k >= g.opts.Days {
			continue
		}
		for _, pm := range g.plannedMeetings(k) {
			if err := add(events.CalendarEventUpsertedV1{CalendarOccurrence: pm.occ}); err != nil {
				return nil, err
			}
		}
	}
	for _, pm := range g.plannedMeetings(idx + 1) {
		if pm.moved != nil && idx+1 < g.opts.Days {
			if err := add(events.CalendarEventUpsertedV1{CalendarOccurrence: *pm.moved}); err != nil {
				return nil, err
			}
		}
	}
	for _, pm := range g.plannedMeetings(idx + 2) {
		if pm.removed && idx+2 < g.opts.Days {
			if err := add(events.CalendarEventRemovedV1{OccurrenceKey: pm.occ.OccurrenceKey}); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func occHash(o model.CalendarOccurrence) string {
	o.Hash = ""
	b, _ := json.Marshal(o)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

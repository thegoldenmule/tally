package days_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Phase 5 time correctness (WP P5-time): day commands and GET /api/days on
// DST days, at midnight, in odd-offset zones, and after the timezone setting
// changes under existing entries.

const (
	spring = "2026-03-08" // Chicago: 02:00 CST → 03:00 CDT (23 h)
	fall   = "2026-11-01" // Chicago: 02:00 CDT → 01:00 CST (25 h)
)

func (h *harness) setZone(name string) {
	h.t.Helper()
	h.append(events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"` + name + `"`)})
}

// wall is a wall-clock time in loc on date; second picks the later of two
// occurrences in a repeated (fall-back) hour.
func wall(t *testing.T, loc *time.Location, date string, hh, mm int, second bool) time.Time {
	t.Helper()
	d := model.MustParseLocalDate(date)
	x := time.Date(d.Year, d.Month, d.Day, hh, mm, 0, 0, loc)
	var hits []time.Time
	for _, c := range []time.Time{x.Add(-time.Hour), x.Add(-30 * time.Minute), x, x.Add(30 * time.Minute), x.Add(time.Hour)} {
		if l := c.In(loc); l.Hour() == hh && l.Minute() == mm && model.DateOf(l) == d {
			hits = append(hits, c.UTC())
		}
	}
	switch {
	case len(hits) == 0:
		t.Fatalf("%s %02d:%02d does not exist in %s", date, hh, mm, loc)
	case second && len(hits) < 2:
		t.Fatalf("%s %02d:%02d is not repeated in %s", date, hh, mm, loc)
	case second:
		return hits[1]
	}
	return hits[0]
}

func seconds(e model.Entry) int64 { return int64(e.End.Sub(e.Start) / time.Second) }

// TestSpringForwardCommands: on the 23-hour day every command works in real
// time across the skipped hour.
func TestSpringForwardCommands(t *testing.T) {
	h := newHarness(t)
	w := func(hh, mm int) time.Time { return wall(t, chicago, spring, hh, mm, false) }
	dm := h.day(spring)
	if dm.End.Sub(dm.Start) != 23*time.Hour {
		t.Fatalf("day length %v", dm.End.Sub(dm.Start))
	}
	// Create 01:00 CST–04:00 CDT: two real hours.
	e := h.create(w(1, 0), w(4, 0), nil)
	if e.Date.String() != spring || seconds(e) != 7200 {
		t.Fatalf("create: %+v", e)
	}
	if got := h.day(spring).Totals.EntrySeconds; got != 7200 {
		t.Fatalf("total %d", got)
	}
	// Split at the real midpoint (03:00 CDT, right after the jump).
	r := h.cmd(http.MethodPost, "/api/entries/"+e.ID+"/split", map[string]any{"expected_version": 1, "at": w(3, 0)})
	a, b := r.Entries[0], r.Entries[1]
	if seconds(a) != 3600 || seconds(b) != 3600 || b.Date.String() != spring {
		t.Fatalf("split: %+v %+v", a, b)
	}
	// Shift the first piece by one grid step: 01:15 CST–03:15 CDT is still
	// one real hour.
	r = h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{a.ID}, "delta_seconds": 900, "expected_versions": map[string]int64{a.ID: 2}})
	if got := r.Entries[0]; !got.Start.Equal(w(1, 15)) || !got.End.Equal(w(3, 15)) || seconds(got) != 3600 {
		t.Fatalf("shift: %+v", got)
	}
	// Merge them back: 01:15 CST–04:00 CDT.
	r = h.cmd(http.MethodPost, "/api/entries/merge", map[string]any{"entry_ids": []string{a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 3, b.ID: 1}})
	if got := r.Entries[0]; !got.Start.Equal(w(1, 15)) || !got.End.Equal(w(4, 0)) {
		t.Fatalf("merge: %+v", got)
	}
	// Snap an off-grid entry around the gap: 01:52 CST → 01:45 (7 min) beats
	// 03:00 CDT (8 real minutes); 03:07 CDT → 03:00 CDT.
	o := h.create(w(1, 52), w(3, 7), nil)
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{o.ID}, "expected_versions": map[string]int64{o.ID: 1}})
	if got := r.Entries[0]; !got.Start.Equal(w(1, 45)) || !got.End.Equal(w(3, 0)) || seconds(got) != 15*60 {
		t.Fatalf("snap: %v–%v", got.Start.In(chicago), got.End.In(chicago))
	}
	// A time inside the skipped hour cannot be typed, but an instant can
	// never fall there either: 02:30 "CST" is 03:30 CDT.
	if x := time.Date(2026, 3, 8, 2, 30, 0, 0, chicago); x.In(chicago).Hour() == 2 {
		t.Fatalf("02:30 exists: %v", x)
	}
}

// TestFallBackCommands: on the 25-hour day entries in the repeated hour
// keep their real lengths, and cells follow the wall clock.
func TestFallBackCommands(t *testing.T) {
	h := newHarness(t)
	first := func(hh, mm int) time.Time { return wall(t, chicago, fall, hh, mm, false) }
	second := func(hh, mm int) time.Time { return wall(t, chicago, fall, hh, mm, true) }
	dm := h.day(fall)
	if dm.End.Sub(dm.Start) != 25*time.Hour {
		t.Fatalf("day length %v", dm.End.Sub(dm.Start))
	}
	// 01:15 CDT – 01:15 CST is one real hour.
	e := h.create(first(1, 15), second(1, 15), nil)
	if seconds(e) != 3600 || e.Date.String() != fall {
		t.Fatalf("create: %+v", e)
	}
	// Shift it an hour later: 01:15 CST – 02:15 CST.
	r := h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{e.ID}, "delta_seconds": 3600, "expected_versions": map[string]int64{e.ID: 1}})
	if got := r.Entries[0]; !got.Start.Equal(second(1, 15)) || !got.End.Equal(first(2, 15)) {
		t.Fatalf("shift: %v–%v", got.Start.In(chicago), got.End.In(chicago))
	}
	// Snap to 30 minutes: 01:15 CST is a tie between 01:00 CST and 01:30 CST
	// (the later wins); 02:15 → 02:30.
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{e.ID}, "grid_minutes": 30, "expected_versions": map[string]int64{e.ID: 2}})
	if got := r.Entries[0]; !got.Start.Equal(second(1, 30)) || !got.End.Equal(first(2, 30)) {
		t.Fatalf("snap: %v–%v", got.Start.In(chicago), got.End.In(chicago))
	}
	// A meeting across the repeated hour is proposed for its real length and
	// accepted as one entry.
	h.meeting("rep", first(0, 30), second(1, 30))
	dm = h.day(fall)
	var pids []string
	var proposed int64
	for _, p := range dm.Proposals {
		pids = append(pids, p.ID)
		proposed += int64(p.End.Sub(p.Start) / time.Second)
	}
	if proposed != int64((2 * time.Hour).Seconds()) { // 00:30 CDT – 01:30 CST; the entry starts at 01:30 CST
		t.Fatalf("proposed %ds: %+v", proposed, dm.Proposals)
	}
	r = h.cmd(http.MethodPost, "/api/days/"+fall+"/accept", map[string]any{"proposal_ids": pids, "inputs_hash": dm.InputsHash})
	// The adjacent snapped entry joins the meeting, including across the clock change.
	if len(r.Entries) != 1 || r.Entries[0].Date.String() != fall || !r.Entries[0].Start.Equal(first(0, 30)) || !r.Entries[0].End.Equal(first(2, 30)) {
		t.Fatalf("combined entry: %+v", r.Entries)
	}
	if got := h.day(fall).Totals.EntrySeconds; got != proposed+3600 {
		t.Fatalf("total %d", got)
	}
}

// TestOverlapResolveAcrossDST: splitting an overlap evenly across the
// skipped hour divides real time.
func TestOverlapResolveAcrossDST(t *testing.T) {
	h := newHarness(t)
	w := func(hh, mm int) time.Time { return wall(t, chicago, spring, hh, mm, false) }
	h.create(w(1, 0), w(3, 30), nil) // overlap 01:30 CST – 03:30 CDT = 1 real hour
	h.create(w(1, 30), w(4, 0), nil)
	c := h.conflictOf(spring, model.ConflictOverlap)
	h.resolve(spring, c.ID, split)
	es := h.day(spring).Entries
	if len(es) != 2 {
		t.Fatalf("entries %+v", es)
	}
	mid := w(1, 30).Add(30 * time.Minute) // 03:00 CDT
	for _, e := range es {
		if !(e.End.Equal(mid) || e.Start.Equal(mid)) {
			t.Errorf("entry %v–%v does not meet at the real midpoint %v", e.Start.In(chicago), e.End.In(chicago), mid.In(chicago))
		}
	}
}

// TestMidnightCreatesAndEdges: creates split at local midnight (also on DST
// days and in odd zones), entries may end at 24:00 and start at 00:00, and
// patches or shifts that would cross midnight are refused.
func TestMidnightCreatesAndEdges(t *testing.T) {
	for _, zone := range []string{tz, "Asia/Kathmandu", "Pacific/Kiritimati", "Etc/GMT+12", "Australia/Lord_Howe"} {
		t.Run(zone, func(t *testing.T) {
			h := newHarness(t)
			h.setZone(zone)
			loc := mustZone(zone)
			for _, d := range []string{"2026-03-07", "2026-10-31", "2026-04-04", "2026-10-03", "2028-02-28", "2028-02-29", "2026-12-31"} {
				next := model.MustParseLocalDate(d).AddDays(1)
				mid := next.Start(loc)
				r := h.cmd(http.MethodPost, "/api/entries", map[string]any{"start": wall(t, loc, d, 23, 0, false), "end": mid.Add(90 * time.Minute)})
				if len(r.Entries) != 2 || r.Entries[0].Date.String() != d || r.Entries[1].Date != next ||
					!r.Entries[0].End.Equal(mid) || !r.Entries[1].Start.Equal(mid) {
					t.Fatalf("%s: split create %+v", d, r.Entries)
				}
				a, b := r.Entries[0], r.Entries[1]
				// The piece ending at 24:00 belongs to d only; the one at 00:00 to the next day.
				if got := h.entriesOf(d); len(got) != 1 || got[a.ID].ID == "" {
					t.Fatalf("%s: %+v", d, got)
				}
				if got := h.entriesOf(next.String()); len(got) != 1 || got[b.ID].ID == "" {
					t.Fatalf("%s: next day %+v", d, got)
				}
				// Moving either piece across midnight is refused.
				h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries/shift",
					map[string]any{"entry_ids": []string{a.ID}, "delta_seconds": 900, "expected_versions": map[string]int64{a.ID: 1}})
				h.call(http.StatusUnprocessableEntity, http.MethodPatch, "/api/entries/"+b.ID,
					map[string]any{"expected_version": 1, "start": mid.Add(-15 * time.Minute)})
				h.cmd(http.MethodDelete, "/api/entries/"+a.ID, `If-Match: "1"`)
				h.cmd(http.MethodDelete, "/api/entries/"+b.ID, `If-Match: "1"`)
			}
		})
	}
}

// TestTimezoneChangeKeepsEntries: after the timezone setting changes,
// entries keep their instants and dates under every command that does not
// move them; commands that move them place them in the new zone; snap and
// merge stay on the entry's day in the new zone instead of moving it.
func TestTimezoneChangeKeepsEntries(t *testing.T) {
	h := newHarness(t)
	late := h.create(at(tue, 22, 30), at(tue, 23, 30), map[string]any{"project_id": projAcme, "description": "late"})
	early := h.create(at(tue, 9, 0), at(tue, 10, 0), map[string]any{"project_id": projAcme})
	early2 := h.create(at(tue, 10, 0), at(tue, 10, 40), map[string]any{"project_id": projAcme})
	h.setZone("Asia/Kolkata") // +11:30 from CST: 22:30 CST Tue is 10:00 IST Wed
	kol := mustZone("Asia/Kolkata")
	wed := "2026-11-04"

	// GET: the late entry shows on Wednesday's timeline (where its instants
	// are), still dated Tuesday; Tuesday's timeline does not draw it.
	if got := h.entriesOf(wed)[late.ID]; got.ID == "" || got.Date.String() != tue || !got.Start.Equal(late.Start) {
		t.Fatalf("wed: %+v", h.entriesOf(wed))
	}
	if _, ok := h.entriesOf(tue)[late.ID]; ok {
		t.Fatal("tue draws the late entry outside its bounds")
	}
	// Description, billable and project patches keep instants and date.
	for i, body := range []map[string]any{{"description": "x"}, {"billable": false}, {"project_id": projInt}, {"project_id": nil}} {
		body["expected_version"] = int64(i + 1)
		got := h.cmd(http.MethodPatch, "/api/entries/"+late.ID, body).Entries[0]
		if got.Date.String() != tue || !got.Start.Equal(late.Start) || !got.End.Equal(late.End) {
			t.Fatalf("patch %v moved the entry: %+v", body, got)
		}
	}
	// Split keeps both pieces on the stored date.
	r := h.cmd(http.MethodPost, "/api/entries/"+late.ID+"/split", map[string]any{"expected_version": 5, "at": late.Start.Add(30 * time.Minute)})
	for _, e := range r.Entries {
		if e.Date.String() != tue {
			t.Fatalf("split piece moved to %s", e.Date)
		}
	}
	piece := r.Entries[1]
	// Merge keeps the survivor's date.
	r = h.cmd(http.MethodPost, "/api/entries/merge", map[string]any{"entry_ids": []string{early.ID, early2.ID}, "expected_versions": map[string]int64{early.ID: 1, early2.ID: 1}})
	if got := r.Entries[0]; got.Date.String() != tue || !got.Start.Equal(early.Start) || !got.End.Equal(early2.End) {
		t.Fatalf("merge: %+v", got)
	}
	// Snap of an entry already on the grid in the new zone changes nothing
	// (CST and IST quarter hours coincide).
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{piece.ID}, "expected_versions": map[string]int64{piece.ID: 1}})
	if r.CorrelationID != "" {
		t.Fatalf("snap of an on-grid entry: %+v", r)
	}
	// An off-grid entry in a 45-minute zone: snap stays where the entry is.
	h.setZone("Asia/Kathmandu") // 10:30 IST = 10:45 NPT
	ktm := mustZone("Asia/Kathmandu")
	r = h.cmd(http.MethodPost, "/api/entries/snap", map[string]any{"entry_ids": []string{piece.ID}, "grid_minutes": 30, "expected_versions": map[string]int64{piece.ID: 1}})
	got := r.Entries[0]
	if d := got.Start.Sub(piece.Start); d < -15*time.Minute || d > 15*time.Minute || got.Start.In(ktm).Minute()%30 != 0 || got.End.Sub(got.Start) < 30*time.Minute {
		t.Fatalf("snap moved the entry from %v to %v–%v", piece.Start.In(ktm), got.Start.In(ktm), got.End.In(ktm))
	}
	if got.Date.String() != wed {
		t.Fatalf("snap re-placed the entry on %s, want its day in the current zone %s", got.Date, wed)
	}
	// Shift moves it: the date follows the new zone.
	r = h.cmd(http.MethodPost, "/api/entries/shift", map[string]any{"entry_ids": []string{got.ID}, "delta_seconds": 1800, "expected_versions": map[string]int64{got.ID: got.Version}})
	if r.Entries[0].Date.String() != wed {
		t.Fatalf("shift: %+v", r.Entries[0])
	}
	// Week boundaries and totals in the new zone: the moved time counts on
	// Wednesday, nothing is lost or counted twice.
	var sum int64
	for _, d := range []string{"2026-11-02", tue, wed, "2026-11-05"} {
		sum += h.day(d).Totals.EntrySeconds
	}
	if sum != 3600+6000 {
		t.Fatalf("total over the days %ds, want %d", sum, 3600+6000)
	}
	_ = kol
}

// TestTimezoneChangeMergeAcrossNewMidnight: two entries of one stored day
// that a new zone puts on either side of local midnight cannot be merged
// into one entry spanning midnight (the no-crossing rule).
func TestTimezoneChangeMergeAcrossNewMidnight(t *testing.T) {
	h := newHarness(t)
	a := h.create(at(tue, 9, 0), at(tue, 10, 0), nil)  // 15:00Z
	b := h.create(at(tue, 20, 0), at(tue, 21, 0), nil) // 02:00Z Wed
	h.setZone("UTC")
	h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries/merge",
		map[string]any{"entry_ids": []string{a.ID, b.ID}, "expected_versions": map[string]int64{a.ID: 1, b.ID: 1}})
}

// TestTimezoneChangeSnapAcrossNewMidnight: an entry that a new zone puts
// across local midnight is never moved by snap. Alone and off the grid it
// is refused (422); on the grid it is a no-op (no event, empty correlation
// id); in a selection it is skipped while the other entries snap.
func TestTimezoneChangeSnapAcrossNewMidnight(t *testing.T) {
	h := newHarness(t)
	off := h.create(at(tue, 17, 7), at(tue, 19, 7), nil)  // 23:07Z–01:07Z
	on := h.create(at(tue, 17, 0), at(tue, 19, 0), nil)   // 23:00Z–01:00Z
	plain := h.create(at(tue, 9, 7), at(tue, 10, 7), nil) // 15:07Z–16:07Z
	h.setZone("UTC")
	snap := func(ids ...string) map[string]any {
		ev := map[string]int64{}
		for _, id := range ids {
			ev[id] = 1
		}
		return map[string]any{"entry_ids": ids, "expected_versions": ev}
	}
	p := decodeProblem(t, h.call(http.StatusUnprocessableEntity, http.MethodPost, "/api/entries/snap", snap(off.ID)))
	if !p.has("body.entry_ids") && !contains(p.Detail, "midnight") {
		t.Fatalf("problem %+v", p)
	}
	if r := h.cmd(http.MethodPost, "/api/entries/snap", snap(on.ID)); r.CorrelationID != "" || len(r.Entries) != 0 {
		t.Fatalf("on-grid crossing entry: %+v", r)
	}
	r := h.cmd(http.MethodPost, "/api/entries/snap", snap(off.ID, plain.ID))
	if len(r.Entries) != 1 || r.Entries[0].ID != plain.ID || !r.Entries[0].Start.Equal(at(tue, 9, 0)) {
		t.Fatalf("multi-entry snap: %+v", r)
	}
	for _, d := range []string{tue, "2026-11-04"} {
		if e, ok := h.entriesOf(d)[off.ID]; ok && (!e.Start.Equal(off.Start) || !e.End.Equal(off.End) || e.Version != 1) {
			t.Fatalf("the crossing entry moved: %+v", e)
		}
	}
}

// TestTimezoneChangeAcrossTheDateLine: from UTC−11 to UTC+14 an entry's
// local date moves by two days; it must still show on the day its instants
// are in, and the engine must not propose over it.
func TestTimezoneChangeAcrossTheDateLine(t *testing.T) {
	h := newHarness(t)
	h.setZone("Pacific/Pago_Pago") // −11
	pago := mustZone("Pacific/Pago_Pago")
	e := h.create(wall(t, pago, tue, 23, 0, false), wall(t, pago, tue, 23, 45, false), nil) // 10:00Z Wed
	h.setZone("Pacific/Kiritimati")                                                         // +14: Thu 00:00–00:45
	kir := mustZone("Pacific/Kiritimati")
	h.meeting("dl", wall(t, kir, "2026-11-05", 0, 0, false), wall(t, kir, "2026-11-05", 1, 0, false))
	dm := h.day("2026-11-05")
	found := false
	for _, x := range dm.Entries {
		found = found || x.ID == e.ID
	}
	if !found {
		t.Fatalf("Thursday does not show the entry: %+v", dm.Entries)
	}
	for _, p := range dm.Proposals {
		if p.Start.Before(e.End) && p.End.After(e.Start) {
			t.Fatalf("proposal %v–%v over the entry", p.Start, p.End)
		}
	}
}

package catalog_test

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Phase 5 time correctness (WP P5-time): approve, weeks and export across
// time zone changes, the date line, DST weeks and ISO week 53.

func (e *env) setZone(name string) {
	e.t.Helper()
	e.append(events.SettingsStream, events.TypeSettingsChanged, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"` + name + `"`)})
}

// entryAt appends an entry with explicit instants and date.
func (e *env) entryAt(date string, start, end time.Time, projectID string) string {
	e.t.Helper()
	id := ulid.Make().String()
	e.append(events.EntryStream(id), events.TypeEntryCreated, events.EntryCreatedV1{Date: model.MustParseLocalDate(date),
		Start: start.UTC(), End: end.UTC(), ProjectID: projectID, Description: "w", Billable: true, Origin: model.OriginUser})
	return id
}

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestApproveAfterTimezoneChange: an entry still dated D that a new zone
// puts outside D's bounds is part of D's entries_hash in the DayModel too,
// so approving D with the hash the UI shows succeeds (it was a permanent
// 409), and the approval lists it.
func TestApproveAfterTimezoneChange(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	chi := zone(t, "America/Chicago")
	e.setZone("America/Chicago")
	late := e.entryAt("2026-11-03", time.Date(2026, 11, 3, 22, 0, 0, 0, chi), time.Date(2026, 11, 3, 23, 0, 0, 0, chi), p.ID)
	e.entryAt("2026-11-03", time.Date(2026, 11, 3, 8, 0, 0, 0, chi), time.Date(2026, 11, 3, 8, 30, 0, 0, chi), p.ID) // 23:00 JST Tue
	e.setZone("Asia/Tokyo")                                                                                          // 22:00 CST Tue is 13:00 JST Wed
	dm := e.day("2026-11-03")
	for _, x := range dm.Entries {
		if x.ID == late {
			t.Fatal("test premise: the late entry should lie outside Tuesday in Tokyo")
		}
	}
	var st catalog.DayStatusBody
	e.must(200, "POST", "/api/days/2026-11-03/approve", map[string]any{"entries_hash": dm.EntriesHash}, &st)
	if st.EntriesHash != dm.EntriesHash {
		t.Fatalf("approved hash %s, day hash %s", st.EntriesHash, dm.EntriesHash)
	}
	// Wednesday shows the entry but does not own it: its hash ignores it.
	if wed := e.day("2026-11-04"); wed.EntriesHash != "" {
		t.Fatalf("wed hash %q", wed.EntriesHash)
	}
}

// TestApproveFutureAcrossTheDateLine: "today" is the settings zone's date,
// which differs by up to two days between UTC+14 and UTC−12.
func TestApproveFutureAcrossTheDateLine(t *testing.T) {
	e := newEnv(t) // now: 2026-11-09 12:00 UTC
	e.setZone("Pacific/Kiritimati")
	e.must(200, "POST", "/api/days/2026-11-10/approve", map[string]any{"entries_hash": ""}, nil) // 02:00 on the 10th there
	e.must(422, "POST", "/api/days/2026-11-11/approve", map[string]any{"entries_hash": ""}, nil)
	e.setZone("Etc/GMT+12")
	e.must(200, "POST", "/api/days/2026-11-09/approve", map[string]any{"entries_hash": ""}, nil) // 00:00 on the 9th there
	e.now = time.Date(2026, 11, 9, 11, 59, 0, 0, time.UTC)
	e.must(422, "POST", "/api/days/2026-11-09/approve", map[string]any{"entries_hash": ""}, nil) // 23:59 on the 8th there
}

// TestWeek53AndYearBoundary: 2026 has an ISO week 53 (Mon 2026-12-28 to
// Sun 2027-01-03); the week holds days of both years and 2027-W01 starts on
// 2027-01-04.
func TestWeek53AndYearBoundary(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	e.entry("2026-12-31", 9, 10, p.ID, "old year")
	e.entry("2027-01-01", 9, 11, p.ID, "new year")
	e.entry("2027-01-04", 9, 12, p.ID, "next week")
	var w model.WeekModel
	e.must(200, "GET", "/api/weeks/2026-W53", nil, &w)
	if w.Days[0].Date.String() != "2026-12-28" || w.Days[6].Date.String() != "2027-01-03" || w.Totals.EntrySeconds != 3*3600 {
		t.Fatalf("2026-W53: %s…%s %ds", w.Days[0].Date, w.Days[6].Date, w.Totals.EntrySeconds)
	}
	e.must(200, "GET", "/api/weeks/2027-W01", nil, &w)
	if w.Days[0].Date.String() != "2027-01-04" || w.Totals.EntrySeconds != 3*3600 {
		t.Fatalf("2027-W01: %s %ds", w.Days[0].Date, w.Totals.EntrySeconds)
	}
	e.must(422, "GET", "/api/weeks/2027-W53", nil, nil)
	e.must(200, "GET", "/api/weeks/2020-W53", nil, &w)
	e.must(200, "GET", "/api/weeks/2028-W09", nil, &w) // the week of 2028-02-29
	if w.Days[1].Date.String() != "2028-02-29" {
		t.Fatalf("2028-W09: %+v", w.Days[1].Date)
	}
}

// TestWeekAcrossDST: the week of a DST change sums real time; the 23-hour
// Sunday's work hours and an entry across the skipped hour count real
// seconds, and a zone change moves totals between days without losing any.
func TestWeekAcrossDST(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	chi := zone(t, "America/Chicago")
	e.setZone("America/Chicago")
	// Sunday 2026-03-08 01:30 CST – 03:30 CDT: one real hour.
	e.entryAt("2026-03-08", time.Date(2026, 3, 8, 1, 30, 0, 0, chi), time.Date(2026, 3, 8, 8, 30, 0, 0, time.UTC), p.ID)
	// Friday 2026-03-06 22:00–23:30 CST.
	e.entryAt("2026-03-06", time.Date(2026, 3, 6, 22, 0, 0, 0, chi), time.Date(2026, 3, 6, 23, 30, 0, 0, chi), p.ID)
	var w model.WeekModel
	e.must(200, "GET", "/api/weeks/2026-W10", nil, &w)
	if w.Days[6].Date.String() != "2026-03-08" || w.Days[6].EntrySeconds != 3600 || w.Totals.EntrySeconds != 3600+5400 {
		t.Fatalf("W10: sunday %ds, total %ds", w.Days[6].EntrySeconds, w.Totals.EntrySeconds)
	}
	// In Tokyo, Friday's late entry lies on Saturday; the week total stays.
	e.setZone("Asia/Tokyo")
	e.must(200, "GET", "/api/weeks/2026-W10", nil, &w)
	if w.Days[4].EntrySeconds != 0 || w.Days[5].EntrySeconds != 5400 || w.Totals.EntrySeconds != 3600+5400 {
		t.Fatalf("W10 in Tokyo: fri %ds sat %ds total %ds", w.Days[4].EntrySeconds, w.Days[5].EntrySeconds, w.Totals.EntrySeconds)
	}
}

// TestExportAfterTimezoneChange: export durations are end − start as
// stored, unchanged by a zone change or a DST transition; dates are the
// stored ones; times are written in the current zone.
func TestExportAfterTimezoneChange(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	chi := zone(t, "America/Chicago")
	e.setZone("America/Chicago")
	e.now = time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	// 2026-11-01 00:30 CDT – 01:30 CST: two real hours across the repeated hour.
	rep := e.entryAt("2026-11-01", time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC), time.Date(2026, 11, 1, 7, 30, 0, 0, time.UTC), p.ID)
	late := e.entryAt("2026-11-01", time.Date(2026, 11, 1, 22, 0, 0, 0, chi), time.Date(2026, 11, 1, 23, 15, 0, 0, chi), p.ID)
	e.must(200, "POST", "/api/days/2026-11-01/approve", map[string]any{"entries_hash": e.day("2026-11-01").EntriesHash}, nil)
	e.setZone("Asia/Kathmandu")
	var out catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-01", "to": "2026-11-02", "format": "csv"}, &out)
	rows, err := csv.NewReader(strings.NewReader(e.read(out.Artifact))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, r := range rows[1:] {
		got[r[0]] = r
	}
	if r := got[rep]; r == nil || r[1] != "2026-11-01" || r[4] != "7200" || !strings.HasSuffix(r[2], "+05:45") {
		t.Fatalf("repeated-hour row %v", r)
	}
	if r := got[late]; r == nil || r[1] != "2026-11-01" || r[4] != "4500" || r[2] != "2026-11-02T09:45:00+05:45" {
		t.Fatalf("late row %v", r)
	}
}

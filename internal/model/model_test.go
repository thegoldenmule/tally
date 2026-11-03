package model

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // zone data independent of the host (Windows CI)
)

func TestLocalDate(t *testing.T) {
	d := MustParseLocalDate("2026-03-08")
	if d.String() != "2026-03-08" || d.Weekday() != time.Sunday {
		t.Fatalf("got %s %s", d, d.Weekday())
	}
	if _, err := ParseLocalDate("2026-02-30"); err == nil {
		t.Fatal("2026-02-30 accepted")
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	// US spring-forward day is 23 hours long, fall-back day is 25.
	for date, want := range map[string]time.Duration{"2026-03-08": 23 * time.Hour, "2026-11-01": 25 * time.Hour, "2026-11-02": 24 * time.Hour} {
		d := MustParseLocalDate(date)
		if got := d.AddDays(1).Start(ny).Sub(d.Start(ny)); got != want {
			t.Errorf("%s length %v, want %v", date, got, want)
		}
	}
	b, _ := json.Marshal(struct {
		D LocalDate `json:"d"`
	}{d})
	if string(b) != `{"d":"2026-03-08"}` {
		t.Fatalf("json %s", b)
	}
	if MustParseLocalDate("2026-12-31").AddDays(1).String() != "2027-01-01" {
		t.Fatal("AddDays across year")
	}
	if _, err := json.Marshal(LocalDate{}); err == nil {
		t.Fatal("zero date marshalled")
	}
}

func TestISOWeek(t *testing.T) {
	w, err := ParseISOWeek("2026-W45")
	if err != nil {
		t.Fatal(err)
	}
	if w.Monday().String() != "2026-11-02" {
		t.Fatalf("monday %s", w.Monday())
	}
	if MustParseLocalDate("2027-01-01").ISOWeekOf().String() != "2026-W53" {
		t.Fatalf("2027-01-01 week %s", MustParseLocalDate("2027-01-01").ISOWeekOf())
	}
	for _, bad := range []string{"2026-W54", "2025-W53", "2026-45", "2026-W5"} {
		if _, err := ParseISOWeek(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestDuration(t *testing.T) {
	cases := map[string]time.Duration{"2m": 2 * time.Minute, "1h30m": 90 * time.Minute, "24h": 24 * time.Hour, "45s": 45 * time.Second, "1m30s": 90 * time.Second, "0s": 0}
	for s, want := range cases {
		d, err := ParseDuration(s)
		if err != nil || d.Std() != want {
			t.Errorf("parse %s = %v, %v", s, d, err)
		}
		if d.String() != s {
			t.Errorf("format %v = %s, want %s", want, d, s)
		}
	}
	if d, err := ParseDuration("7d"); err != nil || d.Std() != 7*24*time.Hour {
		t.Errorf("7d = %v %v", d, err)
	}
}

func TestDefaultSettingsValid(t *testing.T) {
	s := DefaultSettings("")
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if s.Update.Source != UpdateSourceOff {
		t.Fatalf("default source %q", s.Update.Source)
	}
	gh := DefaultSettings("github://thegoldenmule/tally")
	if err := gh.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestSettingsValidateReportsEveryProblem(t *testing.T) {
	s := DefaultSettings("")
	s.GridMinutes = 7
	s.MinCellFill = 2
	s.LeadIn = Duration(time.Hour)
	s.ParallelAttribution = "nope"
	s.Timezone = "Mars/Olympus"
	s.ReviewTime = "25:00"
	s.TicketRegex = "("
	s.Update.Source = "ftp://x"
	s.Server.PreferredPort = 80
	s.WorkHours.Mon = []ClockRange{{Start: "18:00", End: "08:00"}}
	err := s.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, key := range []string{"grid_minutes", "min_cell_fill", "lead_in", "parallel_attribution", "timezone", "review_time", "ticket_regex", "update.source", "server.preferred_port", "work_hours"} {
		if !strings.Contains(err.Error(), key+":") {
			t.Errorf("missing %s in %v", key, err)
		}
	}
}

// TestSettingKeysMatchJSON keeps SettingKeys (the settings.changed key names)
// in sync with the JSON shape of Settings.
func TestSettingKeysMatchJSON(t *testing.T) {
	b, err := json.Marshal(DefaultSettings(""))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var got []string
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok && k != "work_hours" {
			for sk := range sub {
				got = append(got, k+"."+sk)
			}
			continue
		}
		got = append(got, k)
	}
	want := slices.Clone(SettingKeys)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("JSON keys %v\nSettingKeys %v", got, want)
	}
	var back Settings
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	b2, _ := json.Marshal(back)
	if string(b) != string(b2) {
		t.Fatalf("round trip differs:\n%s\n%s", b, b2)
	}
}

func TestRepoIDForRoot(t *testing.T) {
	a := RepoIDForRoot("/Users/me/src/acme-api")
	if a != RepoIDForRoot("/Users/me/src/acme-api/") || len(a) != 16 {
		t.Fatalf("unstable id %q", a)
	}
	if a == RepoIDForRoot("/Users/me/src/acme-web") {
		t.Fatal("collision")
	}
	if DirKey("/tmp/x/") != "dir:/tmp/x" {
		t.Fatal(DirKey("/tmp/x/"))
	}
}

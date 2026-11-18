package model

import (
	"encoding/json"
	"path/filepath"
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

// TestStartWhenMidnightIsSkipped covers zones whose DST jump happens at
// local midnight: the day starts at the transition, not 23:00 the day before.
func TestStartWhenMidnightIsSkipped(t *testing.T) {
	cases := []struct{ tz, date, start, next string }{
		{"America/Santiago", "2026-09-06", "2026-09-06T04:00:00Z", "2026-09-07T03:00:00Z"},
		{"America/Santiago", "2026-09-05", "2026-09-05T04:00:00Z", "2026-09-06T04:00:00Z"},
		{"America/Chicago", "2026-03-08", "2026-03-08T06:00:00Z", "2026-03-09T05:00:00Z"},
		{"America/Chicago", "2026-11-01", "2026-11-01T05:00:00Z", "2026-11-02T06:00:00Z"},
		{"Australia/Lord_Howe", "2026-10-04", "2026-10-03T13:30:00Z", "2026-10-04T13:00:00Z"},
	}
	for _, c := range cases {
		loc, err := time.LoadLocation(c.tz)
		if err != nil {
			t.Fatal(err)
		}
		d := MustParseLocalDate(c.date)
		got, next := d.Start(loc).UTC().Format(time.RFC3339), d.AddDays(1).Start(loc).UTC().Format(time.RFC3339)
		if got != c.start || next != c.next {
			t.Errorf("%s %s: [%s, %s), want [%s, %s)", c.tz, c.date, got, next, c.start, c.next)
		}
		if DateOf(d.Start(loc)) != d {
			t.Errorf("%s %s: start is on %s", c.tz, c.date, DateOf(d.Start(loc)))
		}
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
	if !s.MCP.Enabled {
		t.Fatal("mcp.enabled defaults to false; MCP-PLAN.md §13 decision 1 says true")
	}
	if !s.Codex.Enabled || s.Codex.Home != "" {
		t.Fatalf("codex defaults %+v; CODEX-PLAN.md §3.6 says enabled with the default home", s.Codex)
	}
	gh := DefaultSettings("github://thegoldenmule/tally")
	if err := gh.Validate(); err != nil {
		t.Fatal(err)
	}
}

// codex.home is empty (the default home) or an absolute local path.
func TestCodexHomeValidation(t *testing.T) {
	abs, err := filepath.Abs("codex-home")
	if err != nil {
		t.Fatal(err)
	}
	for home, ok := range map[string]bool{"": true, abs: true, "relative/dir": false, `\\server\share\codex`: false, "//server/share/codex": false} {
		s := DefaultSettings("")
		s.Codex.Home = home
		if err := s.Validate(); (err == nil) != ok {
			t.Errorf("codex.home %q: %v, want ok=%v", home, err, ok)
		}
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

func TestOwningRepoUsesExactRecordedSegments(t *testing.T) {
	for _, tc := range []struct{ checkout, parent string }{
		{"/repo/.claude/worktrees/x", "/repo"},
		{"/repo/.claude/worktrees/x/sub/.claude/worktrees/y", "/repo"},
		{`C:\src\repo\.claude/worktrees\agent-x\src`, "C:/src/repo"},
		{`C:\.claude\worktrees\x`, "C:/"},
		{`\\server\share\repo\.claude\worktrees\x`, "//server/share/repo"},
		{"/.claude/worktrees/agent", "/"},
		{"/repo/.claude/worktrees", ""},
		{"/repo/.claude/worktrees/", ""},
		{"/repo/.claude/worktrees//src", ""},
		{"/repo/.claude/other/worktrees/x", ""},
		{"/repo/pre.claude/worktrees/x", ""},
		{"/repo/.claude/worktrees-old/x", ""},
		{"/repo/.codex/worktrees/x", ""},
		{"/worktrees/x", ""},
	} {
		id, root := OwningRepo("recorded", tc.checkout, "")
		if tc.parent == "" {
			if id != "recorded" || root != tc.checkout {
				t.Errorf("unrelated path %q folded to %q", tc.checkout, root)
			}
		} else if root != tc.parent || id != repoID(tc.parent) {
			t.Errorf("%q: got %q (%s), want %q", tc.checkout, root, id, tc.parent)
		}
	}
}

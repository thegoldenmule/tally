package engine

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

func at(hms string) time.Time { return ts3("2026-11-03T" + hms + "Z") }

// TestTurnCloseRule covers the single turn-close rule (model.Turn): Stop
// first; otherwise the earliest of the fallbacks that exist after the prompt.
func TestTurnCloseRule(t *testing.T) {
	stop := at("15:20:00")
	cases := []struct {
		name   string
		ended  *time.Time
		hb     string
		inter  []model.Interaction
		want   string
		wantBy string
	}{
		{"stop wins even when a fallback is earlier", &stop, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionPrompt, At: at("15:05:00")}}, "15:20:00", endStop},
		{"heartbeat only", nil, "15:10:00", nil, "15:11:00", endHeartbeat},
		{"next prompt earlier than heartbeat + 1m", nil, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionPrompt, At: at("15:10:30")}}, "15:10:30", endNextPrompt},
		{"heartbeat earlier than a later next prompt", nil, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionPrompt, At: at("15:40:00")}}, "15:11:00", endHeartbeat},
		{"session end is the earliest", nil, "15:10:00", []model.Interaction{
			{Kind: model.InteractionPrompt, At: at("15:30:00")}, {Kind: model.InteractionSessionEnd, At: at("15:10:20")}}, "15:10:20", endSessionEnd},
		{"idle_prompt − 60 s is the earliest", nil, "15:10:00", []model.Interaction{
			{Kind: model.InteractionIdlePrompt, At: at("15:10:50")}, {Kind: model.InteractionSessionEnd, At: at("15:20:00")}}, "15:09:50", endIdlePrompt},
		{"fallbacks before the prompt do not exist", nil, "15:10:00", []model.Interaction{
			{Kind: model.InteractionSessionEnd, At: at("14:00:00")}, {Kind: model.InteractionIdlePrompt, At: at("14:59:00")}}, "15:11:00", endHeartbeat},
		{"idle_prompt whose idle start is not after the prompt is ignored", nil, "15:00:00",
			[]model.Interaction{{Kind: model.InteractionIdlePrompt, At: at("15:00:30")}}, "15:01:00", endHeartbeat},
		{"stale idle_prompt of an earlier turn is ignored", nil, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionIdlePrompt, At: at("15:01:30"), PromptID: "earlier"}}, "15:11:00", endHeartbeat},
		{"idle_prompt of this turn counts", nil, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionIdlePrompt, At: at("15:01:30"), PromptID: "p"}}, "15:00:30", endIdlePrompt},
		{"idle_prompt with an unknown prompt id counts", nil, "15:10:00",
			[]model.Interaction{{Kind: model.InteractionIdlePrompt, At: at("15:01:30"), PromptID: "unknown"}}, "15:00:30", endIdlePrompt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tu := model.Turn{SessionID: "s", PromptID: "p", PromptAt: at("15:00:00"), EndedAt: c.ended, LastHeartbeatAt: at(c.hb)}
			if c.ended != nil {
				tu.EndKind = model.TurnEndStop
			}
			inter := []model.Interaction{{SessionID: "s", Kind: model.InteractionPrompt, At: tu.PromptAt}}
			for _, x := range c.inter {
				x.SessionID = "s"
				inter = append(inter, x)
				// Another session's interactions never close this turn.
				inter = append(inter, model.Interaction{SessionID: "other", Kind: x.Kind, At: x.At.Add(-5 * time.Second)})
			}
			earlier := model.Turn{SessionID: "s", PromptID: "earlier", PromptAt: at("14:40:00"), LastHeartbeatAt: at("14:41:00")}
			r := &run{in: canonical(model.Inputs{Turns: []model.Turn{earlier, tu}, Interactions: inter})}
			r.indexSessions()
			got, by := r.closeTurn(&r.in.Turns[1])
			if !got.Equal(at(c.want)) || by != c.wantBy {
				t.Errorf("closeTurn = %v by %s, want %s by %s", got.Format("15:04:05"), by, c.want, c.wantBy)
			}
		})
	}
}

func TestCapAndBridge(t *testing.T) {
	s := model.DefaultSettings(model.UpdateSourceOff)
	stop1, stop2 := at("15:50:00"), at("16:10:00")
	in := model.Inputs{Turns: []model.Turn{
		{SessionID: "s", PromptID: "a", PromptAt: at("15:00:00"), EndedAt: &stop1, EndKind: model.TurnEndStop, LastHeartbeatAt: at("15:45:00")},
		{SessionID: "s", PromptID: "b", PromptAt: at("15:38:00"), EndedAt: &stop2, EndKind: model.TurnEndStop, LastHeartbeatAt: at("16:00:00")},
	}}
	// Turn a has a Stop at 15:50, but the cap ends it at 15:30 (+3 m tail);
	// b's prompt is 8 minutes after the capped end, so the gap is bridged.
	r := &run{s: s, in: canonical(in), mapCache: map[string]*mapping{}, repos: map[string]model.Repo{}, keyIdx: map[model.ProjectKey]int{}}
	r.indexSessions()
	r.buildTurns()
	a := r.turns[0]
	if !a.capped || !a.own.End.Equal(at("15:33:00")) || !a.engaged.End.Equal(at("15:36:00")) || !a.bridged {
		t.Errorf("turn a: capped=%v own end %v engaged end %v bridged=%v", a.capped, a.own.End, a.engaged.End, a.bridged)
	}
}

func TestRuleEvaluation(t *testing.T) {
	yes := true
	rules := []model.Rule{
		{ID: "low", Priority: 10, Enabled: true, Match: model.RuleMatch{Kind: model.MatchDir, Value: "/src"}, Then: model.RuleThen{ProjectID: "p-dir"}},
		{ID: "glob", Priority: 50, Enabled: true, Match: model.RuleMatch{Kind: model.MatchPathGlob, Value: "docs/**/*.md"}, Then: model.RuleThen{ProjectID: "p-docs", Billable: &yes}},
		{ID: "base", Priority: 50, Enabled: true, Match: model.RuleMatch{Kind: model.MatchPathGlob, Value: "*.txt"}, Then: model.RuleThen{ProjectID: "p-txt"}},
		{ID: "off", Priority: 99, Enabled: false, Match: model.RuleMatch{Kind: model.MatchDir, Value: "/"}, Then: model.RuleThen{ProjectID: "p-off"}},
		{ID: "branch", Priority: 30, Enabled: true, Match: model.RuleMatch{Kind: model.MatchBranchRegex, Value: "^rel/", RepoID: "r1"}, Then: model.RuleThen{ProjectID: "p-rel", TaskID: "t1"}},
		{ID: "bad", Priority: 98, Enabled: true, Match: model.RuleMatch{Kind: model.MatchBranchRegex, Value: "("}, Then: model.RuleThen{ProjectID: "p-bad"}},
		{ID: "title", Priority: 5, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "(?i)standup"}, Then: model.RuleThen{ProjectID: "p-mtg"}},
		{ID: "org", Priority: 5, Enabled: true, Match: model.RuleMatch{Kind: model.MatchCalendarOrganizer, Value: "Boss@Example.com"}, Then: model.RuleThen{ProjectID: "p-boss"}},
	}
	in := canonical(model.Inputs{Rules: rules, Catalog: model.Catalog{
		Projects: []model.Project{{ID: "p-rel", BillableDefault: false}},
		Tasks:    []model.Task{{ID: "t1", ProjectID: "p-rel", BillableDefault: true}},
	}})
	r := &run{in: in, rules: compileRules(in.Rules), projects: map[string]model.Project{}, tasks: map[string]model.Task{}}
	for _, p := range in.Catalog.Projects {
		r.projects[p.ID] = p
	}
	for _, tk := range in.Catalog.Tasks {
		r.tasks[tk.ID] = tk
	}
	cases := []struct {
		name string
		s    subject
		want string // rule id, "tie" or "" (unmapped)
	}{
		{"dir at or below", subject{cwd: "/src/app/x"}, "low"},
		{"outside git, Windows relative glob", subject{cwd: `C:\clients\A`, paths: []string{`docs\invoice.md`}}, "glob"},
		{"dir prefix is not a parent", subject{cwd: "/srcfoo"}, ""},
		{"repo-relative glob", subject{repoRoot: "/src/app", cwd: "/src/app", paths: []string{"/src/app/docs/a/b.md"}}, "glob"},
		{"glob ** matches zero dirs", subject{repoRoot: "/src/app", cwd: "/src/app", paths: []string{"/src/app/docs/b.md"}}, "glob"},
		{"equal-priority tie", subject{repoRoot: "/src/app", cwd: "/src/app", paths: []string{"/src/app/docs/b.md", "/src/app/x.txt"}}, "tie"},
		{"branch scoped to its repo", subject{repoID: "r1", branch: "rel/1.2", cwd: "/elsewhere"}, "branch"},
		{"branch in another repo", subject{repoID: "r2", branch: "rel/1.2", cwd: "/elsewhere"}, ""},
		{"meeting title", subject{meeting: true, title: "Daily Standup", organizer: "x@example.com"}, "title"},
		{"organizer is case-insensitive, and ties with title", subject{meeting: true, title: "Daily standup", organizer: "boss@example.com"}, "tie"},
		{"activity rules never match meetings", subject{meeting: true, title: "x", cwd: "/src"}, ""},
	}
	for _, c := range cases {
		m := r.evaluate(&c.s)
		got := m.ruleID
		if len(m.tie) > 0 {
			got = "tie"
			if m.key.ProjectID != "" {
				t.Errorf("%s: a tie must leave the key unmapped", c.name)
			}
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	m := r.evaluate(&subject{repoID: "r1", branch: "rel/2"})
	if m.key != (model.ProjectKey{ProjectID: "p-rel", TaskID: "t1", Billable: true}) {
		t.Errorf("billable must come from the task default: %+v", m.key)
	}
	if m := r.evaluate(&subject{repoRoot: "/r", paths: []string{"/r/docs/x.md"}}); !m.key.Billable {
		t.Errorf("rule billable override: %+v", m.key)
	}
}

func TestGlobRegexp(t *testing.T) {
	cases := map[string][]string{
		"*.go":          {"main.go", "!a/main.go"},
		"docs/**":       {"docs/a", "docs/a/b.md", "!docs", "!x/docs/a"},
		"**/test_*.py":  {"test_a.py", "a/b/test_x.py", "!a/b/x_test.py"},
		"src/?.[ch]":    {"src/a.c", "src/b.h", "!src/ab.c", "!src/a.o"},
		"weird+name.md": {"weird+name.md", "!weirdname.md"},
	}
	for g, paths := range cases {
		re := regexp.MustCompile(globRegexp(g))
		for _, p := range paths {
			want := !strings.HasPrefix(p, "!")
			if got := re.MatchString(strings.TrimPrefix(p, "!")); got != want {
				t.Errorf("glob %q on %q = %v", g, p, got)
			}
		}
	}
}

func TestRenderTemplate(t *testing.T) {
	vars := map[string]string{"repo": "acme-api", "branch": "feature/ABC-1", "branch_ticket": "ABC-1", "top_paths": "a.go, b.go", "title": "Standup"}
	cases := map[string]string{
		"{repo} · {branch_ticket|branch} — {top_commit_subjects|top_paths}": "acme-api · ABC-1 — a.go, b.go",
		"{repo} · {nope} — {top_commit_subjects}":                           "acme-api",
		"{nope} · {repo}":         "acme-api",
		"{repo} ·  — {top_paths}": "acme-api — a.go, b.go",
		"{title}":                 "Standup",
		"Notes — {top_commit_subjects|nothing}": "Notes",
	}
	for tpl, want := range cases {
		if got := renderTemplate(tpl, vars); got != want {
			t.Errorf("renderTemplate(%q) = %q, want %q", tpl, got, want)
		}
	}
}

func TestQualifies(t *testing.T) {
	base := model.CalendarOccurrence{Start: at("15:00:00"), End: at("15:30:00"), Status: model.MeetingConfirmed, MyRSVP: model.RSVPAccepted, Transparency: model.Opaque}
	cases := []struct {
		name   string
		mod    func(*model.CalendarOccurrence)
		tent   bool // count_tentative
		counts bool
	}{
		{"accepted", nil, true, true},
		{"no rsvp", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPNone }, true, true},
		{"declined", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPDeclined }, true, false},
		{"transparent", func(m *model.CalendarOccurrence) { m.Transparency = model.Transparent }, true, false},
		{"cancelled", func(m *model.CalendarOccurrence) { m.Status = model.MeetingCancelled }, true, false},
		{"all day", func(m *model.CalendarOccurrence) { m.AllDay = true }, true, false},
		{"needs action", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPNeedsAction }, true, false},
		{"needs action, organizer", func(m *model.CalendarOccurrence) { m.MyRSVP, m.OrganizerIsMe = model.RSVPNeedsAction, true }, true, true},
		{"tentative counted", func(m *model.CalendarOccurrence) { m.Status = model.MeetingTentative }, true, true},
		{"tentative not counted", func(m *model.CalendarOccurrence) { m.MyRSVP = model.RSVPTentative }, false, false},
		{"empty", func(m *model.CalendarOccurrence) { m.End = m.Start }, true, false},
	}
	for _, c := range cases {
		m := base
		if c.mod != nil {
			c.mod(&m)
		}
		if got, _ := qualifies(&m, c.tent); got != c.counts {
			t.Errorf("%s: counted = %v", c.name, got)
		}
	}
}

func TestIDs(t *testing.T) {
	d := model.MustParseLocalDate("2026-11-03")
	k := model.ProjectKey{ProjectID: "p", TaskID: "t", Billable: true}
	id := ProposalID(d, at("15:00:00"), at("15:30:00"), k)
	if !regexp.MustCompile(`^p-[0-9a-f]{32}$`).MatchString(id) {
		t.Fatalf("proposal id %q", id)
	}
	// The same instant in another location gives the same id.
	if ProposalID(d, at("15:00:00").In(time.FixedZone("x", 3600)), at("15:30:00"), k) != id {
		t.Error("proposal id depends on the location")
	}
	for _, other := range []string{
		ProposalID(d.AddDays(1), at("15:00:00"), at("15:30:00"), k),
		ProposalID(d, at("15:15:00"), at("15:30:00"), k),
		ProposalID(d, at("15:00:00"), at("15:45:00"), k),
		ProposalID(d, at("15:00:00"), at("15:30:00"), model.ProjectKey{ProjectID: "p", TaskID: "t"}),
	} {
		if other == id {
			t.Error("proposal id ignores part of (date, start, end, key)")
		}
	}
	c := ConflictID(model.ConflictOverlap, at("15:00:00"), at("15:30:00"), []string{"b", "a"})
	if c != ConflictID(model.ConflictOverlap, at("15:00:00"), at("15:30:00"), []string{"a", "b", "a"}) || !strings.HasPrefix(c, "c-") {
		t.Error("conflict id must not depend on ref order or duplicates")
	}
}

// TestEmptyDay: a day with no inputs is all gaps inside work hours and has
// non-nil slices everywhere.
func TestEmptyDay(t *testing.T) {
	loc := mustLoc(t, "America/Chicago")
	dm := Propose(model.MustParseLocalDate("2026-11-03"), loc, model.Inputs{}, model.DefaultSettings(model.UpdateSourceOff))
	if dm.EngineVersion != 1 || dm.Status != model.DayOpen || dm.Totals.GapSeconds != 10*3600 || len(dm.Gaps) != 1 {
		t.Fatalf("empty day: %+v", dm.Totals)
	}
	out := string(marshal(t, dm))
	if strings.Contains(out, "null") {
		t.Errorf("empty day marshals a null slice:\n%s", out)
	}
	if dm := Propose(model.MustParseLocalDate("2026-11-07"), loc, model.Inputs{}, model.DefaultSettings(model.UpdateSourceOff)); len(dm.Gaps) != 0 || len(dm.WorkHours) != 0 {
		t.Error("a Saturday has no work hours and so no gaps")
	}
}

func TestLongTurnActivity(t *testing.T) {
	s := model.DefaultSettings(model.UpdateSourceOff)
	s.LeadIn, s.TailAfterStop = 0, 0
	beats := []int{8, 16, 24, 32, 40}
	for _, tc := range []struct {
		name                   string
		agent                  model.Agent
		minutes                []int
		headless, open, capped bool
	}{
		{name: "Claude tool activity", minutes: beats},
		{name: "Codex rollout activity", agent: model.AgentCodex, minutes: beats},
		{name: "silent at start", minutes: []int{16, 24, 32, 40}, capped: true},
		{name: "idle threshold inside turn", minutes: []int{8, 18, 24, 32, 40}, capped: true},
		{name: "silent before stop", minutes: []int{8, 16, 24, 32}, capped: true},
		{name: "legacy turn without history", capped: true},
		{name: "headless", minutes: beats, headless: true, capped: true},
		{name: "missing stop", minutes: beats, open: true, capped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			turn := stopTurn("s", "p", apiRoot, "15:00:00", "15:45:00")
			turn.Agent, turn.Attended = tc.agent, !tc.headless
			turn.LastHeartbeatAt = at("15:40:00")
			for _, m := range tc.minutes {
				turn.Heartbeats = append(turn.Heartbeats, turn.PromptAt.Add(time.Duration(m)*time.Minute))
			}
			if tc.open {
				turn.EndedAt, turn.EndKind = nil, ""
			}
			in := model.Inputs{Turns: []model.Turn{turn}, Rules: reviewRules()}
			dm := Propose(reviewDay, time.UTC, in, s)
			end := at("15:45:00")
			if tc.capped {
				end = at("15:30:00")
			}
			if len(dm.Conflicts) != 0 || len(dm.Proposals) != 1 {
				t.Fatalf("conflicts %v, proposals %v", dm.Conflicts, dm.Proposals)
			}
			p := dm.Proposals[0]
			if !p.End.Equal(end) || p.Confidence != model.ConfidenceHigh || p.Evidence[0].Seconds != int64(end.Sub(turn.PromptAt).Seconds()) {
				t.Errorf("unexpected proposal %+v", p)
			}
			for _, b := range dm.Lanes.Agents[0].Blocks {
				if b.Capped != tc.capped || !b.End.Equal(end) {
					t.Errorf("unexpected activity block %+v", b)
				}
			}
			slices.Reverse(turn.Heartbeats)
			if InputsHash(reviewDay, time.UTC, in, s) != dm.InputsHash {
				t.Error("heartbeat order changed the inputs hash")
			}
		})
	}
}

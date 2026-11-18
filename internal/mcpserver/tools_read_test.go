package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// TestReadTools drives tools 1–6 against the meeting-overlap scenario
// (America/Chicago, 2026-11-02): meetings, one repo with a commit, two
// rules, an entry and a gap mark.
func TestReadTools(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	cs := session(t, f.server(composetest.Version))
	ctx := context.Background()
	var raw model.DayModel
	if err := f.d.Client.Do(ctx, http.MethodGet, "/api/days/2026-11-02", &raw); err != nil {
		t.Fatal(err)
	}

	t.Run("status", func(t *testing.T) {
		st := ok[statusOut](t, cs, "status", nil)
		want := statusOut{TallyVersion: composetest.Version, ServerVersion: composetest.Version, Timezone: "America/Chicago",
			Today: "2026-11-03", ISOWeek: "2026-W45", GridMinutes: 15, MCPEnabled: true}
		if st != want {
			t.Fatalf("status %+v, want %+v", st, want)
		}
	})

	t.Run("get_day summary", func(t *testing.T) {
		day := ok[dayOut](t, cs, "get_day", map[string]any{"date": "2026-11-02"})
		if day.Date != "2026-11-02" || day.Timezone != "America/Chicago" || day.Status != "open" || day.Detail != "summary" {
			t.Fatalf("day header %+v", day)
		}
		if day.Unresolved != daymodel.Unresolved(raw) {
			t.Fatalf("unresolved %d, want %d", day.Unresolved, daymodel.Unresolved(raw))
		}
		if len(day.Entries) != len(raw.Entries) || len(day.Suggestions) != len(raw.Proposals) || len(day.Gaps) != len(raw.Gaps) ||
			len(day.GapMarks) != len(raw.GapMarks) || len(day.Conflicts) != len(raw.Conflicts) {
			t.Fatalf("counts: %d/%d entries, %d/%d suggestions, %d/%d gaps, %d/%d marks, %d/%d conflicts",
				len(day.Entries), len(raw.Entries), len(day.Suggestions), len(raw.Proposals), len(day.Gaps), len(raw.Gaps),
				len(day.GapMarks), len(raw.GapMarks), len(day.Conflicts), len(raw.Conflicts))
		}
		e := day.Entries[0]
		if e.ID != raw.Entries[0].ID || e.Version != raw.Entries[0].Version || !strings.HasSuffix(e.Start, "-06:00") ||
			e.Minutes != spanMinutes(raw.Entries[0].Start, raw.Entries[0].End) {
			t.Fatalf("entry %+v", e)
		}
		if raw.Entries[0].ProjectID != "" && (e.Project == nil || e.Project.Code == "" || e.Project.Name == "") {
			t.Fatalf("entry project not named: %+v", e.Project)
		}
		var sawProject, sawMeetingEvidence bool
		for i, s := range day.Suggestions {
			p := raw.Proposals[i]
			if s.ID != p.ID || s.Confidence != string(p.Confidence) || (s.Project == nil) != (p.Key.ProjectID == "") || s.NeedsProject != (p.Key.ProjectID == "") {
				t.Fatalf("suggestion %d: %+v vs %+v", i, s, p)
			}
			if s.Project != nil && s.Project.Code == "ACME-API" && s.Task != nil && s.Task.Code == "DEV" {
				sawProject = true
			}
			for _, ev := range s.Evidence {
				if ev.Ref != "" {
					t.Fatalf("summary evidence carries a ref: %+v", ev)
				}
				if ev.Kind == "meeting" && ev.Label == "Team standup" && ev.Minutes == 30 && ev.Count == 1 {
					sawMeetingEvidence = true
				}
			}
		}
		if !sawProject || !sawMeetingEvidence {
			t.Fatalf("suggestions %+v", day.Suggestions)
		}
		for _, c := range day.Conflicts {
			if c.ID == "" || c.Kind == "" || c.EntryIDs == nil || c.SuggestionIDs == nil || c.Candidates == nil {
				t.Fatalf("conflict %+v", c)
			}
		}
		if day.Meetings != nil || day.Agents != nil || day.Commits != nil {
			t.Fatal("summary has full-mode lanes")
		}
		if day.Totals.EntryMinutes != minutesOf(raw.Totals.EntrySeconds) || len(day.Totals.ByProject) != len(raw.Totals.ByProject) {
			t.Fatalf("totals %+v", day.Totals)
		}
	})

	t.Run("get_day full", func(t *testing.T) {
		day := ok[dayOut](t, cs, "get_day", map[string]any{"date": "2026-11-02", "detail": "full"})
		if day.Detail != "full" || len(day.Meetings) != 4 || len(day.Commits) != 1 || len(day.Agents) == 0 || day.Truncated {
			t.Fatalf("full lanes: %d meetings, %d commits, %d agents, truncated %v", len(day.Meetings), len(day.Commits), len(day.Agents), day.Truncated)
		}
		if c := day.Commits[0]; len(c.SHA) != 12 || c.Repo != "acme-api" || c.Subject == "" {
			t.Fatalf("commit %+v", c)
		}
		i := slices.IndexFunc(day.Meetings, func(m meetingOut) bool { return m.Title == "Team standup" })
		if i < 0 || day.Meetings[i].Project == nil || day.Meetings[i].Project.Code != "INT-MTG" || day.Meetings[i].RSVP != "accepted" || !day.Meetings[i].Counted {
			t.Fatalf("meetings %+v", day.Meetings)
		}
		if c := day.Agents[0]; c.Label != "acme-api" || c.Turns == 0 || c.Minutes == 0 || c.Branch == "" || c.Agent != "claude" {
			t.Fatalf("agents %+v", day.Agents)
		}
		var refs int
		for _, s := range day.Suggestions {
			for _, ev := range s.Evidence {
				if ev.Ref != "" {
					refs++
				}
			}
		}
		if refs == 0 {
			t.Fatal("full mode has no evidence refs")
		}
	})

	t.Run("get_day today", func(t *testing.T) {
		day := ok[dayOut](t, cs, "get_day", nil)
		if day.Date != "2026-11-03" {
			t.Fatalf("default date %s, want the clock's 2026-11-03 in Chicago", day.Date)
		}
	})

	t.Run("get_week", func(t *testing.T) {
		for _, args := range []map[string]any{{"week": "2026-W45"}, {"date": "2026-11-04"}, {}} {
			w := ok[weekOut](t, cs, "get_week", args)
			if w.Week != "2026-W45" || len(w.Days) != 7 || w.Days[0].Date != "2026-11-02" {
				t.Fatalf("week %v: %+v", args, w)
			}
			if w.Days[0].Unresolved != daymodel.Unresolved(raw) || w.Days[0].Minutes != minutesOf(raw.Totals.EntrySeconds) {
				t.Fatalf("monday %+v", w.Days[0])
			}
		}
	})

	t.Run("list_projects", func(t *testing.T) {
		tree := ok[projectsOut](t, cs, "list_projects", nil)
		if len(tree.Clients) != 2 || len(tree.UnassignedProjects) != 0 {
			t.Fatalf("tree %+v", tree)
		}
		var api *projectNode
		for _, c := range tree.Clients {
			for i, p := range c.Projects {
				if p.Code == "ACME-API" {
					api = &c.Projects[i]
				}
			}
		}
		if api == nil || len(api.Tasks) != 1 || api.Tasks[0].Code != "DEV" || api.ExternalRefs == nil || !api.BillableDefault {
			t.Fatalf("ACME-API node %+v", api)
		}
	})

	t.Run("list_rules", func(t *testing.T) {
		rules := ok[rulesOut](t, cs, "list_rules", nil)
		if len(rules.Rules) != 2 || len(rules.Repos) != 1 {
			t.Fatalf("rules %+v", rules)
		}
		if r := rules.Repos[0]; r.Name != "acme-api" || r.Root == "" || r.ID == "" {
			t.Fatalf("repo %+v", r)
		}
		for i, r := range rules.Rules {
			if i > 0 && r.Priority > rules.Rules[i-1].Priority {
				t.Fatal("rules not in priority order")
			}
			if r.Match.Kind == "repo" && r.Match.RepoName != "acme-api" {
				t.Fatalf("repo rule %+v", r.Match)
			}
			if r.Then.Project == nil || r.Then.Project.Code == "" || r.Ties == nil {
				t.Fatalf("rule %+v", r)
			}
		}
	})

	t.Run("test_rule", func(t *testing.T) {
		rules := ok[rulesOut](t, cs, "list_rules", nil)
		i := slices.IndexFunc(rules.Rules, func(r ruleOut) bool { return r.Match.Kind == "repo" })
		res := ok[ruleTestOut](t, cs, "test_rule", map[string]any{"rule_id": rules.Rules[i].ID, "date": "2026-11-02"})
		if res.Date != "2026-11-02" || res.Minutes == 0 || len(res.Matches) == 0 || res.ShadowedBy == nil || res.Ties == nil {
			t.Fatalf("test %+v", res)
		}
		if res.Timezone != "America/Chicago" {
			t.Fatalf("test_rule zone %q, want the day's", res.Timezone)
		}
		if m := res.Matches[0]; m.Kind != "turn" || !strings.HasSuffix(m.Start, "-06:00") || m.Label == "" ||
			m.RuleID != rules.Rules[i].ID || m.ProjectID != rules.Rules[i].Then.Project.ID {
			t.Fatalf("match %+v", m)
		}
	})

	t.Run("errors", func(t *testing.T) {
		// Input problems are tool errors, before any request.
		for _, c := range []struct {
			tool string
			args map[string]any
			want string
		}{
			{"get_day", map[string]any{"date": "Nov 2"}, `date "Nov 2" is not a date`},
			{"get_day", map[string]any{"detail": "everything"}, `detail "everything" is not summary or full`},
			{"get_week", map[string]any{"week": "2026-46"}, "is not an ISO week"},
			{"get_week", map[string]any{"week": "2026-W46", "date": "2026-11-02"}, "not both"},
			{"test_rule", map[string]any{"rule_id": " ", "date": "2026-11-02"}, "rule_id is empty"},
		} {
			if got := fails(t, cs, c.tool, c.args); !strings.Contains(got, c.want) {
				t.Errorf("%s %v: %q, want %q", c.tool, c.args, got, c.want)
			}
		}
		// Unknown arguments and missing required ones are schema errors.
		fails(t, cs, "get_day", map[string]any{"day": "2026-11-02"})
		fails(t, cs, "test_rule", map[string]any{"date": "2026-11-02"})

		// A daemon problem reaches the model verbatim.
		err := f.d.Client.Do(ctx, http.MethodPost, "/api/rules/01NOPE/test?date=2026-11-02", nil)
		var se *client.StatusError
		if !errors.As(err, &se) || se.Status != http.StatusNotFound {
			t.Fatalf("raw: %v", err)
		}
		got := fails(t, cs, "test_rule", map[string]any{"rule_id": "01NOPE", "date": "2026-11-02"})
		if got != problemText(se) || !strings.HasPrefix(got, se.Detail) {
			t.Fatalf("tool text %q, want the problem %q", got, problemText(se))
		}
		raw := f.d.Client.Do(ctx, http.MethodGet, "/api/days/2026-02-30", nil)
		if !errors.As(raw, &se) {
			t.Fatalf("raw bad date: %v", raw)
		}
		if got := fails(t, cs, "get_day", map[string]any{"date": "2026-02-30"}); !strings.Contains(got, "2026-02-30") {
			t.Fatalf("bad calendar date: %q", got)
		}
	})
}

// TestVersionSkew: a server older than the daemon says so.
func TestVersionSkew(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "single-repo"), nil)
	cs := session(t, f.server("0.0.0-old"))
	st := ok[statusOut](t, cs, "status", nil)
	if !st.VersionSkew || st.ServerVersion != "0.0.0-old" || st.TallyVersion != composetest.Version || !strings.Contains(st.Advice, "new Claude Code or Codex session") {
		t.Fatalf("status %+v", st)
	}
}

// TestProblemText covers the mapping of daemon problems (§5.1 "Errors").
func TestProblemText(t *testing.T) {
	for _, c := range []struct {
		se   client.StatusError
		want string
	}{
		{client.StatusError{Status: 409, Detail: "entry 01X changed (version 3, expected 2)"}, "entry 01X changed (version 3, expected 2)"},
		{client.StatusError{Status: 422, Detail: "validation failed", Messages: []string{"match.value: bad regex", "validation failed"}},
			"validation failed\nmatch.value: bad regex"},
		{client.StatusError{Status: 423, Detail: "day 2026-11-02 is approved"}, "day 2026-11-02 is approved\n" + hintLocked},
		{client.StatusError{Status: 500, Detail: "boom"}, "tally's daemon failed: boom"},
		// huma puts internal error strings into a 5xx's errors[]: never passed on.
		{client.StatusError{Status: 500, Detail: "settings", Messages: []string{"open /Users/me/x/tally.db: disk I/O error"}}, "tally's daemon failed: settings"},
	} {
		se := c.se
		if got := toolError(&se).Error(); got != c.want {
			t.Errorf("%d: %q, want %q", c.se.Status, got, c.want)
		}
	}
	if got := toolError(&daemonDown{errors.New("no daemon")}).Error(); !strings.Contains(got, "is not running and could not be started: no daemon. Run `tally start` or `tally doctor`.") {
		t.Errorf("daemon down: %q", got)
	}
}

func TestGetDayShapesCandidateID(t *testing.T) {
	dm := model.DayModel{
		Conflicts: []model.Conflict{{Candidates: []model.ConflictCandidate{{CandidateID: "cc-checkout"}}}},
	}
	sh := shaper{cat: &catalog{}, loc: time.UTC}
	for _, full := range []bool{false, true} {
		if got := mustJSON(t, shapeDay(dm, sh, full)); !strings.Contains(got, `"candidate_id":"cc-checkout"`) {
			t.Errorf("full=%t: missing candidate_id in %s", full, got)
		}
	}
}

// TestUnattendedCapDetail: the engine's unattended_cap detail names the
// turn's prompt id; summary mode says "A turn" instead, full mode keeps it.
func TestUnattendedCapDetail(t *testing.T) {
	t.Parallel()
	sc := loadScenario(t, "unattended-cap")
	f := serveScenario(t, sc, nil)
	cs := session(t, f.server("v"))
	var raw model.DayModel
	if err := f.d.Client.Do(context.Background(), http.MethodGet, "/api/days/"+sc.Date.String(), &raw); err != nil {
		t.Fatal(err)
	}
	var prompts []string
	for _, c := range raw.Conflicts {
		if c.Kind == model.ConflictUnattendedCap {
			prompts = append(prompts, strings.Fields(c.Detail)[1])
		}
	}
	if len(prompts) == 0 {
		t.Fatal("the scenario has no unattended_cap conflict")
	}
	summary := ok[dayOut](t, cs, "get_day", map[string]any{"date": sc.Date.String()})
	full := ok[dayOut](t, cs, "get_day", map[string]any{"date": sc.Date.String(), "detail": "full"})
	js := mustJSON(t, summary)
	for _, id := range prompts {
		if strings.Contains(js, id) {
			t.Fatalf("summary names prompt id %s", id)
		}
		if !strings.Contains(mustJSON(t, full), id) {
			t.Fatalf("full mode lost the engine detail for %s", id)
		}
	}
	for _, c := range summary.Conflicts {
		if c.Kind == "unattended_cap" && !strings.HasPrefix(c.Detail, "A turn ran ") {
			t.Fatalf("detail %q", c.Detail)
		}
	}
}

// TestCatalogMissRefreshes: an item created after the catalog was cached
// is named, not shown as a bare id.
func TestCatalogMissRefreshes(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server("v")
	cs := session(t, s)
	ok[rulesOut](t, cs, "list_rules", nil) // caches the catalog
	ctx := context.Background()
	var p model.Project
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/projects", map[string]any{"code": "FRESH", "name": "Fresh project"}, &p); err != nil {
		t.Fatal(err)
	}
	rule := map[string]any{"priority": 50, "enabled": true, "match": map[string]any{"kind": "dir", "value": "/tmp/fresh"},
		"then": map[string]any{"project_id": p.ID}}
	if err := f.d.Client.DoJSON(ctx, http.MethodPost, "/api/rules", rule, nil); err != nil {
		t.Fatal(err)
	}
	rules := ok[rulesOut](t, cs, "list_rules", nil)
	i := slices.IndexFunc(rules.Rules, func(r ruleOut) bool { return r.Then.Project != nil && r.Then.Project.ID == p.ID })
	if i < 0 || rules.Rules[i].Then.Project.Code != "FRESH" || rules.Rules[i].Then.Project.Name != "Fresh project" {
		t.Fatalf("new rule's project not named: %+v", rules.Rules)
	}
}

// TestConcurrentReads runs the read tools in parallel while the cache and
// client TTLs expire under them (run with -race).
func TestConcurrentReads(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server("v")
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	s.clock = func() time.Time { return time.Unix(0, now.Load()) }
	cs := session(t, s)
	calls := []struct {
		tool string
		args map[string]any
	}{
		{"status", nil},
		{"get_day", map[string]any{"date": "2026-11-02"}},
		{"get_day", map[string]any{"date": "2026-11-02", "detail": "full"}},
		{"get_week", map[string]any{"week": "2026-W45"}},
		{"list_projects", nil},
		{"list_rules", nil},
	}
	stop := make(chan struct{})
	ticker := make(chan struct{})
	go func() { // expire every TTL again and again
		defer close(ticker)
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
				now.Add(int64(cacheTTL))
			}
		}
	}()
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 12 {
				c := calls[(w+i)%len(calls)]
				args := c.args
				if args == nil {
					args = map[string]any{}
				}
				res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: args})
				if err != nil || res.IsError {
					select {
					case errs <- fmt.Sprintf("%s: %v %+v", c.tool, err, res):
					default:
					}
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	<-ticker
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

// Claude and Codex work in one repo share a lane; get_day full splits the
// lane's summary per branch and agent, and an empty agent is claude.
func TestAgentActivity(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 2, h, m, 0, 0, time.UTC) }
	l := model.ActivityLane{Key: "repo1", Label: "acme-api", Blocks: []model.ActivityBlock{
		{Kind: model.ActivityTurn, Start: at(9, 0), End: at(9, 30), Branch: "main", Agent: model.AgentClaude},
		{Kind: model.ActivityAttention, Start: at(9, 0), End: at(9, 30), Branch: "main", Agent: model.AgentClaude, Weight: 1},
		{Kind: model.ActivityTurn, Start: at(10, 0), End: at(10, 20), Branch: "main", Agent: model.AgentCodex},
		{Kind: model.ActivityAttention, Start: at(10, 0), End: at(10, 20), Branch: "main", Agent: model.AgentCodex, Weight: 0.5},
		{Kind: model.ActivityTurn, Start: at(11, 0), End: at(11, 10), Branch: "main"},
	}}
	got := agentActivity(l, shaper{loc: time.UTC})
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	if c := got[0]; c.Agent != "claude" || c.Turns != 2 || c.Minutes != 30 || c.Start != "2026-11-02T09:00:00Z" || c.End != "2026-11-02T11:10:00Z" {
		t.Errorf("claude %+v", c)
	}
	if c := got[1]; c.Agent != "codex" || c.Turns != 1 || c.Minutes != 10 || c.LaneKey != "repo1" || c.Branch != "main" {
		t.Errorf("codex %+v", c)
	}
}

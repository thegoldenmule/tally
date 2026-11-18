package mcpserver

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// TestRuleFrom covers the ruleFrom vectors (docs/MCP-PLAN.md §12.4): the
// repo lane, the dir: lane, a meeting, no evidence, and duplicate
// detection, on hand-built days.
func TestRuleFrom(t *testing.T) {
	t.Parallel()
	at := func(hm string) time.Time {
		v, err := time.Parse(time.RFC3339, "2026-11-02T"+hm+":00Z")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	turn := func(s, e string) model.ActivityBlock {
		return model.ActivityBlock{Kind: model.ActivityTurn, Start: at(s), End: at(e), Weight: 1}
	}
	attention := func(s, e string) model.ActivityBlock {
		return model.ActivityBlock{Kind: model.ActivityAttention, Start: at(s), End: at(e), Weight: 1}
	}
	meeting := func(title, s, e string, counted bool) model.MeetingBlock {
		return model.MeetingBlock{Title: title, Start: at(s), End: at(e), Counted: counted}
	}
	lane := func(key, label string, bs ...model.ActivityBlock) model.ActivityLane {
		return model.ActivityLane{Key: key, Label: label, Blocks: bs}
	}

	for _, c := range []struct {
		name       string
		lanes      model.Lanes
		start, end string
		want       remembered
		none       bool
	}{
		{
			name: "repo lane with the largest overlap, not the longest turn",
			lanes: model.Lanes{Agents: []model.ActivityLane{
				lane("aaaaaaaaaaaaaaaa", "one-long-turn", turn("09:00", "09:20"), attention("09:00", "10:00")),
				lane("bbbbbbbbbbbbbbbb", "two-turns", turn("09:25", "09:40"), turn("09:45", "10:30")),
			}},
			start: "09:00", end: "10:00",
			want: remembered{match: model.RuleMatch{Kind: model.MatchRepo, Value: "bbbbbbbbbbbbbbbb"}, priority: 100, kind: "agent",
				laneKey: "bbbbbbbbbbbbbbbb", label: "two-turns", start: at("09:25"), end: at("10:00"), overlap: 30 * time.Minute},
		},
		{
			name: "parallel sessions in one lane count once",
			lanes: model.Lanes{Agents: []model.ActivityLane{
				lane("aaaaaaaaaaaaaaaa", "parallel", turn("09:00", "09:20"), turn("09:05", "09:20"), turn("09:10", "09:15")),
				lane("bbbbbbbbbbbbbbbb", "solo", turn("09:30", "09:55")),
			}},
			start: "09:00", end: "10:00",
			want: remembered{match: model.RuleMatch{Kind: model.MatchRepo, Value: "bbbbbbbbbbbbbbbb"}, priority: 100, kind: "agent",
				laneKey: "bbbbbbbbbbbbbbbb", label: "solo", start: at("09:30"), end: at("09:55"), overlap: 25 * time.Minute},
		},
		{
			name: "dir lane gives a dir rule on the path",
			lanes: model.Lanes{Agents: []model.ActivityLane{
				lane("aaaaaaaaaaaaaaaa", "repo", turn("09:00", "09:05")),
				lane(model.DirKey("/Users/me/notes"), "/Users/me/notes", turn("09:10", "09:50")),
			}, Calendar: []model.MeetingBlock{meeting("Standup", "09:00", "10:00", true)}},
			start: "09:00", end: "10:00",
			want: remembered{match: model.RuleMatch{Kind: model.MatchDir, Value: "/Users/me/notes"}, priority: 100, kind: "agent",
				laneKey: "dir:/Users/me/notes", label: "/Users/me/notes", start: at("09:10"), end: at("09:50"), overlap: 40 * time.Minute},
		},
		{
			name: "counted meeting with the largest overlap, title quoted",
			lanes: model.Lanes{
				Agents: []model.ActivityLane{lane("aaaaaaaaaaaaaaaa", "elsewhere", turn("11:00", "11:30"))},
				Calendar: []model.MeetingBlock{
					meeting("Declined but long", "08:00", "12:00", false),
					{Title: "Offsite", Start: at("00:00"), End: at("23:59"), AllDay: true, Counted: true},
					meeting("Short", "09:00", "09:10", true),
					meeting("1:1 (weekly) w/ lead?", "09:15", "10:15", true),
				},
			},
			start: "09:00", end: "10:00",
			want: remembered{match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: `^1:1 \(weekly\) w/ lead\?$`}, priority: 110,
				kind: "meeting", label: "1:1 (weekly) w/ lead?", start: at("09:15"), end: at("10:15"), overlap: 45 * time.Minute},
		},
		{
			name: "equal overlap: the longer meeting",
			lanes: model.Lanes{Calendar: []model.MeetingBlock{
				meeting("A", "09:30", "10:00", true),
				meeting("B", "09:30", "11:00", true),
			}},
			start: "09:00", end: "10:00",
			want: remembered{match: model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: `^B$`}, priority: 110,
				kind: "meeting", label: "B", start: at("09:30"), end: at("11:00"), overlap: 30 * time.Minute},
		},
		{
			name: "no evidence: attention only, uncounted or all-day meetings, turns outside",
			lanes: model.Lanes{
				Agents: []model.ActivityLane{lane("aaaaaaaaaaaaaaaa", "repo", attention("09:00", "10:00"), turn("10:00", "10:30"))},
				Calendar: []model.MeetingBlock{
					meeting("Declined", "09:00", "10:00", false),
					{Title: "Offsite", Start: at("00:00"), End: at("23:59"), AllDay: true, Counted: true},
					meeting("Before", "08:00", "09:00", true),
				},
			},
			start: "09:00", end: "10:00", none: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := ruleFrom(model.DayModel{Lanes: c.lanes}, at(c.start), at(c.end))
			if c.none {
				if ok {
					t.Fatalf("want no evidence, got %+v", got)
				}
				return
			}
			if !ok || got != c.want {
				t.Fatalf("got %+v (%v)\nwant %+v", got, ok, c.want)
			}
		})
	}

	t.Run("duplicate detection", func(t *testing.T) {
		m := model.RuleMatch{Kind: model.MatchDir, Value: "/Users/me/notes"}
		rules := []model.Rule{
			{ID: "other-priority", Priority: 150, Match: m},
			{ID: "scoped", Priority: 100, Match: model.RuleMatch{Kind: model.MatchDir, Value: "/Users/me/notes", RepoID: "x"}},
			{ID: "same", Priority: 100, Match: m, Enabled: false},
		}
		if r, ok := duplicateRule(rules, m, 100); !ok || r.ID != "same" {
			t.Fatalf("duplicate %+v %v", r, ok)
		}
		if r, ok := duplicateRule(rules, m, 110); ok {
			t.Fatalf("no duplicate at 110, got %+v", r)
		}
	})
}

// A checkout rule is evaluated before any parent fallback, even one with
// higher priority. Saving the draft must therefore change the checkout turn.
func TestRememberFoldedCheckout(t *testing.T) {
	sc := loadScenario(t, "agent-worktree")
	turn := sc.Inputs.Turns[1]
	checkout := turn.Segments[0]
	branch := model.Rule{ID: "branch", Enabled: true, Priority: 50,
		Match: model.RuleMatch{Kind: model.MatchBranchRegex, RepoID: checkout.RepoID, Value: "^ui/"},
		Then:  model.RuleThen{ProjectID: "prj-acme-web"}}
	sc.Inputs.Rules = append(sc.Inputs.Rules, branch)
	day := func() model.DayModel {
		dm, err := sc.Want(turn.PromptAt)
		if err != nil {
			t.Fatal(err)
		}
		return dm
	}
	draft, ok := ruleFrom(day(), turn.PromptAt, *turn.EndedAt)
	if !ok || draft.match != (model.RuleMatch{Kind: model.MatchRepo, Value: checkout.RepoID}) {
		t.Fatalf("drafted match %+v, want repo %s", draft.match, checkout.RepoID)
	}
	sc.Inputs.Rules = append(sc.Inputs.Rules, model.Rule{ID: "saved", Enabled: true, Priority: draft.priority,
		Match: draft.match, Then: model.RuleThen{ProjectID: "prj-acme-docs"}})
	for _, b := range day().Lanes.Agents[0].Blocks {
		if b.Kind == model.ActivityTurn && b.PromptID == turn.PromptID {
			if b.RuleID != "saved" || b.Key.ProjectID != "prj-acme-docs" {
				t.Fatalf("checkout after saving draft: %+v", b)
			}
			return
		}
	}
	t.Fatal("missing checkout turn")
}

// TestDirReach: which dir rules are broad (a file system root, the home
// directory or above it, or at or above a known repo root).
func TestDirReach(t *testing.T) {
	t.Parallel()
	repos := []repoDoc{
		{ID: "a", Name: "acme-api", Root: "/Users/me/src/acme-api"},
		{ID: "b", Name: "acme-web", Root: "/Users/me/src/acme-web/"},
	}
	const home = "/Users/me"
	for _, c := range []struct {
		dir         string
		root, homeX bool
		repos       []string
	}{
		{dir: "/", root: true, homeX: true, repos: []string{"acme-api", "acme-web"}},
		{dir: "~", homeX: true, repos: []string{"acme-api", "acme-web"}},
		{dir: "~/src", repos: []string{"acme-api", "acme-web"}},
		{dir: "/Users", homeX: true, repos: []string{"acme-api", "acme-web"}},
		{dir: "/Users/me/", homeX: true, repos: []string{"acme-api", "acme-web"}},
		{dir: "/Users/me/src/acme-api", repos: []string{"acme-api"}},
		{dir: "/Users/me/src/acme-api/docs"},
		{dir: "/Users/me/src/acme"},
		{dir: "/Users/me/notes"},
		{dir: "/Users/meow"},
	} {
		r := reachOf(c.dir, repos, home)
		var names []string
		for _, x := range r.repos {
			names = append(names, x.Name)
		}
		if r.root != c.root || r.home != c.homeX || !slices.Equal(names, c.repos) {
			t.Errorf("%s: root %v home %v repos %v; want %v %v %v", c.dir, r.root, r.home, names, c.root, c.homeX, c.repos)
		}
		if broad := c.root || c.homeX || len(c.repos) > 0; r.broad() != broad {
			t.Errorf("%s: broad %v", c.dir, r.broad())
		}
	}
	if d := reachOf("/Users/me/src", repos, home).describe(); !contains(d, "a dir rule on /Users/me/src", "acme-api (/Users/me/src/acme-api), acme-web (/Users/me/src/acme-web/)", "ties with them") {
		t.Fatalf("describe %q", d)
	}
	// Windows drive letters compare case-insensitively.
	for _, c := range []struct {
		p, dir string
		want   bool
	}{
		{"c:/Users/me/src/x", "C:/Users/me", true},
		{"C:/Users/me", "c:/Users/me", true},
		{"C:/Users", "c:/", true},
		{"D:/Users", "C:/", false},
		{"/Users", "C:/", false},
		{"C:/Users", "/", false},
		{"c:/users/me", "C:/Users", false}, // only the drive letter folds
	} {
		if got := underDir(c.p, c.dir); got != c.want {
			t.Errorf("underDir(%q, %q) = %v", c.p, c.dir, got)
		}
	}
	if r := reachOf("C:/Users", []repoDoc{{Name: "x", Root: "c:/Users/me/x"}}, "c:/Users/me"); !r.home || len(r.repos) != 1 {
		t.Errorf("drive letter case: %+v", r)
	}
	if d := reachOf("/", nil, "").describe(); !strings.Contains(d, "(it is a file system root)") {
		t.Fatalf("describe / %q", d)
	}
}

package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// Ids in the meeting-overlap and rules-config scenarios.
const (
	repoAcmeAPI       = "d3bcb7a418f29e5d"
	ruleAcmeAPIRepo   = "01M6E5GR408M8XFDJ32NBHJNQB" // meeting-overlap: repo acme-api → ACME-API/DEV, 100
	ruleStandup       = "01M6E5JJQ0MVBNBZG1TTJC64FD" // meeting-overlap: (?i)standup → INT-MTG/STANDUP, 200
	ruleNotesDir      = "01M3VNBWG0459BSRVW3PH0CNM7" // rules-config: dir /Users/me/notes, 100
	sugAcmeAPI        = "p-0af71a92c1db08f0daa10548c8428c78"
	sugOneOnOne       = "p-db3adbdfde32a0db484bfe1ab0c82db2" // 21:00Z, "1:1 with lead", needs a project
	sugNotes          = "p-bbd2f609138d18acb1b7b8fa86a6e1ed" // rules-config, dir lane
	meetingOverlapDay = "2026-11-02"
	oneOnOneStart     = "2026-11-02T15:00:00-06:00"
)

// apiError is the problem a raw API call returns.
func apiError(t *testing.T, err error) *client.StatusError {
	t.Helper()
	var se *client.StatusError
	if !errors.As(err, &se) {
		t.Fatalf("want a problem, got %v", err)
	}
	return se
}

// eventsSince lists the events after seq (GET /api/events).
func (f fixture) eventsSince(t *testing.T, after int64) []events.Envelope {
	t.Helper()
	var out []events.Envelope
	for {
		var page struct {
			Events       []events.Envelope `json:"events"`
			NextAfterSeq int64             `json:"next_after_seq"`
		}
		if err := f.d.Client.Do(context.Background(), http.MethodGet, "/api/events?limit=1000&after_seq="+strconv.FormatInt(after, 10), &page); err != nil {
			t.Fatal(err)
		}
		out = append(out, page.Events...)
		if len(page.Events) == 0 || page.NextAfterSeq <= after {
			return out
		}
		after = page.NextAfterSeq
	}
}

func (f fixture) lastSeq(t *testing.T) int64 {
	t.Helper()
	evs := f.eventsSince(t, 0)
	if len(evs) == 0 {
		return 0
	}
	return evs[len(evs)-1].Seq
}

// TestSuggestRule drives suggest_rule on the meeting-overlap day: the repo
// lane (with its duplicate), a meeting, no evidence, and input errors.
func TestSuggestRule(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	cs := session(t, f.server(composetest.Version))

	t.Run("repo lane, duplicate of the existing rule", func(t *testing.T) {
		out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "suggestion_id": sugAcmeAPI})
		r := out.Rule
		if r.Match.Kind != "repo" || r.Match.Value != repoAcmeAPI || r.Match.RepoName != "acme-api" || r.Priority != 100 || !r.Enabled {
			t.Fatalf("rule %+v", r)
		}
		if r.Then.Project == nil || r.Then.Project.Code != "ACME-API" || r.Then.Task == nil || r.Then.Task.Code != "DEV" {
			t.Fatalf("then %+v", r.Then)
		}
		if out.BasedOn.Kind != "agent" || out.BasedOn.LaneKey != repoAcmeAPI || out.BasedOn.Label != "acme-api" || out.BasedOn.Minutes != 20 ||
			!strings.HasSuffix(out.BasedOn.Start, "-06:00") {
			t.Fatalf("based_on %+v", out.BasedOn)
		}
		if out.DuplicateOf == nil || out.DuplicateOf.ID != ruleAcmeAPIRepo || out.DuplicateOf.Then.Project.Code != "ACME-API" {
			t.Fatalf("duplicate_of %+v", out.DuplicateOf)
		}
		// The suggested arguments are what create_rule refuses as identical.
		txt := fails(t, cs, "create_rule", out.CreateRuleArgs)
		if !strings.Contains(txt, ruleAcmeAPIRepo) {
			t.Fatalf("create_rule of a duplicate: %s", txt)
		}
	})

	t.Run("meeting needs a project, then drafts a title rule", func(t *testing.T) {
		if txt := fails(t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "suggestion_id": sugOneOnOne}); !strings.Contains(txt, "has no project; give project") {
			t.Fatalf("no project: %s", txt)
		}
		out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "suggestion_id": sugOneOnOne, "project": "int-mtg"})
		r := out.Rule
		if r.Match.Kind != "calendar_title_regex" || r.Match.Value != "^1:1 with lead$" || r.Priority != 110 || r.Then.Project.Code != "INT-MTG" || r.Then.Task != nil {
			t.Fatalf("rule %+v", r)
		}
		if out.BasedOn.Kind != "meeting" || out.BasedOn.Label != "1:1 with lead" || out.BasedOn.Minutes != 30 || out.BasedOn.LaneKey != "" {
			t.Fatalf("based_on %+v", out.BasedOn)
		}
		if out.DuplicateOf != nil {
			t.Fatalf("unexpected duplicate %+v", out.DuplicateOf)
		}
		want := map[string]any{"match": map[string]any{"kind": "calendar_title_regex", "value": "^1:1 with lead$"}, "project": "prj-internal", "priority": float64(110)}
		if mustJSON(t, out.CreateRuleArgs) != mustJSON(t, want) {
			t.Fatalf("create_rule_args %s", mustJSON(t, out.CreateRuleArgs))
		}
		// Create it as suggested (disabled, so the day's suggestions keep
		// their ids); suggesting again finds it.
		args := out.CreateRuleArgs
		args["enabled"] = false
		created := ok[ruleWriteOut](t, cs, "create_rule", args)
		again := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "suggestion_id": sugOneOnOne, "project": "INT-MTG"})
		if again.DuplicateOf == nil || again.DuplicateOf.ID != created.Rule.ID {
			t.Fatalf("duplicate_of after create: %+v, created %s", again.DuplicateOf, created.Rule.ID)
		}
	})

	t.Run("entry, project override", func(t *testing.T) {
		var dm model.DayModel
		if err := f.d.Client.Do(context.Background(), http.MethodGet, "/api/days/"+meetingOverlapDay, &dm); err != nil {
			t.Fatal(err)
		}
		out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "entry_id": dm.Entries[0].ID})
		if out.Rule.Match.Value != repoAcmeAPI || out.Rule.Then.Project.Code != "ACME-API" || out.BasedOn.Minutes != 30 {
			t.Fatalf("entry draft %+v %+v", out.Rule, out.BasedOn)
		}
		out = ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "entry_id": dm.Entries[0].ID, "project": "ACME-WEB"})
		// Duplicates are by match and priority, whatever the target (as createRule checks).
		if out.Rule.Then.Project.Code != "ACME-WEB" || out.Rule.Then.Task != nil || out.DuplicateOf == nil || out.DuplicateOf.ID != ruleAcmeAPIRepo {
			t.Fatalf("project override %+v, duplicate_of %+v", out.Rule, out.DuplicateOf)
		}
	})

	t.Run("input errors", func(t *testing.T) {
		for _, c := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"date": meetingOverlapDay}, "exactly one of entry_id and suggestion_id"},
			{map[string]any{"date": meetingOverlapDay, "entry_id": "x", "suggestion_id": "y"}, "exactly one of entry_id and suggestion_id"},
			{map[string]any{"date": meetingOverlapDay, "suggestion_id": "p-nope"}, "has no suggestion p-nope"},
			{map[string]any{"date": meetingOverlapDay, "entry_id": "nope"}, "has no entry nope"},
			{map[string]any{"date": "11/02", "entry_id": "nope"}, "is not a date"},
			{map[string]any{"date": meetingOverlapDay, "suggestion_id": sugAcmeAPI, "project": "NOPE"}, "no active project"},
		} {
			if txt := fails(t, cs, "suggest_rule", c.args); !strings.Contains(txt, c.want) {
				t.Errorf("%v: %s", c.args, txt)
			}
		}
	})

	t.Run("no evidence", func(t *testing.T) {
		// 11:00–11:30 local: only the declined (uncounted) Architecture sync.
		var created struct{ Entries []model.Entry }
		if err := f.d.Client.DoJSON(context.Background(), http.MethodPost, "/api/entries",
			map[string]any{"start": "2026-11-02T17:00:00Z", "end": "2026-11-02T17:30:00Z", "project_id": "prj-acme-web"}, &created); err != nil {
			t.Fatal(err)
		}
		txt := fails(t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "entry_id": created.Entries[0].ID})
		if txt != errNoEvidence {
			t.Fatalf("no evidence: %q", txt)
		}
	})
}

// Stage only the agent checkout's turn. A real parent row makes the shared
// lane a valid repo rule target. Before discovery the checkout itself is valid.
func TestSuggestWorktreeRuleCanBeCreated(t *testing.T) {
	for _, known := range []bool{false, true} {
		t.Run("known_parent_"+strconv.FormatBool(known), func(t *testing.T) {
			sc := loadScenario(t, "agent-worktree")
			sc.Inputs.Rules, sc.Inputs.Commits = nil, nil
			sc.Inputs.Turns = sc.Inputs.Turns[1:]
			sc.Inputs.Interactions = sc.Inputs.Interactions[2:]
			want := sc.Inputs.Turns[0].Segments[0].RepoID
			if known {
				sc.Inputs.Repos[0].LastSeen = sc.Inputs.Repos[0].FirstSeen
				want = sc.Inputs.Repos[0].ID
			} else {
				sc.Inputs.Repos = sc.Inputs.Repos[1:]
			}
			f := serveScenario(t, sc, func(runtime.Paths) error { return nil }) // no parent hooks
			cs := session(t, f.server(composetest.Version))
			dm, err := sc.Want(f.now)
			if err != nil || len(dm.Proposals) == 0 {
				t.Fatalf("proposals %v, err %v", dm.Proposals, err)
			}
			out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{
				"date": sc.Date.String(), "suggestion_id": dm.Proposals[0].ID, "project": "ACME-API",
			})
			created := ok[ruleWriteOut](t, cs, "create_rule", out.CreateRuleArgs)
			if created.Rule.Match.Kind != "repo" || created.Rule.Match.Value != want {
				t.Fatalf("created match %+v, want repo %s", created.Rule.Match, want)
			}
		})
	}
}

// TestSuggestRuleDir drives suggest_rule on the rules-config day, whose
// notes session runs outside git (lane dir:/Users/me/notes).
func TestSuggestRuleDir(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "rules-config"), nil)
	cs := session(t, f.server(composetest.Version))
	out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": "2026-11-03", "suggestion_id": sugNotes})
	if r := out.Rule; r.Match.Kind != "dir" || r.Match.Value != "/Users/me/notes" || r.Match.RepoID != "" || r.Priority != 100 ||
		r.Then.Project.ID != "prj-internal" || r.Then.Task.ID != "tsk-internal-notes" {
		t.Fatalf("rule %+v", out.Rule)
	}
	if out.BasedOn.Kind != "agent" || out.BasedOn.LaneKey != "dir:/Users/me/notes" {
		t.Fatalf("based_on %+v", out.BasedOn)
	}
	if out.DuplicateOf == nil || out.DuplicateOf.ID != ruleNotesDir {
		t.Fatalf("duplicate_of %+v", out.DuplicateOf)
	}
	// No repo lies under /Users/me/notes: an ordinary, enabled draft.
	if !out.Rule.Enabled || out.Warning != "" || out.CreateRuleArgs["enabled"] != nil || out.CreateRuleArgs["test_on"] != nil {
		t.Fatalf("narrow dir draft %+v, warning %q, args %v", out.Rule, out.Warning, out.CreateRuleArgs)
	}
	// A dir draft at another priority is accepted by the API (the UI's
	// ruleFrom produced a repo rule on "dir:…", which it refused).
	args := out.CreateRuleArgs
	args["priority"] = 120
	created := ok[ruleWriteOut](t, cs, "create_rule", args)
	if created.Rule.Match.Kind != "dir" || created.Rule.Match.Value != "/Users/me/notes" || created.Rule.Priority != 120 || !created.Rule.Enabled {
		t.Fatalf("created %+v", created.Rule)
	}
}

// TestBroadDirRule: a dir rule that also matches known repos is drafted
// disabled with a test, and create_rule refuses it enabled without one.
// The rules-config day gets a second repo inside /Users/me/notes.
func TestBroadDirRule(t *testing.T) {
	t.Parallel()
	sc := loadScenario(t, "rules-config")
	inner := model.Repo{ID: model.RepoIDForRoot("/Users/me/notes/site"), Root: "/Users/me/notes/site", Name: "notes-site",
		FirstSeen: sc.Date.Start(time.UTC), LastSeen: sc.Date.Start(time.UTC)}
	sc.Inputs.Repos = append(sc.Inputs.Repos, inner)
	f := serveScenario(t, sc, nil)
	cs := session(t, f.server(composetest.Version))

	out := ok[suggestRuleOut](t, cs, "suggest_rule", map[string]any{"date": "2026-11-03", "suggestion_id": sugNotes})
	if out.Rule.Match.Kind != "dir" || out.Rule.Enabled || out.CreateRuleArgs["enabled"] != false || out.CreateRuleArgs["test_on"] != "2026-11-03" {
		t.Fatalf("broad dir draft %+v, args %v", out.Rule, out.CreateRuleArgs)
	}
	if !contains(out.Warning, "a dir rule on /Users/me/notes", "notes-site (/Users/me/notes/site)", "update_rule enabled:true") {
		t.Fatalf("warning %q", out.Warning)
	}
	// The suggested arguments create a tested draft.
	args := out.CreateRuleArgs
	args["priority"] = 120 // the scenario's own notes rule holds 100
	draft := ok[ruleWriteOut](t, cs, "create_rule", args)
	if draft.Rule.Enabled || draft.Test == nil || draft.TestError != "" {
		t.Fatalf("draft %+v (%s)", draft.Rule, draft.TestError)
	}

	// Enabled, with or without test_on: refused, for covered repos, a repo
	// root and "/".
	create := func(value string, extra map[string]any) map[string]any {
		args := map[string]any{"match": map[string]any{"kind": "dir", "value": value}, "project": "INT-MTG"}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	for _, value := range []string{"/Users/me/notes", "/Users/me", "/Users/me/notes/site", "/"} {
		for _, extra := range []map[string]any{{"priority": 130}, {"priority": 130, "enabled": true, "test_on": "2026-11-03"}} {
			txt := fails(t, cs, "create_rule", create(value, extra))
			if !contains(txt, "a dir rule on "+value, "only as a disabled draft", "enabled false", "update_rule enabled:true") {
				t.Errorf("%s %v: %s", value, extra, txt)
			}
		}
	}
	if txt := fails(t, cs, "create_rule", create("/Users/me", nil)); !strings.Contains(txt, "notes-site") {
		t.Errorf("covered repos not named: %s", txt)
	}

	// Disabled, it is created (and tested); enabling it is the last step,
	// allowed with a warning.
	home := ok[ruleWriteOut](t, cs, "create_rule", create("/Users/me", map[string]any{"priority": 131, "enabled": false, "test_on": "2026-11-03"}))
	if home.Rule.Enabled || home.Test == nil || home.Warning != "" {
		t.Fatalf("broad draft %+v", home)
	}
	on := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": home.Rule.ID, "enabled": true})
	if !on.Rule.Enabled || !contains(on.Warning, "a dir rule on /Users/me", "notes-site", "now enabled") {
		t.Fatalf("enable broad %+v, warning %q", on.Rule, on.Warning)
	}
	// Already enabled, match unchanged: no refusal, no warning.
	if again := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": home.Rule.ID, "priority": 134}); again.Warning != "" || !again.Rule.Enabled {
		t.Fatalf("priority change %+v", again)
	}

	// A narrow dir rule is created enabled; changing an enabled rule's
	// match to a broad dir is refused unless the same call disables it.
	narrow := ok[ruleWriteOut](t, cs, "create_rule", create("/Users/me/notes-other", map[string]any{"priority": 133}))
	if !narrow.Rule.Enabled || narrow.Warning != "" {
		t.Fatalf("narrow %+v", narrow)
	}
	broadMatch := map[string]any{"kind": "dir", "value": "/Users/me/notes"}
	if txt := fails(t, cs, "update_rule", map[string]any{"rule_id": narrow.Rule.ID, "match": broadMatch}); !contains(txt, "a dir rule on /Users/me/notes", "notes-site", "does not change an enabled rule's match") {
		t.Fatalf("retarget narrow: %s", txt)
	}
	const repoRuleAcmeWeb = "01M3VNBWG0VJS015VQ89PA6QME" // rules-config: repo acme-web, enabled
	if txt := fails(t, cs, "update_rule", map[string]any{"rule_id": repoRuleAcmeWeb, "match": map[string]any{"kind": "dir", "value": "/"}}); !strings.Contains(txt, "a dir rule on /") {
		t.Fatalf("retarget repo rule: %s", txt)
	}
	// Disabled at once it is allowed, and then enabled with a warning.
	off := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": narrow.Rule.ID, "match": broadMatch, "enabled": false, "test_on": "2026-11-03"})
	if off.Rule.Enabled || off.Rule.Match.Value != "/Users/me/notes" || off.Test == nil {
		t.Fatalf("retarget disabled %+v", off)
	}
	if on := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": narrow.Rule.ID, "enabled": true}); !on.Rule.Enabled || on.Warning == "" {
		t.Fatalf("enable retargeted %+v", on)
	}
	// Enabling and changing the match in one call is refused.
	if txt := fails(t, cs, "update_rule", map[string]any{"rule_id": home.Rule.ID, "enabled": true, "match": map[string]any{"kind": "dir", "value": "/Users"}}); !strings.Contains(txt, "does not change an enabled rule's match") {
		t.Fatalf("change and enable: %s", txt)
	}
}

// TestDirValue: dir rule values are stored absolute, with ~ expanded.
func TestDirValue(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "rules-config"), nil)
	cs := session(t, f.server(composetest.Version))
	home := userHome()
	if home == "" {
		t.Skip("no home directory")
	}
	r := ok[ruleWriteOut](t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "dir", "value": "~/tally-dir-value-test/"},
		"project": "INT-MTG", "enabled": false})
	if want := slashClean(home) + "/tally-dir-value-test"; r.Rule.Match.Value != want {
		t.Fatalf("stored %q, want %q", r.Rule.Match.Value, want)
	}
	// "~" alone is the home directory: broad, so refused enabled.
	if txt := fails(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "dir", "value": "~"}, "project": "INT-MTG"}); !contains(txt, "a dir rule on "+slashClean(home), "covers the home directory") {
		t.Fatalf("~: %s", txt)
	}
	for _, v := range []string{"notes", "./notes", "~bob/notes"} {
		txt := fails(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "dir", "value": v}, "project": "INT-MTG", "enabled": false})
		if !strings.Contains(txt, "is not an absolute directory") {
			t.Errorf("%s: %s", v, txt)
		}
	}
	// update_rule stores the expanded value too.
	u := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": r.Rule.ID, "match": map[string]any{"kind": "dir", "value": "~/tally-dir-value-other"}})
	if want := slashClean(home) + "/tally-dir-value-other"; u.Rule.Match.Value != want {
		t.Fatalf("updated %q, want %q", u.Rule.Match.Value, want)
	}
}

// TestRuleWrites covers create_rule and update_rule: problem texts passed
// through verbatim, the disabled draft → test_on → enable flow, a stale
// ETag, and the merge of partial updates.
func TestRuleWrites(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server(composetest.Version)
	cs := session(t, s)
	ctx := context.Background()

	t.Run("identical rule 409 verbatim", func(t *testing.T) {
		raw := apiError(t, f.d.Client.DoJSON(ctx, http.MethodPost, "/api/rules", map[string]any{"priority": 100, "enabled": true,
			"match": map[string]any{"kind": "repo", "value": repoAcmeAPI}, "then": map[string]any{"project_id": "prj-acme-web"}}, nil))
		if raw.Status != http.StatusConflict {
			t.Fatalf("raw status %d", raw.Status)
		}
		// The repo by name, the project by code: resolved to the same rule.
		txt := fails(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "repo", "value": "ACME-API"}, "project": "acme-web", "priority": 100})
		if txt != problemText(raw) || !strings.Contains(txt, ruleAcmeAPIRepo) {
			t.Fatalf("tool %q\nraw %q", txt, problemText(raw))
		}
	})

	t.Run("invalid regex 422 verbatim", func(t *testing.T) {
		raw := apiError(t, f.d.Client.DoJSON(ctx, http.MethodPost, "/api/rules", map[string]any{"priority": 0, "enabled": true,
			"match": map[string]any{"kind": "calendar_title_regex", "value": "(["}, "then": map[string]any{"project_id": "prj-internal"}}, nil))
		if raw.Status != http.StatusUnprocessableEntity {
			t.Fatalf("raw status %d", raw.Status)
		}
		txt := fails(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "calendar_title_regex", "value": "(["}, "project": "INT-MTG"})
		if txt != problemText(raw) || !strings.Contains(txt, "not a valid regular expression") {
			t.Fatalf("tool %q\nraw %q", txt, problemText(raw))
		}
	})

	t.Run("draft, test_on, enable", func(t *testing.T) {
		draft := ok[ruleWriteOut](t, cs, "create_rule", map[string]any{
			"match": map[string]any{"kind": "calendar_title_regex", "value": "^1:1 with lead$"}, "project": "INT-MTG",
			"enabled": false, "test_on": meetingOverlapDay})
		r := draft.Rule
		if r.Enabled || r.Priority != 110 || r.Then.Project.Code != "INT-MTG" || len(r.Ties) != 0 || draft.TestError != "" {
			t.Fatalf("draft %+v (%s)", r, draft.TestError)
		}
		test := mustDecode[ruleTestOut](t, draft.Test)
		if test.Date != meetingOverlapDay || test.Minutes != 30 || len(test.Matches) != 1 || test.Matches[0].Kind != "meeting" ||
			!strings.Contains(test.Matches[0].Label, "1:1 with lead") {
			t.Fatalf("test %+v", test)
		}
		// Still a draft: the suggestion needs a project.
		if day := ok[dayOut](t, cs, "get_day", map[string]any{"date": meetingOverlapDay}); suggestionAt(day, oneOnOneStart).Project != nil {
			t.Fatalf("a disabled rule mapped the 1:1")
		}
		on := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": r.ID, "enabled": true})
		if !on.Rule.Enabled || on.Rule.Match.Value != "^1:1 with lead$" || on.Rule.Priority != 110 || on.Rule.Then.Project.Code != "INT-MTG" {
			t.Fatalf("enabled %+v", on.Rule)
		}
		day := ok[dayOut](t, cs, "get_day", map[string]any{"date": meetingOverlapDay})
		if p := suggestionAt(day, oneOnOneStart).Project; p == nil || p.Code != "INT-MTG" {
			t.Fatalf("the enabled rule does not map the 1:1: %+v", suggestionAt(day, oneOnOneStart))
		}
	})

	t.Run("update_rule merges and reports ties", func(t *testing.T) {
		out := ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": ruleAcmeAPIRepo, "priority": 200, "test_on": meetingOverlapDay})
		r := out.Rule
		if r.Priority != 200 || !r.Enabled || r.Match.Value != repoAcmeAPI || r.Then.Task == nil || r.Then.Task.Code != "DEV" {
			t.Fatalf("priority update %+v", r)
		}
		if !slices.Equal(r.Ties, []string{ruleStandup}) || out.Test == nil {
			t.Fatalf("ties %v, test %v", r.Ties, out.Test)
		}
		// A new project clears the task; a task alone is resolved in the rule's project.
		r = ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": ruleAcmeAPIRepo, "project": "ACME-WEB", "priority": 100}).Rule
		if r.Then.Project.Code != "ACME-WEB" || r.Then.Task != nil || len(r.Ties) != 0 {
			t.Fatalf("project update %+v", r)
		}
		r = ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": ruleAcmeAPIRepo, "project": "ACME-API", "task": "dev",
			"billable": false, "description_template": "{branch}"}).Rule
		if r.Then.Project.Code != "ACME-API" || r.Then.Task.Code != "DEV" || r.Then.Billable == nil || *r.Then.Billable || r.Then.DescriptionTemplate != "{branch}" {
			t.Fatalf("target update %+v", r.Then)
		}
		r = ok[ruleWriteOut](t, cs, "update_rule", map[string]any{"rule_id": ruleAcmeAPIRepo, "task": "", "description_template": ""}).Rule
		if r.Then.Task != nil || r.Then.DescriptionTemplate != "" || r.Then.Billable == nil {
			t.Fatalf("clear %+v", r.Then)
		}
		if txt := fails(t, cs, "update_rule", map[string]any{"rule_id": ruleAcmeAPIRepo}); !strings.Contains(txt, "nothing to change") {
			t.Fatalf("empty update: %s", txt)
		}
		raw := apiError(t, f.d.Client.Do(ctx, http.MethodGet, "/api/rules/nope", nil))
		if txt := fails(t, cs, "update_rule", map[string]any{"rule_id": "nope", "enabled": false}); txt != problemText(raw) {
			t.Fatalf("unknown rule: %q, want %q", txt, problemText(raw))
		}
	})

	t.Run("stale ETag gives 409", func(t *testing.T) {
		setHook(t, s, "update_rule.before_write", func() {
			// Someone else edits the rule between the tool's read and its write.
			if err := f.d.Client.DoJSON(ctx, http.MethodPatch, "/api/rules/"+ruleStandup, map[string]any{"priority": 201, "enabled": true,
				"match": map[string]any{"kind": "calendar_title_regex", "value": "(?i)standup"},
				"then":  map[string]any{"project_id": "prj-internal", "task_id": "tsk-internal-standup"}}, nil); err != nil {
				t.Error(err)
			}
		})
		txt := fails(t, cs, "update_rule", map[string]any{"rule_id": ruleStandup, "enabled": false})
		s.testHook = nil
		if !contains(txt, "rule "+ruleStandup+" changed since you loaded it", "call list_rules again") {
			t.Fatalf("stale: %s", txt)
		}
		var cur model.Rule
		if err := f.d.Client.Do(ctx, http.MethodGet, "/api/rules/"+ruleStandup, &cur); err != nil {
			t.Fatal(err)
		}
		if !cur.Enabled || cur.Priority != 201 {
			t.Fatalf("the stale write landed: %+v", cur)
		}
	})
}

// setHook sets s's test hook to run fn at point only, until the test ends
// (or the caller clears s.testHook).
func setHook(t *testing.T, s *Server, point string, fn func()) {
	t.Helper()
	s.testHook = func(p string) {
		if p == point {
			fn()
		}
	}
	t.Cleanup(func() { s.testHook = nil })
}

// suggestionAt is the suggestion of day that starts at start (local RFC 3339).
func suggestionAt(day dayOut, start string) suggestionOut {
	for _, s := range day.Suggestions {
		if s.Start == start {
			return s
		}
	}
	return suggestionOut{}
}

// mustDecode re-decodes a value decoded as any.
func mustDecode[T any](t *testing.T, v any) T {
	t.Helper()
	var out T
	if err := json.Unmarshal([]byte(mustJSON(t, v)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCatalogWriteTools covers create_project, update_project and
// archive_project for clients, projects and tasks, with the actor of each
// event.
func TestCatalogWriteTools(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	s := f.server(composetest.Version)
	cs := session(t, s)
	ctx := context.Background()
	base := f.lastSeq(t)

	cl := ok[itemOut](t, cs, "create_project", map[string]any{"kind": "client", "code": "NEWCO", "name": "New Co"})
	if cl.Kind != "client" || cl.Code != "NEWCO" || cl.BillableDefault || cl.Archived || cl.ExternalRefs == nil {
		t.Fatalf("client %+v", cl)
	}
	pr := ok[itemOut](t, cs, "create_project", map[string]any{"code": "NEWCO-APP", "name": "App", "client": "newco",
		"external_refs": map[string]any{"bizinta": "42"}})
	if pr.Kind != "project" || pr.Client == nil || pr.Client.Code != "NEWCO" || !pr.BillableDefault || pr.ExternalRefs["bizinta"] != "42" {
		t.Fatalf("project %+v", pr)
	}
	tk := ok[itemOut](t, cs, "create_project", map[string]any{"kind": "task", "code": "BUILD", "name": "Build", "project": "NEWCO-APP", "billable_default": false})
	if tk.Kind != "task" || tk.Project == nil || tk.Project.Code != "NEWCO-APP" || tk.BillableDefault {
		t.Fatalf("task %+v", tk)
	}
	// Resolution and kinds: list_projects sees the new items at once.
	tree := ok[projectsOut](t, cs, "list_projects", nil)
	if !slices.ContainsFunc(tree.Clients, func(c clientNode) bool {
		return c.Code == "NEWCO" && len(c.Projects) == 1 && len(c.Projects[0].Tasks) == 1
	}) {
		t.Fatalf("tree %+v", tree.Clients)
	}
	for _, c := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"create_project", map[string]any{"kind": "team", "code": "X", "name": "X"}, `kind "team" is not client, project or task`},
		{"create_project", map[string]any{"kind": "task", "code": "X", "name": "X"}, "a task needs project"},
		{"create_project", map[string]any{"code": "X", "name": "X", "client": "NOPE"}, "no active client has the id or code \"NOPE\""},
		{"create_project", map[string]any{"kind": "client", "code": "X", "name": "X", "client": "ACME"}, "client only applies to a project"},
		{"update_project", map[string]any{"item": "NEWCO-APP"}, "nothing to change"},
		{"update_project", map[string]any{"item": "NOPE", "name": "x"}, `no project has the id or code "NOPE"`},
		{"archive_project", map[string]any{"kind": "task", "item": "DEV", "project": "NOPE"}, `no project has the id or code "NOPE"`},
	} {
		if txt := fails(t, cs, c.tool, c.args); !strings.Contains(txt, c.want) {
			t.Errorf("%s %v: %s", c.tool, c.args, txt)
		}
	}
	// A clashing code: the API's 409 verbatim.
	raw := apiError(t, f.d.Client.DoJSON(ctx, http.MethodPost, "/api/clients", map[string]any{"code": "newco", "name": "Dup"}, nil))
	if txt := fails(t, cs, "create_project", map[string]any{"kind": "client", "code": "newco", "name": "Dup"}); txt != problemText(raw) {
		t.Fatalf("clash %q, want %q", txt, problemText(raw))
	}

	t.Run("update_project", func(t *testing.T) {
		up := ok[itemOut](t, cs, "update_project", map[string]any{"item": "newco-app", "name": "Application", "code": "NEWCO-APPL",
			"external_refs": map[string]any{}, "billable_default": false})
		if up.ID != pr.ID || up.Name != "Application" || up.Code != "NEWCO-APPL" || len(up.ExternalRefs) != 0 || up.BillableDefault || up.Client.Code != "NEWCO" {
			t.Fatalf("update %+v", up)
		}
		up = ok[itemOut](t, cs, "update_project", map[string]any{"item": pr.ID, "client": ""})
		if up.Client != nil {
			t.Fatalf("client not cleared %+v", up)
		}
		up = ok[itemOut](t, cs, "update_project", map[string]any{"item": pr.ID, "client": "NEWCO"})
		if up.Client == nil || up.Client.ID != cl.ID {
			t.Fatalf("client not set %+v", up)
		}
		ut := ok[itemOut](t, cs, "update_project", map[string]any{"kind": "task", "item": "build", "project": "NEWCO-APPL", "name": "Building"})
		if ut.ID != tk.ID || ut.Name != "Building" {
			t.Fatalf("task update %+v", ut)
		}
		// A stale ETag: someone renames the client between read and write.
		setHook(t, s, "update_project.before_write", func() {
			if err := f.d.Client.DoJSON(ctx, http.MethodPatch, "/api/clients/"+cl.ID, map[string]any{"name": "Renamed elsewhere"}, nil); err != nil {
				t.Error(err)
			}
		})
		txt := fails(t, cs, "update_project", map[string]any{"kind": "client", "item": "NEWCO", "name": "Mine"})
		s.testHook = nil
		if !strings.Contains(txt, "client "+cl.ID+" changed since you loaded it") {
			t.Fatalf("stale: %s", txt)
		}
		var cur model.Client
		if err := f.d.Client.Do(ctx, http.MethodGet, "/api/clients/"+cl.ID, &cur); err != nil {
			t.Fatal(err)
		}
		if cur.Name != "Renamed elsewhere" {
			t.Fatalf("the stale write landed: %+v", cur)
		}
	})

	t.Run("archive and restore", func(t *testing.T) {
		a := ok[itemOut](t, cs, "archive_project", map[string]any{"item": "NEWCO-APPL"})
		if a.ID != pr.ID || !a.Archived || a.Changed == nil || !*a.Changed {
			t.Fatalf("archive %+v", a)
		}
		if a = ok[itemOut](t, cs, "archive_project", map[string]any{"item": "NEWCO-APPL"}); !a.Archived || *a.Changed {
			t.Fatalf("archive again %+v", a)
		}
		// Archived: not a rule target, and not resolvable as an active project.
		if txt := fails(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "dir", "value": "/tmp/x"}, "project": pr.ID}); !strings.Contains(txt, "no active project") {
			t.Fatalf("rule on archived: %s", txt)
		}
		r := ok[itemOut](t, cs, "archive_project", map[string]any{"item": "newco-appl", "restore": true})
		if r.ID != pr.ID || r.Archived || !*r.Changed || r.Code != "NEWCO-APPL" {
			t.Fatalf("restore %+v", r)
		}
		if r = ok[itemOut](t, cs, "archive_project", map[string]any{"item": pr.ID, "restore": true}); r.Archived || *r.Changed {
			t.Fatalf("restore again %+v", r)
		}
		// Tasks and clients, a task found by code within its project.
		if a = ok[itemOut](t, cs, "archive_project", map[string]any{"kind": "task", "item": "BUILD", "project": "NEWCO-APPL"}); !a.Archived || a.ID != tk.ID {
			t.Fatalf("task archive %+v", a)
		}
		if a = ok[itemOut](t, cs, "archive_project", map[string]any{"kind": "task", "item": "BUILD", "restore": true}); a.Archived || a.ID != tk.ID {
			t.Fatalf("task restore %+v", a)
		}
		if a = ok[itemOut](t, cs, "archive_project", map[string]any{"kind": "client", "item": "NEWCO"}); !a.Archived {
			t.Fatalf("client archive %+v", a)
		}
		if a = ok[itemOut](t, cs, "archive_project", map[string]any{"kind": "client", "item": "NEWCO", "restore": true}); a.Archived {
			t.Fatalf("client restore %+v", a)
		}
	})

	t.Run("archived items: no update, fresh changed", func(t *testing.T) {
		ok[projectsOut](t, cs, "list_projects", nil) // the cache now holds NEWCO-APPL active
		if err := f.d.Client.Do(ctx, http.MethodDelete, "/api/projects/"+pr.ID, nil); err != nil {
			t.Fatal(err)
		}
		// Archived elsewhere moments ago: archive_project reads a fresh catalog.
		if a := ok[itemOut](t, cs, "archive_project", map[string]any{"item": "NEWCO-APPL"}); !a.Archived || *a.Changed {
			t.Fatalf("archive of an archived project %+v", a)
		}
		if txt := fails(t, cs, "update_project", map[string]any{"item": "NEWCO-APPL", "name": "x"}); txt != "project NEWCO-APPL is archived; restore it first with archive_project restore:true" {
			t.Fatalf("update of archived: %s", txt)
		}
		ok[itemOut](t, cs, "archive_project", map[string]any{"item": pr.ID, "restore": true})
	})

	t.Run("restore with the code taken: 409 verbatim", func(t *testing.T) {
		old := ok[itemOut](t, cs, "create_project", map[string]any{"code": "TWIN", "name": "Old twin"})
		ok[itemOut](t, cs, "archive_project", map[string]any{"item": old.ID})
		ok[itemOut](t, cs, "create_project", map[string]any{"code": "twin", "name": "New twin"})
		// "TWIN" names two projects; restore prefers the archived one.
		raw := apiError(t, f.d.Client.Do(ctx, http.MethodPost, "/api/projects/"+old.ID+"/unarchive", nil))
		txt := fails(t, cs, "archive_project", map[string]any{"item": "TWIN", "restore": true})
		if raw.Status != http.StatusConflict || txt != problemText(raw) {
			t.Fatalf("tool %q\nraw %d %q", txt, raw.Status, problemText(raw))
		}
		// Archive prefers the active one.
		a := ok[itemOut](t, cs, "archive_project", map[string]any{"item": "TWIN"})
		if a.ID == old.ID || !*a.Changed {
			t.Fatalf("archive of TWIN picked %+v", a)
		}
		// Now both are archived: ambiguous.
		if txt := fails(t, cs, "archive_project", map[string]any{"item": "TWIN", "restore": true}); !contains(txt, `project "TWIN" is ambiguous`, old.ID, a.ID) {
			t.Fatalf("ambiguous: %s", txt)
		}
	})

	t.Run("events carry actor mcp", func(t *testing.T) {
		seen := map[string]bool{}
		for _, e := range f.eventsSince(t, base) {
			if e.Source != events.SourceUser {
				continue
			}
			switch {
			case e.Stream == events.CatalogStream(pr.ID), e.Stream == events.CatalogStream(cl.ID), e.Stream == events.CatalogStream(tk.ID):
				if e.Actor == events.ActorMCP {
					seen[e.Type] = true
					continue
				}
				// The fixture's own edits (the stale-ETag rename, the archive
				// behind the cache) go through the plain client.
				if e.Actor != events.ActorUser || (e.Type != "client.updated" && e.Type != "project.archived") {
					t.Errorf("%s on %s: actor %q", e.Type, e.Stream, e.Actor)
				}
			}
		}
		for _, typ := range []string{"client.created", "project.created", "task.created", "project.updated", "task.updated",
			"project.archived", "project.unarchived", "task.archived", "task.unarchived", "client.archived", "client.unarchived"} {
			if !seen[typ] {
				t.Errorf("no %s event (saw %v)", typ, seen)
			}
		}
	})
}

// TestSetDayStatus approves and reopens the meeting-overlap day and passes
// the API's refusals through.
func TestSetDayStatus(t *testing.T) {
	t.Parallel()
	f := serveScenario(t, loadScenario(t, "meeting-overlap"), nil)
	cs := session(t, f.server(composetest.Version))
	ctx := context.Background()
	base := f.lastSeq(t)

	st := ok[dayStatusOut](t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "approved"})
	if st.Date != meetingOverlapDay || st.Status != "approved" || !strings.HasSuffix(st.ApprovedAt, "-06:00") || st.CorrelationID == "" {
		t.Fatalf("approve %+v", st)
	}
	if day := ok[dayOut](t, cs, "get_day", map[string]any{"date": meetingOverlapDay}); day.Status != "approved" {
		t.Fatalf("day status %s", day.Status)
	}
	raw := apiError(t, f.d.Client.DoJSON(ctx, http.MethodPost, "/api/days/"+meetingOverlapDay+"/approve", map[string]any{"entries_hash": "x"}, nil))
	if txt := fails(t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "approved"}); txt != problemText(raw) || !strings.Contains(txt, "already approved") {
		t.Fatalf("approve twice: %q, want %q", txt, problemText(raw))
	}
	st = ok[dayStatusOut](t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "open"})
	if st.Status != "open" || st.ApprovedAt != "" || st.CorrelationID == "" {
		t.Fatalf("reopen %+v", st)
	}
	raw = apiError(t, f.d.Client.Do(ctx, http.MethodPost, "/api/days/"+meetingOverlapDay+"/reopen", nil))
	if txt := fails(t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "open"}); txt != problemText(raw) {
		t.Fatalf("reopen twice: %q, want %q", txt, problemText(raw))
	}

	// The future: today is 2026-11-03 in Chicago.
	raw = apiError(t, f.d.Client.DoJSON(ctx, http.MethodPost, "/api/days/2026-11-05/approve", map[string]any{"entries_hash": ""}, nil))
	txt := fails(t, cs, "set_day_status", map[string]any{"date": "2026-11-05", "status": "approved"})
	if raw.Status != http.StatusUnprocessableEntity || txt != problemText(raw) || !strings.Contains(txt, "is in the future") {
		t.Fatalf("future: %q, raw %d %q", txt, raw.Status, problemText(raw))
	}
	if txt := fails(t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "closed"}); !strings.Contains(txt, `status "closed" is not approved or open`) {
		t.Fatalf("bad status: %s", txt)
	}

	var approved, reopened int
	for _, e := range f.eventsSince(t, base) {
		switch e.Type {
		case "day.approved":
			approved++
			if e.Actor != events.ActorMCP {
				t.Errorf("day.approved actor %q", e.Actor)
			}
		case "day.reopened":
			reopened++
			if e.Actor != events.ActorMCP {
				t.Errorf("day.reopened actor %q", e.Actor)
			}
		}
	}
	if approved != 1 || reopened != 1 {
		t.Fatalf("approved %d, reopened %d", approved, reopened)
	}
}

// TestRequiresUserInteraction pins the gate (docs/MCP-PLAN.md §6, §12.4):
// _meta["anthropic/requiresUserInteraction"] is the JSON true on
// set_day_status and on no other tool.
func TestRequiresUserInteraction(t *testing.T) {
	t.Parallel()
	cs := session(t, New(Options{Paths: runtime.NewPaths(t.TempDir(), "")}))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var gated []string
	for _, tool := range res.Tools {
		if v, ok := tool.Meta[metaRequiresUserInteraction]; ok {
			if v != true {
				t.Errorf("%s: %s is %#v, want the JSON true", tool.Name, metaRequiresUserInteraction, v)
			}
			gated = append(gated, tool.Name)
		}
	}
	if !slices.Equal(gated, []string{"set_day_status"}) {
		t.Fatalf("gated tools %v, want [set_day_status]", gated)
	}
}

// TestReviewDayPrompt checks the review_day prompt (§5.5).
func TestReviewDayPrompt(t *testing.T) {
	t.Parallel()
	cs := session(t, New(Options{Paths: runtime.NewPaths(t.TempDir(), "")}))
	ctx := context.Background()
	list, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Prompts) != 1 || list.Prompts[0].Name != "review_day" || len(list.Prompts[0].Arguments) != 1 ||
		list.Prompts[0].Arguments[0].Name != "date" || list.Prompts[0].Arguments[0].Required {
		t.Fatalf("prompts %s", mustJSON(t, list.Prompts))
	}
	get := func(args map[string]string) (string, error) {
		res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "review_day", Arguments: args})
		if err != nil {
			return "", err
		}
		if len(res.Messages) != 1 || res.Messages[0].Role != "user" {
			t.Fatalf("messages %s", mustJSON(t, res.Messages))
		}
		return res.Messages[0].Content.(*mcp.TextContent).Text, nil
	}
	txt, err := get(map[string]string{"date": "2026-11-12"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Review my timesheet for 2026-11-12: call get_day with date 2026-11-12; walk me through gaps, conflicts, needs-project and low-confidence suggestions; " +
		"propose concrete tool calls and wait for my go-ahead; do not approve the day unless I say so."; txt != want {
		t.Fatalf("prompt %q", txt)
	}
	if txt, err = get(nil); err != nil || !strings.HasPrefix(txt, "Review my timesheet for today: call get_day; ") {
		t.Fatalf("no date: %q %v", txt, err)
	}
	if _, err = get(map[string]string{"date": "tomorrow"}); err == nil || !strings.Contains(err.Error(), "is not a date") {
		t.Fatalf("bad date: %v", err)
	}
}

func init() {
	// Every write tool's result on the canary day (docs/MCP-PLAN.md §7).
	// The probes leave the day as they found it (approve then reopen,
	// archive then restore, rules created disabled), so the probes after
	// them still see the scenario.
	privacyProbes = append(privacyProbes,
		privacyProbe{"suggest_rule (every suggestion and entry)", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			day := ok[dayOut](t, cs, "get_day", map[string]any{"date": meetingOverlapDay})
			var out []*mcp.CallToolResult
			for _, s := range day.Suggestions {
				out = append(out, succeeds(t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "suggestion_id": s.ID, "project": "INT-MTG"}))
			}
			for _, e := range day.Entries {
				out = append(out, succeeds(t, cs, "suggest_rule", map[string]any{"date": meetingOverlapDay, "entry_id": e.ID}))
			}
			return out
		}},
		privacyProbe{"create_rule, update_rule (disabled, tested)", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			res := succeeds(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "repo", "value": "acme-api"}, "project": "ACME-WEB",
				"priority": 90, "enabled": false, "test_on": meetingOverlapDay})
			res2 := succeeds(t, cs, "create_rule", map[string]any{"match": map[string]any{"kind": "calendar_title_regex", "value": "."},
				"project": "INT-MTG", "priority": 91, "enabled": false, "test_on": meetingOverlapDay})
			var created ruleWriteOut
			if err := json.Unmarshal([]byte(text(t, res2)), &created); err != nil {
				t.Fatal(err)
			}
			return []*mcp.CallToolResult{res, res2,
				succeeds(t, cs, "update_rule", map[string]any{"rule_id": created.Rule.ID, "priority": 92, "test_on": meetingOverlapDay})}
		}},
		privacyProbe{"create_project, update_project, archive_project", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			return []*mcp.CallToolResult{
				succeeds(t, cs, "create_project", map[string]any{"kind": "client", "code": "PRIV", "name": "Privacy client"}),
				succeeds(t, cs, "create_project", map[string]any{"code": "PRIV-P", "name": "Privacy project", "client": "PRIV"}),
				succeeds(t, cs, "create_project", map[string]any{"kind": "task", "code": "PRIV-T", "name": "Privacy task", "project": "PRIV-P"}),
				succeeds(t, cs, "update_project", map[string]any{"item": "PRIV-P", "name": "Renamed"}),
				succeeds(t, cs, "archive_project", map[string]any{"item": "PRIV-P"}),
				succeeds(t, cs, "archive_project", map[string]any{"item": "PRIV-P", "restore": true}),
			}
		}},
		privacyProbe{"set_day_status approve, reopen", func(t *testing.T, cs *mcp.ClientSession) []*mcp.CallToolResult {
			return []*mcp.CallToolResult{
				succeeds(t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "approved"}),
				succeeds(t, cs, "set_day_status", map[string]any{"date": meetingOverlapDay, "status": "open"}),
			}
		}},
	)
}

// succeeds is call for a tool that must not fail (a privacy probe that
// only returned errors would check nothing).
func succeeds(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res := call(t, cs, name, args)
	if res.IsError {
		t.Fatalf("%s(%v): %s", name, args, text(t, res))
	}
	return res
}

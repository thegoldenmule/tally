package catalog_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/api/catalog"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	catcmd "github.com/thegoldenmule/tally/internal/commands/catalog"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

const monday = "2026-11-02"

type env struct {
	t   *testing.T
	st  *store.DB
	api humatest.TestAPI
	b   *daymodel.Builder
	dir string
	now time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "tally.db"), store.Options{Projections: reg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e := &env{t: t, st: st, dir: dir, now: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)}
	e.b = &daymodel.Builder{DB: st.ReadDB(), Now: func() time.Time { return e.now }}
	_, e.api = humatest.New(t)
	catalog.Register(e.api, catalog.Deps{Service: &catcmd.Service{Store: st, DB: st.ReadDB(), Builder: e.b,
		ExportDir: filepath.Join(dir, "exports"), Now: func() time.Time { return e.now }}})
	e.append(events.SettingsStream, events.TypeSettingsChanged, events.SettingsChangedV1{Key: "timezone", Value: json.RawMessage(`"UTC"`)})
	return e
}

func (e *env) append(stream, _ string, data any) events.Envelope {
	e.t.Helper()
	d, err := events.NewDraft(stream, data, events.Meta{Source: events.SourceUser, OccurredAt: e.now})
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := e.st.Append(context.Background(), []events.Draft{d})
	if err != nil {
		e.t.Fatal(err)
	}
	return out[0]
}

// call sends a request and decodes a JSON object or array reply into v (when not nil).
func (e *env) call(method, path string, body any, v any) int {
	e.t.Helper()
	var resp *httptest.ResponseRecorder
	switch method {
	case http.MethodGet:
		resp = e.api.Get(path)
	case http.MethodPost:
		if body == nil {
			resp = e.api.Post(path)
		} else {
			resp = e.api.Post(path, body)
		}
	case http.MethodPatch:
		resp = e.api.Patch(path, body)
	case http.MethodDelete:
		resp = e.api.Delete(path)
	}
	if v != nil && resp.Code/100 == 2 {
		if err := json.Unmarshal(resp.Body.Bytes(), v); err != nil {
			e.t.Fatalf("%s %s: %v\n%s", method, path, err, resp.Body)
		}
	}
	if resp.Code/100 != 2 {
		e.t.Logf("%s %s -> %d %s", method, path, resp.Code, strings.TrimSpace(resp.Body.String()))
	}
	return resp.Code
}

func (e *env) must(code int, method, path string, body any, v any) {
	e.t.Helper()
	if got := e.call(method, path, body, v); got != code {
		e.t.Fatalf("%s %s: status %d, want %d", method, path, got, code)
	}
}

func (e *env) project(code string) model.Project {
	e.t.Helper()
	var p model.Project
	e.must(201, "POST", "/api/projects", map[string]any{"code": code, "name": code + " project", "billable_default": true}, &p)
	return p
}

func (e *env) entry(date string, startH, endH int, projectID, desc string) string {
	e.t.Helper()
	d, err := model.ParseLocalDate(date)
	if err != nil {
		e.t.Fatal(err)
	}
	id := ulid.Make().String()
	at := func(h int) time.Time { return d.Start(time.UTC).Add(time.Duration(h) * time.Hour) }
	e.append(events.EntryStream(id), events.TypeEntryCreated, events.EntryCreatedV1{Date: d, Start: at(startH), End: at(endH),
		ProjectID: projectID, Description: desc, Billable: true, Origin: model.OriginUser})
	return id
}

func (e *env) day(date string) model.DayModel {
	e.t.Helper()
	var dm model.DayModel
	d, _ := model.ParseLocalDate(date)
	dm, err := e.b.Day(context.Background(), d)
	if err != nil {
		e.t.Fatal(err)
	}
	return dm
}

func TestWithoutServiceIsStub(t *testing.T) {
	_, api := humatest.New(t)
	catalog.Register(api, catalog.Deps{})
	for _, p := range []string{"/api/clients", "/api/projects", "/api/tasks", "/api/rules", "/api/weeks/2026-W45"} {
		if resp := api.Get(p); resp.Code != http.StatusNotImplemented {
			t.Fatalf("GET %s: %d", p, resp.Code)
		}
	}
}

func TestCatalogCRUD(t *testing.T) {
	e := newEnv(t)
	var c model.Client
	e.must(201, "POST", "/api/clients", map[string]any{"code": "ACME", "name": "Acme", "billable_default": true,
		"external_refs": map[string]string{"bizinta": "c-1"}}, &c)
	if c.ID == "" || c.Code != "ACME" || !c.BillableDefault || c.ExternalRefs["bizinta"] != "c-1" {
		t.Fatalf("client %+v", c)
	}
	e.must(409, "POST", "/api/clients", map[string]any{"code": "acme", "name": "Again", "billable_default": false}, nil)
	e.must(422, "POST", "/api/clients", map[string]any{"code": "  ", "name": "Blank", "billable_default": false}, nil) // minLength fails in huma (422) or trims in the service

	var p model.Project
	e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "WEB", "name": "Website"}, &p)
	if p.ClientID != c.ID || p.BillableDefault {
		t.Fatalf("project %+v", p)
	}
	e.must(409, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "web", "name": "Dup"}, nil)
	e.must(201, "POST", "/api/projects", map[string]any{"code": "WEB", "name": "Same code, no client"}, nil)
	e.must(422, "POST", "/api/projects", map[string]any{"client_id": "nope", "code": "X", "name": "X"}, nil)

	var tk model.Task
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "DEV", "name": "Development", "billable_default": true}, &tk)
	e.must(422, "POST", "/api/tasks", map[string]any{"project_id": "nope", "code": "DEV", "name": "x"}, nil)
	e.must(409, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "DEV", "name": "x"}, nil)

	// Patch: absent fields stay; external_refs replaces only when present.
	e.must(200, "PATCH", "/api/clients/"+c.ID, map[string]any{"name": "Acme Corp"}, &c)
	if c.Name != "Acme Corp" || c.Code != "ACME" || c.ExternalRefs["bizinta"] != "c-1" {
		t.Fatalf("after name patch %+v", c)
	}
	e.must(200, "PATCH", "/api/clients/"+c.ID, map[string]any{"external_refs": map[string]string{"bizinta": "c-2", "x": "y"}}, &c)
	if len(c.ExternalRefs) != 2 || c.ExternalRefs["bizinta"] != "c-2" {
		t.Fatalf("refs replaced %+v", c.ExternalRefs)
	}
	id := c.ID
	c = model.Client{} // json.Unmarshal merges into an existing map
	e.must(200, "PATCH", "/api/clients/"+id, map[string]any{"external_refs": map[string]string{}}, &c)
	if len(c.ExternalRefs) != 0 {
		t.Fatalf("refs cleared %+v", c.ExternalRefs)
	}
	before, _ := e.st.MaxSeq(context.Background())
	e.must(200, "PATCH", "/api/clients/"+c.ID, map[string]any{"name": "Acme Corp"}, &c)
	if after, _ := e.st.MaxSeq(context.Background()); after != before {
		t.Fatal("a patch that changes nothing appended an event")
	}
	id = p.ID
	p = model.Project{}
	e.must(200, "PATCH", "/api/projects/"+id, map[string]any{"billable_default": true, "client_id": "", "code": "WEB3"}, &p)
	if !p.BillableDefault || p.ClientID != "" {
		t.Fatalf("project patch %+v", p)
	}
	e.must(409, "PATCH", "/api/projects/"+p.ID, map[string]any{"code": "WEB"}, &p) // collides with the client-less WEB once detached
	e.must(404, "PATCH", "/api/tasks/nope", map[string]any{"name": "x"}, nil)
	e.must(200, "PATCH", "/api/tasks/"+tk.ID, map[string]any{"project_id": p.ID, "name": "Dev"}, &tk)

	// Archive hides from lists but keeps the item readable.
	e.must(204, "DELETE", "/api/tasks/"+tk.ID, nil, nil)
	e.must(204, "DELETE", "/api/tasks/"+tk.ID, nil, nil) // idempotent
	e.must(404, "DELETE", "/api/tasks/nope", nil, nil)
	var tasks []model.Task
	e.must(200, "GET", "/api/tasks", nil, &tasks)
	if len(tasks) != 0 {
		t.Fatalf("archived task listed: %+v", tasks)
	}
	e.must(200, "GET", "/api/tasks?include_archived=true", nil, &tasks)
	if len(tasks) != 1 || !tasks[0].Archived {
		t.Fatalf("include_archived: %+v", tasks)
	}
	e.must(200, "GET", "/api/tasks/"+tk.ID, nil, &tk)
	if !tk.Archived {
		t.Fatal("archived task not readable")
	}
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "NEW", "name": "x"}, nil)
	e.must(204, "DELETE", "/api/projects/"+p.ID, nil, nil)
	e.must(422, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "NEW2", "name": "x"}, nil) // archived project
	e.must(204, "DELETE", "/api/clients/"+c.ID, nil, nil)
	var clients []model.Client
	e.must(200, "GET", "/api/clients", nil, &clients)
	if len(clients) != 0 {
		t.Fatalf("archived client listed: %+v", clients)
	}
}

func TestRulesValidationAndDefaults(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	var tk model.Task
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "T", "name": "T", "billable_default": false}, &tk)
	other := e.project("P2")
	repo := model.RepoIDForRoot("/work/app")
	e.append(events.RepoStream(repo), events.TypeRepoDiscovered, events.RepoDiscoveredV1{Root: "/work/app", Name: "app"})

	rule := func(kind, value string, prio int, then map[string]any) map[string]any {
		return map[string]any{"priority": prio, "enabled": true, "match": map[string]any{"kind": kind, "value": value}, "then": then}
	}
	to := func(pid string) map[string]any { return map[string]any{"project_id": pid} }

	// Defaults: priority 0 means the default for the kind.
	var r1, r2 model.Rule
	e.must(201, "POST", "/api/rules", rule("repo", repo, 0, to(p.ID)), &r1)
	e.must(201, "POST", "/api/rules", rule("calendar_title_regex", "^Standup$", 0, to(p.ID)), &r2)
	if r1.Priority != catcmd.DefaultActivityPriority || r2.Priority != catcmd.DefaultMeetingPriority || r1.ID == "" {
		t.Fatalf("defaults: %d %d", r1.Priority, r2.Priority)
	}
	// Validation.
	e.must(422, "POST", "/api/rules", rule("branch_regex", "(", 50, to(p.ID)), nil)
	e.must(422, "POST", "/api/rules", rule("repo", "deadbeefdeadbeef", 50, to(p.ID)), nil)
	e.must(422, "POST", "/api/rules", rule("repo", "/work/app", 50, to(p.ID)), nil) // a path, not a repo id
	e.must(422, "POST", "/api/rules", rule("calendar_organizer", "not-an-email", 50, to(p.ID)), nil)
	e.must(422, "POST", "/api/rules", rule("dir", "", 50, to(p.ID)), nil)
	e.must(422, "POST", "/api/rules", rule("dir", "/work", 50, to("nope")), nil)
	e.must(422, "POST", "/api/rules", rule("dir", "/work", 50, map[string]any{"project_id": other.ID, "task_id": tk.ID}), nil) // task of another project
	e.must(422, "POST", "/api/rules", rule("bogus", "x", 50, to(p.ID)), nil)
	e.must(201, "POST", "/api/rules", map[string]any{"priority": 40, "enabled": true,
		"match": map[string]any{"kind": "branch_regex", "value": "^feat/", "repo_id": repo}, "then": map[string]any{"project_id": p.ID, "task_id": tk.ID, "billable": false}}, nil)
	e.must(422, "POST", "/api/rules", map[string]any{"priority": 40, "enabled": true,
		"match": map[string]any{"kind": "dir", "value": "/x", "repo_id": repo}, "then": to(p.ID)}, nil)
	// An identical rule at the same priority is a conflict; a different priority is fine.
	e.must(409, "POST", "/api/rules", rule("repo", repo, 100, to(other.ID)), nil)
	e.must(201, "POST", "/api/rules", rule("repo", repo, 120, to(other.ID)), nil)

	// List is by descending priority.
	var all []model.Rule
	e.must(200, "GET", "/api/rules", nil, &all)
	for i := 1; i < len(all); i++ {
		if all[i-1].Priority < all[i].Priority {
			t.Fatalf("not sorted: %+v", all)
		}
	}
	// Update (full replace) and delete.
	e.must(200, "PATCH", "/api/rules/"+r1.ID, rule("repo", repo, 130, to(other.ID)), &r1)
	if r1.Priority != 130 || r1.Then.ProjectID != other.ID {
		t.Fatalf("update: %+v", r1)
	}
	e.must(422, "PATCH", "/api/rules/"+r1.ID, rule("repo", repo, 130, to("nope")), nil)
	e.must(404, "PATCH", "/api/rules/nope", rule("repo", repo, 130, to(p.ID)), nil)
	e.must(204, "DELETE", "/api/rules/"+r2.ID, nil, nil)
	e.must(404, "DELETE", "/api/rules/"+r2.ID, nil, nil)
	e.must(404, "GET", "/api/rules/"+r2.ID, nil, nil)
}

func (e *env) meeting(key, title, organizer string, startH, endH int) {
	e.t.Helper()
	d, _ := model.ParseLocalDate(monday)
	at := func(h int) time.Time { return d.Start(time.UTC).Add(time.Duration(h) * time.Hour) }
	e.append(events.CalendarStream("src1"), events.TypeCalendarEventUpserted, events.CalendarEventUpsertedV1{CalendarOccurrence: model.CalendarOccurrence{
		OccurrenceKey: key, SourceID: "src1", Start: at(startH), End: at(endH), Title: title, Status: model.MeetingConfirmed,
		MyRSVP: model.RSVPAccepted, Transparency: model.Opaque, Organizer: organizer, AttendeeCount: 3, Hash: key}})
}

func TestRuleTestShadowAndTies(t *testing.T) {
	e := newEnv(t)
	p, q := e.project("P1"), e.project("P2")
	e.meeting("m1", "Standup", "boss@example.com", 9, 10)
	e.meeting("m2", "Planning", "boss@example.com", 11, 12)

	mk := func(kind, value string, prio int, pid string) model.Rule {
		var r model.Rule
		e.must(201, "POST", "/api/rules", map[string]any{"priority": prio, "enabled": true,
			"match": map[string]any{"kind": kind, "value": value}, "then": map[string]any{"project_id": pid}}, &r)
		return r
	}
	standup := mk("calendar_title_regex", "^Standup$", 100, p.ID)
	var res catalog.RuleTestResult
	e.must(200, "POST", "/api/rules/"+standup.ID+"/test?date="+monday, nil, &res)
	if len(res.Matches) != 1 || res.Matches[0].Kind != model.EvidenceMeeting || res.Matches[0].Label != "Standup" || res.Seconds != 3600 ||
		len(res.ShadowedBy) != 0 || len(res.Ties) != 0 {
		t.Fatalf("plain test: %+v", res)
	}
	// A higher-priority rule on the same meeting shadows it.
	boss := mk("calendar_organizer", "boss@example.com", 200, q.ID)
	e.must(200, "POST", "/api/rules/"+standup.ID+"/test?date="+monday, nil, &res)
	if len(res.Matches) != 1 || len(res.ShadowedBy) != 1 || res.ShadowedBy[0] != boss.ID {
		t.Fatalf("shadowed: %+v", res)
	}
	// The organizer rule itself maps both meetings and is not shadowed.
	e.must(200, "POST", "/api/rules/"+boss.ID+"/test?date="+monday, nil, &res)
	if len(res.Matches) != 2 || len(res.ShadowedBy) != 0 {
		t.Fatalf("boss: %+v", res)
	}
	// A rule that is off can still be tested.
	var off model.Rule
	e.must(200, "PATCH", "/api/rules/"+standup.ID, map[string]any{"priority": 100, "enabled": false,
		"match": map[string]any{"kind": "calendar_title_regex", "value": "^Standup$"}, "then": map[string]any{"project_id": p.ID}}, &off)
	e.must(200, "POST", "/api/rules/"+standup.ID+"/test?date="+monday, nil, &res)
	if len(res.Matches) != 1 {
		t.Fatalf("disabled rule: %+v", res)
	}
	// Equal priorities that both match are reported as ties.
	other := mk("calendar_title_regex", "Plan", 200, p.ID)
	e.must(200, "POST", "/api/rules/"+other.ID+"/test?date="+monday, nil, &res)
	if len(res.Ties) != 1 || res.Ties[0] != boss.ID {
		t.Fatalf("ties: %+v", res)
	}
	e.must(404, "POST", "/api/rules/nope/test?date="+monday, nil, nil)
	e.must(422, "POST", "/api/rules/"+other.ID+"/test", nil, nil) // date is required
}

func TestRuleTestSumsFractionalSegmentsPerPrompt(t *testing.T) {
	e := newEnv(t)
	for _, key := range []string{"lead_in", "tail_after_stop"} {
		e.append(events.SettingsStream, events.TypeSettingsChanged, events.SettingsChangedV1{Key: key, Value: json.RawMessage(`"0s"`)})
	}
	const root = "/work/app"
	p := e.project("APP")
	var rule model.Rule
	e.must(201, "POST", "/api/rules", catalog.RuleBody{Enabled: true, Priority: 100,
		Match: model.RuleMatch{Kind: model.MatchDir, Value: root}, Then: model.RuleThen{ProjectID: p.ID}}, &rule)

	clock := e.now
	for i, prompt := range []string{"first", "second"} {
		e.now = time.Date(2026, 11, 2, 9+i, 0, 0, 0, time.UTC)
		for _, hook := range []struct{ kind, cwd string }{
			{"UserPromptSubmit", root}, {"PostToolUse", root + "/src"}, {"PostToolUse", root}, {"Stop", root},
		} {
			e.append(events.SessionStream("session"), events.TypeClaudeHook, events.ClaudeHookV1{
				HookEvent: hook.kind, SessionID: "session", PromptID: prompt, Cwd: hook.cwd, ReceivedAt: e.now})
			e.now = e.now.Add(30500 * time.Millisecond)
		}
	}
	e.now = clock
	var res catalog.RuleTestResult
	e.must(200, "POST", "/api/rules/"+rule.ID+"/test?date="+monday, nil, &res)
	// Three 30.5-second segments contribute 91 whole seconds per prompt.
	if len(res.Matches) != 6 || res.Seconds != 182 {
		t.Fatalf("got %d matches totaling %d seconds, want 6 totaling 182", len(res.Matches), res.Seconds)
	}
}

func TestRuleTestShowsWinnersAcrossCheckoutAndParent(t *testing.T) {
	e := newEnv(t)
	parent, checkout := "/work/app", "/work/app/.claude/worktrees/feature"
	for _, root := range []string{parent, checkout} {
		e.append(events.RepoStream(model.RepoIDForRoot(root)), events.TypeRepoDiscovered,
			events.RepoDiscoveredV1{Root: root, Name: filepath.Base(root)})
	}
	addRule := func(match model.RuleMatch, priority int, project string) model.Rule {
		var r model.Rule
		e.must(201, "POST", "/api/rules", catalog.RuleBody{Enabled: true, Priority: priority, Match: match,
			Then: model.RuleThen{ProjectID: project}}, &r)
		return r
	}
	p, q := e.project("PARENT"), e.project("CHECKOUT")
	tested := addRule(model.RuleMatch{Kind: model.MatchRepo, Value: model.RepoIDForRoot(parent)}, 100, p.ID)
	branch := addRule(model.RuleMatch{Kind: model.MatchBranchRegex, RepoID: model.RepoIDForRoot(checkout), Value: "^feature$"}, 50, q.ID)
	// The parent subdirectory shares the last segment's branch and lane.
	// With the tested rule alone the engine coalesces those two segments.
	subdir := addRule(model.RuleMatch{Kind: model.MatchDir, Value: parent + "/src"}, 150, q.ID)
	clock := e.now
	hook := func(minute int, kind, root, cwd string) {
		e.now = time.Date(2026, 11, 2, 12, minute, 0, 0, time.UTC)
		e.append(events.SessionStream("session"), events.TypeClaudeHook, events.ClaudeHookV1{
			HookEvent: kind, SessionID: "session", PromptID: "prompt", RepoRoot: root,
			RepoID: model.RepoIDForRoot(root), Cwd: cwd, Branch: "feature", ReceivedAt: e.now})
	}
	hook(0, "UserPromptSubmit", checkout, checkout)
	hook(5, "PostToolUse", parent, parent+"/src")
	hook(10, "PostToolUse", parent, parent)
	hook(15, "Stop", parent, parent)
	e.now = clock

	var res catalog.RuleTestResult
	e.must(200, "POST", "/api/rules/"+tested.ID+"/test?date="+monday, nil, &res)
	if !slices.Contains(res.ShadowedBy, branch.ID) || !slices.Contains(res.ShadowedBy, subdir.ID) || len(res.ShadowedBy) != 2 {
		t.Fatalf("shadowed by %v, want checkout %s and subdirectory %s", res.ShadowedBy, branch.ID, subdir.ID)
	}
	if len(res.Matches) != 3 || res.Seconds != 20*60 {
		t.Fatalf("want three segments totaling 20 minutes, got %+v", res)
	}
	for i, want := range []model.Rule{branch, subdir, tested} {
		m := res.Matches[i]
		if m.RuleID != want.ID || m.ProjectID != want.Then.ProjectID ||
			(i > 0 && (!m.Start.Equal(res.Matches[i-1].End) || m.Start.Minute() != i*5)) {
			t.Errorf("segment %d: %+v, want rule %s and project %s", i, m, want.ID, want.Then.ProjectID)
		}
	}
}

func TestApproveReopen(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	e.entry(monday, 9, 10, p.ID, "work")
	e.entry(monday, 10, 12, p.ID, "more work")
	dm := e.day(monday)
	if dm.EntriesHash == "" || dm.Status != model.DayOpen {
		t.Fatalf("day %+v", dm)
	}

	e.must(409, "POST", "/api/days/"+monday+"/approve", map[string]any{"entries_hash": "stale"}, nil)
	var st catalog.DayStatusBody
	e.must(200, "POST", "/api/days/"+monday+"/approve", map[string]any{"entries_hash": dm.EntriesHash}, &st)
	if st.Status != model.DayApproved || st.ApprovedAt == nil || st.EntriesHash != dm.EntriesHash || st.CorrelationID == "" {
		t.Fatalf("approved: %+v", st)
	}
	if got := e.day(monday); got.Status != model.DayApproved || got.EntriesHash != dm.EntriesHash {
		t.Fatalf("day after approve: %s %s", got.Status, got.EntriesHash)
	}
	// The approval event lists the approved entries.
	evs, _ := e.st.ReadStream(context.Background(), events.DayStream(dm.Date), 0)
	var approved events.DayApprovedV1
	_ = json.Unmarshal(evs[len(evs)-1].Data, &approved)
	if evs[len(evs)-1].Type != events.TypeDayApproved || len(approved.EntryIDs) != 2 || approved.EntriesHash != dm.EntriesHash {
		t.Fatalf("event %s %+v", evs[len(evs)-1].Type, approved)
	}
	e.must(409, "POST", "/api/days/"+monday+"/approve", map[string]any{"entries_hash": dm.EntriesHash}, nil) // already approved

	e.must(200, "POST", "/api/days/"+monday+"/reopen", nil, &st)
	if st.Status != model.DayOpen {
		t.Fatalf("reopened: %+v", st)
	}
	e.must(409, "POST", "/api/days/"+monday+"/reopen", nil, nil)

	// An edit after review makes the hash stale.
	e.entry(monday, 13, 14, p.ID, "late")
	e.must(409, "POST", "/api/days/"+monday+"/approve", map[string]any{"entries_hash": dm.EntriesHash}, nil)
	fresh := e.day(monday)
	e.must(200, "POST", "/api/days/"+monday+"/approve", map[string]any{"entries_hash": fresh.EntriesHash}, nil)

	// A day without entries approves with the empty hash.
	e.must(200, "POST", "/api/days/2026-11-03/approve", map[string]any{"entries_hash": ""}, nil)
	e.must(422, "POST", "/api/days/nope/approve", map[string]any{"entries_hash": ""}, nil)
}

func TestWeek(t *testing.T) {
	e := newEnv(t)
	p, q := e.project("P1"), e.project("P2")
	e.entry("2026-11-02", 9, 11, p.ID, "a")
	e.entry("2026-11-03", 9, 10, p.ID, "b")
	e.entry("2026-11-03", 10, 13, q.ID, "c")
	e.entry("2026-11-09", 9, 10, p.ID, "next week")
	e.must(200, "POST", "/api/days/2026-11-03/approve", map[string]any{"entries_hash": e.day("2026-11-03").EntriesHash}, nil)

	var w model.WeekModel
	e.must(200, "GET", "/api/weeks/2026-W45", nil, &w)
	if w.Week.String() != "2026-W45" || len(w.Days) != 7 || w.Days[0].Date.String() != "2026-11-02" || w.Days[6].Date.String() != "2026-11-08" {
		t.Fatalf("days: %+v", w.Days)
	}
	if w.Days[0].EntrySeconds != 7200 || w.Days[1].EntrySeconds != 4*3600 || w.Totals.EntrySeconds != 6*3600 {
		t.Fatalf("seconds: %d %d %d", w.Days[0].EntrySeconds, w.Days[1].EntrySeconds, w.Totals.EntrySeconds)
	}
	if w.Days[0].Status != model.DayOpen || w.Days[1].Status != model.DayApproved {
		t.Fatalf("status: %s %s", w.Days[0].Status, w.Days[1].Status)
	}
	by := map[string]int64{}
	for _, b := range w.Totals.ByProject {
		by[b.ProjectID] = b.EntrySeconds
	}
	if by[p.ID] != 3*3600 || by[q.ID] != 3*3600 {
		t.Fatalf("by project: %+v", w.Totals.ByProject)
	}
	e.must(422, "GET", "/api/weeks/2026-W99", nil, nil)
	e.must(422, "GET", "/api/weeks/nope", nil, nil)
}

func (e *env) read(path string) string {
	e.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

func (e *env) exportEvents(date string) int {
	e.t.Helper()
	d, _ := model.ParseLocalDate(date)
	evs, err := e.st.ReadStream(context.Background(), events.DayStream(d), 0)
	if err != nil {
		e.t.Fatal(err)
	}
	n := 0
	for _, ev := range evs {
		if ev.Type == events.TypeExportCompleted {
			n++
		}
	}
	return n
}

func TestExportApprovedOnlyAndIdempotent(t *testing.T) {
	e := newEnv(t)
	var c model.Client
	e.must(201, "POST", "/api/clients", map[string]any{"code": "ACME", "name": "Acme", "billable_default": false, "external_refs": map[string]string{"bizinta": "c-1"}}, &c)
	var p model.Project
	e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "WEB", "name": "Web", "billable_default": true}, &p)
	e.entry("2026-11-02", 9, 10, p.ID, "approved work")
	e.entry("2026-11-03", 9, 11, p.ID, "unapproved work")
	e.must(200, "POST", "/api/days/2026-11-02/approve", map[string]any{"entries_hash": e.day("2026-11-02").EntriesHash}, nil)

	// Nothing approved in range: 422.
	e.must(422, "POST", "/api/export", map[string]any{"from": "2026-11-03", "to": "2026-11-03", "format": "csv"}, nil)
	e.must(422, "POST", "/api/export", map[string]any{"from": "2026-11-03", "to": "2026-11-02", "format": "csv"}, nil)
	e.must(422, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-02", "format": "xml"}, nil)

	var out catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-03", "format": "csv"}, &out)
	if len(out.Days) != 1 || out.Days[0].String() != "2026-11-02" || len(out.Skipped) != 1 || out.Skipped[0].String() != "2026-11-03" ||
		len(out.EntryIDs) != 1 || out.Reused {
		t.Fatalf("export: %+v", out)
	}
	if !strings.HasPrefix(out.Artifact, filepath.Join(e.dir, "exports")) || !strings.HasSuffix(out.Artifact, ".csv") {
		t.Fatalf("artifact %s", out.Artifact)
	}
	csv := e.read(out.Artifact)
	if out.Content != csv {
		t.Fatalf("content %q, file %q", out.Content, csv)
	}
	if !strings.Contains(csv, "approved work") || strings.Contains(csv, "unapproved work") || !strings.Contains(csv, "ACME,WEB,,") || !strings.Contains(csv, "bizinta=c-1") {
		t.Fatalf("csv:\n%s", csv)
	}
	if e.exportEvents("2026-11-02") != 1 || e.exportEvents("2026-11-03") != 0 {
		t.Fatal("export.completed events")
	}

	// Re-export: same artifact, no new file, no new event.
	var again catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-03", "format": "csv"}, &again)
	if !again.Reused || again.Artifact != out.Artifact || again.Content != csv || len(again.AlreadyExported) != 1 || e.exportEvents("2026-11-02") != 1 {
		t.Fatalf("re-export: %+v events %d", again, e.exportEvents("2026-11-02"))
	}
	files, _ := os.ReadDir(filepath.Join(e.dir, "exports"))
	if len(files) != 1 {
		t.Fatalf("%d files", len(files))
	}
	// Another format is a separate export of the same day.
	var js catalog.ExportResult
	e.now = e.now.Add(time.Minute)
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-02", "format": "json"}, &js)
	if js.Reused || !strings.HasSuffix(js.Artifact, ".json") || !strings.Contains(e.read(js.Artifact), `"duration_seconds": 3600`) || js.Content != e.read(js.Artifact) ||
		e.exportEvents("2026-11-02") != 2 {
		t.Fatalf("json: %+v", js)
	}
	// Approve the second day: the range export writes a full file of both days.
	e.must(200, "POST", "/api/days/2026-11-03/approve", map[string]any{"entries_hash": e.day("2026-11-03").EntriesHash}, nil)
	e.now = e.now.Add(time.Minute)
	var mixed catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-03", "format": "csv"}, &mixed)
	if mixed.Reused || len(mixed.Days) != 2 || len(mixed.AlreadyExported) != 1 || len(mixed.EntryIDs) != 2 || mixed.Artifact == out.Artifact {
		t.Fatalf("mixed: %+v", mixed)
	}
	if got := e.read(mixed.Artifact); !strings.Contains(got, "unapproved work") || !strings.Contains(got, ",approved work,") {
		t.Fatalf("mixed csv:\n%s", got)
	}
	// The same range again: one earlier export covers both days, so it is reused...
	var again2 catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-03", "format": "csv"}, &again2)
	if !again2.Reused || again2.Artifact != mixed.Artifact {
		t.Fatalf("re-export of the full range: %+v", again2)
	}
	// ...unless its file is gone: then a new full file is written.
	if err := os.Remove(mixed.Artifact); err != nil {
		t.Fatal(err)
	}
	e.now = e.now.Add(time.Minute)
	var rewritten catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-03", "format": "csv"}, &rewritten)
	if rewritten.Reused || rewritten.Artifact == mixed.Artifact || len(rewritten.EntryIDs) != 2 {
		t.Fatalf("missing file: %+v", rewritten)
	}
	// Reopen + re-approve makes a day exportable again.
	e.must(200, "POST", "/api/days/2026-11-02/reopen", nil, nil)
	e.must(200, "POST", "/api/days/2026-11-02/approve", map[string]any{"entries_hash": e.day("2026-11-02").EntriesHash}, nil)
	e.now = e.now.Add(time.Minute)
	var redo catalog.ExportResult
	e.must(200, "POST", "/api/export", map[string]any{"from": "2026-11-02", "to": "2026-11-02", "format": "csv"}, &redo)
	if redo.Reused || len(redo.EntryIDs) != 1 || redo.Artifact == out.Artifact {
		t.Fatalf("after re-approve: %+v", redo)
	}
}

func TestApproveIgnoresNeighbourEntries(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	e.entry("2026-11-02", 9, 10, p.ID, "mine")
	// A previous-day entry that runs past midnight into the 2nd, and a next-day one starting early.
	prev := e.entry("2026-11-01", 22, 26, p.ID, "late night")
	e.entry("2026-11-03", 0, 1, p.ID, "early")
	dm := e.day("2026-11-02")
	var seen int
	for _, en := range dm.Entries {
		if en.Date.String() != "2026-11-02" {
			seen++
		}
	}
	if seen == 0 {
		t.Fatal("the day model should contain the overlapping neighbour entry (test premise)")
	}
	// Editing the neighbour does not change this day's hash.
	d1, _ := model.ParseLocalDate("2026-11-01")
	_ = d1
	desc := "edited"
	e.append(events.EntryStream(prev), events.TypeEntryUpdated, events.EntryUpdatedV1{Description: &desc})
	if got := e.day("2026-11-02").EntriesHash; got != dm.EntriesHash {
		t.Fatalf("neighbour edit changed the hash: %s -> %s", dm.EntriesHash, got)
	}
	e.must(200, "POST", "/api/days/2026-11-02/approve", map[string]any{"entries_hash": dm.EntriesHash}, nil)
}

func TestApproveRejectsFutureDays(t *testing.T) {
	e := newEnv(t) // "now" is 2026-11-09 12:00 UTC
	e.must(422, "POST", "/api/days/2026-11-10/approve", map[string]any{"entries_hash": ""}, nil)
	e.must(200, "POST", "/api/days/2026-11-09/approve", map[string]any{"entries_hash": ""}, nil)
}

func TestConditionalPatch(t *testing.T) {
	e := newEnv(t)
	resp := e.api.Post("/api/clients", map[string]any{"code": "A", "name": "A"})
	var c model.Client
	_ = json.Unmarshal(resp.Body.Bytes(), &c)
	get := e.api.Get("/api/clients/" + c.ID)
	etag := get.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag on get")
	}
	// Body expected_version, then If-Match, each a lost update after a first change.
	e.must(200, "PATCH", "/api/clients/"+c.ID, map[string]any{"name": "B", "expected_version": 1}, nil)
	e.must(409, "PATCH", "/api/clients/"+c.ID, map[string]any{"name": "C", "expected_version": 1}, nil)
	if r := e.api.Patch("/api/clients/"+c.ID, "If-Match: "+etag, map[string]any{"name": "D"}); r.Code != http.StatusConflict {
		t.Fatalf("stale If-Match: %d %s", r.Code, r.Body)
	}
	etag = e.api.Get("/api/clients/" + c.ID).Header().Get("ETag")
	if r := e.api.Patch("/api/clients/"+c.ID, "If-Match: "+etag, map[string]any{"name": "D"}); r.Code != 200 {
		t.Fatalf("fresh If-Match: %d %s", r.Code, r.Body)
	}
	// Rules too.
	p := e.project("P1")
	var r1 model.Rule
	e.must(201, "POST", "/api/rules", map[string]any{"priority": 50, "enabled": true,
		"match": map[string]any{"kind": "dir", "value": "/w"}, "then": map[string]any{"project_id": p.ID}}, &r1)
	body := func(v any) map[string]any {
		return map[string]any{"priority": 60, "enabled": true, "match": map[string]any{"kind": "dir", "value": "/w"},
			"then": map[string]any{"project_id": p.ID}, "expected_version": v}
	}
	e.must(409, "PATCH", "/api/rules/"+r1.ID, body(7), nil)
	e.must(200, "PATCH", "/api/rules/"+r1.ID, body(1), nil)
}

func TestRuleKeepsWorkingWhenItsProjectIsArchived(t *testing.T) {
	e := newEnv(t)
	p := e.project("P1")
	var r model.Rule
	e.must(201, "POST", "/api/rules", map[string]any{"priority": 50, "enabled": true,
		"match": map[string]any{"kind": "dir", "value": "/w"}, "then": map[string]any{"project_id": p.ID}}, &r)
	e.must(204, "DELETE", "/api/projects/"+p.ID, nil, nil)
	upd := func(prio int, enabled bool, project string) map[string]any {
		return map[string]any{"priority": prio, "enabled": enabled, "match": map[string]any{"kind": "dir", "value": "/w"},
			"then": map[string]any{"project_id": project}}
	}
	e.must(200, "PATCH", "/api/rules/"+r.ID, upd(50, false, p.ID), nil) // disable
	e.must(200, "PATCH", "/api/rules/"+r.ID, upd(70, false, p.ID), nil) // reprioritise
	q := e.project("P2")
	_ = q
	e.must(422, "PATCH", "/api/rules/"+r.ID, upd(70, false, "nope"), nil) // a changed target is still validated
}

// TestUnarchive covers CCR MCP-2: archive then unarchive restores a client,
// a project and a task, with their tasks' visibility and their rules'
// targets; unarchiving an active item is a no-op; a code taken while the
// item was archived is a conflict.
func TestUnarchive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	var c model.Client
	e.must(201, "POST", "/api/clients", map[string]any{"code": "ACME", "name": "Acme"}, &c)
	var p model.Project
	e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "WEB", "name": "Website"}, &p)
	var dev, old model.Task
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "DEV", "name": "Development"}, &dev)
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "OLD", "name": "Old work"}, &old)
	e.must(204, "DELETE", "/api/tasks/"+old.ID, nil, nil) // archived on its own, before the project
	rule := func(prio int, dir, project, task string) map[string]any {
		return map[string]any{"priority": prio, "enabled": true, "match": map[string]any{"kind": "dir", "value": dir},
			"then": map[string]any{"project_id": project, "task_id": task}}
	}
	var r model.Rule
	e.must(201, "POST", "/api/rules", rule(50, "/w", p.ID, dev.ID), &r)

	ids := func(path string) map[string]bool {
		var xs []struct {
			ID string `json:"id"`
		}
		e.must(200, "GET", path, nil, &xs)
		out := map[string]bool{}
		for _, x := range xs {
			out[x.ID] = true
		}
		return out
	}
	etag := func(path string) string { return e.api.Get(path).Header().Get("ETag") }
	ruleTarget := func() model.RuleThen {
		var got model.Rule
		e.must(200, "GET", "/api/rules/"+r.ID, nil, &got)
		return got.Then
	}
	lastType := func() string {
		seq, err := e.st.MaxSeq(ctx)
		if err != nil {
			t.Fatal(err)
		}
		evs, err := e.st.ReadAfter(ctx, seq-1, 1)
		if err != nil || len(evs) != 1 {
			t.Fatalf("read last event: %v %v", evs, err)
		}
		if evs[0].CorrelationID == "" || evs[0].Actor != events.ActorUser || evs[0].Source != events.SourceUser {
			t.Fatalf("last event meta %+v", evs[0])
		}
		return evs[0].Type
	}

	// Unarchiving an active item is a no-op: 204 and no event.
	before, _ := e.st.MaxSeq(ctx)
	e.must(204, "POST", "/api/clients/"+c.ID+"/unarchive", nil, nil)
	e.must(204, "POST", "/api/projects/"+p.ID+"/unarchive", nil, nil)
	e.must(204, "POST", "/api/tasks/"+dev.ID+"/unarchive", nil, nil)
	if after, _ := e.st.MaxSeq(ctx); after != before {
		t.Fatal("unarchiving an active item appended an event")
	}
	for _, path := range []string{"/api/clients/nope/unarchive", "/api/projects/nope/unarchive", "/api/tasks/nope/unarchive"} {
		e.must(404, "POST", path, nil, nil)
	}

	t.Run("client", func(t *testing.T) {
		v := etag("/api/clients/" + c.ID)
		e.must(204, "DELETE", "/api/clients/"+c.ID, nil, nil)
		if ids("/api/clients")[c.ID] {
			t.Fatal("archived client listed")
		}
		if !ids("/api/projects")[p.ID] {
			t.Fatal("archiving a client hid its project (archive does not cascade)")
		}
		e.must(422, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "NEW", "name": "x"}, nil)

		e.must(204, "POST", "/api/clients/"+c.ID+"/unarchive", nil, nil)
		if got := lastType(); got != events.TypeClientUnarchived {
			t.Fatalf("event %s", got)
		}
		var got model.Client
		e.must(200, "GET", "/api/clients/"+c.ID, nil, &got)
		if got.Archived || got.Code != "ACME" || !ids("/api/clients")[c.ID] {
			t.Fatalf("after unarchive %+v", got)
		}
		if etag("/api/clients/"+c.ID) == v {
			t.Fatal("unarchive did not move the version")
		}
		e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "NEW", "name": "x"}, nil)
		before, _ := e.st.MaxSeq(ctx)
		e.must(204, "POST", "/api/clients/"+c.ID+"/unarchive", nil, nil) // twice: no-op
		if after, _ := e.st.MaxSeq(ctx); after != before {
			t.Fatal("a second unarchive appended an event")
		}
	})

	t.Run("project", func(t *testing.T) {
		e.must(204, "DELETE", "/api/projects/"+p.ID, nil, nil)
		if ids("/api/projects")[p.ID] {
			t.Fatal("archived project listed")
		}
		// Rules keep their target, but a new or retargeted rule cannot point at it.
		if th := ruleTarget(); th.ProjectID != p.ID || th.TaskID != dev.ID {
			t.Fatalf("rule target changed by archive: %+v", th)
		}
		e.must(422, "POST", "/api/rules", rule(60, "/x", p.ID, ""), nil)
		e.must(422, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "NEW", "name": "x"}, nil)

		e.must(204, "POST", "/api/projects/"+p.ID+"/unarchive", nil, nil)
		if got := lastType(); got != events.TypeProjectUnarchived {
			t.Fatalf("event %s", got)
		}
		if !ids("/api/projects")[p.ID] {
			t.Fatal("unarchived project not listed")
		}
		// Its tasks are back as they were: DEV active, OLD still archived.
		tasks := ids("/api/tasks")
		if !tasks[dev.ID] || tasks[old.ID] {
			t.Fatalf("tasks after unarchive: %v", tasks)
		}
		if th := ruleTarget(); th.ProjectID != p.ID || th.TaskID != dev.ID {
			t.Fatalf("rule target after unarchive: %+v", th)
		}
		e.must(201, "POST", "/api/rules", rule(60, "/x", p.ID, ""), nil)
		e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "NEW", "name": "x"}, nil)
	})

	t.Run("task", func(t *testing.T) {
		e.must(204, "DELETE", "/api/tasks/"+dev.ID, nil, nil)
		if ids("/api/tasks")[dev.ID] {
			t.Fatal("archived task listed")
		}
		if th := ruleTarget(); th.TaskID != dev.ID {
			t.Fatalf("rule target changed by archive: %+v", th)
		}
		e.must(422, "PATCH", "/api/rules/"+r.ID, rule(55, "/y", p.ID, dev.ID), nil) // a changed match re-validates the target

		e.must(204, "POST", "/api/tasks/"+dev.ID+"/unarchive", nil, nil)
		if got := lastType(); got != events.TypeTaskUnarchived {
			t.Fatalf("event %s", got)
		}
		if !ids("/api/tasks")[dev.ID] {
			t.Fatal("unarchived task not listed")
		}
		e.must(200, "PATCH", "/api/rules/"+r.ID, rule(55, "/y", p.ID, dev.ID), nil)
	})

	t.Run("code taken while archived", func(t *testing.T) {
		e.must(204, "DELETE", "/api/clients/"+c.ID, nil, nil)
		var c2 model.Client
		e.must(201, "POST", "/api/clients", map[string]any{"code": "acme", "name": "Acme again"}, &c2)
		e.must(409, "POST", "/api/clients/"+c.ID+"/unarchive", nil, nil)
		e.must(200, "PATCH", "/api/clients/"+c2.ID, map[string]any{"code": "ACME2"}, nil)
		e.must(204, "POST", "/api/clients/"+c.ID+"/unarchive", nil, nil)

		e.must(204, "DELETE", "/api/projects/"+p.ID, nil, nil)
		var p2 model.Project
		e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "WEB", "name": "Website 2"}, &p2)
		e.must(409, "POST", "/api/projects/"+p.ID+"/unarchive", nil, nil)
		e.must(204, "DELETE", "/api/projects/"+p2.ID, nil, nil)
		e.must(204, "POST", "/api/projects/"+p.ID+"/unarchive", nil, nil)

		e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "old", "name": "Old again"}, nil)
		e.must(409, "POST", "/api/tasks/"+old.ID+"/unarchive", nil, nil)
	})

	t.Run("codes are scoped and archived parents are allowed", func(t *testing.T) {
		// A project code is unique per client and a task code per project, so the
		// same code elsewhere does not block an unarchive.
		var q model.Project
		e.must(201, "POST", "/api/projects", map[string]any{"client_id": c.ID, "code": "SCOPE", "name": "Scoped"}, &q)
		e.must(204, "DELETE", "/api/projects/"+q.ID, nil, nil)
		e.must(201, "POST", "/api/projects", map[string]any{"code": "SCOPE", "name": "Scoped, no client"}, nil)
		e.must(204, "POST", "/api/projects/"+q.ID+"/unarchive", nil, nil)
		var u model.Task
		e.must(201, "POST", "/api/tasks", map[string]any{"project_id": p.ID, "code": "T1", "name": "T1"}, &u)
		e.must(204, "DELETE", "/api/tasks/"+u.ID, nil, nil)
		e.must(201, "POST", "/api/tasks", map[string]any{"project_id": q.ID, "code": "T1", "name": "T1 elsewhere"}, nil)
		e.must(204, "POST", "/api/tasks/"+u.ID+"/unarchive", nil, nil)

		// Archive leaves active children under archived parents, so unarchiving
		// a child of an archived parent is allowed too.
		var c3 model.Client
		e.must(201, "POST", "/api/clients", map[string]any{"code": "PARENT", "name": "Parent"}, &c3)
		var r3 model.Project
		e.must(201, "POST", "/api/projects", map[string]any{"client_id": c3.ID, "code": "CHILD", "name": "Child"}, &r3)
		var t3 model.Task
		e.must(201, "POST", "/api/tasks", map[string]any{"project_id": r3.ID, "code": "LEAF", "name": "Leaf"}, &t3)
		e.must(204, "DELETE", "/api/tasks/"+t3.ID, nil, nil)
		e.must(204, "DELETE", "/api/projects/"+r3.ID, nil, nil)
		e.must(204, "DELETE", "/api/clients/"+c3.ID, nil, nil)
		e.must(204, "POST", "/api/tasks/"+t3.ID+"/unarchive", nil, nil)    // its project is archived
		e.must(204, "POST", "/api/projects/"+r3.ID+"/unarchive", nil, nil) // its client is archived
		var gotT model.Task
		var gotP model.Project
		e.must(200, "GET", "/api/tasks/"+t3.ID, nil, &gotT)
		e.must(200, "GET", "/api/projects/"+r3.ID, nil, &gotP)
		if gotT.Archived || gotP.Archived {
			t.Fatalf("not unarchived: task %+v project %+v", gotT, gotP)
		}
	})

	// A rebuild replays archive and unarchive to the same catalog.
	want := e.archivedByID()
	if _, err := e.st.Rebuild(ctx, "catalog"); err != nil {
		t.Fatal(err)
	}
	if got := e.archivedByID(); !reflect.DeepEqual(got, want) {
		t.Fatalf("rebuild differs\n got %+v\nwant %+v", got, want)
	}
}

// TestNoMoveIntoArchivedParent: a patch cannot move a project under an
// archived client or a task into an archived project (as create cannot), but
// an item already under an archived parent can still be patched in place.
func TestNoMoveIntoArchivedParent(t *testing.T) {
	e := newEnv(t)
	var gone, live model.Client
	e.must(201, "POST", "/api/clients", map[string]any{"code": "GONE", "name": "Gone"}, &gone)
	e.must(201, "POST", "/api/clients", map[string]any{"code": "LIVE", "name": "Live"}, &live)
	var under, free model.Project
	e.must(201, "POST", "/api/projects", map[string]any{"client_id": gone.ID, "code": "UNDER", "name": "Under"}, &under)
	e.must(201, "POST", "/api/projects", map[string]any{"client_id": live.ID, "code": "FREE", "name": "Free"}, &free)
	var inUnder, inFree model.Task
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": under.ID, "code": "A", "name": "A"}, &inUnder)
	e.must(201, "POST", "/api/tasks", map[string]any{"project_id": free.ID, "code": "B", "name": "B"}, &inFree)
	e.must(204, "DELETE", "/api/clients/"+gone.ID, nil, nil)
	e.must(204, "DELETE", "/api/projects/"+under.ID, nil, nil)

	e.must(422, "PATCH", "/api/projects/"+free.ID, map[string]any{"client_id": gone.ID}, nil)
	e.must(422, "PATCH", "/api/tasks/"+inFree.ID, map[string]any{"project_id": under.ID}, nil)
	// Unchanged parents (sent as the edit dialog sends them) are fine.
	e.must(200, "PATCH", "/api/projects/"+under.ID, map[string]any{"client_id": gone.ID, "name": "Under, renamed"}, nil)
	e.must(200, "PATCH", "/api/tasks/"+inUnder.ID, map[string]any{"project_id": under.ID, "name": "A, renamed"}, nil)
	// Moving out of an archived client works, and so does moving to an active one.
	e.must(200, "PATCH", "/api/projects/"+free.ID, map[string]any{"client_id": live.ID, "name": "Free, renamed"}, nil)
	e.must(200, "PATCH", "/api/projects/"+under.ID, map[string]any{"client_id": live.ID}, nil)
}

// archivedByID maps every client, project and task id to its archived flag.
func (e *env) archivedByID() map[string]bool {
	e.t.Helper()
	out := map[string]bool{}
	for _, kind := range []string{"clients", "projects", "tasks"} {
		var xs []struct {
			ID       string `json:"id"`
			Archived bool   `json:"archived"`
		}
		e.must(200, "GET", "/api/"+kind+"?include_archived=true", nil, &xs)
		for _, x := range xs {
			out[x.ID] = x.Archived
		}
	}
	return out
}

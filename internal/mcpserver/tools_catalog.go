package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/model"
)

// Tools 7 and 20–25 (docs/MCP-PLAN.md §5.3): "Remember this"
// (suggest_rule, create_rule), rule edits (update_rule), catalog writes
// (create_project, update_project, archive_project) and day approval
// (set_day_status, the one tier G tool).
//
// Catalog and rule writes are tier C: they append catalog and rule events
// that undo does not reverse (decision 10); a compensating edit does, and
// archive_project restore reverses an archive. They return no
// correlation_id for that reason. Rule deletion is left out (decision 7):
// update_rule enabled:false disables a rule reversibly.

func init() { registrars = append(registrars, (*Server).registerCatalogTools) }

func (s *Server) registerCatalogTools(srv *mcp.Server) {
	addTool(s, srv, toolSpec{name: "suggest_rule", title: "Suggest a rule (Remember this)", tier: tierR,
		description: "Step 1 of \"Remember this\": drafts an attribution rule from the evidence under one entry or suggestion. " +
			"The coding-agent activity (Claude Code, Codex) that overlaps it most gives a repo rule (or a dir rule outside git); otherwise the counted meeting that overlaps it most " +
			"gives a calendar title rule. The rule maps to the item's own project unless project is given. Nothing is saved: show the user the draft, " +
			"and only after they confirm pass create_rule_args to create_rule. duplicate_of means an identical rule already exists."},
		s.suggestRule)
	addTool(s, srv, toolSpec{name: "create_rule", title: "Create a rule", tier: tierC,
		description: "Step 2 of \"Remember this\": saves an attribution rule (evidence → project) that the engine applies to every day. " +
			"Create it only after the user confirmed it. To try a rule first, create it with enabled false and test_on a past date, show the user the matches, " +
			"then enable it with update_rule. A dir rule that also covers known repos, the home directory or / can only be created disabled. " +
			"Undo does not reverse this; disable the rule with update_rule instead."},
		s.createRule)
	addTool(s, srv, toolSpec{name: "update_rule", title: "Update a rule", tier: tierC, idempotent: true,
		description: "Changes one rule: enable or disable it, change its priority, its match or its target. Fields left out keep their value. " +
			"Rules cannot be deleted here; disable one with enabled false. The result lists ties (enabled rules of the same priority)."},
		s.updateRule)
	addTool(s, srv, toolSpec{name: "create_project", title: "Create a client, project or task", tier: tierC,
		description: "Adds a client, a project (optionally under a client) or a task (under a project) to the catalog. " +
			"Undo does not reverse this; archive_project hides an item again."},
		s.createProject)
	addTool(s, srv, toolSpec{name: "update_project", title: "Update a client, project or task", tier: tierC,
		description: "Renames or recodes a client, project or task, changes its billable default or external refs, or moves a project to another client. " +
			"Fields left out keep their value. Undo does not reverse this; make another update to change it back."},
		s.updateProject)
	addTool(s, srv, toolSpec{name: "archive_project", title: "Archive or unarchive", tier: tierC, idempotent: true,
		description: "Archives a client, project or task (it disappears from pickers and new rules; existing entries and rules keep it), " +
			"or with restore true makes an archived one active again. Confirm with the user before archiving. " +
			"Archiving an archived item, or restoring an active one, changes nothing."},
		s.archiveProject)
	addTool(s, srv, toolSpec{name: "set_day_status", title: "Approve or reopen a day", tier: tierG,
		description: "Approves a day (locks its timesheet as reviewed; export reads approved days only) or reopens an approved day. " +
			"Call it only when the user explicitly asked for that action in this conversation, never on your own initiative. " +
			"Approves the entries as they are at the time of the call: re-read the day with get_day and confirm with the user if anything changed since they reviewed it."},
		s.setDayStatus)
}

// hook runs the test hook at point (see Server.testHook); a no-op in
// production.
func (s *Server) hook(point string) {
	if s.testHook != nil {
		s.testHook(point)
	}
}

// userHome is the user's home directory ("" when unknown). The daemon runs
// on this machine as this user.
func userHome() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// ifMatch is the request header of a write conditional on etag.
func ifMatch(etag string) http.Header {
	if etag == "" {
		return nil
	}
	return http.Header{"If-Match": {etag}}
}

// --- shared: rules and repos ------------------------------------------------

// ruleState returns the rules, the repos and the catalog that name them.
func (s *Server) ruleState(ctx context.Context) ([]model.Rule, []repoDoc, *catalog, error) {
	var rules []model.Rule
	if err := s.conn.get(ctx, "/api/rules", &rules); err != nil {
		return nil, nil, nil, err
	}
	var repos []repoDoc
	if err := s.conn.get(ctx, "/api/repos", &repos); err != nil {
		return nil, nil, nil, err
	}
	cat, err := s.catalog(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	return rules, repos, cat, nil
}

// shapedRule is rule id as list_rules shows it (named, with its ties).
func (s *Server) shapedRule(ctx context.Context, id string) (ruleOut, error) {
	rules, repos, cat, err := s.ruleState(ctx)
	if err != nil {
		return ruleOut{}, err
	}
	for _, r := range shapeRules(rules, repos, cat).Rules {
		if r.ID == id {
			return r, nil
		}
	}
	return ruleOut{}, errorf("rule " + id + " is gone")
}

// resolveRepo resolves a repo input: an id, or a name compared
// case-insensitively. An unknown value is returned unchanged, so the API
// refuses it with its own text.
func (s *Server) resolveRepo(ctx context.Context, field, in string) (string, error) {
	in = strings.TrimSpace(in)
	var repos []repoDoc
	if err := s.conn.get(ctx, "/api/repos", &repos); err != nil {
		return "", err
	}
	var hits []repoDoc
	for _, r := range repos {
		if r.ID == in {
			return r.ID, nil
		}
		if strings.EqualFold(r.Name, in) {
			hits = append(hits, r)
		}
	}
	switch len(hits) {
	case 0:
		return in, nil
	case 1:
		return hits[0].ID, nil
	}
	var b strings.Builder
	for _, r := range hits {
		fmt.Fprintf(&b, "\n- id %s, name %q, root %s", r.ID, r.Name, r.Root)
	}
	return "", errorf(fmt.Sprintf("%s %q names more than one repo; use one of these ids:%s", field, in, b.String()))
}

// matchIn is a rule's match as tools take it.
type matchIn struct {
	Kind  string `json:"kind" jsonschema:"repo, dir, branch_regex, path_glob, calendar_title_regex or calendar_organizer"`
	Value string `json:"value" jsonschema:"repo: a repo id or name (list_rules lists repos); dir: an absolute directory (a leading ~/ is expanded), matching all activity at or below it, repos included; branch_regex and calendar_title_regex: a Go regular expression; path_glob: a slash-separated glob of touched files; calendar_organizer: an organizer e-mail"`
	Repo  string `json:"repo,omitempty" jsonschema:"branch_regex and path_glob only: limit the rule to this repo (id or name)"`
}

// ruleMatch resolves the repo references of m.
func (s *Server) ruleMatch(ctx context.Context, m matchIn) (model.RuleMatch, error) {
	out := model.RuleMatch{Kind: model.RuleMatchKind(strings.TrimSpace(m.Kind)), Value: m.Value}
	var err error
	if out.Kind == model.MatchRepo {
		if out.Value, err = s.resolveRepo(ctx, "match.value", m.Value); err != nil {
			return out, err
		}
	}
	if out.Kind == model.MatchDir {
		if out.Value, err = dirValue(m.Value); err != nil {
			return out, err
		}
	}
	if strings.TrimSpace(m.Repo) != "" {
		if out.RepoID, err = s.resolveRepo(ctx, "match.repo", m.Repo); err != nil {
			return out, err
		}
	}
	return out, nil
}

// dirValue is the value a dir rule is stored with: "~" and "~/…" expanded
// to the home directory (the engine never expands them, so a literal ~
// would match nothing), then cleaned and slash-separated like the
// engine's dir: keys. A relative value is refused. So the stored value is
// the one the broad-rule guard judged.
func dirValue(v string) (string, error) {
	d := strings.TrimSpace(v)
	if d == "" {
		return v, nil // the API refuses an empty value with its own text
	}
	if x, ok := expandHome(d, userHome()); ok {
		d = x
	} else if d == "~" || strings.HasPrefix(d, "~/") {
		return "", errorf(fmt.Sprintf("match.value %q starts with ~ but the home directory is unknown; give an absolute path", v))
	}
	if !filepath.IsAbs(d) && !path.IsAbs(filepath.ToSlash(d)) {
		return "", errorf(fmt.Sprintf("match.value %q is not an absolute directory; give a full path such as /Users/me/notes (a leading ~/ is expanded)", v))
	}
	return slashClean(d), nil
}

// broadDirRefusal is the refusal of a change that would leave a broad dir
// rule enabled before anyone saw what it matches.
func broadDirRefusal(reach dirReach, what string) error {
	return errorf(reach.describe() + ". " + what + " Create or change it with enabled false (test_on shows what it matches), " +
		"check the matches with the user, then enable it with update_rule enabled:true.")
}

// target resolves a rule's project and optional task.
func (s *Server) target(ctx context.Context, project, task string) (model.Project, string, error) {
	p, err := s.resolveProject(ctx, project)
	if err != nil {
		return p, "", err
	}
	if strings.TrimSpace(task) == "" {
		return p, "", nil
	}
	t, err := s.resolveTask(ctx, p, task)
	return p, t.ID, err
}

// ruleBody is the createRule and updateRule request body.
type ruleBody struct {
	Priority int             `json:"priority"`
	Enabled  bool            `json:"enabled"`
	Match    model.RuleMatch `json:"match"`
	Then     model.RuleThen  `json:"then"`
}

// --- suggest_rule (7) -------------------------------------------------------

type suggestRuleIn struct {
	Date         string `json:"date" jsonschema:"Local day of the item, YYYY-MM-DD"`
	EntryID      string `json:"entry_id,omitempty" jsonschema:"An entry id from get_day (give this or suggestion_id)"`
	SuggestionID string `json:"suggestion_id,omitempty" jsonschema:"A suggestion id from get_day (give this or entry_id)"`
	Project      string `json:"project,omitempty" jsonschema:"Project id or code the rule maps to (default: the item's own project)"`
	Task         string `json:"task,omitempty" jsonschema:"Task id or code within that project (default: the item's own task when project is left out)"`
}

type draftRuleOut struct {
	Match    ruleMatchOut `json:"match"`
	Then     ruleThenOut  `json:"then"`
	Priority int          `json:"priority"`
	Enabled  bool         `json:"enabled"`
}

type basedOnOut struct {
	Kind    string `json:"kind"`
	LaneKey string `json:"lane_key,omitempty"`
	Label   string `json:"label"`
	Start   string `json:"start"`
	End     string `json:"end"`
	Minutes int64  `json:"minutes"`
}

type suggestRuleOut struct {
	Rule    draftRuleOut `json:"rule"`
	BasedOn basedOnOut   `json:"based_on"`
	// DuplicateOf is the existing rule with the same match and priority:
	// create_rule would refuse the draft.
	DuplicateOf *ruleOut `json:"duplicate_of,omitempty"`
	// CreateRuleArgs are create_rule's arguments for the draft.
	CreateRuleArgs map[string]any `json:"create_rule_args"`
	// Warning explains a draft that create_rule_args create disabled with a
	// test (a dir rule that also matches repos, the home directory or /).
	Warning string `json:"warning,omitempty"`
}

func (s *Server) suggestRule(ctx context.Context, in suggestRuleIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	entryID, sugID := strings.TrimSpace(in.EntryID), strings.TrimSpace(in.SuggestionID)
	if (entryID == "") == (sugID == "") {
		return nil, errorf("give exactly one of entry_id and suggestion_id (get_day lists them)")
	}
	var dm model.DayModel
	if err := s.conn.get(ctx, "/api/days/"+date.String(), &dm); err != nil {
		return nil, err
	}
	var start, end time.Time
	var key model.ProjectKey
	found := false
	if entryID != "" {
		for _, e := range dm.Entries {
			if e.ID == entryID {
				start, end, key, found = e.Start, e.End, model.ProjectKey{ProjectID: e.ProjectID, TaskID: e.TaskID}, true
			}
		}
		if !found {
			return nil, errorf(fmt.Sprintf("%s has no entry %s; get_day lists the entries", date, entryID))
		}
	} else {
		for _, p := range dm.Proposals {
			if p.ID == sugID {
				start, end, key, found = p.Start, p.End, p.Key, true
			}
		}
		if !found {
			return nil, errorf(fmt.Sprintf("%s has no suggestion %s (suggestion ids change when the day's evidence does); call get_day again", date, sugID))
		}
	}
	projectID, taskID := key.ProjectID, key.TaskID
	switch {
	case strings.TrimSpace(in.Project) != "":
		p, t, err := s.target(ctx, in.Project, in.Task)
		if err != nil {
			return nil, err
		}
		projectID, taskID = p.ID, t
	case projectID == "":
		return nil, errorf("the item has no project; give project (list_projects lists them)")
	case strings.TrimSpace(in.Task) != "":
		cat, err := s.catalog(ctx)
		if err != nil {
			return nil, err
		}
		t, err := s.resolveTask(ctx, cat.projects[projectID], in.Task)
		if err != nil {
			return nil, err
		}
		taskID = t.ID
	}
	ev, ok := ruleFrom(dm, start, end)
	if !ok {
		return nil, errorf(errNoEvidence)
	}
	rules, repos, cat, err := s.ruleState(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := loadZone(dm.Timezone)
	if err != nil {
		return nil, err
	}
	m := ruleMatchOut{Kind: string(ev.match.Kind), Value: ev.match.Value}
	if ev.match.Kind == model.MatchRepo {
		m.RepoID = ev.match.Value
		for _, r := range repos {
			if r.ID == ev.match.Value {
				m.RepoName = r.Name
			}
		}
	}
	out := suggestRuleOut{
		Rule: draftRuleOut{Match: m, Then: ruleThenOut{Project: cat.projectRef(projectID), Task: cat.taskRef(taskID)},
			Priority: ev.priority, Enabled: true},
		BasedOn: basedOnOut{Kind: ev.kind, LaneKey: ev.laneKey, Label: ev.label, Start: fmtTime(ev.start, loc), End: fmtTime(ev.end, loc),
			Minutes: minutesOf(int64(ev.overlap.Round(time.Second) / time.Second))},
		CreateRuleArgs: map[string]any{"match": map[string]any{"kind": string(ev.match.Kind), "value": ev.match.Value},
			"project": projectID, "priority": ev.priority},
	}
	if taskID != "" {
		out.CreateRuleArgs["task"] = taskID
	}
	if ev.match.Kind == model.MatchDir {
		if reach := reachOf(ev.match.Value, repos, userHome()); reach.broad() {
			out.Rule.Enabled = false
			out.CreateRuleArgs["enabled"] = false
			out.CreateRuleArgs["test_on"] = date.String()
			out.Warning = reach.describe() + ". So create_rule_args create it disabled and test it on " + date.String() +
				": show the user the matches, and enable it with update_rule enabled:true only if they agree."
		}
	}
	if dup, ok := duplicateRule(rules, ev.match, ev.priority); ok {
		for _, r := range shapeRules(rules, repos, cat).Rules {
			if r.ID == dup.ID {
				out.DuplicateOf = &r
			}
		}
	}
	return out, nil
}

// --- create_rule (22) -------------------------------------------------------

type createRuleIn struct {
	Match               matchIn `json:"match" jsonschema:"What the rule matches"`
	Project             string  `json:"project" jsonschema:"Project id or code the matching time goes to"`
	Task                string  `json:"task,omitempty" jsonschema:"Task id or code within that project"`
	Billable            *bool   `json:"billable,omitempty" jsonschema:"Override the project's billable default"`
	DescriptionTemplate string  `json:"description_template,omitempty" jsonschema:"Entry description template, e.g. {branch} or {top_paths}"`
	Priority            int     `json:"priority,omitempty" jsonschema:"Higher wins; 0 or left out: the kind's default (100 for activity, 110 for meetings)"`
	Enabled             *bool   `json:"enabled,omitempty" jsonschema:"Default true; false saves a draft that test_on and test_rule can still test"`
	TestOn              string  `json:"test_on,omitempty" jsonschema:"A past local day, YYYY-MM-DD: also report what the rule maps on it, as test_rule does"`
}

type ruleWriteOut struct {
	Rule ruleOut `json:"rule"`
	// Warning says what else an enabled broad dir rule matches.
	Warning string `json:"warning,omitempty"`
	// Test is test_rule's result when test_on was given.
	Test any `json:"test,omitempty"`
	// TestError is why the test failed (the rule was saved anyway).
	TestError string `json:"test_error,omitempty"`
}

func (s *Server) createRule(ctx context.Context, in createRuleIn) (any, error) {
	var testOn model.LocalDate
	if strings.TrimSpace(in.TestOn) != "" {
		d, err := parseDate("test_on", in.TestOn)
		if err != nil {
			return nil, err
		}
		testOn = d
	}
	m, err := s.ruleMatch(ctx, in.Match)
	if err != nil {
		return nil, err
	}
	enabled := in.Enabled == nil || *in.Enabled
	if m.Kind == model.MatchDir && enabled {
		// A broad dir rule is only ever created disabled (see dirReach); a
		// test_on alongside would show its matches after it went live.
		reach, err := s.dirReach(ctx, m.Value)
		if err != nil {
			return nil, err
		}
		if reach.broad() {
			return nil, broadDirRefusal(reach, "So create_rule makes it only as a disabled draft.")
		}
	}
	p, taskID, err := s.target(ctx, in.Project, in.Task)
	if err != nil {
		return nil, err
	}
	body := ruleBody{Priority: in.Priority, Enabled: enabled, Match: m,
		Then: model.RuleThen{ProjectID: p.ID, TaskID: taskID, Billable: in.Billable, DescriptionTemplate: in.DescriptionTemplate}}
	var created model.Rule
	if _, err := s.conn.do(ctx, http.MethodPost, "/api/rules", nil, body, &created); err != nil {
		return nil, err
	}
	out, err := s.ruleResult(ctx, created.ID, testOn)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ruleResult is the output of a rule write: the rule as list_rules shows it
// and, when date is set, its test on that day.
func (s *Server) ruleResult(ctx context.Context, id string, date model.LocalDate) (ruleWriteOut, error) {
	r, err := s.shapedRule(ctx, id)
	if err != nil {
		return ruleWriteOut{}, err
	}
	out := ruleWriteOut{Rule: r}
	if !date.IsZero() {
		t, err := s.testRule(ctx, testRuleIn{RuleID: id, Date: date.String()})
		if err != nil {
			out.TestError = toolError(err).Error()
		} else {
			out.Test = t
		}
	}
	return out, nil
}

// --- update_rule (23) -------------------------------------------------------

type updateRuleIn struct {
	RuleID              string   `json:"rule_id" jsonschema:"Rule id from list_rules"`
	Enabled             *bool    `json:"enabled,omitempty" jsonschema:"false disables the rule (the way to retire one), true enables it"`
	Priority            *int     `json:"priority,omitempty" jsonschema:"New priority (higher wins); 0: the kind's default"`
	Match               *matchIn `json:"match,omitempty" jsonschema:"Replaces the whole match"`
	Project             string   `json:"project,omitempty" jsonschema:"New target project (id or code); its task is cleared unless task is given"`
	Task                *string  `json:"task,omitempty" jsonschema:"New task (id or code) within the target project; empty clears it"`
	Billable            *bool    `json:"billable,omitempty" jsonschema:"Override the project's billable default"`
	DescriptionTemplate *string  `json:"description_template,omitempty" jsonschema:"New description template; empty clears it"`
	TestOn              string   `json:"test_on,omitempty" jsonschema:"A past local day, YYYY-MM-DD: also report what the rule maps on it, as test_rule does"`
}

func (s *Server) updateRule(ctx context.Context, in updateRuleIn) (any, error) {
	id := strings.TrimSpace(in.RuleID)
	if id == "" {
		return nil, errorf("rule_id is empty; list_rules lists the rule ids")
	}
	if in.Enabled == nil && in.Priority == nil && in.Match == nil && in.Project == "" && in.Task == nil && in.Billable == nil &&
		in.DescriptionTemplate == nil {
		return nil, errorf("nothing to change; give at least one of enabled, priority, match, project, task, billable, description_template")
	}
	var testOn model.LocalDate
	if strings.TrimSpace(in.TestOn) != "" {
		d, err := parseDate("test_on", in.TestOn)
		if err != nil {
			return nil, err
		}
		testOn = d
	}
	var cur model.Rule
	hdr, err := s.conn.do(ctx, http.MethodGet, "/api/rules/"+pathEscape(id), nil, nil, &cur)
	if err != nil {
		return nil, err
	}
	body := ruleBody{Priority: cur.Priority, Enabled: cur.Enabled, Match: cur.Match, Then: cur.Then}
	if in.Enabled != nil {
		body.Enabled = *in.Enabled
	}
	if in.Priority != nil {
		body.Priority = *in.Priority
	}
	if in.Match != nil {
		if body.Match, err = s.ruleMatch(ctx, *in.Match); err != nil {
			return nil, err
		}
	}
	switch {
	case strings.TrimSpace(in.Project) != "":
		task := ""
		if in.Task != nil {
			task = *in.Task
		}
		p, t, err := s.target(ctx, in.Project, task)
		if err != nil {
			return nil, err
		}
		body.Then.ProjectID, body.Then.TaskID = p.ID, t
	case in.Task != nil && strings.TrimSpace(*in.Task) == "":
		body.Then.TaskID = ""
	case in.Task != nil:
		cat, err := s.catalog(ctx)
		if err != nil {
			return nil, err
		}
		p, ok := cat.projects[cur.Then.ProjectID]
		if !ok {
			return nil, errorf("the rule's project is unknown; give project as well")
		}
		t, err := s.resolveTask(ctx, p, *in.Task)
		if err != nil {
			return nil, err
		}
		body.Then.TaskID = t.ID
	}
	if in.Billable != nil {
		body.Then.Billable = in.Billable
	}
	if in.DescriptionTemplate != nil {
		body.Then.DescriptionTemplate = *in.DescriptionTemplate
	}
	// Broad dir rules (see dirReach): a changed match may not go live in
	// the same call; enabling a disabled one (the last step of the tested
	// draft flow) goes through with a warning.
	warning := ""
	if body.Match.Kind == model.MatchDir && body.Enabled {
		reach, err := s.dirReach(ctx, body.Match.Value)
		if err != nil {
			return nil, err
		}
		switch {
		case !reach.broad():
		case body.Match != cur.Match:
			return nil, broadDirRefusal(reach, "So update_rule does not change an enabled rule's match to it.")
		case !cur.Enabled:
			warning = reach.describe() + ". The rule is now enabled; disable it with update_rule enabled:false if the day's mapping looks wrong."
		}
	}
	s.hook("update_rule.before_write")
	if _, err := s.conn.do(ctx, http.MethodPatch, "/api/rules/"+pathEscape(id), ifMatch(hdr.Get("ETag")), body, nil); err != nil {
		if statusOf(err) == http.StatusConflict && strings.Contains(toolError(err).Error(), "changed since you loaded it") {
			return nil, errorf(toolError(err).Error() + "\nthe rule changed meanwhile; call list_rules again")
		}
		return nil, err
	}
	out, err := s.ruleResult(ctx, id, testOn)
	if err != nil {
		return nil, err
	}
	out.Warning = warning
	return out, nil
}

// dirReach is the reach of a dir rule on dir among the known repos.
func (s *Server) dirReach(ctx context.Context, dir string) (dirReach, error) {
	var repos []repoDoc
	if err := s.conn.get(ctx, "/api/repos", &repos); err != nil {
		return dirReach{}, err
	}
	return reachOf(dir, repos, userHome()), nil
}

// --- catalog items ------------------------------------------------------------

// itemKind is a catalog item kind: client, project or task.
type itemKind string

const (
	kindClient  itemKind = "client"
	kindProject itemKind = "project"
	kindTask    itemKind = "task"
)

func parseKind(s string) (itemKind, error) {
	switch k := itemKind(strings.ToLower(strings.TrimSpace(s))); k {
	case "":
		return kindProject, nil
	case kindClient, kindProject, kindTask:
		return k, nil
	}
	return "", errorf(fmt.Sprintf("kind %q is not client, project or task", s))
}

// apiPath is the collection path of kind.
func (k itemKind) apiPath() string { return "/api/" + string(k) + "s" }

// item is a client, project or task.
type item struct {
	kind            itemKind
	id, code, name  string
	parentID        string
	billableDefault bool
	externalRefs    map[string]string
	archived        bool
}

func (c *catalog) items(k itemKind) []item {
	var out []item
	switch k {
	case kindClient:
		for _, x := range c.Clients {
			out = append(out, item{kind: k, id: x.ID, code: x.Code, name: x.Name, billableDefault: x.BillableDefault, externalRefs: x.ExternalRefs, archived: x.Archived})
		}
	case kindProject:
		for _, x := range c.Projects {
			out = append(out, item{kind: k, id: x.ID, code: x.Code, name: x.Name, parentID: x.ClientID, billableDefault: x.BillableDefault,
				externalRefs: x.ExternalRefs, archived: x.Archived})
		}
	case kindTask:
		for _, x := range c.Tasks {
			out = append(out, item{kind: k, id: x.ID, code: x.Code, name: x.Name, parentID: x.ProjectID, billableDefault: x.BillableDefault,
				externalRefs: x.ExternalRefs, archived: x.Archived})
		}
	}
	return out
}

// parentLabel names an item's client (project) or project (task).
func (c *catalog) parentLabel(it item) string {
	switch it.kind {
	case kindProject:
		if cl, ok := c.clients[it.parentID]; ok {
			return ", client " + cl.Code
		}
	case kindTask:
		if p, ok := c.projects[it.parentID]; ok {
			return ", project " + p.Code
		}
	}
	return ""
}

func (c *catalog) itemCandidates(its []item) string {
	its = slices.Clone(its)
	slices.SortFunc(its, func(a, b item) int { return cmp.Or(cmp.Compare(a.code, b.code), cmp.Compare(a.id, b.id)) })
	var b strings.Builder
	for i, it := range its {
		if i == candidateLimit {
			fmt.Fprintf(&b, "\n… and %d more (list_projects include_archived lists them all)", len(its)-i)
			break
		}
		state := ""
		if it.archived {
			state = ", archived"
		}
		fmt.Fprintf(&b, "\n- id %s, code %s, name %q%s%s", it.id, it.code, it.name, c.parentLabel(it), state)
	}
	if len(its) == 0 {
		b.WriteString("\n(none)")
	}
	return b.String()
}

// resolveItem resolves an item input of kind (an id or a code, compared
// case-insensitively) among active and archived items; for a task, within
// project when given. When the input matches several items, those whose
// archived state is preferArchived win (an archive acts on an active item,
// a restore on an archived one, an update on an active one). A miss is
// retried once on a fresh catalog.
func (s *Server) resolveItem(ctx context.Context, k itemKind, in, project string, preferArchived bool) (item, error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return item{}, errorf(fmt.Sprintf("item is empty; give the %s's id or code (list_projects lists them)", k))
	}
	if strings.TrimSpace(project) != "" && k != kindTask {
		return item{}, errorf("project only narrows a task lookup; leave it out for a " + string(k))
	}
	for fresh := false; ; fresh = true {
		cat, err := s.catalog(ctx)
		if err != nil {
			return item{}, err
		}
		scope := ""
		if k == kindTask && strings.TrimSpace(project) != "" {
			p, err := s.anyProject(cat, project)
			if err != nil {
				return item{}, err
			}
			scope = p.id
		}
		var all, hits []item
		for _, it := range cat.items(k) {
			if scope != "" && it.parentID != scope {
				continue
			}
			all = append(all, it)
			if strings.EqualFold(it.id, in) || strings.EqualFold(it.code, in) {
				hits = append(hits, it)
			}
		}
		if len(hits) > 1 {
			var pref []item
			for _, it := range hits {
				if it.archived == preferArchived {
					pref = append(pref, it)
				}
			}
			if len(pref) > 0 {
				hits = pref
			}
		}
		switch {
		case len(hits) == 1:
			return hits[0], nil
		case len(hits) > 1:
			hint := ""
			if k == kindTask && scope == "" {
				hint = " (or give project)"
			}
			return item{}, errorf(fmt.Sprintf("%s %q is ambiguous; use one of these ids%s:%s", k, in, hint, cat.itemCandidates(hits)))
		case !fresh:
			s.catalogCache.reset()
			continue
		}
		return item{}, errorf(fmt.Sprintf("no %s has the id or code %q; %ss:%s", k, in, k, cat.itemCandidates(all)))
	}
}

// anyProject resolves a project among active and archived ones (active
// preferred), for scoping a task lookup.
func (s *Server) anyProject(cat *catalog, in string) (item, error) {
	in = strings.TrimSpace(in)
	var hits, active []item
	for _, it := range cat.items(kindProject) {
		if strings.EqualFold(it.id, in) || strings.EqualFold(it.code, in) {
			hits = append(hits, it)
			if !it.archived {
				active = append(active, it)
			}
		}
	}
	if len(hits) > 1 && len(active) > 0 {
		hits = active
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return item{}, errorf(fmt.Sprintf("no project has the id or code %q (list_projects lists them)", in))
	}
	return item{}, errorf(fmt.Sprintf("project %q is ambiguous; use one of these ids:%s", in, cat.itemCandidates(hits)))
}

// resolveClient resolves a client input among active clients.
func (s *Server) resolveClient(ctx context.Context, in string) (model.Client, error) {
	in = strings.TrimSpace(in)
	for fresh := false; ; fresh = true {
		cat, err := s.catalog(ctx)
		if err != nil {
			return model.Client{}, err
		}
		var active, hits []item
		for _, it := range cat.items(kindClient) {
			if it.archived {
				continue
			}
			active = append(active, it)
			if strings.EqualFold(it.id, in) || strings.EqualFold(it.code, in) {
				hits = append(hits, it)
			}
		}
		switch {
		case len(hits) == 1:
			return cat.clients[hits[0].id], nil
		case len(hits) > 1:
			return model.Client{}, errorf(fmt.Sprintf("client %q is ambiguous; use one of these ids:%s", in, cat.itemCandidates(hits)))
		case !fresh:
			s.catalogCache.reset()
			continue
		}
		return model.Client{}, errorf(fmt.Sprintf("no active client has the id or code %q; active clients:%s", in, cat.itemCandidates(active)))
	}
}

// itemOut is a catalog write's result.
type itemOut struct {
	Kind            string            `json:"kind"`
	ID              string            `json:"id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	Client          *ref              `json:"client,omitempty"`
	Project         *ref              `json:"project,omitempty"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
	// Changed is false when archive_project found the item already in the
	// requested state.
	Changed *bool `json:"changed,omitempty"`
}

// itemDoc decodes any of model.Client, model.Project and model.Task.
type itemDoc struct {
	ID              string            `json:"id"`
	ClientID        string            `json:"client_id"`
	ProjectID       string            `json:"project_id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
}

// shapeItem names d's parent. Callers reset the catalog cache after their
// write; catalogCovering reloads it once more if the parent is unknown.
func (s *Server) shapeItem(ctx context.Context, k itemKind, d itemDoc) (itemOut, error) {
	cat, err := s.catalogCovering(ctx, d.ClientID, d.ProjectID)
	if err != nil {
		return itemOut{}, err
	}
	out := itemOut{Kind: string(k), ID: d.ID, Code: d.Code, Name: d.Name, BillableDefault: d.BillableDefault,
		ExternalRefs: nonNilMap(d.ExternalRefs), Archived: d.Archived}
	switch k {
	case kindProject:
		if cl, ok := cat.clients[d.ClientID]; ok {
			out.Client = &ref{ID: cl.ID, Code: cl.Code, Name: cl.Name}
		}
	case kindTask:
		out.Project = cat.projectRef(d.ProjectID)
	}
	return out, nil
}

// --- create_project (20) ----------------------------------------------------

type createProjectIn struct {
	Kind            string            `json:"kind,omitempty" jsonschema:"client, project (default) or task"`
	Code            string            `json:"code" jsonschema:"Short unique code, e.g. ACME-API"`
	Name            string            `json:"name" jsonschema:"Display name"`
	Client          string            `json:"client,omitempty" jsonschema:"project only: the client (id or code) it belongs to"`
	Project         string            `json:"project,omitempty" jsonschema:"task only, required: the project (id or code) it belongs to"`
	BillableDefault *bool             `json:"billable_default,omitempty" jsonschema:"Whether time on it is billable by default (default: true for projects and tasks, false for clients)"`
	ExternalRefs    map[string]string `json:"external_refs,omitempty" jsonschema:"Ids in other systems, by exporter name, e.g. {\"bizinta\": \"123\"}"`
}

func (s *Server) createProject(ctx context.Context, in createProjectIn) (any, error) {
	k, err := parseKind(in.Kind)
	if err != nil {
		return nil, err
	}
	if in.Client != "" && k != kindProject {
		return nil, errorf("client only applies to a project")
	}
	if in.Project != "" && k != kindTask {
		return nil, errorf("project only applies to a task")
	}
	body := map[string]any{"code": in.Code, "name": in.Name, "billable_default": k != kindClient}
	if in.BillableDefault != nil {
		body["billable_default"] = *in.BillableDefault
	}
	if in.ExternalRefs != nil {
		body["external_refs"] = in.ExternalRefs
	}
	switch k {
	case kindProject:
		if strings.TrimSpace(in.Client) != "" {
			c, err := s.resolveClient(ctx, in.Client)
			if err != nil {
				return nil, err
			}
			body["client_id"] = c.ID
		}
	case kindTask:
		if strings.TrimSpace(in.Project) == "" {
			return nil, errorf("a task needs project (id or code)")
		}
		p, err := s.resolveProject(ctx, in.Project)
		if err != nil {
			return nil, err
		}
		body["project_id"] = p.ID
	}
	var d itemDoc
	_, err = s.conn.do(ctx, http.MethodPost, k.apiPath(), nil, body, &d)
	s.catalogCache.reset()
	if err != nil {
		return nil, err
	}
	return s.shapeItem(ctx, k, d)
}

// --- update_project (21) ----------------------------------------------------

type updateProjectIn struct {
	Kind            string             `json:"kind,omitempty" jsonschema:"client, project (default) or task"`
	Item            string             `json:"item" jsonschema:"The id or current code of the item to change"`
	Project         string             `json:"project,omitempty" jsonschema:"task only: the project (id or code) to find the task code in"`
	Name            *string            `json:"name,omitempty" jsonschema:"New name"`
	Code            *string            `json:"code,omitempty" jsonschema:"New code"`
	BillableDefault *bool              `json:"billable_default,omitempty" jsonschema:"New billable default"`
	Client          *string            `json:"client,omitempty" jsonschema:"project only: move it to this client (id or code); empty removes the client"`
	ExternalRefs    *map[string]string `json:"external_refs,omitempty" jsonschema:"Replaces the whole map of ids in other systems; {} clears it"`
}

func (s *Server) updateProject(ctx context.Context, in updateProjectIn) (any, error) {
	k, err := parseKind(in.Kind)
	if err != nil {
		return nil, err
	}
	if in.Client != nil && k != kindProject {
		return nil, errorf("client only applies to a project")
	}
	if in.Name == nil && in.Code == nil && in.BillableDefault == nil && in.Client == nil && in.ExternalRefs == nil {
		return nil, errorf("nothing to change; give at least one of name, code, billable_default, client, external_refs")
	}
	it, err := s.resolveItem(ctx, k, in.Item, in.Project, false)
	if err != nil {
		return nil, err
	}
	if it.archived {
		return nil, errorf(fmt.Sprintf("%s %s is archived; restore it first with archive_project restore:true", k, it.code))
	}
	body := map[string]any{}
	if in.Name != nil {
		body["name"] = *in.Name
	}
	if in.Code != nil {
		body["code"] = *in.Code
	}
	if in.BillableDefault != nil {
		body["billable_default"] = *in.BillableDefault
	}
	if in.ExternalRefs != nil {
		body["external_refs"] = nonNilMap(*in.ExternalRefs)
	}
	if in.Client != nil {
		body["client_id"] = ""
		if strings.TrimSpace(*in.Client) != "" {
			c, err := s.resolveClient(ctx, *in.Client)
			if err != nil {
				return nil, err
			}
			body["client_id"] = c.ID
		}
	}
	path := k.apiPath() + "/" + pathEscape(it.id)
	hdr, err := s.conn.do(ctx, http.MethodGet, path, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	s.hook("update_project.before_write")
	var d itemDoc
	_, err = s.conn.do(ctx, http.MethodPatch, path, ifMatch(hdr.Get("ETag")), body, &d)
	s.catalogCache.reset()
	if err != nil {
		return nil, err
	}
	return s.shapeItem(ctx, k, d)
}

// --- archive_project (25) ---------------------------------------------------

type archiveProjectIn struct {
	Kind    string `json:"kind,omitempty" jsonschema:"client, project (default) or task"`
	Item    string `json:"item" jsonschema:"The id or code of the item"`
	Project string `json:"project,omitempty" jsonschema:"task only: the project (id or code) to find the task code in"`
	Restore bool   `json:"restore,omitempty" jsonschema:"true unarchives (makes an archived item active again)"`
}

func (s *Server) archiveProject(ctx context.Context, in archiveProjectIn) (any, error) {
	k, err := parseKind(in.Kind)
	if err != nil {
		return nil, err
	}
	// A fresh catalog: changed compares the state before and after.
	s.catalogCache.reset()
	it, err := s.resolveItem(ctx, k, in.Item, in.Project, in.Restore)
	if err != nil {
		return nil, err
	}
	path := k.apiPath() + "/" + pathEscape(it.id)
	if in.Restore {
		_, err = s.conn.do(ctx, http.MethodPost, path+"/unarchive", nil, nil, nil)
	} else {
		_, err = s.conn.do(ctx, http.MethodDelete, path, nil, nil, nil)
	}
	s.catalogCache.reset()
	if err != nil {
		return nil, err
	}
	// Archive and unarchive answer 204: read the item back.
	var d itemDoc
	if err := s.conn.get(ctx, path, &d); err != nil {
		return nil, err
	}
	out, err := s.shapeItem(ctx, k, d)
	if err != nil {
		return nil, err
	}
	changed := it.archived != d.Archived
	out.Changed = &changed
	return out, nil
}

// --- set_day_status (24) ----------------------------------------------------

type setDayStatusIn struct {
	Date   string `json:"date" jsonschema:"Local day, YYYY-MM-DD"`
	Status string `json:"status" jsonschema:"approved (approve the day as it is now) or open (reopen an approved day)"`
}

type dayStatusOut struct {
	Date          string `json:"date"`
	Status        string `json:"status"`
	ApprovedAt    string `json:"approved_at,omitempty"`
	CorrelationID string `json:"correlation_id"`
}

// dayStatusDoc is the approveDay and reopenDay response.
type dayStatusDoc struct {
	Date          model.LocalDate `json:"date"`
	Status        string          `json:"status"`
	ApprovedAt    *time.Time      `json:"approved_at"`
	CorrelationID string          `json:"correlation_id"`
}

func (s *Server) setDayStatus(ctx context.Context, in setDayStatusIn) (any, error) {
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	var doc dayStatusDoc
	switch strings.TrimSpace(in.Status) {
	case "approved":
		// Approve the entries as they are now: the API refuses a stale
		// entries_hash, and between this read and the approve that can only
		// be a change made meanwhile.
		var dm model.DayModel
		if err := s.conn.get(ctx, "/api/days/"+date.String(), &dm); err != nil {
			return nil, err
		}
		if _, err := s.conn.do(ctx, http.MethodPost, "/api/days/"+date.String()+"/approve", nil,
			map[string]string{"entries_hash": dm.EntriesHash}, &doc); err != nil {
			return nil, err
		}
	case "open":
		if _, err := s.conn.do(ctx, http.MethodPost, "/api/days/"+date.String()+"/reopen", nil, nil, &doc); err != nil {
			return nil, err
		}
	default:
		return nil, errorf(fmt.Sprintf("status %q is not approved or open", in.Status))
	}
	out := dayStatusOut{Date: doc.Date.String(), Status: doc.Status, CorrelationID: doc.CorrelationID}
	if doc.ApprovedAt != nil {
		loc, err := s.dayZone(ctx, date)
		if err != nil {
			return nil, err
		}
		out.ApprovedAt = fmtTime(*doc.ApprovedAt, loc)
	}
	return out, nil
}

package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/model"
)

// Tier R tools 1–6 (docs/MCP-PLAN.md §5.3): status, get_day, get_week,
// list_projects, list_rules, test_rule. None of them appends an event.

func init() { registrars = append(registrars, (*Server).registerReadTools) }

func (s *Server) registerReadTools(srv *mcp.Server) {
	addTool(s, srv, toolSpec{name: "status", title: "tally status", tier: tierR, ungated: true,
		description: "Versions, time zone, today's date and ISO week, the snap grid, and whether MCP access is on. " +
			"Works even when MCP access is off. version_skew means this server is older or newer than the daemon: start a new Claude Code or Codex session."},
		s.status)
	addTool(s, srv, toolSpec{name: "get_day", title: "Get a day", tier: tierR,
		description: "One day of the timesheet: entries, suggestions (engine proposals, not yet on the timesheet; project null means it needs one), " +
			"gaps, gap marks, conflicts, totals, the review status and the count of unresolved items. " +
			"detail full adds meetings, coding-agent activity (Claude Code, Codex) per repo, branch and agent, commits and evidence refs."},
		s.getDay)
	addTool(s, srv, toolSpec{name: "get_week", title: "Get a week", tier: tierR,
		description: "An ISO week, Monday to Sunday: each day's status, entry minutes, unresolved count and per-project minutes, plus the week's totals."},
		s.getWeek)
	addTool(s, srv, toolSpec{name: "list_projects", title: "List projects", tier: tierR,
		description: "The catalog as a tree: clients with their projects and tasks, plus projects without a client. Ids and codes from here are what project and task inputs take."},
		s.listProjects)
	addTool(s, srv, toolSpec{name: "list_rules", title: "List rules", tier: tierR,
		description: "Attribution rules in evaluation order (highest priority first) with what they match and the project they map to, " +
			"ties (enabled rules of equal priority, a configuration error), and the known repos."},
		s.listRules)
	addTool(s, srv, toolSpec{name: "test_rule", title: "Test a rule", tier: tierR,
		description: "What one rule would map on a day, as if it were enabled: the matching evidence, the minutes, " +
			"each segment's winning rule and project, and the rules that shadow or tie with the tested rule."},
		s.testRule)
}

// --- status ---------------------------------------------------------------

type statusIn struct{}

type statusOut struct {
	TallyVersion  string `json:"tally_version"`
	ServerVersion string `json:"server_version"`
	VersionSkew   bool   `json:"version_skew"`
	Advice        string `json:"advice,omitempty"`
	Timezone      string `json:"timezone"`
	Today         string `json:"today"`
	ISOWeek       string `json:"iso_week"`
	GridMinutes   int    `json:"grid_minutes"`
	MCPEnabled    bool   `json:"mcp_enabled"`
}

func (s *Server) status(ctx context.Context, _ statusIn) (any, error) {
	h, err := s.conn.health(ctx)
	if err != nil {
		return nil, err
	}
	s.settingsCache.reset() // report (and gate on) the current switch
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	out := statusOut{TallyVersion: h.Version, ServerVersion: s.opts.Version, Timezone: st.ResolvedTimezone,
		GridMinutes: st.GridMinutes, MCPEnabled: st.MCP.Enabled}
	loc := time.Local
	if out.Timezone == "" {
		out.Timezone = st.Timezone
		out.Advice = "The system time zone has no IANA name, so days cannot be computed; ask the user to set the timezone setting in tally."
	} else if loc, err = loadZone(out.Timezone); err != nil {
		return nil, err
	}
	today := todayIn(s.now(), loc)
	out.Today, out.ISOWeek = today.String(), today.ISOWeekOf().String()
	if h.Version != "" && s.opts.Version != "" && h.Version != s.opts.Version {
		out.VersionSkew = true
		out.Advice = strings.TrimSpace(out.Advice + " This MCP server (" + s.opts.Version + ") differs from the daemon (" + h.Version +
			"), usually after an update: start a new Claude Code or Codex session to pick up the new server.")
	}
	return out, nil
}

// --- get_day --------------------------------------------------------------

type getDayIn struct {
	Date   string `json:"date,omitempty" jsonschema:"Local day, YYYY-MM-DD (default: today)"`
	Detail string `json:"detail,omitempty" jsonschema:"summary (default) or full; full adds meetings, coding-agent activity, commits and evidence refs"`
}

// fullCap caps the items full mode adds (meetings, agent activity, commits).
const fullCap = 200

type projectTotalOut struct {
	Project         *ref  `json:"project"`
	EntryMinutes    int64 `json:"entry_minutes"`
	ProposedMinutes int64 `json:"proposed_minutes"`
	BillableMinutes int64 `json:"billable_minutes"`
}

type totalsOut struct {
	EntryMinutes    int64             `json:"entry_minutes"`
	ProposedMinutes int64             `json:"proposed_minutes"`
	GapMinutes      int64             `json:"gap_minutes"`
	MarkedMinutes   int64             `json:"marked_minutes"`
	ByProject       []projectTotalOut `json:"by_project"`
}

type gapOut struct {
	Start   string `json:"start"`
	End     string `json:"end"`
	Minutes int64  `json:"minutes"`
}

type meetingOut struct {
	Title   string `json:"title"`
	Start   string `json:"start"`
	End     string `json:"end"`
	AllDay  bool   `json:"all_day,omitempty"`
	RSVP    string `json:"rsvp"`
	Status  string `json:"status"`
	Counted bool   `json:"counted"`
	Project *ref   `json:"project"`
	Task    *ref   `json:"task,omitempty"`
}

// agentOut is one lane's coding-agent activity on one branch with one
// agent (claude or codex).
type agentOut struct {
	LaneKey string `json:"lane_key"`
	Label   string `json:"label"`
	Branch  string `json:"branch,omitempty"`
	Agent   string `json:"agent"`
	Turns   int    `json:"turns"`
	Minutes int64  `json:"minutes"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

type commitOut struct {
	Repo    string `json:"repo"`
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	At      string `json:"at"`
}

type dayOut struct {
	Date           string          `json:"date"`
	Timezone       string          `json:"timezone"`
	Detail         string          `json:"detail"`
	Status         string          `json:"status"`
	ApprovedAt     string          `json:"approved_at,omitempty"`
	ReadyForReview bool            `json:"ready_for_review"`
	Totals         totalsOut       `json:"totals"`
	Unresolved     int             `json:"unresolved"`
	Entries        []entryOut      `json:"entries"`
	Suggestions    []suggestionOut `json:"suggestions"`
	Gaps           []gapOut        `json:"gaps"`
	GapMarks       []gapMarkOut    `json:"gap_marks"`
	Conflicts      []conflictOut   `json:"conflicts"`
	// Dismissed and ignored ids, for dismiss_suggestions restore and
	// resolve_conflict unignore.
	DismissedSuggestionIDs []string `json:"dismissed_suggestion_ids,omitempty"`
	IgnoredConflictIDs     []string `json:"ignored_conflict_ids,omitempty"`
	// Full mode only.
	Meetings  []meetingOut `json:"meetings,omitempty"`
	Agents    []agentOut   `json:"agents,omitempty"`
	Commits   []commitOut  `json:"commits,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
}

// today is the daemon's current local date.
func (s *Server) today(ctx context.Context) (model.LocalDate, error) {
	loc, err := s.zone(ctx)
	if err != nil {
		return model.LocalDate{}, err
	}
	return todayIn(s.now(), loc), nil
}

// dayZone is the zone the daemon computes date in (the DayModel's
// timezone), for formatting times that belong to that day.
func (s *Server) dayZone(ctx context.Context, date model.LocalDate) (*time.Location, error) {
	var dm struct {
		Timezone string `json:"timezone"`
	}
	if err := s.conn.get(ctx, "/api/days/"+date.String(), &dm); err != nil {
		return nil, err
	}
	return loadZone(dm.Timezone)
}

// dateOrToday parses an optional date input.
func (s *Server) dateOrToday(ctx context.Context, field, in string) (model.LocalDate, error) {
	if strings.TrimSpace(in) == "" {
		return s.today(ctx)
	}
	return parseDate(field, in)
}

func (s *Server) getDay(ctx context.Context, in getDayIn) (any, error) {
	full := false
	switch in.Detail {
	case "", "summary":
	case "full":
		full = true
	default:
		return nil, errorf(fmt.Sprintf("detail %q is not summary or full", in.Detail))
	}
	date, err := s.dateOrToday(ctx, "date", in.Date)
	if err != nil {
		return nil, err
	}
	var dm model.DayModel
	if err := s.conn.get(ctx, "/api/days/"+date.String(), &dm); err != nil {
		return nil, err
	}
	cat, err := s.catalogCovering(ctx, dayIDs(dm)...)
	if err != nil {
		return nil, err
	}
	loc, err := loadZone(dm.Timezone)
	if err != nil {
		return nil, err
	}
	return shapeDay(dm, shaper{cat: cat, loc: loc}, full), nil
}

// shapeDay builds get_day's output from a DayModel (privacy: shape.go).
func shapeDay(dm model.DayModel, sh shaper, full bool) dayOut {
	out := dayOut{Date: dm.Date.String(), Timezone: dm.Timezone, Detail: "summary", Status: string(dm.Status),
		ReadyForReview: dm.ReadyForReview, Unresolved: daymodel.Unresolved(dm),
		Totals:  sh.totals(dm.Totals),
		Entries: []entryOut{}, Suggestions: []suggestionOut{}, Gaps: []gapOut{}, GapMarks: []gapMarkOut{}, Conflicts: []conflictOut{},
		DismissedSuggestionIDs: dm.DismissedProposalIDs, IgnoredConflictIDs: dm.IgnoredConflictIDs}
	if full {
		out.Detail = "full"
	}
	if dm.ApprovedAt != nil {
		out.ApprovedAt = sh.t(*dm.ApprovedAt)
	}
	for _, e := range dm.Entries {
		out.Entries = append(out.Entries, sh.entry(e))
	}
	for _, p := range dm.Proposals {
		out.Suggestions = append(out.Suggestions, sh.suggestion(p, full))
	}
	for _, g := range dm.Gaps {
		out.Gaps = append(out.Gaps, gapOut{Start: sh.t(g.Start), End: sh.t(g.End), Minutes: minutesOf(g.Seconds)})
	}
	for _, g := range dm.GapMarks {
		out.GapMarks = append(out.GapMarks, sh.gapMark(g))
	}
	for _, c := range dm.Conflicts {
		co := sh.conflict(c)
		if full {
			co.Detail = c.Detail // full mode carries refs and ids
		}
		out.Conflicts = append(out.Conflicts, co)
	}
	if !full {
		return out
	}
	budget := fullCap
	take := func() bool {
		if budget == 0 {
			out.Truncated = true
			return false
		}
		budget--
		return true
	}
	for _, m := range dm.Lanes.Calendar {
		if !take() {
			break
		}
		out.Meetings = append(out.Meetings, meetingOut{Title: m.Title, Start: sh.t(m.Start), End: sh.t(m.End), AllDay: m.AllDay,
			RSVP: string(m.MyRSVP), Status: string(m.Status), Counted: m.Counted,
			Project: sh.cat.projectRef(m.Key.ProjectID), Task: sh.cat.taskRef(m.Key.TaskID)})
	}
	labels := map[string]string{}
	for _, l := range dm.Lanes.Agents {
		labels[l.Key] = l.Label
		for _, c := range agentActivity(l, sh) {
			if !take() {
				break
			}
			out.Agents = append(out.Agents, c)
		}
	}
	for _, c := range dm.Lanes.Commits {
		if !take() {
			break
		}
		repo := labels[c.RepoID]
		if repo == "" {
			repo = c.RepoID
		}
		out.Commits = append(out.Commits, commitOut{Repo: repo, SHA: c.SHA[:min(12, len(c.SHA))], Subject: c.Subject, At: sh.t(c.At)})
	}
	return out
}

// dayIDs lists the catalog ids a day's output names.
func dayIDs(dm model.DayModel) []string {
	var ids []string
	key := func(k model.ProjectKey) { ids = append(ids, k.ProjectID, k.TaskID) }
	for _, e := range dm.Entries {
		ids = append(ids, e.ProjectID, e.TaskID)
	}
	for _, p := range dm.Proposals {
		key(p.Key)
	}
	for _, c := range dm.Conflicts {
		for _, k := range c.Candidates {
			key(k.Key)
		}
	}
	for _, m := range dm.Lanes.Calendar {
		key(m.Key)
	}
	return append(ids, totalIDs(dm.Totals.ByProject)...)
}

// totalIDs lists the project ids of per-project totals.
func totalIDs(ts []model.ProjectTotal) []string {
	ids := make([]string, 0, len(ts))
	for _, t := range ts {
		ids = append(ids, t.ProjectID)
	}
	return ids
}

// agentActivity summarises one agent lane per branch and agent (in order
// of first appearance): turns counts the turn blocks, minutes the
// attention the engine attributed to the lane (weighted by its split
// share). Claude and Codex work in one repo share the lane, so each item
// names its agent.
func agentActivity(l model.ActivityLane, sh shaper) []agentOut {
	type acc struct {
		out        agentOut
		start, end time.Time
		secs       float64
	}
	type key struct {
		branch string
		agent  model.Agent
	}
	var order []key
	byKey := map[key]*acc{}
	for _, b := range l.Blocks {
		k := key{b.Branch, b.Agent.OrClaude()}
		a := byKey[k]
		if a == nil {
			a = &acc{out: agentOut{LaneKey: l.Key, Label: l.Label, Branch: b.Branch, Agent: string(k.agent)}, start: b.Start, end: b.End}
			byKey[k] = a
			order = append(order, k)
		}
		if b.Start.Before(a.start) {
			a.start = b.Start
		}
		if b.End.After(a.end) {
			a.end = b.End
		}
		switch b.Kind {
		case model.ActivityTurn:
			a.out.Turns++
		case model.ActivityAttention:
			a.secs += b.End.Sub(b.Start).Seconds() * b.Weight
		}
	}
	out := make([]agentOut, 0, len(order))
	for _, k := range order {
		a := byKey[k]
		a.out.Minutes = minutesOf(int64(a.secs + 0.5))
		a.out.Start, a.out.End = sh.t(a.start), sh.t(a.end)
		out = append(out, a.out)
	}
	return out
}

func (sh shaper) projectTotals(ps []model.ProjectTotal) []projectTotalOut {
	out := []projectTotalOut{}
	for _, p := range ps {
		out = append(out, projectTotalOut{Project: sh.cat.projectRef(p.ProjectID), EntryMinutes: minutesOf(p.EntrySeconds),
			ProposedMinutes: minutesOf(p.ProposedSeconds), BillableMinutes: minutesOf(p.BillableSeconds)})
	}
	return out
}

func (sh shaper) totals(t model.Totals) totalsOut {
	return totalsOut{EntryMinutes: minutesOf(t.EntrySeconds), ProposedMinutes: minutesOf(t.ProposedSeconds),
		GapMinutes: minutesOf(t.GapSeconds), MarkedMinutes: minutesOf(t.MarkedSeconds), ByProject: sh.projectTotals(t.ByProject)}
}

// --- get_week -------------------------------------------------------------

type getWeekIn struct {
	Week string `json:"week,omitempty" jsonschema:"ISO week, e.g. 2026-W46 (default: this week)"`
	Date string `json:"date,omitempty" jsonschema:"Any day of the week, YYYY-MM-DD, instead of week"`
}

type weekDayOut struct {
	Date       string            `json:"date"`
	Status     string            `json:"status"`
	Minutes    int64             `json:"minutes"`
	Unresolved int               `json:"unresolved"`
	ByProject  []projectTotalOut `json:"by_project"`
}

type weekOut struct {
	Week   string       `json:"week"`
	Days   []weekDayOut `json:"days"`
	Totals totalsOut    `json:"totals"`
}

func (s *Server) getWeek(ctx context.Context, in getWeekIn) (any, error) {
	var week model.ISOWeek
	switch {
	case in.Week != "" && in.Date != "":
		return nil, errorf("give week or date, not both")
	case in.Week != "":
		w, err := model.ParseISOWeek(strings.TrimSpace(in.Week))
		if err != nil {
			return nil, errorf(fmt.Sprintf("week %q is not an ISO week; use YYYY-Www, e.g. 2026-W46", in.Week))
		}
		week = w
	default:
		d, err := s.dateOrToday(ctx, "date", in.Date)
		if err != nil {
			return nil, err
		}
		week = d.ISOWeekOf()
	}
	var wm model.WeekModel
	if err := s.conn.get(ctx, "/api/weeks/"+week.String(), &wm); err != nil {
		return nil, err
	}
	ids := totalIDs(wm.Totals.ByProject)
	for _, d := range wm.Days {
		ids = append(ids, totalIDs(d.ByProject)...)
	}
	cat, err := s.catalogCovering(ctx, ids...)
	if err != nil {
		return nil, err
	}
	sh := shaper{cat: cat, loc: time.UTC} // no instants in a week
	out := weekOut{Week: wm.Week.String(), Days: []weekDayOut{}, Totals: sh.totals(wm.Totals)}
	for _, d := range wm.Days {
		out.Days = append(out.Days, weekDayOut{Date: d.Date.String(), Status: string(d.Status), Minutes: minutesOf(d.EntrySeconds),
			Unresolved: d.Unresolved, ByProject: sh.projectTotals(d.ByProject)})
	}
	return out, nil
}

// --- list_projects --------------------------------------------------------

type listProjectsIn struct {
	IncludeArchived bool `json:"include_archived,omitempty" jsonschema:"Also list archived clients, projects and tasks (default false)"`
}

type taskNode struct {
	ID              string `json:"id"`
	Code            string `json:"code"`
	Name            string `json:"name"`
	BillableDefault bool   `json:"billable_default"`
	Archived        bool   `json:"archived"`
}

type projectNode struct {
	ID              string            `json:"id"`
	Code            string            `json:"code"`
	Name            string            `json:"name"`
	BillableDefault bool              `json:"billable_default"`
	ExternalRefs    map[string]string `json:"external_refs"`
	Archived        bool              `json:"archived"`
	Tasks           []taskNode        `json:"tasks"`
}

type clientNode struct {
	ID       string        `json:"id"`
	Code     string        `json:"code"`
	Name     string        `json:"name"`
	Archived bool          `json:"archived"`
	Projects []projectNode `json:"projects"`
}

type projectsOut struct {
	Clients            []clientNode  `json:"clients"`
	UnassignedProjects []projectNode `json:"unassigned_projects"`
}

func (s *Server) listProjects(ctx context.Context, in listProjectsIn) (any, error) {
	s.catalogCache.reset() // an explicit listing is always fresh
	cat, err := s.catalog(ctx)
	if err != nil {
		return nil, err
	}
	return shapeProjects(cat, in.IncludeArchived), nil
}

// shapeProjects builds the client → project → task tree. Without
// archived, an archived client still appears (marked) when it has an
// active project, so no active project is hidden.
func shapeProjects(cat *catalog, archived bool) projectsOut {
	tasks := map[string][]taskNode{}
	for _, t := range cat.Tasks {
		if t.Archived && !archived {
			continue
		}
		tasks[t.ProjectID] = append(tasks[t.ProjectID], taskNode{ID: t.ID, Code: t.Code, Name: t.Name, BillableDefault: t.BillableDefault, Archived: t.Archived})
	}
	projects := map[string][]projectNode{}
	for _, p := range cat.Projects {
		if p.Archived && !archived {
			continue
		}
		projects[p.ClientID] = append(projects[p.ClientID], projectNode{ID: p.ID, Code: p.Code, Name: p.Name, BillableDefault: p.BillableDefault,
			ExternalRefs: nonNilMap(p.ExternalRefs), Archived: p.Archived, Tasks: nonNil(tasks[p.ID])})
	}
	out := projectsOut{Clients: []clientNode{}, UnassignedProjects: []projectNode{}}
	known := map[string]bool{}
	for _, c := range cat.Clients {
		known[c.ID] = true
		ps := projects[c.ID]
		if c.Archived && !archived && len(ps) == 0 {
			continue
		}
		out.Clients = append(out.Clients, clientNode{ID: c.ID, Code: c.Code, Name: c.Name, Archived: c.Archived, Projects: nonNil(ps)})
	}
	for _, p := range cat.Projects {
		if (p.Archived && !archived) || known[p.ClientID] {
			continue
		}
		out.UnassignedProjects = append(out.UnassignedProjects, projectNode{ID: p.ID, Code: p.Code, Name: p.Name,
			BillableDefault: p.BillableDefault, ExternalRefs: nonNilMap(p.ExternalRefs), Archived: p.Archived, Tasks: nonNil(tasks[p.ID])})
	}
	return out
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// --- list_rules -----------------------------------------------------------

type listRulesIn struct{}

type ruleMatchOut struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	RepoID   string `json:"repo_id,omitempty"`
	RepoName string `json:"repo_name,omitempty"`
}

type ruleThenOut struct {
	Project             *ref   `json:"project"`
	Task                *ref   `json:"task,omitempty"`
	Billable            *bool  `json:"billable"`
	DescriptionTemplate string `json:"description_template,omitempty"`
}

type ruleOut struct {
	ID       string       `json:"id"`
	Priority int          `json:"priority"`
	Enabled  bool         `json:"enabled"`
	Match    ruleMatchOut `json:"match"`
	Then     ruleThenOut  `json:"then"`
	Ties     []string     `json:"ties"`
}

type repoOut struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Root    string `json:"root"`
	Ignored bool   `json:"ignored,omitempty"`
}

type rulesOut struct {
	Rules []ruleOut `json:"rules"`
	Repos []repoOut `json:"repos"`
}

// repoDoc is the part of GET /api/repos the tools read. user_email and
// remote_url are never decoded (§7).
type repoDoc struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Root    string `json:"root"`
	Ignored bool   `json:"ignored"`
}

func (s *Server) listRules(ctx context.Context, _ listRulesIn) (any, error) {
	var rules []model.Rule
	if err := s.conn.get(ctx, "/api/rules", &rules); err != nil {
		return nil, err
	}
	var repos []repoDoc
	if err := s.conn.get(ctx, "/api/repos", &repos); err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rules {
		ids = append(ids, r.Then.ProjectID, r.Then.TaskID)
	}
	cat, err := s.catalogCovering(ctx, ids...)
	if err != nil {
		return nil, err
	}
	return shapeRules(rules, repos, cat), nil
}

// shapeRules lists rules in evaluation order with their ties, and the repos.
func shapeRules(rules []model.Rule, repos []repoDoc, cat *catalog) rulesOut {
	names := map[string]string{}
	out := rulesOut{Rules: []ruleOut{}, Repos: []repoOut{}}
	for _, r := range repos {
		names[r.ID] = r.Name
		out.Repos = append(out.Repos, repoOut(r))
	}
	rules = slices.Clone(rules)
	slices.SortStableFunc(rules, func(a, b model.Rule) int { return b.Priority - a.Priority })
	for _, r := range rules {
		m := ruleMatchOut{Kind: string(r.Match.Kind), Value: r.Match.Value, RepoID: r.Match.RepoID}
		if r.Match.Kind == model.MatchRepo && m.RepoID == "" {
			m.RepoID = r.Match.Value
		}
		m.RepoName = names[m.RepoID]
		out.Rules = append(out.Rules, ruleOut{ID: r.ID, Priority: r.Priority, Enabled: r.Enabled, Match: m,
			Then: ruleThenOut{Project: cat.projectRef(r.Then.ProjectID), Task: cat.taskRef(r.Then.TaskID), Billable: r.Then.Billable,
				DescriptionTemplate: r.Then.DescriptionTemplate},
			Ties: ruleTies(rules, r)})
	}
	return out
}

// ruleTies are the other enabled rules with r's priority when r is enabled
// (the UI's samePriority, ui/src/routes/rules/ruleModel.ts).
func ruleTies(rules []model.Rule, r model.Rule) []string {
	ties := []string{}
	if !r.Enabled {
		return ties
	}
	for _, o := range rules {
		if o.Enabled && o.ID != r.ID && o.Priority == r.Priority {
			ties = append(ties, o.ID)
		}
	}
	return ties
}

// --- test_rule ------------------------------------------------------------

type testRuleIn struct {
	RuleID string `json:"rule_id" jsonschema:"Rule id from list_rules"`
	Date   string `json:"date" jsonschema:"Local day to test on, YYYY-MM-DD"`
}

type ruleTestMatchOut struct {
	Kind      string `json:"kind"`
	Label     string `json:"label"`
	Start     string `json:"start"`
	End       string `json:"end"`
	Minutes   int64  `json:"minutes"`
	RuleID    string `json:"rule_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
}

type ruleTestOut struct {
	Date       string             `json:"date"`
	Timezone   string             `json:"timezone,omitempty"`
	Minutes    int64              `json:"minutes"`
	Matches    []ruleTestMatchOut `json:"matches"`
	ShadowedBy []string           `json:"shadowed_by"`
	Ties       []string           `json:"ties"`
}

// ruleTestDoc is the testRule response (internal/api/catalog
// RuleTestResult). Each match's ref (session/prompt ids) is not decoded.
type ruleTestDoc struct {
	Date    model.LocalDate `json:"date"`
	Seconds int64           `json:"seconds"`
	Matches []struct {
		Kind      string    `json:"kind"`
		Label     string    `json:"label"`
		Start     time.Time `json:"start"`
		End       time.Time `json:"end"`
		Seconds   int64     `json:"seconds"`
		RuleID    string    `json:"rule_id"`
		ProjectID string    `json:"project_id"`
	} `json:"matches"`
	ShadowedBy []string `json:"shadowed_by"`
	Ties       []string `json:"ties"`
}

func (s *Server) testRule(ctx context.Context, in testRuleIn) (any, error) {
	id := strings.TrimSpace(in.RuleID)
	if id == "" {
		return nil, errorf("rule_id is empty; list_rules lists the rule ids")
	}
	date, err := parseDate("date", in.Date)
	if err != nil {
		return nil, err
	}
	var doc ruleTestDoc
	path := "/api/rules/" + pathEscape(id) + "/test?date=" + url.QueryEscape(date.String())
	if _, err := s.conn.do(ctx, http.MethodPost, path, nil, nil, &doc); err != nil {
		return nil, err
	}
	out := ruleTestOut{Date: doc.Date.String(), Minutes: minutesOf(doc.Seconds), Matches: []ruleTestMatchOut{},
		ShadowedBy: nonNil(doc.ShadowedBy), Ties: nonNil(doc.Ties)}
	if len(doc.Matches) == 0 {
		return out, nil
	}
	loc, err := s.dayZone(ctx, date)
	if err != nil {
		return nil, err
	}
	out.Timezone = loc.String()
	for _, m := range doc.Matches {
		out.Matches = append(out.Matches, ruleTestMatchOut{Kind: m.Kind, Label: m.Label, Start: fmtTime(m.Start, loc), End: fmtTime(m.End, loc),
			Minutes: minutesOf(m.Seconds), RuleID: m.RuleID, ProjectID: m.ProjectID})
	}
	return out, nil
}

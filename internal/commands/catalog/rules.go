package catalog

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	pcatalog "github.com/thegoldenmule/tally/internal/projections/catalog"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/projections/rules"
	"github.com/thegoldenmule/tally/internal/store"
)

// Default rule priorities. "Remember this" rules (and any rule created with
// priority 0) get these: meeting rules sit above repo rules so a
// recurring-meeting rule beats the repo the meeting happens to be about.
const (
	DefaultActivityPriority = 100
	DefaultMeetingPriority  = 110
)

// DefaultPriority is the priority a rule of kind gets when none is given.
func DefaultPriority(kind model.RuleMatchKind) int {
	switch kind {
	case model.MatchCalendarTitleRegex, model.MatchCalendarOrganizer:
		return DefaultMeetingPriority
	}
	return DefaultActivityPriority
}

// ListRules returns every rule in descending priority.
func (s *Service) ListRules(ctx context.Context) ([]model.Rule, error) {
	return rules.List(ctx, s.DB)
}

// GetRule returns one rule.
func (s *Service) GetRule(ctx context.Context, id string) (model.Rule, error) {
	all, err := rules.List(ctx, s.DB)
	if err != nil {
		return model.Rule{}, err
	}
	for _, r := range all {
		if r.ID == id {
			return r, nil
		}
	}
	return model.Rule{}, notFound("rule %s not found", id)
}

// ValidateRule checks r against the catalog and the known repos.
func ValidateRule(r model.Rule, cat model.Catalog, known []model.Repo) error {
	m := r.Match
	m.Value = strings.TrimSpace(m.Value)
	if m.Value == "" {
		return invalid("match.value must not be empty")
	}
	switch m.Kind {
	case model.MatchRepo:
		if !slices.ContainsFunc(known, func(x model.Repo) bool { return x.ID == m.Value }) {
			return invalid("match.value %q is not a known repo id", m.Value)
		}
		if m.RepoID != "" {
			return invalid("match.repo_id only applies to branch_regex and path_glob rules")
		}
	case model.MatchBranchRegex, model.MatchCalendarTitleRegex:
		if _, err := regexp.Compile(m.Value); err != nil {
			return invalid("match.value is not a valid regular expression: %v", err)
		}
	case model.MatchPathGlob:
	case model.MatchCalendarOrganizer:
		if !strings.Contains(m.Value, "@") {
			return invalid("match.value must be an organizer email address")
		}
	case model.MatchDir:
	default:
		return invalid("match.kind %q is not one of repo, branch_regex, path_glob, calendar_title_regex, calendar_organizer, dir", m.Kind)
	}
	if m.RepoID != "" {
		if m.Kind != model.MatchBranchRegex && m.Kind != model.MatchPathGlob {
			return invalid("match.repo_id only applies to branch_regex and path_glob rules")
		}
		if !slices.ContainsFunc(known, func(x model.Repo) bool { return x.ID == m.RepoID }) {
			return invalid("match.repo_id %q is not a known repo id", m.RepoID)
		}
	}
	if r.Then.ProjectID == "" {
		return invalid("then.project_id is required")
	}
	p, ok := findProject(cat, r.Then.ProjectID)
	if !ok {
		return invalid("project %s does not exist", r.Then.ProjectID)
	}
	if p.Archived {
		return invalid("project %s is archived", p.Code)
	}
	if r.Then.TaskID != "" {
		t, ok := findTask(cat, r.Then.TaskID)
		switch {
		case !ok:
			return invalid("task %s does not exist", r.Then.TaskID)
		case t.ProjectID != r.Then.ProjectID:
			return invalid("task %s belongs to another project", t.Code)
		case t.Archived:
			return invalid("task %s is archived", t.Code)
		}
	}
	return nil
}

func normalizeRule(r model.Rule) model.Rule {
	r.Match.Value = strings.TrimSpace(r.Match.Value)
	r.Then.DescriptionTemplate = strings.TrimSpace(r.Then.DescriptionTemplate)
	return r
}

// duplicateOf returns the rule that has the same match and priority as r.
func duplicateOf(all []model.Rule, r model.Rule) (model.Rule, bool) {
	for _, x := range all {
		if x.ID != r.ID && x.Priority == r.Priority && x.Match == r.Match {
			return x, true
		}
	}
	return model.Rule{}, false
}

// CreateRule validates and creates a rule. Priority 0 means "the default for
// the kind". An identical rule (same match and priority) is a conflict;
// other equal-priority rules are allowed and reported by [Service.TestRule]
// when they match the same evidence.
func (s *Service) CreateRule(ctx context.Context, in model.Rule) (model.Rule, error) {
	in = normalizeRule(in)
	if in.Priority == 0 {
		in.Priority = DefaultPriority(in.Match.Kind)
	}
	id := newID()
	in.ID = id
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, known, all, err := loadRuleContext(ctx, tx)
		if err != nil {
			return nil, err
		}
		if err := ValidateRule(in, cat, known); err != nil {
			return nil, err
		}
		if dup, ok := duplicateOf(all, in); ok {
			return nil, conflict("rule %s already has this match at priority %d", dup.ID, dup.Priority)
		}
		d, err := s.draft(ctx, events.RuleStream(id), events.RuleCreatedV1{Rule: in}, events.ExpectNew, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Rule{}, err
	}
	return s.GetRule(ctx, id)
}

func loadRuleContext(ctx context.Context, tx store.Tx) (model.Catalog, []model.Repo, []model.Rule, error) {
	cat, err := pcatalog.Load(ctx, tx.DB())
	if err != nil {
		return cat, nil, nil, err
	}
	known, err := repos.List(ctx, tx.DB())
	if err != nil {
		return cat, nil, nil, err
	}
	all, err := rules.List(ctx, tx.DB())
	return cat, known, all, err
}

// UpdateRule replaces rule id (priority, enabled, match and then).
func (s *Service) UpdateRule(ctx context.Context, id string, in model.Rule, expected *int64) (model.Rule, error) {
	in = normalizeRule(in)
	in.ID = id
	if in.Priority == 0 {
		in.Priority = DefaultPriority(in.Match.Kind)
	}
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		cat, known, all, err := loadRuleContext(ctx, tx)
		if err != nil {
			return nil, err
		}
		cur, ok := findRule(all, id)
		if !ok {
			return nil, notFound("rule %s not found", id)
		}
		if err := checkVersion(ctx, tx, "rule", id, expected); err != nil {
			return nil, err
		}
		if reflect.DeepEqual(cur, in) {
			return nil, nil
		}
		// References are re-validated only when the match or target changes, so
		// a rule that points at an archived project or a removed repo can still
		// be disabled or reprioritised.
		matchOrThen := !reflect.DeepEqual(cur.Match, in.Match) || !reflect.DeepEqual(cur.Then, in.Then)
		if matchOrThen {
			if err := ValidateRule(in, cat, known); err != nil {
				return nil, err
			}
		}
		if matchOrThen || cur.Priority != in.Priority {
			if dup, ok := duplicateOf(all, in); ok {
				return nil, conflict("rule %s already has this match at priority %d", dup.ID, dup.Priority)
			}
		}
		d, err := s.draft(ctx, events.RuleStream(id), events.RuleUpdatedV1{Rule: in}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	if err != nil {
		return model.Rule{}, err
	}
	return s.GetRule(ctx, id)
}

func findRule(all []model.Rule, id string) (model.Rule, bool) {
	for _, r := range all {
		if r.ID == id {
			return r, true
		}
	}
	return model.Rule{}, false
}

// DeleteRule deletes rule id.
func (s *Service) DeleteRule(ctx context.Context, id string) error {
	_, err := s.run(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		all, err := rules.List(ctx, tx.DB())
		if err != nil {
			return nil, err
		}
		if _, ok := findRule(all, id); !ok {
			return nil, notFound("rule %s not found", id)
		}
		d, err := s.draft(ctx, events.RuleStream(id), events.RuleDeletedV1{}, events.ExpectAny, newID())
		return []events.Draft{d}, err
	})
	return err
}

// RuleMatch is one piece of evidence the rule maps on the tested day.
type RuleMatch struct {
	Kind    model.EvidenceKind
	Ref     string
	Start   time.Time
	End     time.Time
	Label   string
	Seconds int64

	// The winner with the tested rule enabled in the full rule set.
	RuleID    string
	ProjectID string
}

// RuleTest is the outcome of [Service.TestRule].
type RuleTest struct {
	Date    model.LocalDate
	Matches []RuleMatch
	Seconds int64
	// ShadowedBy are the rules that win some of the matches in the day's real
	// rule set, including checkout rules that take precedence over parent rules.
	ShadowedBy []string
	// Ties are the other rules sharing this rule's priority that also match
	// some of its evidence: the configuration error of PLAN.md section 6.4.
	Ties []string
}

// TestRule runs the engine on date with the rule alone (enabled, even if the
// saved rule is off) to list what it maps, then with the day's real rules to
// find the rules that shadow it or tie with it.
func (s *Service) TestRule(ctx context.Context, id string, date model.LocalDate) (RuleTest, error) {
	rule, err := s.GetRule(ctx, id)
	if err != nil {
		return RuleTest{}, err
	}
	snap, err := s.Builder.Snapshot(ctx, date)
	if err != nil {
		return RuleTest{}, err
	}
	alone := snap.Inputs
	rule.Enabled = true
	alone.Rules = []model.Rule{rule}
	only, _ := engine.RuleTestEvidence(date, snap.Zone, alone, snap.Settings)
	real := snap.Inputs
	real.Rules = slices.Clone(real.Rules)
	if i := slices.IndexFunc(real.Rules, func(r model.Rule) bool { return r.ID == id }); i >= 0 {
		real.Rules[i].Enabled = true
	}
	full, conflicts := engine.RuleTestEvidence(date, snap.Zone, real, snap.Settings)

	out := RuleTest{Date: date, Matches: []RuleMatch{}, ShadowedBy: []string{}, Ties: []string{}}
	shadow, ties := map[string]bool{}, map[string]bool{}
	type segmentKey struct {
		session, prompt string
		start           time.Time
	}
	type winner struct{ rule, project string }
	segments := map[segmentKey]winner{}
	for _, l := range full.Agents {
		for _, b := range l.Blocks {
			if b.Kind == model.ActivityTurn {
				segments[segmentKey{b.SessionID, b.PromptID, b.Start}] = winner{b.RuleID, b.Key.ProjectID}
			}
		}
	}
	meetings := map[string]winner{}
	for _, m := range full.Calendar {
		meetings[m.OccurrenceKey] = winner{m.RuleID, m.Key.ProjectID}
	}
	addMatch := func(m RuleMatch, w winner) {
		m.RuleID, m.ProjectID = w.rule, w.project
		out.Matches = append(out.Matches, m)
		if w.rule != "" && w.rule != id {
			shadow[w.rule] = true
		}
	}
	type promptKey struct{ session, prompt string }
	promptDurations := map[promptKey]time.Duration{}
	for _, l := range only.Agents {
		for _, b := range l.Blocks {
			if b.Kind != model.ActivityTurn || b.RuleID != id {
				continue
			}
			duration := b.End.Sub(b.Start)
			promptDurations[promptKey{b.SessionID, b.PromptID}] += duration
			label := l.Label
			if b.Branch != "" {
				label += " · " + b.Branch
			}
			addMatch(RuleMatch{Kind: model.EvidenceTurn, Ref: b.SessionID + "/" + b.PromptID,
				Start: b.Start, End: b.End, Label: label, Seconds: int64(duration / time.Second)}, segments[segmentKey{b.SessionID, b.PromptID, b.Start}])
		}
	}
	for _, duration := range promptDurations {
		out.Seconds += int64(duration / time.Second)
	}
	for _, m := range only.Calendar {
		if m.RuleID != id {
			continue
		}
		sec := int64(m.End.Sub(m.Start) / time.Second)
		addMatch(RuleMatch{Kind: model.EvidenceMeeting, Ref: m.OccurrenceKey, Start: m.Start, End: m.End,
			Label: m.Title, Seconds: sec}, meetings[m.OccurrenceKey])
		if m.Counted {
			out.Seconds += sec
		}
	}
	// A tie leaves the evidence unmapped; its conflict (needs_project or
	// meeting_unmapped) names every tied rule in its detail.
	for _, c := range conflicts {
		if !strings.HasPrefix(c.Detail, "rule_tie:") {
			continue
		}
		for _, other := range tiedRules(c.Detail) {
			if other != id && slices.Contains(tiedRules(c.Detail), id) {
				ties[other] = true
			}
		}
	}
	for k := range shadow {
		out.ShadowedBy = append(out.ShadowedBy, k)
	}
	for k := range ties {
		out.Ties = append(out.Ties, k)
	}
	slices.Sort(out.ShadowedBy)
	slices.Sort(out.Ties)
	slices.SortFunc(out.Matches, func(a, b RuleMatch) int { return a.Start.Compare(b.Start) })
	return out, nil
}

// tiedRules extracts the rule ids from an engine "rule_tie: rules a, b, c have ..." detail.
func tiedRules(detail string) []string {
	rest, ok := strings.CutPrefix(detail, "rule_tie: rules ")
	if !ok {
		return nil
	}
	list, _, _ := strings.Cut(rest, " have ")
	var ids []string
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p != "" {
			ids = append(ids, p)
		}
	}
	return ids
}

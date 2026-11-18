package engine

import (
	"path"
	"regexp"
	"strings"

	"github.com/thegoldenmule/tally/internal/model"
)

// mapping is the result of rule evaluation for one piece of evidence
// (PLAN.md §6.1 step 5, §6.4).
type mapping struct {
	key    model.ProjectKey
	ruleID string
	// tpl is the matching rule's description_template, if any.
	tpl string
	// tie lists the enabled rules that share the highest matching priority
	// when there is more than one: a configuration error. The evidence is
	// then left unmapped (needs_project) and the conflict names the rules.
	tie []*model.Rule
}

// subject is what rules match against.
type subject struct {
	meeting bool
	// activity
	repoID, repoRoot, cwd, branch string
	paths                         []string
	// meetings
	title, organizer string
}

type compiledRule struct {
	r  *model.Rule
	re *regexp.Regexp // branch_regex, calendar_title_regex, path_glob
	// globBase is true for a path_glob without "/", which matches base names.
	globBase bool
	dir      string // cleaned dir for kind dir
	bad      bool   // the rule's value does not compile; it never matches
}

func compileRules(rules []model.Rule) []compiledRule {
	out := make([]compiledRule, 0, len(rules))
	for i := range rules {
		r := &rules[i]
		if !r.Enabled {
			continue
		}
		c := compiledRule{r: r}
		var err error
		switch r.Match.Kind {
		case model.MatchBranchRegex, model.MatchCalendarTitleRegex:
			c.re, err = regexp.Compile(r.Match.Value)
		case model.MatchPathGlob:
			c.globBase = !strings.Contains(r.Match.Value, "/")
			c.re, err = regexp.Compile(globRegexp(r.Match.Value))
		case model.MatchDir:
			c.dir = cleanSlash(r.Match.Value)
		}
		c.bad = err != nil
		out = append(out, c)
	}
	return out // already in descending priority, then id (canonical order)
}

// globRegexp translates a slash-separated glob into an anchored regexp:
// "**" matches any run of characters including "/", "*" any run without "/",
// "?" one character other than "/", and "[...]" is a character class.
func globRegexp(g string) string {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case c == '*' && i+1 < len(g) && g[i+1] == '*':
			i++
			if i+1 < len(g) && g[i+1] == '/' {
				i++
				b.WriteString("(?:.*/)?") // "**/" also matches zero directories
			} else {
				b.WriteString(".*")
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			if j := strings.IndexByte(g[i:], ']'); j > 0 {
				b.WriteString(g[i : i+j+1])
				i += j
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return b.String()
}

func cleanSlash(p string) string {
	if p == "" {
		return ""
	}
	// Interpret recorded Windows paths consistently on replay hosts.
	if windowsPath(p) {
		p = strings.ReplaceAll(p, `\`, "/")
	}
	return path.Clean(p)
}

func windowsPath(p string) bool {
	return (len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\')) || strings.HasPrefix(p, `\\`)
}

// atOrBelow reports whether p is dir or inside it (both cleaned, slash-separated).
func atOrBelow(p, dir string) bool {
	if dir == "" || p == "" {
		return false
	}
	if p == dir {
		return true
	}
	if strings.HasSuffix(dir, "/") {
		return strings.HasPrefix(p, dir)
	}
	return strings.HasPrefix(p, dir+"/")
}

func (c *compiledRule) matches(s *subject) bool {
	if c.bad {
		return false
	}
	m := c.r.Match
	switch m.Kind {
	case model.MatchRepo:
		return !s.meeting && s.repoID != "" && s.repoID == m.Value
	case model.MatchBranchRegex:
		return !s.meeting && (m.RepoID == "" || m.RepoID == s.repoID) && s.branch != "" && c.re.MatchString(s.branch)
	case model.MatchPathGlob:
		if s.meeting || (m.RepoID != "" && m.RepoID != s.repoID) {
			return false
		}
		root := cleanSlash(s.repoRoot)
		for _, p := range s.paths {
			// Relative tool paths inherit the checkout's path convention.
			if windowsPath(s.repoRoot) || windowsPath(s.cwd) {
				p = strings.ReplaceAll(p, `\`, "/")
			}
			p = cleanSlash(p)
			if c.globBase {
				if c.re.MatchString(path.Base(p)) {
					return true
				}
				continue
			}
			if c.re.MatchString(p) {
				return true
			}
			if root != "" && atOrBelow(p, root) && p != root && c.re.MatchString(strings.TrimPrefix(p[len(root):], "/")) {
				return true
			}
		}
		return false
	case model.MatchDir:
		return !s.meeting && atOrBelow(cleanSlash(s.cwd), c.dir)
	case model.MatchCalendarTitleRegex:
		return s.meeting && c.re.MatchString(s.title)
	case model.MatchCalendarOrganizer:
		return s.meeting && s.organizer != "" && strings.EqualFold(strings.TrimSpace(s.organizer), strings.TrimSpace(m.Value))
	}
	return false
}

// evaluate applies the rules in descending priority; the first match wins
// (PLAN.md §6.4). When several enabled rules match at the winning priority,
// that is a configuration error: the subject stays unmapped and the tie is
// recorded so the DayModel can surface it.
func (r *run) evaluate(s *subject) *mapping {
	for i := 0; i < len(r.rules); i++ {
		c := &r.rules[i]
		if !c.matches(s) {
			continue
		}
		var tied []*model.Rule
		for j := i + 1; j < len(r.rules) && r.rules[j].r.Priority == c.r.Priority; j++ {
			if r.rules[j].matches(s) {
				tied = append(tied, r.rules[j].r)
			}
		}
		if len(tied) > 0 {
			return &mapping{tie: append([]*model.Rule{c.r}, tied...)}
		}
		return &mapping{key: r.ruleKey(c.r), ruleID: c.r.ID, tpl: c.r.Then.DescriptionTemplate}
	}
	return &mapping{}
}

// ruleKey resolves a rule's (project, task, billable) key. Billable comes
// from the rule when it sets it, else from the task's default (when the rule
// names a known task), else from the project's default, else false.
func (r *run) ruleKey(rule *model.Rule) model.ProjectKey {
	k := model.ProjectKey{ProjectID: rule.Then.ProjectID, TaskID: rule.Then.TaskID}
	switch {
	case rule.Then.Billable != nil:
		k.Billable = *rule.Then.Billable
	case k.TaskID != "" && r.hasTask(k.TaskID):
		k.Billable = r.tasks[k.TaskID].BillableDefault
	default:
		k.Billable = r.projects[k.ProjectID].BillableDefault
	}
	return k
}

func (r *run) hasTask(id string) bool { _, ok := r.tasks[id]; return ok }

// mapActivity returns the (cached) mapping of an activity piece.
func (r *run) mapActivity(t *model.Turn, seg *activitySegment) *mapping {
	ck := "a\x00" + seg.RepoID + "\x00" + seg.RepoRoot + "\x00" + seg.checkoutID + "\x00" + seg.Cwd + "\x00" + seg.Branch + "\x00" + strings.Join(t.FilePaths, "\x00")
	if m, ok := r.mapCache[ck]; ok {
		return m
	}
	s := subject{repoID: seg.RepoID, repoRoot: seg.RepoRoot, cwd: seg.Cwd, branch: seg.Branch, paths: t.FilePaths}
	if seg.checkoutID != "" {
		s.repoID = seg.checkoutID
	}
	m := r.evaluate(&s)
	if seg.checkoutID != "" && m.ruleID == "" && len(m.tie) == 0 {
		s.repoID = seg.RepoID
		m = r.evaluate(&s)
	}
	r.mapCache[ck] = m
	return m
}

// mapMeeting returns the mapping of a calendar occurrence.
func (r *run) mapMeeting(m *model.CalendarOccurrence) *mapping {
	return r.evaluate(&subject{meeting: true, title: m.Title, organizer: m.Organizer})
}

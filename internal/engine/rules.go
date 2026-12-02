package engine

import (
	"cmp"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/model"
)

// mapping is the result of rule evaluation for one piece of evidence
// (PLAN.md §6.1 step 5, §6.4).
type mapping struct {
	key    model.ProjectKey
	ruleID string
	// root and branch group coding claims after cwd and file rules have matched.
	root, branch             string
	lane                     string // attribution key, shared by the turn and its attention blocks
	checkout, checkoutRepoID string // recorded root and repo id when folded into a parent lane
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
	checkout                      *model.TurnSegment // recorded location of paths during an owner retry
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

var windowsVolume = regexp.MustCompile(`^(?:[A-Za-z]:|//[^/]+/[^/]+)`)

func cleanSlash(p string) string {
	if p == "" {
		return ""
	}
	if filepath.Separator == '\\' || !windowsRoot(p) {
		return filepath.ToSlash(filepath.Clean(p))
	}
	// Replay Windows paths on other hosts without cleaning past the volume root.
	p = strings.ReplaceAll(p, `\`, "/")
	volume := windowsVolume.FindString(p)
	if p == volume {
		return p
	}
	return volume + path.Clean(p[len(volume):])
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
		roots := [2]string{cleanSlash(s.repoRoot)}
		windowsPaths := windowsRoot(s.repoRoot) || windowsRoot(s.cwd)
		if s.checkout != nil {
			roots[1] = cleanSlash(s.checkout.RepoRoot)
			windowsPaths = windowsRoot(s.checkout.RepoRoot) || windowsRoot(s.checkout.Cwd)
		}
		for _, p := range s.paths {
			if windowsPaths {
				p = strings.ReplaceAll(p, `\`, "/") // file paths may be repo-relative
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
			for _, root := range roots {
				if atOrBelow(p, root) && p != root && c.re.MatchString(strings.TrimPrefix(p[len(root):], "/")) {
					return true
				}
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

// rebase moves the paths at or below from to the same place below to; others stay as they are.
func rebase(paths []string, from, to string) []string {
	from, to = cleanSlash(from), cleanSlash(to)
	if from == "" || to == "" {
		return paths
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = p
		if c := cleanSlash(p); atOrBelow(c, from) {
			out[i] = to + c[len(from):]
		}
	}
	return out
}

// ruleMatches reports whether the enabled rule with this id matches s.
func (r *run) ruleMatches(id string, s *subject) bool {
	for i := range r.rules {
		if r.rules[i].r.ID == id {
			return r.rules[i].matches(s)
		}
	}
	return false
}

// mapActivity returns the (cached) mapping of an activity piece.
func (r *run) mapActivity(t *model.Turn, seg *model.TurnSegment) *mapping {
	target := seg
	var parentLane, parentRoot, parentCwd string
	if parent := r.parents[seg]; parent != nil {
		target = parent
		parentLane, parentRoot, parentCwd = laneOf(parent), parent.RepoRoot, cmp.Or(parent.Cwd, parent.RepoRoot)
	}
	ck := strings.Join(append([]string{parentLane, parentRoot, parentCwd, seg.RepoID, seg.RepoRoot, seg.Cwd, seg.Branch}, t.FilePaths...), "\x00")
	if m, ok := r.mapCache[ck]; ok {
		return m
	}
	sub := subject{repoID: seg.RepoID, repoRoot: seg.RepoRoot, cwd: seg.Cwd, branch: seg.Branch, paths: t.FilePaths}
	m := r.evaluate(&sub)
	if target != seg {
		// A checkout folded into its home is the same project as the home, so it maps as
		// the home does. Only rules that single out this checkout (that would not match the
		// same turn made in the home) keep its own mapping, and when that is another project,
		// or a tie, the checkout keeps its own lane: a fold never mixes projects in a lane.
		// The same turn made in the home: its paths moved there. Mapping it keeps the checkout's
		// root too, for file globs relative to it; deciding whether a rule singles the checkout out
		// does not.
		moved := rebase(t.FilePaths, seg.RepoRoot, cmp.Or(parentRoot, parentCwd)) // repo checkouts only, not scratch folders
		home := subject{repoID: target.RepoID, repoRoot: parentRoot, cwd: parentCwd, branch: seg.Branch, paths: moved, checkout: seg}
		there := home
		there.checkout = nil
		won := make([]string, 0, 1+len(m.tie))
		if m.ruleID != "" {
			won = append(won, m.ruleID)
		}
		for _, rule := range m.tie {
			won = append(won, rule.ID)
		}
		if !slices.ContainsFunc(won, func(id string) bool { return !r.ruleMatches(id, &there) }) {
			m = r.evaluate(&home)
		} else if r.evaluate(&there).key.ProjectID != m.key.ProjectID {
			target = seg
		}
	}
	m.lane = laneOf(target)
	m.root = cleanSlash(target.RepoRoot)
	if m.root == "" {
		m.root = m.lane
	}
	if target != seg {
		m.checkout, m.checkoutRepoID = seg.RepoRoot, seg.RepoID
		if m.checkout == "" {
			m.checkout = seg.Cwd
		}
	}
	m.branch = seg.Branch
	r.mapCache[ck] = m
	return m
}

// mapMeeting returns the mapping of a calendar occurrence.
func (r *run) mapMeeting(m *model.CalendarOccurrence) *mapping {
	return r.evaluate(&subject{meeting: true, title: m.Title, organizer: m.Organizer})
}

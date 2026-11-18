package mcpserver

import (
	"cmp"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// "Remember this" (docs/MCP-PLAN.md §5.3 tool 7): the Go port of the UI's
// ruleFrom (ui/src/timeline/SelectionPanel.tsx), which builds a rule from
// the strongest evidence under a block. It differs from the UI in three
// ways:
//   - the agent repo or directory is the recorded one whose turns overlap
//     the item the most (the UI takes the single longest turn block);
//   - a lane keyed dir:<path> (activity outside git, model.DirKey) gives a
//     dir rule on <path>; the UI turns it into a repo rule whose value is
//     the lane key, which the API refuses as an unknown repo (the dir: fix);
//   - the meeting is the counted one that overlaps the item the most
//     (ties: the longer meeting), measured like the lanes.
// Priorities are the API's defaults for the kinds (commands/catalog
// DefaultActivityPriority and DefaultMeetingPriority).

// Priorities of the drafted rules: a meeting rule sits above an activity
// rule, so a recurring meeting beats the repo it happens to be about.
const (
	rememberActivityPriority = 100
	rememberMeetingPriority  = 110
)

// errNoEvidence is the text when nothing under the item can carry a rule
// (the UI's "No repo or meeting evidence to base a rule on.").
const errNoEvidence = "no repo or meeting evidence to base a rule on"

// remembered is the evidence a drafted rule is based on.
type remembered struct {
	match    model.RuleMatch
	priority int
	// kind is "agent" (coding-agent activity) or "meeting".
	kind string
	// laneKey is the agent lane's key (repo id or dir:<path>).
	laneKey string
	// label is the lane's label (repo name or directory) or the meeting
	// title.
	label string
	// start and end bound the evidence: the overlapping part of the lane's
	// turns, or the meeting.
	start, end time.Time
	// overlap is how much of the item the evidence covers.
	overlap time.Duration
}

// ruleFrom drafts a rule match for the item [start, end) of dm: the agent
// repo or directory whose turns overlap it the most, else the counted meeting that
// overlaps it the most. ok is false when neither exists.
func ruleFrom(dm model.DayModel, start, end time.Time) (remembered, bool) {
	var best remembered
	// Compare overlap per recorded repo, as before checkout lanes were folded.
	var bestKey string
	for _, l := range dm.Lanes.Agents {
		byRepo := map[string][]span{}
		for _, b := range l.Blocks {
			if b.Kind != model.ActivityTurn {
				continue
			}
			if iv, ok := clip(b.Start, b.End, start, end); ok {
				key := cmp.Or(b.CheckoutRepoID, l.Key)
				byRepo[key] = append(byRepo[key], iv)
			}
		}
		for key, ivs := range byRepo {
			total, lo, hi := union(ivs)
			// The original lanes were ordered by key on equal overlap.
			if total < best.overlap || (total == best.overlap && key >= bestKey) {
				continue
			}
			bestKey = key
			best = remembered{kind: "agent", laneKey: l.Key, label: l.Label, start: lo, end: hi, overlap: total,
				priority: rememberActivityPriority}
			if dir, ok := strings.CutPrefix(key, "dir:"); ok {
				best.match = model.RuleMatch{Kind: model.MatchDir, Value: dir}
			} else {
				best.match = model.RuleMatch{Kind: model.MatchRepo, Value: key}
			}
		}
	}
	if best.overlap > 0 {
		return best, true
	}
	for _, m := range dm.Lanes.Calendar {
		if !m.Counted || m.AllDay {
			continue
		}
		iv, ok := clip(m.Start, m.End, start, end)
		if !ok {
			continue
		}
		d := iv.end.Sub(iv.start)
		if d < best.overlap || (d == best.overlap && m.End.Sub(m.Start) <= best.end.Sub(best.start)) {
			continue
		}
		best = remembered{kind: "meeting", label: m.Title, start: m.Start, end: m.End, overlap: d,
			priority: rememberMeetingPriority,
			match:    model.RuleMatch{Kind: model.MatchCalendarTitleRegex, Value: "^" + regexp.QuoteMeta(m.Title) + "$"}}
	}
	return best, best.overlap > 0
}

// span is a half-open time interval.
type span struct{ start, end time.Time }

// clip intersects [s, e) with [lo, hi); ok is false when they do not
// overlap.
func clip(s, e, lo, hi time.Time) (span, bool) {
	if s.Before(lo) {
		s = lo
	}
	if e.After(hi) {
		e = hi
	}
	return span{s, e}, s.Before(e)
}

// union returns the length of the union of ivs (overlapping turns of
// parallel sessions count once) and its bounds.
func union(ivs []span) (total time.Duration, lo, hi time.Time) {
	if len(ivs) == 0 {
		return 0, time.Time{}, time.Time{}
	}
	slices.SortFunc(ivs, func(a, b span) int { return cmp.Or(a.start.Compare(b.start), a.end.Compare(b.end)) })
	lo, hi = ivs[0].start, ivs[0].end
	cur := ivs[0]
	for _, iv := range ivs[1:] {
		if iv.start.After(cur.end) {
			total += cur.end.Sub(cur.start)
			cur = iv
		} else if iv.end.After(cur.end) {
			cur.end = iv.end
		}
		if iv.end.After(hi) {
			hi = iv.end
		}
	}
	total += cur.end.Sub(cur.start)
	return total, lo, hi
}

// duplicateRule returns the existing rule with the same match and
// priority as the draft (what createRule refuses with a 409).
func duplicateRule(rules []model.Rule, m model.RuleMatch, priority int) (model.Rule, bool) {
	for _, r := range rules {
		if r.Priority == priority && r.Match == m {
			return r, true
		}
	}
	return model.Rule{}, false
}

// A dir rule matches all activity whose cwd is at or below its directory,
// repositories included (internal/engine/rules.go, MatchDir). Drafted from
// a lane like dir:/Users/me (Claude run from ~), it would also match every
// repo under ~: at the activity priority it ties with their repo rules,
// leaving that time unmapped, and it takes over the repos without a rule.

// maxReachRepos caps the repos a dir warning names.
const maxReachRepos = 10

// dirReach is what a dir rule on dir also matches.
type dirReach struct {
	dir string
	// root and home: dir is a file system root, or the home directory or
	// one of its ancestors.
	root, home bool
	// repos are the known repos whose root is at or below dir.
	repos []repoDoc
}

// reachOf computes the reach of a dir rule on dir, given the known repos
// and the user's home directory ("" when unknown). "~" and "~/…" stand
// for home.
func reachOf(dir string, repos []repoDoc, home string) dirReach {
	r := dirReach{dir: dir}
	home = slashClean(home)
	d := strings.TrimSpace(dir)
	tilde := d == "~"
	if x, ok := expandHome(d, home); ok {
		d = x
	}
	d = slashClean(d)
	if d == "" {
		return r
	}
	r.root = filepath.Dir(filepath.FromSlash(d)) == filepath.FromSlash(d)
	r.home = tilde || (home != "" && underDir(home, d))
	for _, repo := range repos {
		if underDir(slashClean(repo.Root), d) {
			r.repos = append(r.repos, repo)
		}
	}
	return r
}

// broad reports whether a dir rule with this reach needs a test first.
func (r dirReach) broad() bool { return r.root || r.home || len(r.repos) > 0 }

// describe says what else the rule matches, for warnings and refusals.
func (r dirReach) describe() string {
	var b strings.Builder
	fmt.Fprintf(&b, "a dir rule on %s matches all coding-agent activity at or below it, repositories included", r.dir)
	switch {
	case r.root:
		b.WriteString(" (it is a file system root)")
	case r.home:
		b.WriteString(" (it covers the home directory)")
	}
	if len(r.repos) > 0 {
		b.WriteString("; it would also match these repos:")
		for i, repo := range r.repos {
			if i == maxReachRepos {
				fmt.Fprintf(&b, " and %d more", len(r.repos)-i)
				break
			}
			sep := ","
			if i == 0 {
				sep = ""
			}
			fmt.Fprintf(&b, "%s %s (%s)", sep, repo.Name, repo.Root)
		}
	}
	b.WriteString(". Enabled at the same priority as their repo rules it ties with them, which leaves that time unmapped, and it takes over repos that have no rule")
	return b.String()
}

// slashClean is the engine's path form: cleaned, slash-separated.
func slashClean(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// expandHome expands a leading "~" or "~/" in dir to home; ok is false
// when dir has no such prefix or home is unknown.
func expandHome(dir, home string) (string, bool) {
	if home == "" || (dir != "~" && !strings.HasPrefix(dir, "~/")) {
		return dir, false
	}
	return slashClean(home + strings.TrimPrefix(dir, "~")), true
}

// driveOf returns the drive letter prefix of a slash path ("C:"), or "".
// Windows drive letters are case-insensitive, so [underDir] compares them
// with EqualFold (on every OS: elsewhere such a path is relative and never
// a dir rule's value, see dirValue).
func driveOf(p string) string {
	if len(p) >= 2 && p[1] == ':' && ('a' <= p[0] && p[0] <= 'z' || 'A' <= p[0] && p[0] <= 'Z') {
		return p[:2]
	}
	return ""
}

// underDir reports whether p is dir or inside it (the engine's atOrBelow,
// with drive letters compared case-insensitively).
func underDir(p, dir string) bool {
	if dir == "" || p == "" {
		return false
	}
	if vp, vd := driveOf(p), driveOf(dir); vp != "" || vd != "" {
		if !strings.EqualFold(vp, vd) {
			return false
		}
		p, dir = p[len(vp):], dir[len(vd):]
		if dir == "" || p == "" {
			return dir == p
		}
	}
	if p == dir {
		return true
	}
	if strings.HasSuffix(dir, "/") {
		return strings.HasPrefix(p, dir)
	}
	return strings.HasPrefix(p, dir+"/")
}

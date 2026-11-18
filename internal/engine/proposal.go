package engine

import (
	"cmp"
	"math/big"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/model"
)

// maxListed is how many commit subjects or paths a description lists.
const maxListed = 3

// meetingTemplate is the description template of meeting proposals (§6.5).
const meetingTemplate = "{title}"

// itemLabel is the evidence caption of an item: "repo · branch" for a turn,
// the title for a meeting.
func (r *run) itemLabel(it *item, link *model.WorktreeLink) string {
	if it.kind == model.EvidenceMeeting {
		return r.meetings[it.meet].occ.Title
	}
	seg := r.pieces[r.att[it.att].piece].seg
	name := r.repoName(seg)
	if link != nil {
		name = r.parentLane(link).Label
	}
	if seg.Branch != "" {
		return name + " · " + seg.Branch
	}
	return name
}

// proposal turns a prop into the model type: evidence, description and
// confidence (PLAN.md §6.1 step 8, §6.5).
func (r *run) proposal(p *prop) model.Proposal {
	type evAcc struct {
		kind  model.EvidenceKind
		units int64
		label string
	}
	ev := map[string]*evAcc{}
	ruleUnits := map[string]int64{}
	var turnUnits, meetUnits int64
	repoUnits := map[string]int64{} // repo name → units
	pieceUnits := map[int]int64{}   // piece → units
	turnRefUnits := map[int]int64{} // turn index → units
	meetingUnits := map[int]int64{} // meeting index → units
	repoIDs := map[string]bool{}
	lowReasons := false
	idxs := make([]int, 0, len(p.units))
	for idx := range p.units {
		idxs = append(idxs, idx)
	}
	slices.Sort(idxs)
	for _, idx := range idxs {
		u := p.units[idx]
		it := &r.items[idx]
		a := ev[it.ref]
		if a == nil {
			a = &evAcc{kind: it.kind}
			ev[it.ref] = a
		}
		a.units += u
		ruleUnits[it.m.ruleID] += u
		if it.kind == model.EvidenceMeeting {
			meetUnits += u
			meetingUnits[it.meet] += u
			a.label = r.meetings[it.meet].occ.Title
			if r.meetings[it.meet].tentative {
				lowReasons = true
			}
			continue
		}
		turnUnits += u
		pi := r.att[it.att].piece
		pc := &r.pieces[pi]
		pieceUnits[pi] += u
		turnRefUnits[pc.turn] += u
		repoUnits[r.repoName(pc.seg)] += u
		if pc.seg.RepoID != "" {
			repoIDs[pc.seg.RepoID] = true
		}
		if r.turns[pc.turn].capped {
			lowReasons = true
		}
	}
	// Each turn ref's label comes from its largest piece.
	for _, pi := range sortedByUnits(pieceUnits) {
		pc := &r.pieces[pi]
		if a := ev[r.turns[pc.turn].ref]; a != nil && a.label == "" {
			seg := pc.seg
			a.label = r.repoName(seg)
			if seg.Branch != "" {
				a.label += " · " + seg.Branch
			}
		}
	}

	out := model.Proposal{
		ID: p.id, Start: p.iv.Start, End: p.iv.End, Key: r.keys[p.key],
		Evidence: []model.Evidence{}, ConflictIDs: nonNil(r.propConflicts[p.id]),
		RuleID: topString(ruleUnits),
	}
	for ref, a := range ev {
		out.Evidence = append(out.Evidence, model.Evidence{Kind: a.kind, Ref: ref, Seconds: secondsOf(a.units), Label: a.label})
	}
	slices.SortFunc(out.Evidence, func(a, b model.Evidence) int {
		return cmp.Or(cmp.Compare(b.Seconds, a.Seconds), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Ref, b.Ref))
	})
	var commits []model.Commit
	for _, c := range r.in.Commits {
		if repoIDs[c.RepoID] && !c.AuthorTime.Before(p.iv.Start) && c.AuthorTime.Before(p.iv.End) {
			commits = append(commits, c)
			out.Evidence = append(out.Evidence, model.Evidence{Kind: model.EvidenceCommit, Ref: c.SHA, Seconds: 0, Label: c.Subject})
		}
	}

	// Description.
	var tpl string
	if m := r.mappingOfRule(out.RuleID, p); m != nil {
		tpl = m.tpl
	}
	vars := map[string]string{}
	if pr, ok := r.projects[out.Key.ProjectID]; ok {
		vars["project"] = pr.Name
	}
	if t, ok := r.tasks[out.Key.TaskID]; ok {
		vars["task"] = t.Name
	}
	if mt := sortedByUnits(meetingUnits); len(mt) > 0 {
		vars["title"] = r.meetings[mt[0]].occ.Title
	}
	if meetUnits >= turnUnits && meetUnits > 0 {
		if tpl == "" {
			tpl = meetingTemplate
		}
	} else {
		if tpl == "" {
			tpl = r.s.DescriptionTemplate
		}
		if tpl == "" {
			tpl = model.DefaultSettings(model.UpdateSourceOff).DescriptionTemplate
		}
		repos := sortedStringsByUnits(repoUnits)
		vars["repo"] = strings.Join(repos, ", ")
		if top := sortedByUnits(pieceUnits); len(top) > 0 {
			br := r.pieces[top[0]].seg.Branch
			vars["branch"] = br
			vars["branch_ticket"] = r.ticket.FindString(br)
		}
		var subjects []string
		for _, c := range commits {
			if !slices.Contains(subjects, c.Subject) && len(subjects) < maxListed {
				subjects = append(subjects, c.Subject)
			}
		}
		vars["top_commit_subjects"] = strings.Join(subjects, "; ")
		var paths []string
		for _, ti := range sortedByUnits(turnRefUnits) {
			t := r.turns[ti].t
			for _, fp := range t.FilePaths {
				if isDirOfTurn(t, fp) {
					continue // a Grep/Glob path over the repo or cwd says nothing
				}
				b := path.Base(cleanSlash(fp))
				if !slices.Contains(paths, b) && len(paths) < maxListed {
					paths = append(paths, b)
				}
			}
		}
		vars["top_paths"] = strings.Join(paths, ", ")
	}
	out.Description = renderTemplate(tpl, vars)

	out.Confidence = r.confidenceOf(p, out, turnUnits, meetUnits, lowReasons)
	return out
}

// isDirOfTurn reports whether p is the repo root or a working directory of t.
func isDirOfTurn(t *model.Turn, p string) bool {
	p = cleanSlash(p)
	for _, seg := range t.Segments {
		if p == cleanSlash(seg.RepoRoot) || p == cleanSlash(seg.Cwd) {
			return true
		}
	}
	return false
}

// confidenceOf grades a proposal (PLAN.md §6.1 "Confidence"):
//   - low: a tentative meeting, a capped (unattended) turn, a fragmented
//     cell, or no project;
//   - high: one source (only Claude turns, or only meetings; commits are
//     corroborating point evidence and do not count as a source), an
//     average cell coverage of at least 0.8, and no (non-ignored) conflicts;
//   - medium otherwise.
func (r *run) confidenceOf(p *prop, out model.Proposal, turnUnits, meetUnits int64, low bool) model.Confidence {
	// Average cell coverage, exactly: Σ winUnits/(freeLen·W) over the cells,
	// compared with 0.8·n as rationals (a day can sit exactly on 0.8).
	sum := new(big.Rat)
	for _, ci := range p.cells {
		c := &r.cells[ci]
		low = low || c.frag
		sum.Add(sum, big.NewRat(c.winUnits, int64(c.freeLen)*fullWeight))
	}
	if low || out.Key.ProjectID == "" {
		return model.ConfidenceLow
	}
	oneSource := (turnUnits == 0) != (meetUnits == 0)
	highCover := sum.Mul(sum, big.NewRat(5, 1)).Cmp(big.NewRat(4*int64(len(p.cells)), 1)) >= 0 // avg ≥ 4/5
	if oneSource && len(p.cells) > 0 && highCover && len(out.ConflictIDs) == 0 {
		return model.ConfidenceHigh
	}
	return model.ConfidenceMedium
}

// mappingOfRule finds the mapping that carries ruleID among the proposal's items.
func (r *run) mappingOfRule(ruleID string, p *prop) *mapping {
	if ruleID == "" {
		return nil
	}
	for idx := range p.units {
		if m := r.items[idx].m; m.ruleID == ruleID {
			return m
		}
	}
	return nil
}

// sortedByUnits returns the map's keys by descending units, then ascending key.
func sortedByUnits(m map[int]int64) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b int) int { return cmp.Or(cmp.Compare(m[b], m[a]), cmp.Compare(a, b)) })
	return out
}

func sortedStringsByUnits(m map[string]int64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		if k != "" {
			out = append(out, k)
		}
	}
	slices.SortFunc(out, func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), cmp.Compare(a, b)) })
	return out
}

var placeholderRe = regexp.MustCompile(`\{([a-z_|]+)\}`)

// renderTemplate fills a description template (PLAN.md §6.5). A placeholder
// is {name} or {a|b|…}: the first alternative with a non-empty value wins.
// Unknown names are empty. Separators (· — - : , ; |) left dangling by empty
// values are removed, and runs of spaces collapse to one.
//
// Variables: repo, branch, branch_ticket (ticket_regex over the branch),
// top_commit_subjects (up to 3, "; "), top_paths (up to 3 base names, ", "),
// title (the meeting title), project and task (catalog names).
func renderTemplate(tpl string, vars map[string]string) string {
	s := placeholderRe.ReplaceAllStringFunc(tpl, func(m string) string {
		for _, alt := range strings.Split(m[1:len(m)-1], "|") {
			if v := vars[alt]; v != "" {
				return v
			}
		}
		return ""
	})
	words := strings.Fields(s)
	isSep := func(w string) bool { return strings.Trim(w, "·—–-:,;|") == "" }
	var out []string
	for _, w := range words {
		if isSep(w) {
			if len(out) == 0 {
				continue // leading separator
			}
			if isSep(out[len(out)-1]) {
				out[len(out)-1] = w // keep the later of two adjacent separators
				continue
			}
		}
		out = append(out, w)
	}
	for len(out) > 0 && isSep(out[len(out)-1]) {
		out = out[:len(out)-1]
	}
	return strings.Join(out, " ")
}

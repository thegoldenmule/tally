package mcpserver

import (
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// Output shaping and privacy (docs/MCP-PLAN.md §5.1 "Outputs name things",
// §7). Every tool output is built here or in a tool file from scratch,
// never by passing an API document through, so a field the API adds later
// does not reach the model until someone adds it on purpose. Left out by
// construction:
//   - MeetingBlock.meeting_url (it can carry passcodes);
//   - Repo.user_email and Repo.remote_url;
//   - the DayModel settings snapshot;
//   - evidence refs (session/prompt ids, occurrence keys, full SHAs) in
//     summary mode, and the prompt id an unattended_cap conflict's detail
//     names (conflictDetail); conflict session ids, occurrence keys and
//     candidate refs always;
//   - ActivityLane.repo_root in day output (list_rules gives repo roots).
// Prompt, command and other blob text never reaches the API at all.
// privacy_test.go checks every read tool against canaries.

// ref names a catalog item: {id, code, name}. Code and name are empty for
// an id the catalog does not know.
type ref struct {
	ID   string `json:"id"`
	Code string `json:"code,omitempty"`
	Name string `json:"name,omitempty"`
}

// projectRef names project id, or nil for "".
func (c *catalog) projectRef(id string) *ref {
	if id == "" {
		return nil
	}
	p := c.projects[id]
	return &ref{ID: id, Code: p.Code, Name: p.Name}
}

// taskRef names task id, or nil for "".
func (c *catalog) taskRef(id string) *ref {
	if id == "" {
		return nil
	}
	t := c.tasks[id]
	return &ref{ID: id, Code: t.Code, Name: t.Name}
}

// shaper formats one day's (or one range's) model values: times in loc,
// catalog ids as refs.
type shaper struct {
	cat *catalog
	loc *time.Location
}

func (sh shaper) t(t time.Time) string { return fmtTime(t, sh.loc) }

// entryOut is the compact entry form every tool returns.
type entryOut struct {
	ID          string `json:"id"`
	Version     int64  `json:"version"`
	Start       string `json:"start"`
	End         string `json:"end"`
	Minutes     int64  `json:"minutes"`
	Project     *ref   `json:"project"`
	Task        *ref   `json:"task,omitempty"`
	Description string `json:"description"`
	Billable    bool   `json:"billable"`
	Origin      string `json:"origin"`
}

func (sh shaper) entry(e model.Entry) entryOut {
	return entryOut{ID: e.ID, Version: e.Version, Start: sh.t(e.Start), End: sh.t(e.End), Minutes: spanMinutes(e.Start, e.End),
		Project: sh.cat.projectRef(e.ProjectID), Task: sh.cat.taskRef(e.TaskID), Description: e.Description,
		Billable: e.Billable, Origin: string(e.Origin)}
}

// gapMarkOut is a gap mark (break, personal, …).
type gapMarkOut struct {
	GapID string `json:"gap_id"`
	Start string `json:"start"`
	End   string `json:"end"`
	Kind  string `json:"kind"`
}

func (sh shaper) gapMark(g model.GapMark) gapMarkOut {
	return gapMarkOut{GapID: g.GapID, Start: sh.t(g.Start), End: sh.t(g.End), Kind: string(g.Kind)}
}

// evidenceOut is one piece of evidence behind a suggestion. In summary
// mode the evidence of one kind and label is merged (minutes summed, count
// kept) and refs are left out; full mode lists each piece with its ref.
type evidenceOut struct {
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	Minutes int64  `json:"minutes"`
	Count   int    `json:"count,omitempty"`
	Ref     string `json:"ref,omitempty"`
}

func evidence(ev []model.Evidence, full bool) []evidenceOut {
	out := []evidenceOut{}
	if full {
		for _, e := range ev {
			out = append(out, evidenceOut{Kind: string(e.Kind), Label: e.Label, Minutes: minutesOf(e.Seconds), Ref: e.Ref})
		}
		return out
	}
	type key struct{ kind, label string }
	idx := map[key]int{}
	secs := []int64{}
	for _, e := range ev {
		k := key{string(e.Kind), e.Label}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, evidenceOut{Kind: k.kind, Label: k.label})
			secs = append(secs, 0)
		}
		out[i].Count++
		secs[i] += e.Seconds
	}
	for i := range out {
		out[i].Minutes = minutesOf(secs[i])
	}
	return out
}

// suggestionOut is an engine proposal ("suggestion" in tool vocabulary).
// A nil project means the suggestion needs one (needs_project).
type suggestionOut struct {
	ID           string        `json:"id"`
	Start        string        `json:"start"`
	End          string        `json:"end"`
	Minutes      int64         `json:"minutes"`
	Project      *ref          `json:"project"`
	NeedsProject bool          `json:"needs_project,omitempty"`
	Task         *ref          `json:"task,omitempty"`
	Billable     bool          `json:"billable"`
	Confidence   string        `json:"confidence"`
	Description  string        `json:"description"`
	Evidence     []evidenceOut `json:"evidence"`
	ConflictIDs  []string      `json:"conflict_ids"`
}

func (sh shaper) suggestion(p model.Proposal, full bool) suggestionOut {
	return suggestionOut{ID: p.ID, Start: sh.t(p.Start), End: sh.t(p.End), Minutes: spanMinutes(p.Start, p.End),
		Project: sh.cat.projectRef(p.Key.ProjectID), NeedsProject: p.Key.ProjectID == "", Task: sh.cat.taskRef(p.Key.TaskID),
		Billable: p.Key.Billable, Confidence: string(p.Confidence), Description: p.Description,
		Evidence: evidence(p.Evidence, full), ConflictIDs: nonNil(p.ConflictIDs)}
}

// candidateOut is one claim competing in a conflict.
type candidateOut struct {
	CandidateID string `json:"candidate_id"`
	Project     *ref   `json:"project"`
	Task        *ref   `json:"task,omitempty"`
	Billable    bool   `json:"billable"`
	RuleID      string `json:"rule_id,omitempty"`
	Label       string `json:"label,omitempty"`
	Minutes     int64  `json:"minutes"`
	Source      string `json:"source"`
}

// conflictOut is something to resolve before approving.
type conflictOut struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Start         string         `json:"start"`
	End           string         `json:"end"`
	Detail        string         `json:"detail,omitempty"`
	EntryIDs      []string       `json:"entry_ids"`
	SuggestionIDs []string       `json:"suggestion_ids"`
	Candidates    []candidateOut `json:"candidates"`
}

// conflict shapes c in summary form (get_day full mode puts the engine's
// detail back).
func (sh shaper) conflict(c model.Conflict) conflictOut {
	out := conflictOut{ID: c.ID, Kind: string(c.Kind), Start: sh.t(c.Start), End: sh.t(c.End), Detail: conflictDetail(c),
		EntryIDs: nonNil(c.EntryIDs), SuggestionIDs: nonNil(c.ProposalIDs), Candidates: []candidateOut{}}
	for _, k := range c.Candidates {
		out.Candidates = append(out.Candidates, candidateOut{CandidateID: k.CandidateID, Project: sh.cat.projectRef(k.Key.ProjectID), Task: sh.cat.taskRef(k.Key.TaskID),
			Billable: k.Key.Billable, RuleID: k.RuleID, Label: k.Label, Minutes: minutesOf(k.Seconds), Source: string(k.Source)})
	}
	return out
}

// conflictDetail is c's detail without opaque ids: the engine's
// unattended_cap detail starts "Turn <prompt id> ran ..."
// (internal/engine/conflicts.go), which becomes "A turn ran ...".
func conflictDetail(c model.Conflict) string {
	d := c.Detail
	if c.Kind == model.ConflictUnattendedCap && strings.HasPrefix(d, "Turn ") {
		if i := strings.Index(d, " ran "); i > 0 {
			return "A turn" + d[i:]
		}
	}
	return d
}

// nonNil returns s, or an empty slice for nil (outputs carry [] not null).
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

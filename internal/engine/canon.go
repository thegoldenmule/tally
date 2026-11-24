package engine

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// canonical returns a deep copy of in with every instant in UTC, every slice
// non-nil and sorted into a fixed order, so that Propose never depends on
// the order (or location) in which the caller supplied its inputs.
func canonical(in model.Inputs) model.Inputs {
	out := model.Inputs{
		Turns:                make([]model.Turn, len(in.Turns)),
		Interactions:         make([]model.Interaction, len(in.Interactions)),
		Meetings:             make([]model.CalendarOccurrence, len(in.Meetings)),
		Commits:              make([]model.Commit, len(in.Commits)),
		Suspended:            make([]model.Interval, len(in.Suspended)),
		Entries:              make([]model.Entry, len(in.Entries)),
		GapMarks:             make([]model.GapMark, len(in.GapMarks)),
		Rules:                make([]model.Rule, len(in.Rules)),
		Repos:                make([]model.Repo, len(in.Repos)),
		DismissedProposalIDs: sortedSet(in.DismissedProposalIDs),
		DismissedRanges:      dismissedRanges(in.DismissedRanges),
		IgnoredConflictIDs:   sortedSet(in.IgnoredConflictIDs),
		Status:               in.Status,
		EntriesHash:          in.EntriesHash,
	}
	if out.Status == "" {
		out.Status = model.DayOpen
	}
	if in.ApprovedAt != nil {
		t := in.ApprovedAt.UTC()
		out.ApprovedAt = &t
	}
	for i, t := range in.Turns {
		t.PromptAt = t.PromptAt.UTC()
		t.LastHeartbeatAt = t.LastHeartbeatAt.UTC()
		t.Heartbeats = slices.Clone(t.Heartbeats)
		for i := range t.Heartbeats {
			t.Heartbeats[i] = t.Heartbeats[i].UTC()
		}
		slices.SortFunc(t.Heartbeats, time.Time.Compare)
		t.Heartbeats = slices.CompactFunc(t.Heartbeats, time.Time.Equal)
		if t.EndedAt != nil {
			e := t.EndedAt.UTC()
			t.EndedAt = &e
		}
		segs := make([]model.TurnSegment, len(t.Segments))
		for j, s := range t.Segments {
			s.At = s.At.UTC()
			segs[j] = s
		}
		slices.SortStableFunc(segs, func(a, b model.TurnSegment) int { return a.At.Compare(b.At) })
		t.Segments = segs
		t.FilePaths = sortedSet(t.FilePaths)
		out.Turns[i] = t
	}
	slices.SortFunc(out.Turns, func(a, b model.Turn) int {
		return cmp.Or(a.PromptAt.Compare(b.PromptAt), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.PromptID, b.PromptID))
	})
	for i, x := range in.Interactions {
		x.At = x.At.UTC()
		out.Interactions[i] = x
	}
	slices.SortFunc(out.Interactions, func(a, b model.Interaction) int {
		return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.PromptID, b.PromptID), cmp.Compare(a.Detail, b.Detail), cmp.Compare(a.Cwd, b.Cwd), cmp.Compare(a.RepoID, b.RepoID))
	})
	for i, m := range in.Meetings {
		m.Start, m.End = m.Start.UTC(), m.End.UTC()
		out.Meetings[i] = m
	}
	slices.SortFunc(out.Meetings, func(a, b model.CalendarOccurrence) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.OccurrenceKey, b.OccurrenceKey), cmp.Compare(a.SourceID, b.SourceID))
	})
	for i, c := range in.Commits {
		c.AuthorTime, c.CommitterTime = c.AuthorTime.UTC(), c.CommitterTime.UTC()
		c.FilesChanged = sortedSet(c.FilesChanged)
		out.Commits[i] = c
	}
	slices.SortFunc(out.Commits, func(a, b model.Commit) int {
		return cmp.Or(a.AuthorTime.Compare(b.AuthorTime), cmp.Compare(a.RepoID, b.RepoID), cmp.Compare(a.SHA, b.SHA))
	})
	for i, s := range in.Suspended {
		out.Suspended[i] = model.Interval{Start: s.Start.UTC(), End: s.End.UTC()}
	}
	slices.SortFunc(out.Suspended, cmpInterval)
	for i, e := range in.Entries {
		e.Start, e.End = e.Start.UTC(), e.End.UTC()
		out.Entries[i] = e
	}
	slices.SortFunc(out.Entries, func(a, b model.Entry) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.ID, b.ID))
	})
	for i, g := range in.GapMarks {
		g.Start, g.End = g.Start.UTC(), g.End.UTC()
		out.GapMarks[i] = g
	}
	slices.SortFunc(out.GapMarks, func(a, b model.GapMark) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.GapID, b.GapID))
	})
	copy(out.Rules, in.Rules)
	slices.SortFunc(out.Rules, func(a, b model.Rule) int {
		return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.ID, b.ID))
	})
	out.Catalog = model.Catalog{
		Clients:  slices.Clone(in.Catalog.Clients),
		Projects: slices.Clone(in.Catalog.Projects),
		Tasks:    slices.Clone(in.Catalog.Tasks),
	}
	if out.Catalog.Clients == nil {
		out.Catalog.Clients = []model.Client{}
	}
	if out.Catalog.Projects == nil {
		out.Catalog.Projects = []model.Project{}
	}
	if out.Catalog.Tasks == nil {
		out.Catalog.Tasks = []model.Task{}
	}
	slices.SortFunc(out.Catalog.Clients, func(a, b model.Client) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(out.Catalog.Projects, func(a, b model.Project) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(out.Catalog.Tasks, func(a, b model.Task) int { return cmp.Compare(a.ID, b.ID) })
	for i, r := range in.Repos {
		r.FirstSeen, r.LastSeen = r.FirstSeen.UTC(), r.LastSeen.UTC()
		out.Repos[i] = r
	}
	slices.SortFunc(out.Repos, func(a, b model.Repo) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

func cmpInterval(a, b model.Interval) int {
	return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End))
}

// sortedSet returns the sorted, de-duplicated, non-nil copy of s.
func sortedSet(s []string) []string {
	out := slices.Clone(s)
	if out == nil {
		out = []string{}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// dismissedRanges returns the non-empty ranges in UTC, merged per project
// and sorted; nil when there are none, so the field stays out of the JSON
// and the hash.
func dismissedRanges(in []model.DismissedRange) []model.DismissedRange {
	byProject := map[string][]intervals.Interval{}
	for _, d := range in {
		if d.Start.Before(d.End) {
			byProject[d.ProjectID] = append(byProject[d.ProjectID], intervals.New(d.Start.UTC(), d.End.UTC()))
		}
	}
	var out []model.DismissedRange
	for project, ivs := range byProject {
		for _, iv := range intervals.Union(ivs) {
			out = append(out, model.DismissedRange{ProjectID: project, Start: iv.Start, End: iv.End})
		}
	}
	slices.SortFunc(out, func(a, b model.DismissedRange) int {
		return cmp.Or(a.Start.Compare(b.Start), a.End.Compare(b.End), cmp.Compare(a.ProjectID, b.ProjectID))
	})
	return out
}

// ProposalID returns the deterministic id of a proposal (PLAN.md §6.1 step 8):
//
//	"p-" + hex(SHA-256(join("\x00", "tally/proposal/v1", date, start, end,
//	                         project_id, task_id, billable)))[:32]
//
// where date is "YYYY-MM-DD", start and end are UTC RFC 3339 with
// nanoseconds ([time.RFC3339Nano]) and billable is "true" or "false".
//
// The id depends on nothing else (not on evidence, confidence or engine
// internals), so UI selection is stable across regeneration. proposal.dismissed
// events record these ids, and the engine leaves out every proposal whose id
// is dismissed. Since the id changes with the range, a dismissal also
// records the proposal's range and project (Inputs.DismissedRanges), and the
// engine keeps later proposals for that project out of that time.
func ProposalID(day model.LocalDate, start, end time.Time, key model.ProjectKey) string {
	return "p-" + hashParts("tally/proposal/v1", day.String(), ts(start), ts(end), key.ProjectID, key.TaskID, boolStr(key.Billable))
}

// ConflictID returns the deterministic id of a conflict:
//
//	"c-" + hex(SHA-256(join("\x00", "tally/conflict/v1", kind, start, end,
//	                         refs...)))[:32]
//
// with refs sorted. The engine's refs are the conflict's entry ids, session
// ids, occurrence keys, the turn refs it is about and its candidate keys
// ("project|task|billable"), never proposal ids, so ignoring a conflict
// (conflict.ignored) survives changes that only move proposals around.
func ConflictID(kind model.ConflictKind, start, end time.Time, refs []string) string {
	parts := append([]string{"tally/conflict/v1", string(kind), ts(start), ts(end)}, sortedSet(refs)...)
	return "c-" + hashParts(parts...)
}

func hashParts(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func keyString(k model.ProjectKey) string {
	return k.ProjectID + "|" + k.TaskID + "|" + boolStr(k.Billable)
}

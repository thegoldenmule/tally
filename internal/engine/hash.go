package engine

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// InputsHash returns the same review and cache key as Propose.
func InputsHash(day model.LocalDate, tz *time.Location, in model.Inputs, s model.Settings) string {
	r := newRun(day, tz, in, s)
	var changed bool
	if s.Conflicts.PreferClient && len(in.Turns) > 0 && len(in.Meetings) > 0 && len(in.Catalog.Clients) > 0 {
		r.prepareItems()
		if len(r.settlements) > 0 {
			_, changed = r.review()
		}
	} else if len(r.parents) > 0 {
		r.indexSessions()
		r.timeTurns()
	}
	return r.inputsHash(changed)
}

// hashedSettings is model.Settings as the inputs hash sees it: without
// mcp. mcp.enabled only says whether Claude may reach the timesheet through
// MCP (docs/MCP-PLAN.md §3); nothing the engine computes depends on it. If
// it were hashed, flipping the switch would make every day's inputs_hash
// stale, so an accept or approve in an open review tab would get a 409.
// The outer MCP field hides the embedded one by its JSON name and is always
// nil, so "mcp" is omitted and the rest encodes as it did before the
// setting existed. The codex settings (whether and where the Codex session
// files are read, docs/CODEX-PLAN.md §3.6) are left out the same way: they
// change which inputs exist, not how the engine computes from them.
type hashedSettings struct {
	model.Settings
	// Changing the display goal must not invalidate a review.
	WeeklyGoalHours *struct{} `json:"weekly_goal_hours,omitempty"`
	MCP             *struct{} `json:"mcp,omitempty"`
	Codex           *struct{} `json:"codex,omitempty"`
}

// inputsHash is SHA-256 over a length-prefixed encoding of the engine
// version, day, zone, settings (as JSON) and every field of the canonical
// inputs, as 32 lowercase hex characters. TestHasherCoversInputs fails when
// a model type gains a field this encoder does not write.
func (r *run) inputsHash(changed bool) string {
	in := r.in
	version := ordinaryVersion
	var settings any = struct {
		hashedSettings
		Conflicts *model.ConflictSettings `json:"conflicts,omitempty"`
	}{hashedSettings: hashedSettings{Settings: r.s}}
	if changed {
		version = Version
		settings = hashedSettings{Settings: r.s}
	}
	w := &hasher{h: sha256.New(), buf: make([]byte, 0, 16<<10)}
	w.str("tally/inputs/v1")
	w.int(version)
	w.str(r.day.String())
	w.str(r.loc.String())
	encoded, _ := json.Marshal(settings) // a few hundred bytes; cannot fail
	w.str(string(encoded))

	w.int(len(in.Turns))
	for i, t := range in.Turns {
		w.str(t.SessionID, t.PromptID)
		w.time(t.PromptAt)
		w.timep(t.EndedAt)
		w.str(string(t.EndKind))
		w.time(t.LastHeartbeatAt)
		// Invalidate reviews made under the old cap and conflict rules. Short
		// turns retain their original encoding on ordinary and client days.
		end := t.LastHeartbeatAt.Add(heartbeatGrace)
		if t.EndedAt != nil {
			end = *t.EndedAt
		}
		if end.Sub(t.PromptAt) > r.s.MaxUnattendedTurn.Std() || len(t.Heartbeats) > 0 {
			w.str("turn-activity/v1")
			w.int(len(t.Heartbeats))
			for _, at := range t.Heartbeats {
				w.time(at)
			}
		}
		w.bool(t.Attended)
		w.int(len(t.Segments))
		for j, sg := range t.Segments {
			w.time(sg.At)
			w.str(sg.Cwd, sg.RepoID, sg.RepoRoot, sg.Branch)
			// Only tag folded time on this day. Padded inputs otherwise keep
			// their original encoding, including when a turn changes checkout.
			if parent := r.parents[&t.Segments[j]]; parent != nil && !r.repos[sg.RepoID].Ignored {
				ti := &r.turns[i]
				if intervals.Overlaps(ti.segmentInterval(j, ti.own), r.bounds) ||
					intervals.Overlaps(ti.segmentInterval(j, ti.engaged), r.bounds) {
					w.str("folded-lane/v3", laneOf(parent)) // v3: a checkout maps as its home unless a rule singles it out
				}
			}
		}
		w.strs(t.FilePaths)
		w.int(t.ToolCount)
		w.int(t.SubagentCount)
		w.str(t.Source, string(t.Agent.OrClaude()))
	}
	w.int(len(in.Interactions))
	for _, x := range in.Interactions {
		w.str(x.SessionID)
		w.time(x.At)
		w.str(string(x.Kind), x.Detail, x.PromptID, x.Cwd, x.RepoID, string(x.Agent.OrClaude()))
	}
	w.int(len(in.Meetings))
	for _, m := range in.Meetings {
		w.str(m.OccurrenceKey, m.SourceID)
		w.time(m.Start)
		w.time(m.End)
		w.bool(m.AllDay)
		w.str(m.Title, string(m.Status), string(m.MyRSVP), string(m.Transparency))
		w.bool(m.OrganizerIsMe)
		w.str(m.Organizer)
		w.int(m.AttendeeCount)
		w.str(m.MeetingURL, m.Hash)
	}
	w.int(len(in.Commits))
	for _, c := range in.Commits {
		w.str(c.RepoID, c.SHA)
		w.time(c.AuthorTime)
		w.time(c.CommitterTime)
		w.str(c.Subject)
		w.strs(c.FilesChanged)
		w.str(c.AuthorEmail)
	}
	w.int(len(in.Suspended))
	for _, iv := range in.Suspended {
		w.time(iv.Start)
		w.time(iv.End)
	}
	w.int(len(in.Entries))
	for _, e := range in.Entries {
		w.str(e.ID)
		w.int(int(e.Version))
		w.str(e.Date.String())
		w.time(e.Start)
		w.time(e.End)
		w.str(e.ProjectID, e.TaskID, e.Description)
		w.bool(e.Billable)
		w.str(string(e.Origin))
	}
	w.int(len(in.GapMarks))
	for _, g := range in.GapMarks {
		w.str(g.GapID, g.Date.String())
		w.time(g.Start)
		w.time(g.End)
		w.str(string(g.Kind))
	}
	w.int(len(in.Rules))
	for _, r := range in.Rules {
		w.str(r.ID)
		w.int(r.Priority)
		w.bool(r.Enabled)
		w.str(string(r.Match.Kind), r.Match.Value, r.Match.RepoID)
		w.str(r.Then.ProjectID, r.Then.TaskID)
		w.boolp(r.Then.Billable)
		w.str(r.Then.DescriptionTemplate)
	}
	w.int(len(in.Catalog.Clients))
	for _, c := range in.Catalog.Clients {
		w.str(c.ID, c.Code, c.Name)
		w.bool(c.BillableDefault)
		w.refs(c.ExternalRefs)
		w.bool(c.Archived)
	}
	w.int(len(in.Catalog.Projects))
	for _, p := range in.Catalog.Projects {
		w.str(p.ID, p.ClientID, p.Code, p.Name)
		w.bool(p.BillableDefault)
		w.refs(p.ExternalRefs)
		w.bool(p.Archived)
	}
	w.int(len(in.Catalog.Tasks))
	for _, t := range in.Catalog.Tasks {
		w.str(t.ID, t.ProjectID, t.Code, t.Name)
		w.bool(t.BillableDefault)
		w.refs(t.ExternalRefs)
		w.bool(t.Archived)
	}
	w.int(len(in.Repos))
	for _, r := range in.Repos {
		w.str(r.ID, r.Root, r.RemoteURL, r.Name, r.UserEmail)
		// Preserve the historical encoding for catalog rows without git metadata.
		if r.MainRoot != "" {
			w.str("main_root", r.MainRoot)
		}
		w.time(r.FirstSeen)
		w.time(r.LastSeen)
		w.bool(r.Ignored)
	}
	w.strs(in.DismissedProposalIDs)
	w.strs(in.IgnoredConflictIDs)
	w.str(string(in.Status))
	w.timep(in.ApprovedAt)
	w.str(in.EntriesHash)
	// Appended only when present, so days without range dismissals keep
	// the hashes they had before ranges existed.
	if len(in.DismissedRanges) > 0 {
		w.str("dismissed_ranges")
		w.int(len(in.DismissedRanges))
		for _, iv := range in.DismissedRanges {
			w.str(iv.ProjectID)
			w.time(iv.Start)
			w.time(iv.End)
		}
	}
	w.flush()
	return hex.EncodeToString(w.h.Sum(nil)[:16])
}

// hasher writes length-prefixed values so that no two different inputs
// produce the same byte stream.
type hasher struct {
	h   hash.Hash
	buf []byte // pending bytes, flushed to h in chunks
}

func (w *hasher) flush() {
	w.h.Write(w.buf)
	w.buf = w.buf[:0]
}

func (w *hasher) int(v int) {
	w.buf = binary.AppendVarint(w.buf, int64(v))
	if len(w.buf) >= 8<<10 {
		w.flush()
	}
}

func (w *hasher) str(ss ...string) {
	for _, s := range ss {
		w.int(len(s))
		w.buf = append(w.buf, s...)
	}
}

func (w *hasher) strs(ss []string) {
	w.int(len(ss))
	w.str(ss...)
}

func (w *hasher) bool(b bool) {
	if b {
		w.int(1)
	} else {
		w.int(0)
	}
}

func (w *hasher) boolp(b *bool) {
	if b == nil {
		w.int(-1)
		return
	}
	w.bool(*b)
}

func (w *hasher) time(t time.Time) {
	w.int(int(t.Unix()))
	w.int(t.Nanosecond())
}

func (w *hasher) timep(t *time.Time) {
	if t == nil {
		w.int(-1)
		return
	}
	w.int(1)
	w.time(*t)
}

func (w *hasher) refs(m map[string]string) {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	w.int(len(keys))
	for _, k := range keys {
		w.str(k, m[k])
	}
}

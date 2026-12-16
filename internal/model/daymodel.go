package model

import "time"

// DayStatus is the review status of a day.
type DayStatus string

// DayStatus values. Entry commands on an approved day return HTTP 423 until
// the day is reopened (PLAN.md §5.2).
const (
	DayOpen     DayStatus = "open"
	DayApproved DayStatus = "approved"
)

// Confidence grades a proposal (PLAN.md §6.1 "Confidence").
type Confidence string

// Confidence values.
const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// EvidenceKind says what a piece of evidence is.
type EvidenceKind string

// EvidenceKind values.
const (
	EvidenceTurn    EvidenceKind = "turn"
	EvidenceMeeting EvidenceKind = "meeting"
	EvidenceCommit  EvidenceKind = "commit"
)

// Evidence explains why a proposal exists. Ref is "<session_id>/<prompt_id>"
// for a turn, the occurrence_key for a meeting and the commit sha for a
// commit. Seconds is the exact time it contributed (0 for commits, which are
// point evidence).
type Evidence struct {
	Kind    EvidenceKind `json:"kind" enum:"turn,meeting,commit"`
	Ref     string       `json:"ref"`
	Seconds int64        `json:"seconds"`
	// Label is a short human-readable caption (repo · branch, meeting title,
	// commit subject).
	Label string `json:"label,omitempty"`
}

// ProjectKey is the (project, task, billable) key the engine aggregates by
// (PLAN.md §6.1 step 7). An empty ProjectID means needs_project.
type ProjectKey struct {
	ProjectID string `json:"project_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Billable  bool   `json:"billable"`
}

// Proposal is an engine suggestion (a ghost block in the Suggested lane).
// Proposals are not stored; ID is deterministic, hash(date, start, end, key),
// so UI selection is stable across regeneration (PLAN.md §6.1 step 8).
type Proposal struct {
	ID          string     `json:"id"`
	Start       time.Time  `json:"start"`
	End         time.Time  `json:"end"`
	Key         ProjectKey `json:"key"`
	Description string     `json:"description"`
	Confidence  Confidence `json:"confidence" enum:"high,medium,low"`
	Evidence    []Evidence `json:"evidence"`
	// RuleID is the rule that mapped the project, if any.
	RuleID string `json:"rule_id,omitempty"`
	// ConflictIDs reference entries in DayModel.Conflicts.
	ConflictIDs []string `json:"conflict_ids"`
}

// Gap is a region inside work hours with no proposal, entry or gap mark
// (PLAN.md §6.1 step 9). Gaps are computed, never stored.
type Gap struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Seconds int64     `json:"seconds"`
}

// ConflictKind classifies a conflict (PLAN.md §6.1 step 10).
type ConflictKind string

// ConflictKind values.
const (
	ConflictMultitasking    ConflictKind = "multitasking"
	ConflictOverlap         ConflictKind = "overlap"
	ConflictFragmented      ConflictKind = "fragmented"
	ConflictUnattendedCap   ConflictKind = "unattended_cap"
	ConflictNeedsProject    ConflictKind = "needs_project"
	ConflictMeetingUnmapped ConflictKind = "meeting_unmapped"
)

// Conflict is something the user should resolve before approving. ID is
// deterministic (hash of kind, range and refs).
type Conflict struct {
	ID             string       `json:"id"`
	Kind           ConflictKind `json:"kind" enum:"multitasking,overlap,fragmented,unattended_cap,needs_project,meeting_unmapped"`
	Start          time.Time    `json:"start"`
	End            time.Time    `json:"end"`
	EntryIDs       []string     `json:"entry_ids"`
	ProposalIDs    []string     `json:"proposal_ids"`
	SessionIDs     []string     `json:"session_ids"`
	OccurrenceKeys []string     `json:"occurrence_keys"`
	// Candidates are the keys competing for the conflict's time, so the
	// conflicts drawer can offer "give the time to A / B" and "split evenly".
	// Empty for kinds with nothing to choose between (needs_project,
	// meeting_unmapped); an overlap of user entries lists them in EntryIDs.
	Candidates []ConflictCandidate `json:"candidates"`
	Detail     string              `json:"detail,omitempty"`
}

// ConflictCandidate is one claim competing in a conflict.
type ConflictCandidate struct {
	CandidateID string     `json:"candidate_id" doc:"Stable identity of this claim within the conflict, independent of candidate order or coverage"`
	Key         ProjectKey `json:"key"`
	// RuleID is the rule that mapped Key, if any.
	RuleID string `json:"rule_id,omitempty"`
	// Source says where the claim comes from.
	Source EvidenceKind `json:"source" enum:"turn,meeting,commit"`
	// Refs are the evidence refs behind this candidate (Evidence.Ref format).
	Refs []string `json:"refs"`
	// Seconds is the candidate's coverage inside the conflict range.
	Seconds int64  `json:"seconds"`
	Label   string `json:"label,omitempty"`
}

// MeetingBlock is a meeting in the Calendar lane.
type MeetingBlock struct {
	OccurrenceKey string        `json:"occurrence_key"`
	SourceID      string        `json:"source_id"`
	Title         string        `json:"title"`
	Start         time.Time     `json:"start"`
	End           time.Time     `json:"end"`
	AllDay        bool          `json:"all_day"`
	Status        MeetingStatus `json:"status" enum:"confirmed,tentative,cancelled"`
	MyRSVP        RSVP          `json:"my_rsvp" enum:"accepted,tentative,declined,needs_action,none"`
	Transparency  Transparency  `json:"transparency" enum:"opaque,transparent"`
	// Counted is true when the occurrence qualifies as busy time (PLAN.md §6.1 step 4).
	Counted bool `json:"counted"`
	// Key is the project mapping a rule gives the meeting (empty ProjectID:
	// unmapped), so dropping the block on the timesheet creates a mapped entry.
	Key        ProjectKey `json:"key"`
	RuleID     string     `json:"rule_id,omitempty"`
	MeetingURL string     `json:"meeting_url,omitempty"`
}

// ActivityBlockKind distinguishes raw turns from bridged attention.
type ActivityBlockKind string

// ActivityBlockKind values.
const (
	// ActivityTurn is a turn's engaged interval (lead-in, turn, tail).
	ActivityTurn ActivityBlockKind = "turn"
	// ActivityAttention is the post-sweep attention attributed to this key.
	ActivityAttention ActivityBlockKind = "attention"
)

// ActivityBlock is one block in a coding-agent activity sub-lane.
type ActivityBlock struct {
	Kind      ActivityBlockKind `json:"kind" enum:"turn,attention"`
	SessionID string            `json:"session_id"`
	// Agent is the coding agent of the block's turn, for its badge. The
	// engine always sets it: an input with no Agent is claude.
	Agent    Agent     `json:"agent" enum:"claude,codex"`
	PromptID string    `json:"prompt_id,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Branch   string    `json:"branch,omitempty"`
	// CheckoutRoot preserves the recorded path when the block shares its parent repo’s lane.
	CheckoutRoot   string `json:"checkout_root,omitempty"`
	CheckoutRepoID string `json:"checkout_repo_id,omitempty" doc:"Recorded repo id when folded into the parent lane"`
	// Capped is true when max_unattended_turn cut the turn short.
	Capped bool `json:"capped"`
	// Weight is the split_even coverage share (1 otherwise).
	Weight float64 `json:"weight"`
	// Key is the block's project mapping from rules (PLAN.md §6.4), so
	// dropping it on the timesheet creates an entry with that project. An
	// empty ProjectID means needs_project.
	Key    ProjectKey `json:"key"`
	RuleID string     `json:"rule_id,omitempty"`
}

// ActivityLane is the coding-agent sub-lane for one attribution key: a repo id, or
// "dir:<path>" outside git ([DirKey]).
type ActivityLane struct {
	Key      string          `json:"key"`
	Label    string          `json:"label"`
	RepoRoot string          `json:"repo_root,omitempty"`
	Blocks   []ActivityBlock `json:"blocks"`
}

// CommitMarker is a point in the Git lane.
type CommitMarker struct {
	RepoID  string    `json:"repo_id"`
	SHA     string    `json:"sha"`
	At      time.Time `json:"at"`
	Subject string    `json:"subject"`
}

// Lanes are the evidence lanes above the timesheet (PLAN.md §8.2). Agents
// are the coding-agent sub-lanes, one per repo or directory: Claude and
// Codex work in the same place share a sub-lane, and each block carries its
// agent (docs/CODEX-PLAN.md §3.5).
type Lanes struct {
	Calendar []MeetingBlock `json:"calendar"`
	Agents   []ActivityLane `json:"agents"`
	Commits  []CommitMarker `json:"commits"`
}

// ProjectTotal is the per-project total for a day or week.
type ProjectTotal struct {
	ProjectID       string `json:"project_id,omitempty"`
	EntrySeconds    int64  `json:"entry_seconds"`
	ProposedSeconds int64  `json:"proposed_seconds"`
	BillableSeconds int64  `json:"billable_seconds" doc:"Billable entry seconds"`
}

// Totals summarise a day.
type Totals struct {
	EntrySeconds    int64          `json:"entry_seconds"`
	ProposedSeconds int64          `json:"proposed_seconds"`
	GapSeconds      int64          `json:"gap_seconds"`
	MarkedSeconds   int64          `json:"marked_seconds" doc:"Seconds covered by gap marks"`
	ByProject       []ProjectTotal `json:"by_project"`
}

// DaySettings includes the client preference only on days it changed the review.
// GET /api/settings always returns the full configuration.
type DaySettings struct {
	Settings
	Conflicts ConflictSettings `json:"conflicts,omitzero"`
	// The weekly goal is a display preference, excluded from engine snapshots.
	WeeklyGoalHours *float64 `json:"weekly_goal_hours,omitempty" hidden:"true"`
}

// DayModel is the engine output for one local day plus the stored state the
// day view needs (GET /api/days/{date}, PLAN.md §6, §9). Same inputs must give
// byte-identical JSON.
type DayModel struct {
	Date LocalDate `json:"date"`
	// Timezone is the resolved IANA zone the day was computed in.
	Timezone string `json:"timezone"`
	// Start and End are the local day's bounds as UTC instants (23 or 25 hours
	// apart on DST days).
	Start         time.Time `json:"start"`
	End           time.Time `json:"end"`
	EngineVersion int       `json:"engine_version"`
	// InputsHash keys the in-memory proposal cache.
	InputsHash  string     `json:"inputs_hash"`
	Status      DayStatus  `json:"status" enum:"open,approved"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	EntriesHash string     `json:"entries_hash,omitempty"`
	// ReadyForReview is true once review_time has passed on this day. The
	// engine reads no clock, so the API handler sets it.
	ReadyForReview bool `json:"ready_for_review"`
	// WorkHours are today's work ranges as UTC intervals.
	WorkHours []Interval `json:"work_hours"`
	Lanes     Lanes      `json:"lanes"`
	Proposals []Proposal `json:"proposals"`
	Entries   []Entry    `json:"entries"`
	GapMarks  []GapMark  `json:"gap_marks"`
	Gaps      []Gap      `json:"gaps"`
	Conflicts []Conflict `json:"conflicts"`
	// DismissedProposalIDs and IgnoredConflictIDs echo Inputs: the engine
	// leaves those proposals out of Proposals (their time stays a gap) and
	// those conflicts out of Conflicts. The UI uses them for "undismiss".
	DismissedProposalIDs []string    `json:"dismissed_proposal_ids"`
	IgnoredConflictIDs   []string    `json:"ignored_conflict_ids"`
	Totals               Totals      `json:"totals"`
	Settings             DaySettings `json:"settings" doc:"Settings snapshot the day was computed with"`
}

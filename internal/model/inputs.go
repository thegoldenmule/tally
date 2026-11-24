package model

import "time"

// Interval is a half-open UTC time range [Start, End).
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// DismissedRange is the time a dismissed proposal covered and the project
// it suggested ("" for an unassigned proposal).
type DismissedRange struct {
	ProjectID string    `json:"project_id,omitempty"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

// TurnEndKind says how a turn ended.
type TurnEndKind string

// TurnEndKind values. An interrupted Claude turn (Esc) emits no hook at all
// (C0), so its EndKind is TurnEndNone and the engine applies the fallback
// rule of [Turn] (PLAN.md §6.1 step 1). Codex records its interruptions
// (turn_aborted), so an interrupted Codex turn has an EndedAt with
// TurnEndInterrupted (docs/CODEX-PLAN.md §3.4).
const (
	TurnEndStop        TurnEndKind = "stop"
	TurnEndStopFailure TurnEndKind = "stop_failure"
	TurnEndInterrupted TurnEndKind = "interrupted"
	TurnEndNone        TurnEndKind = ""
)

// Agent is the coding agent a turn, interaction, session or activity block
// came from (docs/CODEX-PLAN.md §3.5).
//
// The empty value means [AgentClaude]: rows and events written before the
// field existed are Claude's, and so are hand-built inputs that leave it
// out. Compare through [Agent.OrClaude], never against "" alone.
type Agent string

// Agent values.
const (
	AgentClaude Agent = "claude"
	AgentCodex  Agent = "codex"
)

// OrClaude returns a, or [AgentClaude] when a is empty.
func (a Agent) OrClaude() Agent {
	if a == "" {
		return AgentClaude
	}
	return a
}

// Turn.Source values.
const (
	// TurnSourceHook: built from claude.hook events.
	TurnSourceHook = "hook"
	// TurnSourceBackfill: a Claude transcript line filled a hole.
	TurnSourceBackfill = "backfill"
	// TurnSourceRollout: built from a Codex session file (codex.rollout_seen).
	TurnSourceRollout = "rollout"
)

// TurnSegment is a stretch of a turn spent in one working directory. A turn's
// first segment starts at its prompt; later ones start at the first hook event
// that reported a different cwd (C0: CwdChanged does not fire for plugins, so
// the per-event cwd is the source of truth).
type TurnSegment struct {
	At       time.Time `json:"at"`
	Cwd      string    `json:"cwd"`
	RepoID   string    `json:"repo_id,omitempty" doc:"RepoIDForRoot(repo_root); empty outside git"`
	RepoRoot string    `json:"repo_root,omitempty"`
	Branch   string    `json:"branch,omitempty"`
}

// Turn is one human prompt and the work that followed, as built by the turns
// projection (PLAN.md §5.4) from claude.hook events (and transcript backfill).
//
// The projection records facts only; it never closes a turn by inference.
// The engine owns the single turn-close rule (PLAN.md §6.1 step 1): turn_end
// is EndedAt (the Stop/StopFailure with the same prompt_id) when it exists.
// Otherwise it is the earliest of these fallbacks, over the ones that exist
// after PromptAt:
//   - the session's next prompt Interaction;
//   - the session's next session_end Interaction;
//   - the session's next idle_prompt Interaction minus 60 s (Claude sends it
//     60 s after the turn went idle), counted only when that instant is
//     after PromptAt and the notification does not carry the prompt_id of
//     an earlier turn (a stale notification about the previous turn);
//   - LastHeartbeatAt + 1 min (always present).
//
// The engine caps a long turn unless heartbeat evidence covers an attended
// turn from its prompt to its recorded end.
type Turn struct {
	SessionID string `json:"session_id"`
	// PromptID is the hook prompt_id of the UserPromptSubmit that started the turn.
	PromptID string    `json:"prompt_id"`
	PromptAt time.Time `json:"prompt_at"`
	// EndedAt is the Stop/StopFailure with the same prompt_id (for Codex,
	// the turn's task_complete or turn_aborted), or nil.
	EndedAt *time.Time  `json:"ended_at,omitempty"`
	EndKind TurnEndKind `json:"end_kind,omitempty" enum:"stop,stop_failure,interrupted"`
	// LastHeartbeatAt is the latest tool or subagent event of the turn
	// (PromptAt when there was none).
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	// Heartbeats are the activity instants used to check continuity on long,
	// attended turns with a recorded end. Older inputs may omit them.
	Heartbeats []time.Time `json:"heartbeats,omitempty"`
	// Attended is false for headless sessions (CLAUDE_CODE_SESSION_ATTENDED=0).
	Attended      bool          `json:"attended"`
	Segments      []TurnSegment `json:"segments"`
	FilePaths     []string      `json:"file_paths"`
	ToolCount     int           `json:"tool_count"`
	SubagentCount int           `json:"subagent_count"`
	// Source is one of the TurnSource* values.
	Source string `json:"source" enum:"hook,backfill,rollout"`
	// Agent is the coding agent; empty means claude ([Agent.OrClaude]).
	Agent Agent `json:"agent,omitempty" enum:"claude,codex"`
}

// InteractionKind classifies a hook interaction.
type InteractionKind string

// InteractionKind values.
const (
	// InteractionPrompt is a UserPromptSubmit (the human-presence signal).
	InteractionPrompt InteractionKind = "prompt"
	// InteractionSessionStart is a SessionStart; Detail holds its source.
	InteractionSessionStart InteractionKind = "session_start"
	// InteractionSessionEnd is a SessionEnd; Detail holds its reason.
	InteractionSessionEnd InteractionKind = "session_end"
	// InteractionIdlePrompt is Notification(idle_prompt).
	InteractionIdlePrompt InteractionKind = "idle_prompt"
	// InteractionPermissionPrompt is Notification(permission_prompt).
	InteractionPermissionPrompt InteractionKind = "permission_prompt"
)

// Interaction is a point event used for "latest human interaction"
// attribution (PLAN.md §6.1 step 2) and for closing turns.
type Interaction struct {
	SessionID string          `json:"session_id"`
	At        time.Time       `json:"at"`
	Kind      InteractionKind `json:"kind" enum:"prompt,session_start,session_end,idle_prompt,permission_prompt"`
	// Detail is the SessionStart source or SessionEnd reason.
	Detail string `json:"detail,omitempty"`
	// PromptID is the hook prompt_id carried by the event, when present
	// (absent on SessionStart before the first input).
	PromptID string `json:"prompt_id,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
	RepoID   string `json:"repo_id,omitempty"`
	// Agent is the coding agent; empty means claude ([Agent.OrClaude]).
	Agent Agent `json:"agent,omitempty" enum:"claude,codex"`
}

// MeetingStatus is the iCalendar STATUS of an occurrence.
type MeetingStatus string

// MeetingStatus values.
const (
	MeetingConfirmed MeetingStatus = "confirmed"
	MeetingTentative MeetingStatus = "tentative"
	MeetingCancelled MeetingStatus = "cancelled"
)

// RSVP is the user's participation status (ATTENDEE;PARTSTAT matched against
// the identity emails).
type RSVP string

// RSVP values.
const (
	RSVPAccepted    RSVP = "accepted"
	RSVPTentative   RSVP = "tentative"
	RSVPDeclined    RSVP = "declined"
	RSVPNeedsAction RSVP = "needs_action"
	RSVPNone        RSVP = "none"
)

// Transparency is TRANSP / X-MICROSOFT-CDO-BUSYSTATUS normalized.
type Transparency string

// Transparency values.
const (
	Opaque      Transparency = "opaque"
	Transparent Transparency = "transparent"
)

// CalendarOccurrence is one normalized meeting occurrence (PLAN.md §7.3). It
// is the data of calendar.event_upserted and an engine input.
type CalendarOccurrence struct {
	// OccurrenceKey is unique per source: UID plus original start.
	OccurrenceKey string        `json:"occurrence_key"`
	SourceID      string        `json:"source_id"`
	Start         time.Time     `json:"start"`
	End           time.Time     `json:"end"`
	AllDay        bool          `json:"all_day"`
	Title         string        `json:"title"`
	Status        MeetingStatus `json:"status" enum:"confirmed,tentative,cancelled"`
	MyRSVP        RSVP          `json:"my_rsvp" enum:"accepted,tentative,declined,needs_action,none"`
	Transparency  Transparency  `json:"transparency" enum:"opaque,transparent"`
	OrganizerIsMe bool          `json:"organizer_is_me"`
	Organizer     string        `json:"organizer,omitempty" doc:"Organizer email, for calendar_organizer rules"`
	AttendeeCount int           `json:"attendee_count"`
	MeetingURL    string        `json:"meeting_url,omitempty"`
	// Hash is the content hash; calendar.event_upserted is emitted only when it changes.
	Hash string `json:"hash"`
}

// Commit is a git commit by the user (PLAN.md §7.4). Commits are point
// evidence: they feed descriptions and confidence but create no time in v1.
type Commit struct {
	RepoID        string    `json:"repo_id"`
	SHA           string    `json:"sha"`
	AuthorTime    time.Time `json:"author_time"`
	CommitterTime time.Time `json:"committer_time"`
	Subject       string    `json:"subject"`
	FilesChanged  []string  `json:"files_changed"`
	AuthorEmail   string    `json:"author_email"`
}

// Inputs is everything the engine needs to propose one day (PLAN.md §6):
// engine.Propose(day LocalDate, tz *time.Location, in Inputs, s Settings) DayModel.
//
// Callers include every item that overlaps the local day plus the
// idle_threshold on either side, so bridging across midnight works. The
// engine must not assume any ordering; it sorts deterministically itself.
type Inputs struct {
	Turns        []Turn               `json:"turns"`
	Interactions []Interaction        `json:"interactions"`
	Meetings     []CalendarOccurrence `json:"meetings"`
	Commits      []Commit             `json:"commits"`
	Suspended    []Interval           `json:"suspended"`
	Entries      []Entry              `json:"entries"`
	GapMarks     []GapMark            `json:"gap_marks"`
	Rules        []Rule               `json:"rules"`
	Catalog      Catalog              `json:"catalog"`
	Repos        []Repo               `json:"repos"`
	// DismissedProposalIDs (proposal.dismissed minus proposal.undismissed on
	// the day stream) are left out of the DayModel's proposals; their time
	// becomes a gap. Ids are deterministic, so on its own an id stops
	// matching when the proposal's range or key changes.
	DismissedProposalIDs []string `json:"dismissed_proposal_ids"`
	// DismissedRanges are the times and projects of the dismissed proposals
	// when they were dismissed. The engine proposes nothing for that
	// project that overlaps them, so a dismissal sticks after later
	// activity reshapes the proposal; new time next to a dismissed range,
	// and other projects' time inside it, is still proposed.
	DismissedRanges []DismissedRange `json:"dismissed_ranges,omitempty"`
	// IgnoredConflictIDs (conflict.ignored minus conflict.unignored) are left
	// out of the DayModel's conflicts.
	IgnoredConflictIDs []string `json:"ignored_conflict_ids"`
	// Day status, carried through to the DayModel.
	Status      DayStatus  `json:"status" enum:"open,approved"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	EntriesHash string     `json:"entries_hash,omitempty"`
}

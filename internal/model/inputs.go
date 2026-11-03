package model

import "time"

// Interval is a half-open UTC time range [Start, End).
type Interval struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// TurnEndKind says how a turn ended.
type TurnEndKind string

// TurnEndKind values. An interrupted turn (Esc) emits no hook at all (C0), so
// its EndKind is TurnEndNone and the engine falls back to the next prompt or
// the last heartbeat (PLAN.md §6.1 step 1).
const (
	TurnEndStop        TurnEndKind = "stop"
	TurnEndStopFailure TurnEndKind = "stop_failure"
	TurnEndNone        TurnEndKind = ""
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
type Turn struct {
	SessionID string `json:"session_id"`
	// PromptID is the hook prompt_id of the UserPromptSubmit that started the turn.
	PromptID string    `json:"prompt_id"`
	PromptAt time.Time `json:"prompt_at"`
	// EndedAt is the Stop/StopFailure with the same prompt_id, or nil.
	EndedAt *time.Time  `json:"ended_at,omitempty"`
	EndKind TurnEndKind `json:"end_kind,omitempty" enum:"stop,stop_failure"`
	// LastHeartbeatAt is the latest tool or subagent event of the turn
	// (PromptAt when there was none).
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	// Attended is false for headless sessions (CLAUDE_CODE_SESSION_ATTENDED=0).
	Attended      bool          `json:"attended"`
	Segments      []TurnSegment `json:"segments"`
	FilePaths     []string      `json:"file_paths"`
	ToolCount     int           `json:"tool_count"`
	SubagentCount int           `json:"subagent_count"`
	// Source is "hook" or "backfill".
	Source string `json:"source" enum:"hook,backfill"`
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
	Cwd    string `json:"cwd,omitempty"`
	RepoID string `json:"repo_id,omitempty"`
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
	// Day status, carried through to the DayModel.
	Status      DayStatus  `json:"status" enum:"open,approved"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	EntriesHash string     `json:"entries_hash,omitempty"`
}

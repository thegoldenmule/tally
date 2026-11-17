package model

import "time"

// WeekDay is one day row of the week view.
type WeekDay struct {
	Date         LocalDate `json:"date"`
	Status       DayStatus `json:"status" enum:"open,approved"`
	EntrySeconds int64     `json:"entry_seconds"`
	// Unresolved counts gaps, conflicts, needs_project and low-confidence proposals.
	Unresolved int            `json:"unresolved"`
	ByProject  []ProjectTotal `json:"by_project"`
}

// WeekModel is GET /api/weeks/{isoWeek}: days × projects totals (PLAN.md §8.1).
type WeekModel struct {
	Week   ISOWeek   `json:"week"`
	Days   []WeekDay `json:"days" doc:"Monday through Sunday"`
	Totals Totals    `json:"totals"`
}

// LiveTurn is the turn currently open in a session.
type LiveTurn struct {
	PromptID        string    `json:"prompt_id"`
	StartedAt       time.Time `json:"started_at"`
	LastHeartbeatAt time.Time `json:"last_heartbeat_at"`
	ToolCount       int       `json:"tool_count"`
}

// LiveSession is an open coding-agent session on the Live page.
type LiveSession struct {
	SessionID string `json:"session_id"`
	// Agent is the session's coding agent; always set (claude for sessions
	// recorded before the field existed).
	Agent Agent `json:"agent" enum:"claude,codex"`
	// Surface is CLAUDE_CODE_ENTRYPOINT (cli, sdk-cli, …).
	Surface       string    `json:"surface"`
	Attended      bool      `json:"attended"`
	Cwd           string    `json:"cwd"`
	RepoID        string    `json:"repo_id,omitempty"`
	RepoName      string    `json:"repo_name,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	LastSeenAt    time.Time `json:"last_seen_at"`
	LastHookEvent string    `json:"last_hook_event"`
	PluginVersion string    `json:"plugin_version"`
	CurrentTurn   *LiveTurn `json:"current_turn,omitempty"`
}

// LiveModel is GET /api/live: what is being tracked right now.
type LiveModel struct {
	Now      time.Time     `json:"now"`
	Sessions []LiveSession `json:"sessions"`
}

// CalendarSourceKind is the kind of a calendar source (PLAN.md §7.3).
type CalendarSourceKind string

// CalendarSourceKind values.
const (
	CalendarICSURL  CalendarSourceKind = "ics_url"
	CalendarICSFile CalendarSourceKind = "ics_file"
	CalendarCalDAV  CalendarSourceKind = "caldav"
)

// CalendarSource is a configured calendar as shown in Settings → Sources. It
// never contains the secret (URL or password); only a keyring reference.
type CalendarSource struct {
	ID          string             `json:"id"`
	Kind        CalendarSourceKind `json:"kind" enum:"ics_url,ics_file,caldav"`
	DisplayName string             `json:"display_name"`
	// Host is the non-secret host shown to the user (no path or query).
	Host string `json:"host,omitempty"`
	// ApprovedHosts are extra egress hosts the user approved (redirect targets,
	// CalDAV per-account hosts; PLAN.md §10.6).
	ApprovedHosts []string `json:"approved_hosts"`
	// AllowPrivate: the user opted in to the source's own host resolving to
	// a private (RFC 1918/ULA) address, for a self-hosted CalDAV server on
	// the LAN (PLAN.md §10.6, CCR K-1). Never applies to approved hosts.
	AllowPrivate bool       `json:"allow_private"`
	LastSyncAt   *time.Time `json:"last_sync_at,omitempty"`
	LastError    string     `json:"last_error,omitempty"`
	EventCount   int        `json:"event_count"`
}

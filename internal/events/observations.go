package events

import (
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// Observation event types (PLAN.md §5.3): facts about the world, produced by sensors.
const (
	TypeClaudeHook            = "claude.hook"
	TypeClaudeTranscriptSeen  = "claude.transcript_seen"
	TypeCodexRolloutSeen      = "codex.rollout_seen"
	TypeRepoDiscovered        = "repo.discovered"
	TypeGitCommitSeen         = "git.commit_seen"
	TypeCalendarSourceAdded   = "calendar.source_added"
	TypeCalendarSourceUpdated = "calendar.source_updated"
	TypeCalendarSourceRemoved = "calendar.source_removed"
	TypeCalendarEventUpserted = "calendar.event_upserted"
	TypeCalendarEventRemoved  = "calendar.event_removed"
	TypeSystemSuspended       = "system.suspended"
)

// ClaudeHookV1 is one Claude Code hook event, normalized from a spool record
// (internal/spool) by the ingester. The event id is the spool id and
// occurred_at is the record's received_at.
//
// Fields mirror what Claude Code 2.1.317 actually sends (C0 fixtures in
// testdata/fixtures/hooks/); a field is empty when the hook event does not
// carry it. Free text never appears here: each non-empty spool text field is
// stored as its own blob and referenced by a random blob id, so purges really
// remove it and the log keeps no content hash (PLAN.md §5.5). The ingester
// puts the blobs in the same store.Command transaction as the event, and only
// when the event id is new.
type ClaudeHookV1 struct {
	// HookEvent is payload.hook_event_name, e.g. UserPromptSubmit.
	HookEvent string `json:"hook_event" doc:"payload.hook_event_name"`
	SessionID string `json:"session_id" doc:"payload.session_id; /clear and fork start a new one"`
	// PromptID is absent before the first input of a session and changes with
	// every input, including slash commands that emit no UserPromptSubmit.
	PromptID       string `json:"prompt_id,omitempty" doc:"payload.prompt_id; new for every input"`
	Cwd            string `json:"cwd" doc:"payload.cwd: the shell cwd, follows cd"`
	TranscriptPath string `json:"transcript_path" doc:"payload.transcript_path; reveals the real transcript root"`
	// These repository fields come from the hook's git enrichment.
	RepoRoot   string `json:"repo_root,omitempty" doc:"spool git.repo_root"`
	RepoID     string `json:"repo_id,omitempty" doc:"id of the main checkout when linked, otherwise the checkout id"`
	CommonRoot string `json:"common_root,omitempty" doc:"main repository root for a linked worktree"`
	CheckoutID string `json:"checkout_id,omitempty" doc:"id of the linked checkout, recorded at capture"`
	Branch     string `json:"branch,omitempty" doc:"spool git.branch"`
	Detached   bool   `json:"detached,omitempty" doc:"spool git.detached"`
	// PermissionMode appears only on prompt, tool, Stop and SubagentStop events.
	PermissionMode string `json:"permission_mode,omitempty" doc:"payload.permission_mode"`
	Effort         string `json:"effort,omitempty" doc:"payload.effort.level"`
	Model          string `json:"model,omitempty" doc:"payload.model (SessionStart)"`
	// Tool events (PostToolUse, PostToolUseFailure).
	ToolName  string `json:"tool_name,omitempty" doc:"payload.tool_name"`
	ToolUseID string `json:"tool_use_id,omitempty" doc:"payload.tool_use_id"`
	// FilePaths are tool_input.file_path, path and notebook_path, in that order, deduplicated.
	FilePaths   []string `json:"file_paths,omitempty" doc:"tool_input file_path/path/notebook_path"`
	DurationMS  *int64   `json:"duration_ms,omitempty" doc:"payload.duration_ms (tool time)"`
	IsInterrupt bool     `json:"is_interrupt,omitempty" doc:"payload.is_interrupt (PostToolUseFailure)"`
	// Subagent events. An internal agent (compaction, title generator) sends
	// only SubagentStop, with agent_id set and agent_type "" (so absent here);
	// ignore those for attribution.
	AgentID             string `json:"agent_id,omitempty" doc:"payload.agent_id"`
	AgentType           string `json:"agent_type,omitempty" doc:"payload.agent_type; empty for internal agents"`
	AgentTranscriptPath string `json:"agent_transcript_path,omitempty" doc:"payload.agent_transcript_path (SubagentStop)"`
	// Lifecycle.
	Source           string `json:"source,omitempty" doc:"SessionStart source: startup|resume|clear|compact|fork"`
	Reason           string `json:"reason,omitempty" doc:"SessionEnd reason: clear|resume|logout|prompt_input_exit|other"`
	NotificationType string `json:"notification_type,omitempty" doc:"Notification type, e.g. permission_prompt, idle_prompt (open set)"`
	OldCwd           string `json:"old_cwd,omitempty" doc:"CwdChanged old_cwd"`
	NewCwd           string `json:"new_cwd,omitempty" doc:"CwdChanged new_cwd"`
	Trigger          string `json:"trigger,omitempty" doc:"Pre/PostCompact trigger: manual|auto"`
	// StopError is the StopFailure error enum (payload.error on StopFailure).
	StopError string `json:"stop_error,omitempty" doc:"StopFailure error enum, e.g. authentication_failed"`
	// Provenance.
	HookVersion   string    `json:"hook_version" doc:"spool hook_version"`
	PluginVersion string    `json:"plugin_version" doc:"spool plugin_version (observed plugin version)"`
	ReceivedAt    time.Time `json:"received_at" doc:"spool received_at"`
	Entrypoint    string    `json:"entrypoint,omitempty" doc:"env CLAUDE_CODE_ENTRYPOINT (cli, sdk-cli, …)"`
	// Attended is env CLAUDE_CODE_SESSION_ATTENDED: false for -p/SDK sessions,
	// nil when the variable was not set.
	Attended *bool `json:"attended,omitempty" doc:"env CLAUDE_CODE_SESSION_ATTENDED == 1"`
	// Blob ids (random ULIDs minted by store.Blobs.PutBlob, never content
	// hashes) of the spool text fields. A purged blob leaves a dangling id.
	PromptBlob             string `json:"prompt_blob,omitempty" doc:"blob id of text.prompt"`
	CommandBlob            string `json:"command_blob,omitempty" doc:"blob id of text.command"`
	AssistantBlob          string `json:"assistant_blob,omitempty" doc:"blob id of text.last_assistant_message"`
	ErrorBlob              string `json:"error_blob,omitempty" doc:"blob id of text.error"`
	ErrorDetailsBlob       string `json:"error_details_blob,omitempty" doc:"blob id of text.error_details"`
	CompactSummaryBlob     string `json:"compact_summary_blob,omitempty" doc:"blob id of text.compact_summary"`
	CustomInstructionsBlob string `json:"custom_instructions_blob,omitempty" doc:"blob id of text.custom_instructions"`
	// RawBlob is the redacted spool payload, kept so new Claude Code fields
	// can be re-normalized later. It can still hold short free text
	// (tool_input.description, query, url, pattern, notification messages),
	// so it is a text kind (hook_payload): purged with text retention
	// (prompt_retention_days) and by `tally purge`, leaving a dangling id.
	RawBlob string `json:"raw_blob" doc:"blob id of the redacted spool payload; purged with text retention"`
}

// IdentityRoot is the checkout that owns this observation's repository.
func (p ClaudeHookV1) IdentityRoot() string {
	if p.CommonRoot != "" {
		return p.CommonRoot
	}
	return p.RepoRoot
}

// ClaudeTranscriptSeenV1 is one transcript line seen by backfill (PLAN.md
// §7.2). Deduplicated against hook events by the turns projection.
type ClaudeTranscriptSeenV1 struct {
	SessionID      string    `json:"session_id" doc:"sessionId"`
	UUID           string    `json:"uuid" doc:"line uuid"`
	ParentUUID     string    `json:"parent_uuid,omitempty" doc:"parentUuid"`
	Timestamp      time.Time `json:"timestamp" doc:"line timestamp (UTC)"`
	LineType       string    `json:"type" doc:"user|assistant"`
	Cwd            string    `json:"cwd,omitempty"`
	GitBranch      string    `json:"git_branch,omitempty" doc:"gitBranch from the transcript, or the branch observed at backfill"`
	RepoID         string    `json:"repo_id,omitempty" doc:"repository id recorded at backfill"`
	RepoRoot       string    `json:"repo_root,omitempty" doc:"checkout root recorded at backfill"`
	CommonRoot     string    `json:"common_root,omitempty" doc:"main repository root for a linked worktree"`
	CheckoutID     string    `json:"checkout_id,omitempty" doc:"id of the linked checkout, recorded at backfill"`
	Entrypoint     string    `json:"entrypoint,omitempty" doc:"cli|sdk-cli"`
	Version        string    `json:"version,omitempty" doc:"Claude Code version"`
	PromptID       string    `json:"prompt_id,omitempty" doc:"promptId; joins the hook prompt_id"`
	PromptSource   string    `json:"prompt_source,omitempty" doc:"promptSource: typed|sdk; absent for slash commands"`
	TurnOrigin     string    `json:"turn_origin,omitempty" doc:"turnOrigin: human|sdk"`
	PermissionMode string    `json:"permission_mode,omitempty" doc:"permissionMode"`
	IsSidechain    bool      `json:"is_sidechain,omitempty" doc:"isSidechain"`
	AgentID        string    `json:"agent_id,omitempty" doc:"set for subagents/*.jsonl lines"`
	TranscriptPath string    `json:"transcript_path" doc:"file the line came from"`
}

// CodexRolloutKind is the kind of a [CodexRolloutSeenV1]: which session-file
// line it was made from (docs/CODEX-PLAN.md §3.2).
type CodexRolloutKind string

// CodexRolloutKind values.
const (
	// CodexKindSession is line 0's session_meta.
	CodexKindSession CodexRolloutKind = "session"
	// CodexKindTurnStarted is event_msg task_started (At = started_at).
	CodexKindTurnStarted CodexRolloutKind = "turn_started"
	// CodexKindTurnCompleted is event_msg task_complete (At = completed_at).
	CodexKindTurnCompleted CodexRolloutKind = "turn_completed"
	// CodexKindTurnAborted is event_msg turn_aborted (At = line timestamp).
	CodexKindTurnAborted CodexRolloutKind = "turn_aborted"
	// CodexKindCwd is a turn_context whose cwd differs from the previous one.
	CodexKindCwd CodexRolloutKind = "cwd"
	// CodexKindActivity is any other item_completed (a heartbeat); a
	// CommandExecution carries its cwd and command blob.
	CodexKindActivity CodexRolloutKind = "activity"
	// CodexKindPrompt is item_completed UserMessage (At = started_at_ms).
	CodexKindPrompt CodexRolloutKind = "prompt"
)

// CodexRolloutSeenV1 is one relevant line of a Codex session file
// ($CODEX_HOME/sessions/**/rollout-*.jsonl, or its .jsonl.zst), read by the
// codex-sessions reader (docs/CODEX-PLAN.md §3.1, §3.2). Stream
// "codex:<root_thread_id>" ([CodexStream]); envelope source backfill for a
// file's first import in the reader's first full pass (history), rollout
// otherwise (lines read live). The event id is a hash of
// (thread_id, ordinal), or of (thread_id, line number, timestamp) when the
// line has no ordinal, so a re-read appends nothing.
//
// Free text never appears here: the user prompt, the command and the last
// assistant message are each stored as a blob (random ULID id) in the same
// store.Command transaction as the event, only when the event id is new and
// the line is inside the prompt_retention_days window (§3.3).
type CodexRolloutSeenV1 struct {
	Kind CodexRolloutKind `json:"kind" enum:"session,turn_started,turn_completed,turn_aborted,cwd,activity,prompt" doc:"which line the event was made from"`
	// ThreadID is the thread of the file; RootThreadID is the session tally
	// counts (a helper thread's activity joins its root's turn).
	ThreadID       string `json:"thread_id" doc:"session_meta.id of the file's thread"`
	RootThreadID   string `json:"root_thread_id" doc:"session_meta.session_id: the root thread; the tally session id"`
	ParentThreadID string `json:"parent_thread_id,omitempty" doc:"session_meta.parent_thread_id (helper threads)"`
	TurnID         string `json:"turn_id,omitempty" doc:"turn_id of the line"`
	ParentTurnID   string `json:"parent_turn_id,omitempty" doc:"task_started turn_attribution.parent_turn_id: maps helper activity to the root turn"`
	// At is the exact instant: started_at, completed_at or the item's ms
	// timestamps when the line has them, else the line timestamp. The
	// line timestamp also stands for a started_at or completed_at in the
	// same second, as the more precise value.
	At time.Time `json:"at" doc:"started_at / completed_at / item ms timestamps, else the line timestamp (UTC)"`
	// Cwd is the line's own cwd; a turn start, end or abort carries the
	// thread's current one.
	Cwd        string `json:"cwd,omitempty" doc:"session_meta, turn_context or CommandExecution cwd; the thread's current cwd on turn start/end/abort"`
	RepoRoot   string `json:"repo_root,omitempty" doc:"git root of cwd (FindGit)"`
	RepoID     string `json:"repo_id,omitempty" doc:"id of the main checkout when linked, otherwise the checkout id"`
	CommonRoot string `json:"common_root,omitempty" doc:"main repository root for a linked worktree"`
	CheckoutID string `json:"checkout_id,omitempty" doc:"id of the linked checkout, recorded at capture"`
	Branch     string `json:"branch,omitempty" doc:"session_meta.git.branch for history in the session's cwd, else FindGit(cwd)"`
	// Provenance, from session_meta.
	Originator   string `json:"originator,omitempty" doc:"session_meta.originator: codex-tui, codex_exec, …"`
	ThreadSource string `json:"thread_source,omitempty" doc:"session_meta.thread_source: user|subagent"`
	CLIVersion   string `json:"cli_version,omitempty" doc:"session_meta.cli_version"`
	Trigger      string `json:"trigger,omitempty" doc:"task_started turn_attribution.turn_trigger: user|…"`
	// Blob ids (random ULIDs, never content hashes). A purged blob leaves a
	// dangling id.
	PromptBlob    string `json:"prompt_blob,omitempty" doc:"blob id of the UserMessage text"`
	CommandBlob   string `json:"command_blob,omitempty" doc:"blob id of CommandExecution.command"`
	AssistantBlob string `json:"assistant_blob,omitempty" doc:"blob id of task_complete.last_agent_message"`
	RolloutPath   string `json:"rollout_path" doc:"session file the line came from"`
}

// IdentityRoot is the checkout that owns this observation's repository.
func (p CodexRolloutSeenV1) IdentityRoot() string {
	if p.CommonRoot != "" {
		return p.CommonRoot
	}
	return p.RepoRoot
}

// RecordedRepoID reads the captured ID, with a portable fallback for older
// rollout events that recorded only the root of a standalone checkout.
func (p CodexRolloutSeenV1) RecordedRepoID() string {
	if p.RepoID == "" && p.RepoRoot != "" && p.CommonRoot == "" {
		return model.RepoIDForRecordedRoot(p.RepoRoot)
	}
	return p.RepoID
}

// IsHelper reports whether the line comes from a helper (subagent) thread
// rather than the session's root thread.
func (c CodexRolloutSeenV1) IsHelper() bool {
	return c.ParentThreadID != "" || c.ThreadSource == "subagent" ||
		(c.ThreadID != "" && c.ThreadID != c.RootThreadID)
}

// RepoDiscoveredV1 records a repository. The stream carries its repository ID.
type RepoDiscoveredV1 struct {
	Root         string `json:"root"`
	CheckoutRoot string `json:"checkout_root,omitempty" doc:"checkout observed while discovering the repository"`
	CheckoutID   string `json:"checkout_id,omitempty" doc:"id of the linked checkout, or its recorded legacy id when discovered by the scanner"`
	Branch       string `json:"branch,omitempty" doc:"branch of the observed checkout"`
	RemoteURL    string `json:"remote_url,omitempty" doc:"from .git/config"`
	Name         string `json:"name" doc:"display name (last path element)"`
	UserEmail    string `json:"user_email,omitempty" doc:"git -C <root> config user.email (includes global config)"`
}

// GitCommitSeenV1 is a commit by the user (PLAN.md §7.4), stream "repo:<id>".
type GitCommitSeenV1 struct {
	model.Commit
	CheckoutRoot string `json:"checkout_root,omitempty" doc:"linked checkout that led to the scan"`
	Branch       string `json:"branch,omitempty" doc:"branch of that checkout at scan time"`
}

// CalendarSourceAddedV1 registers a calendar source. The URL or password is
// never in the event; SecretRef is the keyring key.
type CalendarSourceAddedV1 struct {
	Kind          model.CalendarSourceKind `json:"kind" enum:"ics_url,ics_file,caldav"`
	DisplayName   string                   `json:"display_name"`
	SecretRef     string                   `json:"secret_ref" doc:"keyring key holding the URL/credentials"`
	Host          string                   `json:"host,omitempty" doc:"non-secret host for display and egress rules"`
	ApprovedHosts []string                 `json:"approved_hosts,omitempty" doc:"extra egress hosts the user approved"`
	// AllowPrivate is the user's per-source opt-in (CCR K-1): the source's
	// own host may resolve to a private address. Absent in older events,
	// which means false.
	AllowPrivate bool `json:"allow_private,omitempty" doc:"user opted in: the source's host may resolve to a private (RFC 1918/ULA) address"`
}

// CalendarSourceUpdatedV1 replaces a source's whole configuration (not a
// patch): an empty ApprovedHosts means none are approved, an absent
// AllowPrivate means false.
type CalendarSourceUpdatedV1 struct {
	Kind          model.CalendarSourceKind `json:"kind" enum:"ics_url,ics_file,caldav"`
	DisplayName   string                   `json:"display_name"`
	SecretRef     string                   `json:"secret_ref"`
	Host          string                   `json:"host,omitempty"`
	ApprovedHosts []string                 `json:"approved_hosts"`
	AllowPrivate  bool                     `json:"allow_private,omitempty" doc:"user opted in: the source's host may resolve to a private (RFC 1918/ULA) address"`
}

// CalendarSourceRemovedV1 removes a source; its past occurrences stay in the
// log, the projection drops them.
type CalendarSourceRemovedV1 struct{}

// CalendarEventUpsertedV1 is a normalized occurrence, emitted only when its
// content hash changes (PLAN.md §7.3).
type CalendarEventUpsertedV1 struct {
	model.CalendarOccurrence
}

// CalendarEventRemovedV1 removes an occurrence. Only occurrences inside the
// fetched window can be removed; aged-out ones keep their last state.
type CalendarEventRemovedV1 struct {
	OccurrenceKey string `json:"occurrence_key"`
}

// SystemSuspendedV1 is a wall-clock gap detected by the daemon tick (PLAN.md §7.5).
type SystemSuspendedV1 struct {
	Start time.Time `json:"start" doc:"last tick before the gap"`
	End   time.Time `json:"end" doc:"first tick after the gap"`
}

func init() {
	obs := WithCategory(CategoryObservation)
	Register[ClaudeHookV1](TypeClaudeHook, 1, obs, WithStream("session:<session_id>"),
		WithDoc("One Claude Code hook event, normalized from a spool record. Event id = spool id; occurred_at = received_at. Free text is stored in blobs."))
	Register[ClaudeTranscriptSeenV1](TypeClaudeTranscriptSeen, 1, obs, WithStream("session:<session_id>"),
		WithDoc("A transcript line seen by backfill (user/assistant). The turns projection uses it to fill holes not covered by hook events."))
	Register[CodexRolloutSeenV1](TypeCodexRolloutSeen, 1, obs, WithStream("codex:<root_thread_id>"),
		WithDoc("One relevant line of a Codex session file (session start, turn start/end/abort, cwd change, activity, prompt). Event id = hash of (thread_id, ordinal). Free text is stored in blobs."))
	Register[RepoDiscoveredV1](TypeRepoDiscovered, 1, obs, WithStream("repo:<repo_id>"),
		WithDoc("A Git repository with optional evidence from a linked checkout."))
	Register[GitCommitSeenV1](TypeGitCommitSeen, 1, obs, WithStream("repo:<repo_id>"),
		WithDoc("A commit authored by one of the user's identities. Point evidence for descriptions and confidence."))
	Register[CalendarSourceAddedV1](TypeCalendarSourceAdded, 1, obs, WithStream("calendar:<source_id>"),
		WithDoc("A calendar source was configured. Secrets live in the keyring; only the reference is stored."))
	Register[CalendarSourceUpdatedV1](TypeCalendarSourceUpdated, 1, obs, WithStream("calendar:<source_id>"),
		WithDoc("A calendar source's configuration was replaced."))
	Register[CalendarSourceRemovedV1](TypeCalendarSourceRemoved, 1, obs, WithStream("calendar:<source_id>"),
		WithDoc("A calendar source was removed."))
	Register[CalendarEventUpsertedV1](TypeCalendarEventUpserted, 1, obs, WithStream("calendar:<source_id>"),
		WithDoc("A meeting occurrence was added or changed (emitted only when its content hash changes)."))
	Register[CalendarEventRemovedV1](TypeCalendarEventRemoved, 1, obs, WithStream("calendar:<source_id>"),
		WithDoc("A meeting occurrence inside the fetched window disappeared or was cancelled."))
	Register[SystemSuspendedV1](TypeSystemSuspended, 1, obs, WithStream(SystemStream),
		WithDoc("The machine slept: the daemon saw a wall-clock gap between ticks."))
}

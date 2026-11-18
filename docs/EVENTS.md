# tally event catalog

Generated from the events registry (`tally events types`).

## Observations

### `calendar.event_removed` v1, latest

Stream `calendar:<source_id>` · Go `events.CalendarEventRemovedV1`

A meeting occurrence inside the fetched window disappeared or was cancelled.

| Field | Type | Notes |
|---|---|---|
| `occurrence_key` | string |  |

### `calendar.event_upserted` v1, latest

Stream `calendar:<source_id>` · Go `events.CalendarEventUpsertedV1`

A meeting occurrence was added or changed (emitted only when its content hash changes).

| Field | Type | Notes |
|---|---|---|
| `occurrence_key` | string |  |
| `source_id` | string |  |
| `start` | time |  |
| `end` | time |  |
| `all_day` | boolean |  |
| `title` | string |  |
| `status` | string | (confirmed \| tentative \| cancelled) |
| `my_rsvp` | string | (accepted \| tentative \| declined \| needs_action \| none) |
| `transparency` | string | (opaque \| transparent) |
| `organizer_is_me` | boolean |  |
| `organizer?` | string | Organizer email, for calendar_organizer rules |
| `attendee_count` | integer |  |
| `meeting_url?` | string |  |
| `hash` | string |  |

### `calendar.source_added` v1, latest

Stream `calendar:<source_id>` · Go `events.CalendarSourceAddedV1`

A calendar source was configured. Secrets live in the keyring; only the reference is stored.

| Field | Type | Notes |
|---|---|---|
| `kind` | string | (ics_url \| ics_file \| caldav) |
| `display_name` | string |  |
| `secret_ref` | string | keyring key holding the URL/credentials |
| `host?` | string | non-secret host for display and egress rules |
| `approved_hosts?` | []string | extra egress hosts the user approved |
| `allow_private?` | boolean | user opted in: the source's host may resolve to a private (RFC 1918/ULA) address |

### `calendar.source_removed` v1, latest

Stream `calendar:<source_id>` · Go `events.CalendarSourceRemovedV1`

A calendar source was removed.

No fields.

### `calendar.source_updated` v1, latest

Stream `calendar:<source_id>` · Go `events.CalendarSourceUpdatedV1`

A calendar source's configuration was replaced.

| Field | Type | Notes |
|---|---|---|
| `kind` | string | (ics_url \| ics_file \| caldav) |
| `display_name` | string |  |
| `secret_ref` | string |  |
| `host?` | string |  |
| `approved_hosts` | []string |  |
| `allow_private?` | boolean | user opted in: the source's host may resolve to a private (RFC 1918/ULA) address |

### `claude.hook` v1, latest

Stream `session:<session_id>` · Go `events.ClaudeHookV1`

One Claude Code hook event, normalized from a spool record. Event id = spool id; occurred_at = received_at. Free text is stored in blobs.

| Field | Type | Notes |
|---|---|---|
| `hook_event` | string | payload.hook_event_name |
| `session_id` | string | payload.session_id; /clear and fork start a new one |
| `prompt_id?` | string | payload.prompt_id; new for every input |
| `cwd` | string | payload.cwd: the shell cwd, follows cd |
| `transcript_path` | string | payload.transcript_path; reveals the real transcript root |
| `repo_root?` | string | spool git.repo_root |
| `repo_id?` | string | id of the main checkout when linked, otherwise the checkout id |
| `common_root?` | string | main repository root for a linked worktree |
| `checkout_id?` | string | id of the linked checkout, recorded at capture |
| `branch?` | string | spool git.branch |
| `detached?` | boolean | spool git.detached |
| `permission_mode?` | string | payload.permission_mode |
| `effort?` | string | payload.effort.level |
| `model?` | string | payload.model (SessionStart) |
| `tool_name?` | string | payload.tool_name |
| `tool_use_id?` | string | payload.tool_use_id |
| `file_paths?` | []string | tool_input file_path/path/notebook_path |
| `duration_ms?` | integer | payload.duration_ms (tool time) |
| `is_interrupt?` | boolean | payload.is_interrupt (PostToolUseFailure) |
| `agent_id?` | string | payload.agent_id |
| `agent_type?` | string | payload.agent_type; empty for internal agents |
| `agent_transcript_path?` | string | payload.agent_transcript_path (SubagentStop) |
| `source?` | string | SessionStart source: startup\|resume\|clear\|compact\|fork |
| `reason?` | string | SessionEnd reason: clear\|resume\|logout\|prompt_input_exit\|other |
| `notification_type?` | string | Notification type, e.g. permission_prompt, idle_prompt (open set) |
| `old_cwd?` | string | CwdChanged old_cwd |
| `new_cwd?` | string | CwdChanged new_cwd |
| `trigger?` | string | Pre/PostCompact trigger: manual\|auto |
| `stop_error?` | string | StopFailure error enum, e.g. authentication_failed |
| `hook_version` | string | spool hook_version |
| `plugin_version` | string | spool plugin_version (observed plugin version) |
| `received_at` | time | spool received_at |
| `entrypoint?` | string | env CLAUDE_CODE_ENTRYPOINT (cli, sdk-cli, …) |
| `attended?` | boolean | env CLAUDE_CODE_SESSION_ATTENDED == 1 |
| `prompt_blob?` | string | blob id of text.prompt |
| `command_blob?` | string | blob id of text.command |
| `assistant_blob?` | string | blob id of text.last_assistant_message |
| `error_blob?` | string | blob id of text.error |
| `error_details_blob?` | string | blob id of text.error_details |
| `compact_summary_blob?` | string | blob id of text.compact_summary |
| `custom_instructions_blob?` | string | blob id of text.custom_instructions |
| `raw_blob` | string | blob id of the redacted spool payload; purged with text retention |

### `claude.transcript_seen` v1, latest

Stream `session:<session_id>` · Go `events.ClaudeTranscriptSeenV1`

A transcript line seen by backfill (user/assistant). The turns projection uses it to fill holes not covered by hook events.

| Field | Type | Notes |
|---|---|---|
| `session_id` | string | sessionId |
| `uuid` | string | line uuid |
| `parent_uuid?` | string | parentUuid |
| `timestamp` | time | line timestamp (UTC) |
| `type` | string | user\|assistant |
| `cwd?` | string |  |
| `git_branch?` | string | gitBranch from the transcript, or the branch observed at backfill |
| `repo_id?` | string | repository id recorded at backfill |
| `repo_root?` | string | checkout root recorded at backfill |
| `common_root?` | string | main repository root for a linked worktree |
| `checkout_id?` | string | id of the linked checkout, recorded at backfill |
| `entrypoint?` | string | cli\|sdk-cli |
| `version?` | string | Claude Code version |
| `prompt_id?` | string | promptId; joins the hook prompt_id |
| `prompt_source?` | string | promptSource: typed\|sdk; absent for slash commands |
| `turn_origin?` | string | turnOrigin: human\|sdk |
| `permission_mode?` | string | permissionMode |
| `is_sidechain?` | boolean | isSidechain |
| `agent_id?` | string | set for subagents/*.jsonl lines |
| `transcript_path` | string | file the line came from |

### `codex.rollout_seen` v1, latest

Stream `codex:<root_thread_id>` · Go `events.CodexRolloutSeenV1`

One relevant line of a Codex session file (session start, turn start/end/abort, cwd change, activity, prompt). Event id = hash of (thread_id, ordinal). Free text is stored in blobs.

| Field | Type | Notes |
|---|---|---|
| `kind` | string | which line the event was made from (session \| turn_started \| turn_completed \| turn_aborted \| cwd \| activity \| prompt) |
| `thread_id` | string | session_meta.id of the file's thread |
| `root_thread_id` | string | session_meta.session_id: the root thread; the tally session id |
| `parent_thread_id?` | string | session_meta.parent_thread_id (helper threads) |
| `turn_id?` | string | turn_id of the line |
| `parent_turn_id?` | string | task_started turn_attribution.parent_turn_id: maps helper activity to the root turn |
| `at` | time | started_at / completed_at / item ms timestamps, else the line timestamp (UTC) |
| `cwd?` | string | session_meta, turn_context or CommandExecution cwd; the thread's current cwd on turn start/end/abort |
| `repo_root?` | string | git root of cwd (FindGit) |
| `repo_id?` | string | id of the main checkout when linked, otherwise the checkout id |
| `common_root?` | string | main repository root for a linked worktree |
| `checkout_id?` | string | id of the linked checkout, recorded at capture |
| `branch?` | string | session_meta.git.branch for history in the session's cwd, else FindGit(cwd) |
| `originator?` | string | session_meta.originator: codex-tui, codex_exec, … |
| `thread_source?` | string | session_meta.thread_source: user\|subagent |
| `cli_version?` | string | session_meta.cli_version |
| `trigger?` | string | task_started turn_attribution.turn_trigger: user\|… |
| `prompt_blob?` | string | blob id of the UserMessage text |
| `command_blob?` | string | blob id of CommandExecution.command |
| `assistant_blob?` | string | blob id of task_complete.last_agent_message |
| `rollout_path` | string | session file the line came from |

### `git.commit_seen` v1, latest

Stream `repo:<repo_id>` · Go `events.GitCommitSeenV1`

A commit authored by one of the user's identities. Point evidence for descriptions and confidence.

| Field | Type | Notes |
|---|---|---|
| `repo_id` | string |  |
| `sha` | string |  |
| `author_time` | time |  |
| `committer_time` | time |  |
| `subject` | string |  |
| `files_changed` | []string |  |
| `author_email` | string |  |
| `checkout_root?` | string | linked checkout that led to the scan |
| `branch?` | string | branch of that checkout at scan time |

### `repo.discovered` v1, latest

Stream `repo:<repo_id>` · Go `events.RepoDiscoveredV1`

A Git repository with optional evidence from a linked checkout.

| Field | Type | Notes |
|---|---|---|
| `root` | string |  |
| `checkout_root?` | string | checkout observed while discovering the repository |
| `checkout_id?` | string | id of the linked checkout, or its recorded legacy id when discovered by the scanner |
| `branch?` | string | branch of the observed checkout |
| `remote_url?` | string | from .git/config |
| `name` | string | display name (last path element) |
| `user_email?` | string | git -C <root> config user.email (includes global config) |

### `system.suspended` v1, latest

Stream `system` · Go `events.SystemSuspendedV1`

The machine slept: the daemon saw a wall-clock gap between ticks.

| Field | Type | Notes |
|---|---|---|
| `start` | time | last tick before the gap |
| `end` | time | first tick after the gap |

## User actions

### `client.archived` v1, latest

Stream `catalog:<id>` · Go `events.ClientArchivedV1`

A client was archived.

No fields.

### `client.created` v1, latest

Stream `catalog:<id>` · Go `events.ClientCreatedV1`

A client was created.

| Field | Type | Notes |
|---|---|---|
| `code` | string |  |
| `name` | string |  |
| `billable_default` | boolean |  |
| `external_refs?` | map[string]string |  |

### `client.unarchived` v1, latest

Stream `catalog:<id>` · Go `events.ClientUnarchivedV1`

An archived client was made active again (undoes client.archived).

No fields.

### `client.updated` v1, latest

Stream `catalog:<id>` · Go `events.ClientUpdatedV1`

A client was patched.

| Field | Type | Notes |
|---|---|---|
| `code?` | string |  |
| `name?` | string |  |
| `billable_default?` | boolean |  |
| `external_refs?` | map[string]string | present: replaces the whole map ({} clears) |

### `conflict.ignored` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.ConflictIgnoredV1`

A conflict of the day was ignored; the engine leaves it out.

| Field | Type | Notes |
|---|---|---|
| `conflict_id` | string |  |

### `conflict.unignored` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.ConflictUnignoredV1`

An ignored conflict was shown again.

| Field | Type | Notes |
|---|---|---|
| `conflict_id` | string |  |

### `day.approved` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.DayApprovedV1`

A day was approved; entry commands on it are locked (423) until reopened.

| Field | Type | Notes |
|---|---|---|
| `entries_hash` | string |  |
| `entry_ids` | []string |  |

### `day.reopened` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.DayReopenedV1`

An approved day was reopened.

| Field | Type | Notes |
|---|---|---|
| `entries_hash` | string |  |

### `entry.created` v1, latest

Stream `entry:<ulid>` · Go `events.EntryCreatedV1`

A timesheet entry was created (by the user, by accepting a proposal, or by import).

| Field | Type | Notes |
|---|---|---|
| `date` | string |  |
| `start` | time |  |
| `end` | time |  |
| `project_id?` | string |  |
| `task_id?` | string |  |
| `description` | string |  |
| `billable` | boolean |  |
| `origin` | string | (user \| proposal \| import) |
| `proposal_snapshot?` | object |  |
| `proposal_snapshot.engine_version` | integer |  |
| `proposal_snapshot.proposal_id` | string |  |
| `proposal_snapshot.confidence` | string | (high \| medium \| low) |
| `proposal_snapshot.evidence` | []object |  |
| `proposal_snapshot.evidence[].kind` | string | (turn \| meeting \| commit) |
| `proposal_snapshot.evidence[].ref` | string |  |
| `proposal_snapshot.evidence[].seconds` | integer |  |
| `proposal_snapshot.evidence[].label?` | string |  |

### `entry.deleted` v1, latest

Stream `entry:<ulid>` · Go `events.EntryDeletedV1`

An entry was deleted (soft delete).

| Field | Type | Notes |
|---|---|---|
| `reason` | string | user\|merged\|undo\|… |

### `entry.merged` v1, latest

Stream `entry:<ulid>` · Go `events.EntryMergedV1`

An entry absorbed others (each absorbed entry gets entry.deleted, same correlation id).

| Field | Type | Notes |
|---|---|---|
| `absorbed_ids` | []string |  |
| `start` | time |  |
| `end` | time |  |

### `entry.restored` v1, latest

Stream `entry:<ulid>` · Go `events.EntryRestoredV1`

A deleted entry was restored with the fields it had when deleted (undo of entry.deleted or of a merge).

| Field | Type | Notes |
|---|---|---|
| `reason` | string | undo\|… |

### `entry.split` v1, latest

Stream `entry:<ulid>` · Go `events.EntrySplitV1`

An entry was cut at `at`; the remainder is new_entry_id (paired entry.created, same correlation id).

| Field | Type | Notes |
|---|---|---|
| `at` | time |  |
| `new_entry_id` | string |  |

### `entry.updated` v1, latest

Stream `entry:<ulid>` · Go `events.EntryUpdatedV1`

An entry was patched; moves and resizes are start/end patches.

| Field | Type | Notes |
|---|---|---|
| `date?` | string |  |
| `start?` | time |  |
| `end?` | time |  |
| `project_id?` | string |  |
| `task_id?` | string |  |
| `description?` | string |  |
| `billable?` | boolean |  |

### `export.completed` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.ExportCompletedV1`

Approved entries of the day were exported.

| Field | Type | Notes |
|---|---|---|
| `exporter` | string | csv\|json\|… |
| `entry_ids` | []string |  |
| `artifact` | string | file path under <data>/exports |

### `gap.marked` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.GapMarkedV1`

A gap was marked (break, personal, non-billable, or acknowledged unknown).

| Field | Type | Notes |
|---|---|---|
| `gap_id` | string |  |
| `start` | time |  |
| `end` | time |  |
| `kind` | string | (break \| personal \| non_billable \| unknown_ack) |

### `gap.unmarked` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.GapUnmarkedV1`

A gap mark was removed.

| Field | Type | Notes |
|---|---|---|
| `gap_id` | string |  |

### `project.archived` v1, latest

Stream `catalog:<id>` · Go `events.ProjectArchivedV1`

A project was archived.

No fields.

### `project.created` v1, latest

Stream `catalog:<id>` · Go `events.ProjectCreatedV1`

A project was created.

| Field | Type | Notes |
|---|---|---|
| `client_id?` | string |  |
| `code` | string |  |
| `name` | string |  |
| `billable_default` | boolean |  |
| `external_refs?` | map[string]string |  |

### `project.unarchived` v1, latest

Stream `catalog:<id>` · Go `events.ProjectUnarchivedV1`

An archived project was made active again (undoes project.archived).

No fields.

### `project.updated` v1, latest

Stream `catalog:<id>` · Go `events.ProjectUpdatedV1`

A project was patched.

| Field | Type | Notes |
|---|---|---|
| `client_id?` | string |  |
| `code?` | string |  |
| `name?` | string |  |
| `billable_default?` | boolean |  |
| `external_refs?` | map[string]string | present: replaces the whole map ({} clears) |

### `proposal.dismissed` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.ProposalDismissedV1`

Engine proposals of the day were dismissed; the engine leaves them out.

| Field | Type | Notes |
|---|---|---|
| `proposal_ids` | []string |  |

### `proposal.undismissed` v1, latest

Stream `day:<YYYY-MM-DD>` · Go `events.ProposalUndismissedV1`

Dismissed proposals were shown again.

| Field | Type | Notes |
|---|---|---|
| `proposal_ids` | []string |  |

### `redo.applied` v1, latest

Stream `(target stream)` · Go `events.RedoAppliedV1`

A redo of target_correlation_id; re-applied events follow with a new correlation id.

| Field | Type | Notes |
|---|---|---|
| `target_correlation_id` | string |  |

### `repo.updated` v1, latest

Stream `repo:<repo_id>` · Go `events.RepoUpdatedV1`

The user ignored or un-ignored a repository.

| Field | Type | Notes |
|---|---|---|
| `ignored` | boolean |  |

### `rule.created` v1, latest

Stream `rule:<id>` · Go `events.RuleCreatedV1`

A mapping rule was created.

| Field | Type | Notes |
|---|---|---|
| `id` | string |  |
| `priority` | integer |  |
| `enabled` | boolean |  |
| `match` | object |  |
| `match.kind` | string | (repo \| branch_regex \| path_glob \| calendar_title_regex \| calendar_organizer \| dir) |
| `match.value` | string |  |
| `match.repo_id?` | string |  |
| `then` | object |  |
| `then.project_id` | string |  |
| `then.task_id?` | string |  |
| `then.billable?` | boolean |  |
| `then.description_template?` | string |  |

### `rule.deleted` v1, latest

Stream `rule:<id>` · Go `events.RuleDeletedV1`

A mapping rule was deleted.

No fields.

### `rule.updated` v1, latest

Stream `rule:<id>` · Go `events.RuleUpdatedV1`

A mapping rule was replaced.

| Field | Type | Notes |
|---|---|---|
| `id` | string |  |
| `priority` | integer |  |
| `enabled` | boolean |  |
| `match` | object |  |
| `match.kind` | string | (repo \| branch_regex \| path_glob \| calendar_title_regex \| calendar_organizer \| dir) |
| `match.value` | string |  |
| `match.repo_id?` | string |  |
| `then` | object |  |
| `then.project_id` | string |  |
| `then.task_id?` | string |  |
| `then.billable?` | boolean |  |
| `then.description_template?` | string |  |

### `settings.changed` v1, latest

Stream `settings` · Go `events.SettingsChangedV1`

One setting changed (dotted key, JSON value).

| Field | Type | Notes |
|---|---|---|
| `key` | string |  |
| `value` | any |  |

### `task.archived` v1, latest

Stream `catalog:<id>` · Go `events.TaskArchivedV1`

A task was archived.

No fields.

### `task.created` v1, latest

Stream `catalog:<id>` · Go `events.TaskCreatedV1`

A task was created.

| Field | Type | Notes |
|---|---|---|
| `project_id` | string |  |
| `code` | string |  |
| `name` | string |  |
| `billable_default` | boolean |  |
| `external_refs?` | map[string]string |  |

### `task.unarchived` v1, latest

Stream `catalog:<id>` · Go `events.TaskUnarchivedV1`

An archived task was made active again (undoes task.archived).

No fields.

### `task.updated` v1, latest

Stream `catalog:<id>` · Go `events.TaskUpdatedV1`

A task was patched.

| Field | Type | Notes |
|---|---|---|
| `project_id?` | string |  |
| `code?` | string |  |
| `name?` | string |  |
| `billable_default?` | boolean |  |
| `external_refs?` | map[string]string | present: replaces the whole map ({} clears) |

### `undo.applied` v1, latest

Stream `(target stream)` · Go `events.UndoAppliedV1`

An undo of target_correlation_id; compensating events follow with a new correlation id.

| Field | Type | Notes |
|---|---|---|
| `target_correlation_id` | string |  |

## System and integration

### `integration.claude_plugin_installed` v1, latest

Stream `integration:claude` · Go `events.ClaudePluginInstalledV1`

The Claude plugin was installed through the claude CLI.

| Field | Type | Notes |
|---|---|---|
| `version` | string |  |
| `scope` | string |  |
| `cli_version` | string |  |

### `integration.claude_plugin_rendered` v1, latest

Stream `integration:claude` · Go `events.ClaudePluginRenderedV1`

The Claude plugin marketplace was rendered to disk.

| Field | Type | Notes |
|---|---|---|
| `version` | string |  |
| `path` | string |  |

### `integration.claude_plugin_uninstalled` v1, latest

Stream `integration:claude` · Go `events.ClaudePluginUninstalledV1`

The Claude plugin was uninstalled.

No fields.

### `integration.claude_status_changed` v1, latest

Stream `integration:claude` · Go `events.ClaudeStatusChangedV1`

The Claude integration status changed (emitted only on change).

| Field | Type | Notes |
|---|---|---|
| `health` | string | (ok \| degraded \| broken) |
| `cli_found` | boolean |  |
| `cli_version?` | string |  |
| `installed` | boolean |  |
| `enabled` | boolean |  |
| `folder_version?` | string |  |
| `rendered_version?` | string |  |
| `errors?` | []string |  |
| `policy_blockers?` | []string |  |

### `system.backup_created` v1, latest

Stream `system` · Go `events.SystemBackupCreatedV1`

A database backup was written.

| Field | Type | Notes |
|---|---|---|
| `path` | string |  |
| `reason?` | string | daily\|pre-migrate\|manual |

### `system.daemon_started` v1, latest

Stream `system` · Go `events.SystemDaemonStartedV1`

The daemon started.

| Field | Type | Notes |
|---|---|---|
| `version` | string |  |

### `system.migrated` v1, latest

Stream `system` · Go `events.SystemMigratedV1`

Database migrations ran.

| Field | Type | Notes |
|---|---|---|
| `from` | integer |  |
| `to` | integer |  |

### `system.updated` v1, latest

Stream `system` · Go `events.SystemUpdatedV1`

The binary was updated or rolled back.

| Field | Type | Notes |
|---|---|---|
| `from` | string |  |
| `to` | string |  |
| `rolled_back?` | boolean |  |

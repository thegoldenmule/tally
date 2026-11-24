-- WP B queries: projection checkpoints, ingest lookups and the B projection
-- tables (migration *_b_projections.sql). Projectors write with
-- read-modify-write in Go, so most tables have Get / Upsert / List only.

-- ---------------------------------------------------------------- framework

-- name: ListCheckpoints :many
SELECT name, last_seq, schema_version FROM projection_checkpoints ORDER BY name;

-- name: UpsertCheckpoint :exec
INSERT INTO projection_checkpoints (name, last_seq, schema_version)
VALUES (sqlc.arg(name), sqlc.arg(last_seq), sqlc.arg(schema_version))
ON CONFLICT (name) DO UPDATE SET last_seq = excluded.last_seq, schema_version = excluded.schema_version;

-- name: StreamHasType :one
SELECT CAST(EXISTS (
  SELECT 1 FROM events WHERE stream = sqlc.arg(stream) AND type = sqlc.arg(type)
) AS INTEGER) AS found;

-- name: CountBlobs :one
SELECT CAST(COUNT(*) AS INTEGER) AS n FROM blobs;

-- ---------------------------------------------------------------- sessions

-- name: GetSession :one
SELECT session_id, started_at, ended_at, end_reason, last_seen_at, surface, attended,
       first_cwd, transcript_path, plugin_version_last, agent
FROM sessions WHERE session_id = sqlc.arg(session_id);

-- name: UpsertSession :exec
INSERT INTO sessions (session_id, started_at, ended_at, end_reason, last_seen_at, surface, attended,
                      first_cwd, transcript_path, plugin_version_last, agent)
VALUES (sqlc.arg(session_id), sqlc.arg(started_at), sqlc.narg(ended_at), sqlc.arg(end_reason),
        sqlc.arg(last_seen_at), sqlc.arg(surface), sqlc.narg(attended), sqlc.arg(first_cwd),
        sqlc.arg(transcript_path), sqlc.arg(plugin_version_last), sqlc.arg(agent))
ON CONFLICT (session_id) DO UPDATE SET
  started_at = excluded.started_at, ended_at = excluded.ended_at, end_reason = excluded.end_reason,
  last_seen_at = excluded.last_seen_at, surface = excluded.surface, attended = excluded.attended,
  first_cwd = excluded.first_cwd, transcript_path = excluded.transcript_path,
  plugin_version_last = excluded.plugin_version_last, agent = excluded.agent;

-- name: ListSessionsSeenAfter :many
SELECT session_id, started_at, ended_at, end_reason, last_seen_at, surface, attended,
       first_cwd, transcript_path, plugin_version_last, agent
FROM sessions WHERE last_seen_at >= sqlc.arg(since) ORDER BY started_at, session_id;

-- ---------------------------------------------------------------- turns

-- name: GetTurn :one
SELECT session_id, prompt_id, started_at, ended_at, end_kind, last_heartbeat_at, repo_id, branch,
       attended, tool_count, subagent_count, file_paths_json, cwd_changes_json, source, agent
FROM turns WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id);

-- name: UpsertTurn :exec
INSERT INTO turns (session_id, prompt_id, started_at, ended_at, end_kind, last_heartbeat_at, repo_id,
                   branch, attended, tool_count, subagent_count, file_paths_json, cwd_changes_json, source,
                   agent)
VALUES (sqlc.arg(session_id), sqlc.arg(prompt_id), sqlc.arg(started_at), sqlc.narg(ended_at),
        sqlc.arg(end_kind), sqlc.arg(last_heartbeat_at), sqlc.arg(repo_id), sqlc.arg(branch),
        sqlc.arg(attended), sqlc.arg(tool_count), sqlc.arg(subagent_count), sqlc.arg(file_paths_json),
        sqlc.arg(cwd_changes_json), sqlc.arg(source), sqlc.arg(agent))
ON CONFLICT (session_id, prompt_id) DO UPDATE SET
  started_at = excluded.started_at, ended_at = excluded.ended_at, end_kind = excluded.end_kind,
  last_heartbeat_at = excluded.last_heartbeat_at, repo_id = excluded.repo_id, branch = excluded.branch,
  attended = excluded.attended, tool_count = excluded.tool_count, subagent_count = excluded.subagent_count,
  file_paths_json = excluded.file_paths_json, cwd_changes_json = excluded.cwd_changes_json,
  source = excluded.source, agent = excluded.agent;

-- name: ListTurnsStartedBetween :many
SELECT session_id, prompt_id, started_at, ended_at, end_kind, last_heartbeat_at, repo_id, branch,
       attended, tool_count, subagent_count, file_paths_json, cwd_changes_json, source, agent
FROM turns
WHERE started_at >= sqlc.arg(from_at) AND started_at < sqlc.arg(to_at)
ORDER BY started_at, session_id, prompt_id;

-- name: InsertInteraction :exec
INSERT INTO interactions (event_id, session_id, at, kind, detail, prompt_id, cwd, repo_id, agent)
VALUES (sqlc.arg(event_id), sqlc.arg(session_id), sqlc.arg(at), sqlc.arg(kind), sqlc.arg(detail),
        sqlc.arg(prompt_id), sqlc.arg(cwd), sqlc.arg(repo_id), sqlc.arg(agent))
ON CONFLICT (event_id) DO NOTHING;

-- name: ListInteractionsBetween :many
SELECT event_id, session_id, at, kind, detail, prompt_id, cwd, repo_id, agent
FROM interactions
WHERE at >= sqlc.arg(from_at) AND at < sqlc.arg(to_at)
ORDER BY at, session_id, event_id;

-- ---------------------------------------------------------------- repos

-- name: GetRepo :one
SELECT id, root, remote_url, name, user_email, first_seen, last_seen, ignored, main_root
FROM repos WHERE id = sqlc.arg(id);

-- name: ReposWithoutMainRoot :many
SELECT id, root FROM repos WHERE main_root = '' ORDER BY id;

-- name: UpsertRepo :exec
INSERT INTO repos (id, root, remote_url, name, user_email, first_seen, last_seen, ignored, main_root)
VALUES (sqlc.arg(id), sqlc.arg(root), sqlc.arg(remote_url), sqlc.arg(name), sqlc.arg(user_email),
        sqlc.arg(first_seen), sqlc.arg(last_seen), sqlc.arg(ignored), sqlc.arg(main_root))
ON CONFLICT (id) DO UPDATE SET
  root = excluded.root, remote_url = excluded.remote_url, name = excluded.name,
  user_email = excluded.user_email, first_seen = excluded.first_seen, last_seen = excluded.last_seen,
  ignored = excluded.ignored, main_root = excluded.main_root;

-- name: ListRepos :many
SELECT id, root, remote_url, name, user_email, first_seen, last_seen, ignored, main_root
FROM repos ORDER BY name, id;

-- ---------------------------------------------------------------- entries

-- name: GetEntry :one
SELECT id, version, date, start_at, end_at, project_id, task_id, description, billable, origin,
       proposal_id, deleted
FROM entries WHERE id = sqlc.arg(id);

-- name: UpsertEntry :exec
INSERT INTO entries (id, version, date, start_at, end_at, project_id, task_id, description, billable,
                     origin, proposal_id, deleted)
VALUES (sqlc.arg(id), sqlc.arg(version), sqlc.arg(date), sqlc.arg(start_at), sqlc.arg(end_at),
        sqlc.arg(project_id), sqlc.arg(task_id), sqlc.arg(description), sqlc.arg(billable),
        sqlc.arg(origin), sqlc.arg(proposal_id), sqlc.arg(deleted))
ON CONFLICT (id) DO UPDATE SET
  version = excluded.version, date = excluded.date, start_at = excluded.start_at,
  end_at = excluded.end_at, project_id = excluded.project_id, task_id = excluded.task_id,
  description = excluded.description, billable = excluded.billable, origin = excluded.origin,
  proposal_id = excluded.proposal_id, deleted = excluded.deleted;

-- name: SetEntryVersion :exec
UPDATE entries SET version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- name: ListEntriesByDate :many
SELECT id, version, date, start_at, end_at, project_id, task_id, description, billable, origin,
       proposal_id, deleted
FROM entries WHERE date = sqlc.arg(date) AND deleted = 0
ORDER BY start_at, id;

-- ---------------------------------------------------------------- days

-- name: GetDay :one
SELECT date, version, status, approved_at, entries_hash, approved_entry_ids_json
FROM days WHERE date = sqlc.arg(date);

-- name: UpsertDay :exec
INSERT INTO days (date, version, status, approved_at, entries_hash, approved_entry_ids_json)
VALUES (sqlc.arg(date), sqlc.arg(version), sqlc.arg(status), sqlc.narg(approved_at),
        sqlc.arg(entries_hash), sqlc.arg(approved_entry_ids_json))
ON CONFLICT (date) DO UPDATE SET
  version = excluded.version, status = excluded.status, approved_at = excluded.approved_at,
  entries_hash = excluded.entries_hash, approved_entry_ids_json = excluded.approved_entry_ids_json;

-- name: UpsertGapMark :exec
INSERT INTO gap_marks (gap_id, date, start_at, end_at, kind, deleted)
VALUES (sqlc.arg(gap_id), sqlc.arg(date), sqlc.arg(start_at), sqlc.arg(end_at), sqlc.arg(kind),
        sqlc.arg(deleted))
ON CONFLICT (gap_id) DO UPDATE SET
  date = excluded.date, start_at = excluded.start_at, end_at = excluded.end_at,
  kind = excluded.kind, deleted = excluded.deleted;

-- name: DeleteGapMark :exec
UPDATE gap_marks SET deleted = 1 WHERE gap_id = sqlc.arg(gap_id);

-- name: ListGapMarksByDate :many
SELECT gap_id, date, start_at, end_at, kind, deleted
FROM gap_marks WHERE date = sqlc.arg(date) AND deleted = 0
ORDER BY start_at, gap_id;

-- name: InsertDismissedProposal :exec
-- A dismissal without a range (an old event, or an id that was not a
-- current proposal) never clears a range already recorded.
INSERT INTO dismissed_proposals (date, proposal_id, start_at, end_at, project_id)
VALUES (sqlc.arg(date), sqlc.arg(proposal_id), sqlc.arg(start_at), sqlc.arg(end_at), sqlc.arg(project_id))
ON CONFLICT (date, proposal_id) DO UPDATE SET start_at = excluded.start_at, end_at = excluded.end_at, project_id = excluded.project_id
WHERE excluded.start_at <> '';

-- name: DeleteDismissedProposal :exec
DELETE FROM dismissed_proposals WHERE date = sqlc.arg(date) AND proposal_id = sqlc.arg(proposal_id);

-- name: ListDismissedProposals :many
SELECT proposal_id, start_at, end_at, project_id FROM dismissed_proposals WHERE date = sqlc.arg(date) ORDER BY proposal_id;

-- name: InsertIgnoredConflict :exec
INSERT INTO ignored_conflicts (date, conflict_id) VALUES (sqlc.arg(date), sqlc.arg(conflict_id))
ON CONFLICT DO NOTHING;

-- name: DeleteIgnoredConflict :exec
DELETE FROM ignored_conflicts WHERE date = sqlc.arg(date) AND conflict_id = sqlc.arg(conflict_id);

-- name: ListIgnoredConflicts :many
SELECT conflict_id FROM ignored_conflicts WHERE date = sqlc.arg(date) ORDER BY conflict_id;

-- ---------------------------------------------------------------- settings

-- name: UpsertSetting :exec
INSERT INTO settings (key, value) VALUES (sqlc.arg(key), sqlc.arg(value))
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: ListSettings :many
SELECT key, value FROM settings ORDER BY key;

-- ---------------------------------------------------------------- catalog

-- name: GetClient :one
SELECT id, version, code, name, billable_default, external_refs_json, archived
FROM clients WHERE id = sqlc.arg(id);

-- name: UpsertClient :exec
INSERT INTO clients (id, version, code, name, billable_default, external_refs_json, archived)
VALUES (sqlc.arg(id), sqlc.arg(version), sqlc.arg(code), sqlc.arg(name), sqlc.arg(billable_default),
        sqlc.arg(external_refs_json), sqlc.arg(archived))
ON CONFLICT (id) DO UPDATE SET
  version = excluded.version, code = excluded.code, name = excluded.name,
  billable_default = excluded.billable_default, external_refs_json = excluded.external_refs_json,
  archived = excluded.archived;

-- name: ListClients :many
SELECT id, version, code, name, billable_default, external_refs_json, archived
FROM clients ORDER BY code, id;

-- name: GetProject :one
SELECT id, version, client_id, code, name, billable_default, external_refs_json, archived
FROM projects WHERE id = sqlc.arg(id);

-- name: UpsertProject :exec
INSERT INTO projects (id, version, client_id, code, name, billable_default, external_refs_json, archived)
VALUES (sqlc.arg(id), sqlc.arg(version), sqlc.arg(client_id), sqlc.arg(code), sqlc.arg(name),
        sqlc.arg(billable_default), sqlc.arg(external_refs_json), sqlc.arg(archived))
ON CONFLICT (id) DO UPDATE SET
  version = excluded.version, client_id = excluded.client_id, code = excluded.code,
  name = excluded.name, billable_default = excluded.billable_default,
  external_refs_json = excluded.external_refs_json, archived = excluded.archived;

-- name: ListProjects :many
SELECT id, version, client_id, code, name, billable_default, external_refs_json, archived
FROM projects ORDER BY code, id;

-- name: GetTask :one
SELECT id, version, project_id, code, name, billable_default, external_refs_json, archived
FROM tasks WHERE id = sqlc.arg(id);

-- name: UpsertTask :exec
INSERT INTO tasks (id, version, project_id, code, name, billable_default, external_refs_json, archived)
VALUES (sqlc.arg(id), sqlc.arg(version), sqlc.arg(project_id), sqlc.arg(code), sqlc.arg(name),
        sqlc.arg(billable_default), sqlc.arg(external_refs_json), sqlc.arg(archived))
ON CONFLICT (id) DO UPDATE SET
  version = excluded.version, project_id = excluded.project_id, code = excluded.code,
  name = excluded.name, billable_default = excluded.billable_default,
  external_refs_json = excluded.external_refs_json, archived = excluded.archived;

-- name: ListTasks :many
SELECT id, version, project_id, code, name, billable_default, external_refs_json, archived
FROM tasks ORDER BY code, id;

-- ---------------------------------------------------------------- rules

-- name: GetRule :one
SELECT id, version, priority, enabled, rule_json FROM rules WHERE id = sqlc.arg(id);

-- name: UpsertRule :exec
INSERT INTO rules (id, version, priority, enabled, rule_json)
VALUES (sqlc.arg(id), sqlc.arg(version), sqlc.arg(priority), sqlc.arg(enabled), sqlc.arg(rule_json))
ON CONFLICT (id) DO UPDATE SET
  version = excluded.version, priority = excluded.priority, enabled = excluded.enabled,
  rule_json = excluded.rule_json;

-- name: DeleteRule :exec
DELETE FROM rules WHERE id = sqlc.arg(id);

-- name: ListRules :many
SELECT id, version, priority, enabled, rule_json FROM rules ORDER BY priority DESC, id;

-- ---------------------------------------------------------------- stream versions
-- Row versions follow their stream for every event on it (StreamVersioner).

-- name: SetDayVersion :exec
INSERT INTO days (date, version) VALUES (sqlc.arg(date), sqlc.arg(version))
ON CONFLICT (date) DO UPDATE SET version = excluded.version;

-- name: SetClientVersion :exec
UPDATE clients SET version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- name: SetProjectVersion :exec
UPDATE projects SET version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- name: SetTaskVersion :exec
UPDATE tasks SET version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- name: SetRuleVersion :exec
UPDATE rules SET version = sqlc.arg(version) WHERE id = sqlc.arg(id);

-- ---------------------------------------------------------------- turn facts

-- name: InsertTurnFact :exec
INSERT INTO turn_facts (event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch,
                        attended, file_paths_json, agent)
VALUES (sqlc.arg(event_id), sqlc.arg(session_id), sqlc.arg(prompt_id), sqlc.arg(at), sqlc.arg(hook_event),
        sqlc.arg(cwd), sqlc.arg(repo_id), sqlc.arg(repo_root), sqlc.arg(branch), sqlc.arg(attended),
        sqlc.arg(file_paths_json), sqlc.arg(agent))
ON CONFLICT (event_id) DO NOTHING;

-- name: ListTurnFacts :many
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id)
ORDER BY at, event_id;

-- name: DeleteTurn :exec
DELETE FROM turns WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id);

-- name: EarlierAttendedPrompt :one
-- An explicitly ended turn with continuous activity can span the capped
-- lookback. Include intervening turns for ordinary same-session clipping.
SELECT started_at FROM turns
WHERE attended = 1 AND ended_at > sqlc.arg(ended_after) AND started_at >= sqlc.arg(from_at) AND started_at < sqlc.arg(before_at)
ORDER BY started_at LIMIT 1;

-- name: AttendedTurnSpans :many
-- A completion or a late heartbeat can change both days of an overnight
-- turn. Read its bounds once per affected session in a capture batch.
SELECT started_at, ended_at FROM turns
WHERE session_id = sqlc.arg(session_id) AND attended = 1
  AND started_at <= sqlc.arg(last_at) AND ended_at >= sqlc.arg(first_at);

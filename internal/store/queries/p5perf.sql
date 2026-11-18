-- WP P5-perf: queries for the performance work (PLAN.md section 15.3
-- Phase 5 item 5).

-- name: LastTurnFact :one
-- The latest fact of one turn key by (at, event_id), the order the turns
-- projector derives rows in. The turn_facts_turn index answers it.
SELECT at, event_id FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id)
ORDER BY at DESC, event_id DESC
LIMIT 1;

-- name: ListPromptFactsNear :many
-- Prompt facts of one kind (UserPromptSubmit or transcript.prompt) in a
-- session between two instants; the IN term lets the planner use the
-- partial index turn_facts_prompt_near.
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent, common_root, checkout_id
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND hook_event IN ('UserPromptSubmit', 'transcript.prompt')
  AND hook_event = sqlc.arg(hook_event) AND at >= sqlc.arg(from_at) AND at <= sqlc.arg(to_at)
ORDER BY at, event_id;

-- name: ListPromptSessions :many
-- Sessions with a prompt fact of one prompt id (turn_facts_prompt_id).
SELECT DISTINCT session_id FROM turn_facts
WHERE prompt_id = sqlc.arg(prompt_id) AND hook_event IN ('UserPromptSubmit', 'transcript.prompt')
ORDER BY session_id;

-- name: UpdateTurnProgress :exec
-- The turns columns a Stop or heartbeat changes; leaves the indexed
-- columns alone.
UPDATE turns SET
  ended_at = sqlc.narg(ended_at), end_kind = sqlc.arg(end_kind), last_heartbeat_at = sqlc.arg(last_heartbeat_at),
  tool_count = sqlc.arg(tool_count), subagent_count = sqlc.arg(subagent_count),
  file_paths_json = sqlc.arg(file_paths_json), cwd_changes_json = sqlc.arg(cwd_changes_json)
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id);

-- name: TouchRepo :exec
-- A claude.hook event in a repo, in one statement (the repos projector's
-- read-modify-write for hook events): creates the row, or widens
-- first_seen/last_seen and fills an empty root and name. TEXT instants
-- compare like the Go strings (BINARY collation, fixed-width layout).
INSERT INTO repos (id, root, remote_url, name, user_email, first_seen, last_seen, ignored)
VALUES (sqlc.arg(id), sqlc.arg(root), '', sqlc.arg(name), '', sqlc.arg(seen), sqlc.arg(seen), 0)
ON CONFLICT (id) DO UPDATE SET
  root = CASE WHEN repos.root = '' THEN excluded.root ELSE repos.root END,
  name = CASE WHEN repos.name = '' THEN excluded.name ELSE repos.name END,
  first_seen = CASE WHEN repos.first_seen = '' OR excluded.first_seen < repos.first_seen
                    THEN excluded.first_seen ELSE repos.first_seen END,
  last_seen = CASE WHEN repos.last_seen = '' OR excluded.last_seen > repos.last_seen
                   THEN excluded.last_seen ELSE repos.last_seen END;

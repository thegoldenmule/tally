-- ---------------------------------------------------------------- wp/codex-projections: Codex turns

-- name: CodexTurnOwning :one
-- The Codex turn of a session whose prompt is the latest at or before an
-- instant: the root turn that was open then.
SELECT prompt_id, started_at, ended_at FROM turns
WHERE session_id = sqlc.arg(session_id) AND agent = 'codex' AND started_at <= sqlc.arg(at)
ORDER BY started_at DESC, prompt_id DESC
LIMIT 1;

-- name: CodexTurnAfter :one
-- The next Codex turn of a session after (started_at, prompt_id).
SELECT prompt_id, started_at FROM turns
WHERE session_id = sqlc.arg(session_id) AND agent = 'codex'
  AND (started_at > sqlc.arg(at) OR (started_at = sqlc.arg(at) AND prompt_id > sqlc.arg(prompt_id)))
ORDER BY started_at, prompt_id
LIMIT 1;

-- name: CodexTurnBefore :one
-- The previous Codex turn of a session before (started_at, prompt_id).
SELECT prompt_id, started_at FROM turns
WHERE session_id = sqlc.arg(session_id) AND agent = 'codex'
  AND (started_at < sqlc.arg(at) OR (started_at = sqlc.arg(at) AND prompt_id < sqlc.arg(prompt_id)))
ORDER BY started_at DESC, prompt_id DESC
LIMIT 1;

-- name: ListCodexTurnsFrom :many
-- The Codex turns of a session whose prompt is at or after an instant.
SELECT prompt_id FROM turns
WHERE session_id = sqlc.arg(session_id) AND agent = 'codex' AND started_at >= sqlc.arg(from_at)
ORDER BY started_at, prompt_id;

-- name: ListTurnFactsBetween :many
-- The facts of one key of a session in [from_at, to_at) (turn_facts_turn).
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent, common_root, checkout_id
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(prompt_id)
  AND at >= sqlc.arg(from_at) AND at < sqlc.arg(to_at)
ORDER BY at, event_id;

-- name: ListCodexOtherFactsBetween :many
-- The facts of the root turns no user started ('codex:other:<turn id>')
-- of a session in [from_at, to_at).
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent, common_root, checkout_id
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id >= 'codex:other:' AND prompt_id < 'codex:other;'
  AND at >= sqlc.arg(from_at) AND at < sqlc.arg(to_at)
ORDER BY at, event_id;

-- name: LatestCodexCwdBefore :one
-- The newest session or cwd line of a Codex session with a cwd before an
-- instant: the working directory a turn starting then inherits.
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent, common_root, checkout_id
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = 'codex:ctx' AND cwd <> '' AND at < sqlc.arg(before)
ORDER BY at DESC, event_id DESC
LIMIT 1;

-- name: FirstCodexSessionFact :one
-- The earliest session line of a Codex session (its originator decides
-- whether its turns are attended).
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json, agent, common_root, checkout_id
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND prompt_id = 'codex:ctx' AND hook_event = 'codex.session'
ORDER BY at, event_id
LIMIT 1;

-- name: RekeyTurnFacts :exec
-- Moves the facts of one key of a session to another key.
UPDATE turn_facts SET prompt_id = sqlc.arg(to_key)
WHERE session_id = sqlc.arg(session_id) AND prompt_id = sqlc.arg(from_key);

-- name: TurnFactExists :one
SELECT CAST(EXISTS (SELECT 1 FROM turn_facts WHERE event_id = sqlc.arg(event_id)) AS INTEGER) AS found;

-- WP K queries: commits projection, transcript backfill bookkeeping and the
-- turns projector's transcript dedupe (PLAN.md sections 5.4, 7.2, 7.4).

-- ---------------------------------------------------------------- commits

-- name: UpsertCommit :exec
INSERT INTO commits (repo_id, sha, author_time, committer_time, subject, files_changed_json, author_email)
VALUES (sqlc.arg(repo_id), sqlc.arg(sha), sqlc.arg(author_time), sqlc.arg(committer_time),
        sqlc.arg(subject), sqlc.arg(files_changed_json), sqlc.arg(author_email))
ON CONFLICT (repo_id, sha) DO UPDATE SET
  author_time = excluded.author_time, committer_time = excluded.committer_time,
  subject = excluded.subject, files_changed_json = excluded.files_changed_json,
  author_email = excluded.author_email;

-- name: ListCommitsAuthoredBetween :many
SELECT repo_id, sha, author_time, committer_time, subject, files_changed_json, author_email
FROM commits
WHERE author_time >= sqlc.arg(from_at) AND author_time < sqlc.arg(to_at)
ORDER BY author_time, repo_id, sha;

-- name: LatestCommitTime :one
SELECT CAST(COALESCE(MAX(committer_time), '') AS TEXT) AS latest
FROM commits WHERE repo_id = sqlc.arg(repo_id);

-- name: ListAllCommits :many
SELECT repo_id, sha, author_time, committer_time, subject, files_changed_json, author_email
FROM commits ORDER BY repo_id, sha;

-- ---------------------------------------------------------------- backfill

-- name: GetBackfillOffset :one
SELECT path, "offset", size, mtime, head_hash, prompt_id, scanned_at
FROM backfill_offsets WHERE path = sqlc.arg(path);

-- name: UpsertBackfillOffset :exec
INSERT INTO backfill_offsets (path, "offset", size, mtime, head_hash, prompt_id, scanned_at)
VALUES (sqlc.arg(path), sqlc.arg(offset), sqlc.arg(size), sqlc.arg(mtime), sqlc.arg(head_hash), sqlc.arg(prompt_id), sqlc.arg(scanned_at))
ON CONFLICT (path) DO UPDATE SET
  "offset" = excluded."offset", size = excluded.size, mtime = excluded.mtime,
  head_hash = excluded.head_hash, prompt_id = excluded.prompt_id, scanned_at = excluded.scanned_at;

-- name: CountBackfillFiles :one
SELECT COUNT(*) FROM backfill_offsets;

-- name: ListTranscriptPaths :many
SELECT DISTINCT transcript_path FROM sessions WHERE transcript_path <> '' ORDER BY transcript_path;

-- ---------------------------------------------------------------- turns: transcript dedupe

-- name: ListTurnFactsOfKindNear :many
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json
FROM turn_facts
WHERE session_id = sqlc.arg(session_id) AND hook_event = sqlc.arg(hook_event)
  AND at >= sqlc.arg(from_at) AND at <= sqlc.arg(to_at)
ORDER BY at, event_id;

-- name: ListPromptFactsByPromptID :many
-- Prompt facts (hook or transcript) of one prompt id in every session:
-- promptId is a global UUID, and a forked session's transcript repeats the
-- parent's prompts.
SELECT event_id, session_id, prompt_id, at, hook_event, cwd, repo_id, repo_root, branch, attended,
       file_paths_json
FROM turn_facts
WHERE prompt_id = sqlc.arg(prompt_id) AND hook_event IN ('UserPromptSubmit', 'transcript.prompt')
ORDER BY at, session_id, event_id;

-- name: ListSessionsWithPromptID :many
SELECT DISTINCT session_id FROM turn_facts WHERE prompt_id = sqlc.arg(prompt_id) ORDER BY session_id;

-- name: DeleteInteraction :exec
DELETE FROM interactions WHERE event_id = sqlc.arg(event_id);

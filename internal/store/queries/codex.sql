-- CCR CODEX-1 queries: the Codex session-file reader's bookkeeping
-- (codex_offsets, migration 00009_codex_contracts.sql; docs/CODEX-PLAN.md
-- section 3.1). Not a projection table: write it through store.DB.WriteDB,
-- never inside a store.Command.

-- name: GetCodexOffset :one
SELECT thread_id, path, "offset", last_ordinal, size, mtime, head_hash, open_turn_id, scanned_at
FROM codex_offsets WHERE thread_id = sqlc.arg(thread_id);

-- name: UpsertCodexOffset :exec
INSERT INTO codex_offsets (thread_id, path, "offset", last_ordinal, size, mtime, head_hash, open_turn_id, scanned_at)
VALUES (sqlc.arg(thread_id), sqlc.arg(path), sqlc.arg(offset), sqlc.arg(last_ordinal), sqlc.arg(size),
        sqlc.arg(mtime), sqlc.arg(head_hash), sqlc.arg(open_turn_id), sqlc.arg(scanned_at))
ON CONFLICT (thread_id) DO UPDATE SET
  path = excluded.path, "offset" = excluded."offset", last_ordinal = excluded.last_ordinal,
  size = excluded.size, mtime = excluded.mtime, head_hash = excluded.head_hash,
  open_turn_id = excluded.open_turn_id, scanned_at = excluded.scanned_at;

-- name: ListCodexOffsets :many
SELECT thread_id, path, "offset", last_ordinal, size, mtime, head_hash, open_turn_id, scanned_at
FROM codex_offsets ORDER BY thread_id;

-- name: CountCodexThreads :one
SELECT COUNT(*) FROM codex_offsets;

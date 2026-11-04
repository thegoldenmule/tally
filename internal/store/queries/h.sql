-- WP H: day-editing commands (internal/commands/day). Read-only; they run
-- inside store.Command transactions through Tx.DB().

-- name: ListUndoEvents :many
-- The events of one user action (correlation_id = cid) and of every undo or
-- redo of it (causation_id = cid), in log order.
SELECT seq, id, stream, stream_version, type, type_version, occurred_at, recorded_at, source,
       actor, causation_id, correlation_id, data
FROM events
WHERE correlation_id = sqlc.arg(cid) OR causation_id = sqlc.arg(cid)
ORDER BY seq;

-- name: GetGapMark :one
-- One gap mark by id, unmarked or not.
SELECT gap_id, date, start_at, end_at, kind, deleted
FROM gap_marks WHERE gap_id = sqlc.arg(gap_id);

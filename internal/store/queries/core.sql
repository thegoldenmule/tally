-- Core event-store queries (contract C3, PLAN.md section 5.1). Owned by the
-- orchestrator; WP-specific queries live in queries/<wp>.sql.
--
-- InsertEvent: triggers reject UPDATE/DELETE; UNIQUE(id) gives idempotency and
-- UNIQUE(stream, stream_version) optimistic concurrency.
-- StreamVersion and MaxSeq return 0 for an empty stream / table.
-- ReadStream returns events with stream_version > from_version in order;
-- ReadAfterSeq is the global read for projections, SSE and /api/events.
-- Blobs are keyed by a random ULID id (no dedupe); PurgeBlobs deletes one
-- kind older than a cutoff (created_at = the referencing event's occurred_at).

-- name: InsertEvent :one
INSERT INTO events (
  id, stream, stream_version, type, type_version, occurred_at, recorded_at,
  source, actor, causation_id, correlation_id, data
) VALUES (
  sqlc.arg(id), sqlc.arg(stream), sqlc.arg(stream_version), sqlc.arg(type), sqlc.arg(type_version),
  sqlc.arg(occurred_at), sqlc.arg(recorded_at), sqlc.arg(source), sqlc.narg(actor),
  sqlc.narg(causation_id), sqlc.narg(correlation_id), sqlc.arg(data)
)
RETURNING seq;

-- name: GetEventByID :one
SELECT seq, id, stream, stream_version, type, type_version, occurred_at, recorded_at,
       source, actor, causation_id, correlation_id, data
FROM events
WHERE id = sqlc.arg(id);

-- name: StreamVersion :one
SELECT CAST(COALESCE(MAX(stream_version), 0) AS INTEGER) AS version
FROM events
WHERE stream = sqlc.arg(stream);

-- name: ReadStream :many
SELECT seq, id, stream, stream_version, type, type_version, occurred_at, recorded_at,
       source, actor, causation_id, correlation_id, data
FROM events
WHERE stream = sqlc.arg(stream) AND stream_version > sqlc.arg(from_version)
ORDER BY stream_version;

-- name: ReadAfterSeq :many
SELECT seq, id, stream, stream_version, type, type_version, occurred_at, recorded_at,
       source, actor, causation_id, correlation_id, data
FROM events
WHERE seq > sqlc.arg(after_seq)
ORDER BY seq
LIMIT sqlc.arg(max_rows);

-- name: MaxSeq :one
SELECT CAST(COALESCE(MAX(seq), 0) AS INTEGER) AS seq
FROM events;

-- name: PutBlob :exec
INSERT INTO blobs (id, kind, bytes, created_at)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(bytes), sqlc.arg(created_at));

-- name: GetBlob :one
SELECT id, kind, bytes, created_at
FROM blobs
WHERE id = sqlc.arg(id);

-- name: PurgeBlobs :execrows
DELETE FROM blobs
WHERE kind = sqlc.arg(kind) AND created_at < sqlc.arg(before);

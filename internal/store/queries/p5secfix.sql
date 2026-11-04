-- WP P5-secfix queries.

-- name: ListTranscriptPathsSeen :many
-- Every hook-reported transcript path with the latest last_seen_at of its
-- sessions: the backfill scans all of them, and doctor reports an ignored
-- root only while a session using it was seen recently.
SELECT transcript_path, CAST(MAX(last_seen_at) AS TEXT) AS last_seen_at
FROM sessions
WHERE transcript_path <> ''
GROUP BY transcript_path
ORDER BY transcript_path;

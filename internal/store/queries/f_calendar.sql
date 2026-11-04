-- WP F: calendar projection and sync-state queries (PLAN.md section 5.4).
-- Times are stored with store.TimeLayout (fixed 9-digit fraction, UTC), so
-- string comparison orders them.

-- name: UpsertCalendarSource :exec
INSERT INTO calendar_sources (id, kind, display_name, secret_ref, host, approved_hosts_json, allow_private, added_at)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(display_name), sqlc.arg(secret_ref), sqlc.arg(host),
        sqlc.arg(approved_hosts_json), sqlc.arg(allow_private), sqlc.arg(added_at))
ON CONFLICT (id) DO UPDATE SET
  kind = excluded.kind,
  display_name = excluded.display_name,
  secret_ref = excluded.secret_ref,
  host = excluded.host,
  approved_hosts_json = excluded.approved_hosts_json,
  allow_private = excluded.allow_private;

-- name: DeleteCalendarSource :exec
DELETE FROM calendar_sources WHERE id = sqlc.arg(id);

-- name: DeleteCalendarEventsBySource :exec
DELETE FROM calendar_events WHERE source_id = sqlc.arg(source_id);

-- name: ListCalendarSources :many
SELECT id, kind, display_name, secret_ref, host, approved_hosts_json, allow_private, added_at
FROM calendar_sources ORDER BY added_at, id;

-- name: GetCalendarSource :one
SELECT id, kind, display_name, secret_ref, host, approved_hosts_json, allow_private, added_at
FROM calendar_sources WHERE id = sqlc.arg(id);

-- name: UpsertCalendarEvent :exec
INSERT INTO calendar_events (
  source_id, occurrence_key, start, "end", all_day, title, status, my_rsvp, transparency,
  organizer_is_me, organizer, attendee_count, meeting_url, hash
) VALUES (
  sqlc.arg(source_id), sqlc.arg(occurrence_key), sqlc.arg(start), sqlc.arg(end_at), sqlc.arg(all_day),
  sqlc.arg(title), sqlc.arg(status), sqlc.arg(my_rsvp), sqlc.arg(transparency),
  sqlc.arg(organizer_is_me), sqlc.arg(organizer), sqlc.arg(attendee_count), sqlc.arg(meeting_url), sqlc.arg(hash)
)
ON CONFLICT (source_id, occurrence_key) DO UPDATE SET
  start = excluded.start,
  "end" = excluded."end",
  all_day = excluded.all_day,
  title = excluded.title,
  status = excluded.status,
  my_rsvp = excluded.my_rsvp,
  transparency = excluded.transparency,
  organizer_is_me = excluded.organizer_is_me,
  organizer = excluded.organizer,
  attendee_count = excluded.attendee_count,
  meeting_url = excluded.meeting_url,
  hash = excluded.hash;

-- name: DeleteCalendarEvent :exec
DELETE FROM calendar_events WHERE source_id = sqlc.arg(source_id) AND occurrence_key = sqlc.arg(occurrence_key);

-- name: ListCalendarEventsBySource :many
SELECT source_id, occurrence_key, start, "end", all_day, title, status, my_rsvp, transparency,
       organizer_is_me, organizer, attendee_count, meeting_url, hash
FROM calendar_events WHERE source_id = sqlc.arg(source_id) ORDER BY start, occurrence_key;

-- name: CountCalendarEventsBySource :one
SELECT CAST(COUNT(*) AS INTEGER) AS n FROM calendar_events WHERE source_id = sqlc.arg(source_id);

-- name: PutCalendarSyncState :exec
INSERT INTO calendar_sync_state (source_id, last_sync_at, last_error)
VALUES (sqlc.arg(source_id), sqlc.narg(last_sync_at), sqlc.arg(last_error))
ON CONFLICT (source_id) DO UPDATE SET
  last_sync_at = COALESCE(excluded.last_sync_at, calendar_sync_state.last_sync_at),
  last_error = excluded.last_error;

-- name: GetCalendarSyncState :one
SELECT source_id, last_sync_at, last_error FROM calendar_sync_state WHERE source_id = sqlc.arg(source_id);

-- name: DeleteCalendarSyncState :exec
DELETE FROM calendar_sync_state WHERE source_id = sqlc.arg(source_id);

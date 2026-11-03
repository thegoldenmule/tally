-- Phase 3 (H0): read queries the day-model builder needs that no track's
-- query file has. Read-only; they run on the read pool.

-- name: ListCalendarEventsOverlapping :many
-- Occurrences whose [start, end) overlaps [from_at, to_at). Instants are
-- store.TimeLayout strings (fixed width, UTC), so string order is time order.
SELECT source_id, occurrence_key, start, "end", all_day, title, status, my_rsvp, transparency,
       organizer_is_me, organizer, attendee_count, meeting_url, hash
FROM calendar_events
WHERE start < sqlc.arg(to_at) AND "end" > sqlc.arg(from_at)
ORDER BY start, occurrence_key, source_id;

-- name: ListSuspendedSince :many
-- system.suspended events detected at or after from_at. The detector stamps
-- occurred_at with the interval's end, so every interval ending at or after
-- from_at is returned; the caller drops those starting after its window.
SELECT data FROM events
WHERE type = 'system.suspended' AND occurred_at >= sqlc.arg(from_at)
ORDER BY seq;

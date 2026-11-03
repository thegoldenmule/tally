-- WP F: calendar projection tables (PLAN.md section 5.4) and sync bookkeeping.

-- +goose Up
CREATE TABLE calendar_sources (
  id                  TEXT PRIMARY KEY,
  kind                TEXT NOT NULL,           -- ics_url | ics_file | caldav
  display_name        TEXT NOT NULL,
  secret_ref          TEXT NOT NULL,           -- keyring key; never the URL itself
  host                TEXT NOT NULL DEFAULT '',
  approved_hosts_json TEXT NOT NULL DEFAULT '[]',
  added_at            TEXT NOT NULL
);

CREATE TABLE calendar_events (
  source_id       TEXT    NOT NULL,
  occurrence_key  TEXT    NOT NULL,
  start           TEXT    NOT NULL,            -- store.TimeLayout, UTC
  "end"           TEXT    NOT NULL,
  all_day         INTEGER NOT NULL,
  title           TEXT    NOT NULL,
  status          TEXT    NOT NULL,
  my_rsvp         TEXT    NOT NULL,
  transparency    TEXT    NOT NULL,
  organizer_is_me INTEGER NOT NULL,
  organizer       TEXT    NOT NULL DEFAULT '',
  attendee_count  INTEGER NOT NULL,
  meeting_url     TEXT    NOT NULL DEFAULT '',
  hash            TEXT    NOT NULL,
  PRIMARY KEY (source_id, occurrence_key)
);
CREATE INDEX calendar_events_start ON calendar_events(start);

-- Sync bookkeeping written by the poller, not derived from events: a
-- projection rebuild must not clear it (like backfill_offsets).
CREATE TABLE calendar_sync_state (
  source_id    TEXT PRIMARY KEY,
  last_sync_at TEXT,
  last_error   TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE calendar_sync_state;
DROP TABLE calendar_events;
DROP TABLE calendar_sources;

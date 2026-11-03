-- Event store schema, migration 0001 (contract C3, PLAN.md section 5.1).
-- Projection tables are added by later, per-WP migrations
-- (<timestamp>_<wp>_<name>.sql); this file holds only the core tables.

-- +goose Up
CREATE TABLE events (
  seq            INTEGER PRIMARY KEY AUTOINCREMENT,
  id             TEXT    NOT NULL UNIQUE,      -- ULID; idempotency key (spool id for hook events)
  stream         TEXT    NOT NULL,             -- 'session:<uuid>', 'entry:<ulid>', 'day:2026-11-02', 'calendar:<src>', 'settings', 'system'
  stream_version INTEGER NOT NULL,
  type           TEXT    NOT NULL,             -- e.g. 'claude.hook', 'entry.created'
  type_version   INTEGER NOT NULL DEFAULT 1,
  occurred_at    TEXT    NOT NULL,             -- RFC3339Nano UTC
  recorded_at    TEXT    NOT NULL,
  source         TEXT    NOT NULL,             -- hook|backfill|calendar|git|user|engine|system
  actor          TEXT,                         -- user|daemon|cli
  causation_id   TEXT,
  correlation_id TEXT,                         -- groups one user action (split = several events)
  data           TEXT    NOT NULL CHECK (json_valid(data)),
  UNIQUE (stream, stream_version)
);
CREATE INDEX events_type_time ON events(type, occurred_at);
CREATE INDEX events_stream    ON events(stream, stream_version);

-- +goose StatementBegin
CREATE TRIGGER events_no_update BEFORE UPDATE ON events
BEGIN
  SELECT RAISE(ABORT, 'events are append-only');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER events_no_delete BEFORE DELETE ON events
BEGIN
  SELECT RAISE(ABORT, 'events are append-only');
END;
-- +goose StatementEnd

-- Deletable payloads (prompts, commands, ...). Events reference them by a
-- random ULID blob id, never by a content hash, so a purge leaves nothing in
-- the append-only log that could identify the text. No dedupe.
-- created_at is the referencing event's occurred_at; retention purges by it.
CREATE TABLE blobs (
  id         TEXT PRIMARY KEY,
  kind       TEXT NOT NULL,
  bytes      BLOB NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX blobs_kind_created ON blobs(kind, created_at);

CREATE TABLE projection_checkpoints (
  name           TEXT PRIMARY KEY,
  last_seq       INTEGER NOT NULL,
  schema_version INTEGER NOT NULL
);

-- +goose Down
DROP TABLE projection_checkpoints;
DROP TABLE blobs;
DROP TRIGGER events_no_delete;
DROP TRIGGER events_no_update;
DROP TABLE events;

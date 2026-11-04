-- WP K: the commits projection (PLAN.md section 5.4) and transcript backfill
-- bookkeeping.

-- +goose Up

-- commits projector (internal/sources/git/projector): one row per
-- git.commit_seen, keyed by repo and sha.
CREATE TABLE commits (
  repo_id            TEXT NOT NULL,
  sha                TEXT NOT NULL,
  author_time        TEXT NOT NULL,             -- store.TimeLayout, UTC
  committer_time     TEXT NOT NULL,
  subject            TEXT NOT NULL DEFAULT '',
  files_changed_json TEXT NOT NULL DEFAULT '[]',
  author_email       TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (repo_id, sha)
);
CREATE INDEX commits_author_time ON commits(author_time);

-- Transcript backfill bookkeeping (internal/sources/claude backfill), not
-- derived from events: a projection rebuild must not clear it. offset is
-- the byte offset after the last complete line read; size and mtime detect
-- truncation and unchanged files; prompt_id is the promptId of the last
-- user line read, so assistant lines after the offset still join their
-- turn.
CREATE TABLE backfill_offsets (
  path      TEXT    PRIMARY KEY,
  "offset"  INTEGER NOT NULL,
  size      INTEGER NOT NULL,
  mtime     TEXT    NOT NULL,
  prompt_id TEXT    NOT NULL DEFAULT '',
  scanned_at TEXT   NOT NULL
);

-- +goose Down
DROP TABLE backfill_offsets;
DROP TABLE commits;

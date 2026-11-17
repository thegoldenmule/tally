-- CCR CODEX-1 (wp/codex-contracts, docs/CODEX-PLAN.md section 3.1, 3.4):
-- Codex as a second coding-agent source.
--
-- 1. An agent column on the turns and sessions projection tables. Every row
--    written before Codex existed is Claude's, so the default fills them
--    correctly and no projector has to rebuild for the column itself.
-- 2. codex_offsets, the Codex session-file reader's bookkeeping
--    (internal/sources/codex). Like backfill_offsets it is not derived from
--    events and no projector lists it in Tables(), so a projection rebuild
--    never clears it. Keyed by thread id, so a compression rename
--    (.jsonl -> .jsonl.zst) or a move to archived_sessions/ keeps the cursor.

-- +goose Up
ALTER TABLE turns        ADD COLUMN agent TEXT NOT NULL DEFAULT 'claude';  -- model.Agent
ALTER TABLE turn_facts   ADD COLUMN agent TEXT NOT NULL DEFAULT 'claude';
ALTER TABLE interactions ADD COLUMN agent TEXT NOT NULL DEFAULT 'claude';
ALTER TABLE sessions     ADD COLUMN agent TEXT NOT NULL DEFAULT 'claude';

CREATE TABLE codex_offsets (
  thread_id    TEXT    PRIMARY KEY,
  path         TEXT    NOT NULL,              -- current path (.jsonl or .jsonl.zst)
  "offset"     INTEGER NOT NULL,              -- byte offset after the last full line (plain files)
  last_ordinal INTEGER NOT NULL,              -- highest ordinal emitted; the cursor for .zst and rewrites
  size         INTEGER NOT NULL,
  mtime        TEXT    NOT NULL,
  head_hash    TEXT    NOT NULL,              -- SHA-256 of the first 4 KiB, detects rewrites
  open_turn_id TEXT    NOT NULL DEFAULT '',
  scanned_at   TEXT    NOT NULL
);

-- +goose Down
DROP TABLE codex_offsets;
ALTER TABLE sessions     DROP COLUMN agent;
ALTER TABLE interactions DROP COLUMN agent;
ALTER TABLE turn_facts   DROP COLUMN agent;
ALTER TABLE turns        DROP COLUMN agent;

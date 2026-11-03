-- WP B projection tables (PLAN.md section 5.4). Each block names the
-- projector that owns the tables; a rebuild deletes their rows and replays,
-- it never drops them. Instants are TEXT in store.TimeLayout (UTC, sortable);
-- local dates are TEXT YYYY-MM-DD. "start"/"end" are SQL keywords, so
-- interval columns are start_at/end_at.

-- +goose Up

-- sessions projector (internal/projections/sessions)
CREATE TABLE sessions (
  session_id          TEXT    PRIMARY KEY,
  started_at          TEXT    NOT NULL,             -- earliest event of the session
  ended_at            TEXT,                         -- latest SessionEnd; cleared by a later SessionStart
  end_reason          TEXT    NOT NULL DEFAULT '',
  last_seen_at        TEXT    NOT NULL,
  surface             TEXT    NOT NULL DEFAULT '',  -- CLAUDE_CODE_ENTRYPOINT (cli, sdk-cli, ...)
  attended            INTEGER,                      -- NULL when the hook did not report it
  first_cwd           TEXT    NOT NULL DEFAULT '',
  transcript_path     TEXT    NOT NULL DEFAULT '',
  plugin_version_last TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX sessions_last_seen ON sessions(last_seen_at);

-- turns projector (internal/projections/turns): facts only, never closed by
-- inference (the engine owns the turn-close rule).
CREATE TABLE turns (
  session_id        TEXT    NOT NULL,
  prompt_id         TEXT    NOT NULL,
  started_at        TEXT    NOT NULL,              -- the prompt's received_at
  ended_at          TEXT,                          -- matching Stop/StopFailure only
  end_kind          TEXT    NOT NULL DEFAULT '',   -- stop|stop_failure|''
  last_heartbeat_at TEXT    NOT NULL,
  repo_id           TEXT    NOT NULL DEFAULT '',   -- of the first segment
  branch            TEXT    NOT NULL DEFAULT '',
  attended          INTEGER NOT NULL DEFAULT 0,
  tool_count        INTEGER NOT NULL DEFAULT 0,
  subagent_count    INTEGER NOT NULL DEFAULT 0,
  file_paths_json   TEXT    NOT NULL DEFAULT '[]', -- sorted, de-duplicated
  cwd_changes_json  TEXT    NOT NULL DEFAULT '[]', -- []model.TurnSegment
  source            TEXT    NOT NULL DEFAULT 'hook',
  PRIMARY KEY (session_id, prompt_id)
);
CREATE INDEX turns_started ON turns(started_at);

-- The hook events of each (session, prompt_id), whatever order they were
-- ingested in; turns rows are recomputed from them, so the projection does
-- not depend on ingest order (async hooks can arrive before their prompt).
CREATE TABLE turn_facts (
  event_id        TEXT    PRIMARY KEY,
  session_id      TEXT    NOT NULL,
  prompt_id       TEXT    NOT NULL,
  at              TEXT    NOT NULL,
  hook_event      TEXT    NOT NULL,
  cwd             TEXT    NOT NULL DEFAULT '',
  repo_id         TEXT    NOT NULL DEFAULT '',
  repo_root       TEXT    NOT NULL DEFAULT '',
  branch          TEXT    NOT NULL DEFAULT '',
  attended        INTEGER NOT NULL DEFAULT 0,
  file_paths_json TEXT    NOT NULL DEFAULT '[]'
);
CREATE INDEX turn_facts_turn ON turn_facts(session_id, prompt_id, at, event_id);

CREATE TABLE interactions (
  event_id   TEXT PRIMARY KEY,
  session_id TEXT NOT NULL,
  at         TEXT NOT NULL,
  kind       TEXT NOT NULL,                  -- model.InteractionKind
  detail     TEXT NOT NULL DEFAULT '',
  prompt_id  TEXT NOT NULL DEFAULT '',
  cwd        TEXT NOT NULL DEFAULT '',
  repo_id    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX interactions_at ON interactions(at);

-- repos projector (internal/projections/repos)
CREATE TABLE repos (
  id         TEXT    PRIMARY KEY,           -- model.RepoIDForRoot(root)
  root       TEXT    NOT NULL DEFAULT '',
  remote_url TEXT    NOT NULL DEFAULT '',
  name       TEXT    NOT NULL DEFAULT '',
  user_email TEXT    NOT NULL DEFAULT '',
  first_seen TEXT    NOT NULL,
  last_seen  TEXT    NOT NULL,
  ignored    INTEGER NOT NULL DEFAULT 0
);

-- entries projector (internal/projections/entries): soft deletes keep the row.
CREATE TABLE entries (
  id          TEXT    PRIMARY KEY,
  version     INTEGER NOT NULL,               -- entry stream version (expected_version)
  date        TEXT    NOT NULL,
  start_at    TEXT    NOT NULL,
  end_at      TEXT    NOT NULL,
  project_id  TEXT    NOT NULL DEFAULT '',
  task_id     TEXT    NOT NULL DEFAULT '',
  description TEXT    NOT NULL DEFAULT '',
  billable    INTEGER NOT NULL DEFAULT 0,
  origin      TEXT    NOT NULL DEFAULT 'user',
  proposal_id TEXT    NOT NULL DEFAULT '',
  deleted     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX entries_date ON entries(date);

-- days projector (internal/projections/days)
CREATE TABLE days (
  date                    TEXT    PRIMARY KEY,
  version                 INTEGER NOT NULL,   -- day stream version
  status                  TEXT    NOT NULL DEFAULT 'open',
  approved_at             TEXT,
  entries_hash            TEXT    NOT NULL DEFAULT '',
  approved_entry_ids_json TEXT    NOT NULL DEFAULT '[]'
);

CREATE TABLE gap_marks (
  gap_id   TEXT    PRIMARY KEY,
  date     TEXT    NOT NULL,
  start_at TEXT    NOT NULL,
  end_at   TEXT    NOT NULL,
  kind     TEXT    NOT NULL,
  deleted  INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX gap_marks_date ON gap_marks(date);

CREATE TABLE dismissed_proposals (
  date        TEXT NOT NULL,
  proposal_id TEXT NOT NULL,
  PRIMARY KEY (date, proposal_id)
);

CREATE TABLE ignored_conflicts (
  date        TEXT NOT NULL,
  conflict_id TEXT NOT NULL,
  PRIMARY KEY (date, conflict_id)
);

-- settings projector (internal/projections/settings)
CREATE TABLE settings (
  key   TEXT PRIMARY KEY,                     -- dotted key from model.SettingKeys
  value TEXT NOT NULL CHECK (json_valid(value))
);

-- catalog projector (internal/projections/catalog)
CREATE TABLE clients (
  id                 TEXT    PRIMARY KEY,
  version            INTEGER NOT NULL,
  code               TEXT    NOT NULL DEFAULT '',
  name               TEXT    NOT NULL DEFAULT '',
  billable_default   INTEGER NOT NULL DEFAULT 0,
  external_refs_json TEXT    NOT NULL DEFAULT '{}',
  archived           INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE projects (
  id                 TEXT    PRIMARY KEY,
  version            INTEGER NOT NULL,
  client_id          TEXT    NOT NULL DEFAULT '',
  code               TEXT    NOT NULL DEFAULT '',
  name               TEXT    NOT NULL DEFAULT '',
  billable_default   INTEGER NOT NULL DEFAULT 0,
  external_refs_json TEXT    NOT NULL DEFAULT '{}',
  archived           INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE tasks (
  id                 TEXT    PRIMARY KEY,
  version            INTEGER NOT NULL,
  project_id         TEXT    NOT NULL DEFAULT '',
  code               TEXT    NOT NULL DEFAULT '',
  name               TEXT    NOT NULL DEFAULT '',
  billable_default   INTEGER NOT NULL DEFAULT 0,
  external_refs_json TEXT    NOT NULL DEFAULT '{}',
  archived           INTEGER NOT NULL DEFAULT 0
);

-- rules projector (internal/projections/rules); rule.deleted removes the row.
CREATE TABLE rules (
  id        TEXT    PRIMARY KEY,
  version   INTEGER NOT NULL,
  priority  INTEGER NOT NULL,
  enabled   INTEGER NOT NULL,
  rule_json TEXT    NOT NULL CHECK (json_valid(rule_json))  -- model.Rule
);

-- +goose Down
DROP TABLE rules;
DROP TABLE tasks;
DROP TABLE projects;
DROP TABLE clients;
DROP TABLE settings;
DROP TABLE ignored_conflicts;
DROP TABLE dismissed_proposals;
DROP TABLE gap_marks;
DROP TABLE days;
DROP TABLE entries;
DROP TABLE repos;
DROP TABLE interactions;
DROP TABLE turn_facts;
DROP TABLE turns;
DROP TABLE sessions;

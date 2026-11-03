-- WP A: Claude integration projection (PLAN.md section 5.4 "integration",
-- section 11.3). Owned by internal/claudeplugin/integrationproj.
--
-- claude_integration is a single row (id = 1): the latest status snapshot
-- (integration.claude_status_changed) plus the last render, install and
-- uninstall. claude_plugin_sessions keeps the latest observed plugin version
-- per Claude session (from claude.hook), the "observed" signal of 11.3.
-- Timestamps are store.TimeLayout text (UTC, sortable).

-- +goose Up
CREATE TABLE claude_integration (
  id                      INTEGER PRIMARY KEY CHECK (id = 1),
  health                  TEXT    NOT NULL DEFAULT '',
  cli_found               INTEGER NOT NULL DEFAULT 0,
  cli_version             TEXT    NOT NULL DEFAULT '',
  installed               INTEGER NOT NULL DEFAULT 0,
  enabled                 INTEGER NOT NULL DEFAULT 0,
  folder_version          TEXT    NOT NULL DEFAULT '',
  status_rendered_version TEXT    NOT NULL DEFAULT '',
  errors_json             TEXT    NOT NULL DEFAULT '[]',
  policy_blockers_json    TEXT    NOT NULL DEFAULT '[]',
  status_changed_at       TEXT,
  rendered_version        TEXT    NOT NULL DEFAULT '',
  rendered_path           TEXT    NOT NULL DEFAULT '',
  rendered_at             TEXT,
  installed_version       TEXT    NOT NULL DEFAULT '',
  installed_scope         TEXT    NOT NULL DEFAULT '',
  installed_cli_version   TEXT    NOT NULL DEFAULT '',
  installed_at            TEXT,
  uninstalled_at          TEXT
);

CREATE TABLE claude_plugin_sessions (
  session_id     TEXT    PRIMARY KEY,
  plugin_version TEXT    NOT NULL,
  hook_version   TEXT    NOT NULL,
  first_seen     TEXT    NOT NULL,
  last_seen      TEXT    NOT NULL,
  ended          INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX claude_plugin_sessions_last_seen ON claude_plugin_sessions(last_seen);

-- +goose Down
DROP TABLE claude_plugin_sessions;
DROP TABLE claude_integration;

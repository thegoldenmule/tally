-- WP A queries: the Claude integration projection
-- (internal/claudeplugin/integrationproj) and its readers in claudeplugin.

-- name: UpsertClaudeStatus :exec
INSERT INTO claude_integration (
  id, health, cli_found, cli_version, installed, enabled, folder_version,
  status_rendered_version, errors_json, policy_blockers_json, status_changed_at
) VALUES (
  1, sqlc.arg(health), sqlc.arg(cli_found), sqlc.arg(cli_version), sqlc.arg(installed),
  sqlc.arg(enabled), sqlc.arg(folder_version), sqlc.arg(status_rendered_version),
  sqlc.arg(errors_json), sqlc.arg(policy_blockers_json), sqlc.arg(status_changed_at)
)
ON CONFLICT (id) DO UPDATE SET
  health = excluded.health,
  cli_found = excluded.cli_found,
  cli_version = excluded.cli_version,
  installed = excluded.installed,
  enabled = excluded.enabled,
  folder_version = excluded.folder_version,
  status_rendered_version = excluded.status_rendered_version,
  errors_json = excluded.errors_json,
  policy_blockers_json = excluded.policy_blockers_json,
  status_changed_at = excluded.status_changed_at;

-- name: UpsertClaudeRendered :exec
INSERT INTO claude_integration (id, rendered_version, rendered_path, rendered_at)
VALUES (1, sqlc.arg(rendered_version), sqlc.arg(rendered_path), sqlc.arg(rendered_at))
ON CONFLICT (id) DO UPDATE SET
  rendered_version = excluded.rendered_version,
  rendered_path = excluded.rendered_path,
  rendered_at = excluded.rendered_at;

-- name: UpsertClaudeInstalled :exec
INSERT INTO claude_integration (id, installed_version, installed_scope, installed_cli_version, installed_at)
VALUES (1, sqlc.arg(installed_version), sqlc.arg(installed_scope), sqlc.arg(installed_cli_version), sqlc.arg(installed_at))
ON CONFLICT (id) DO UPDATE SET
  installed_version = excluded.installed_version,
  installed_scope = excluded.installed_scope,
  installed_cli_version = excluded.installed_cli_version,
  installed_at = excluded.installed_at;

-- name: UpsertClaudeUninstalled :exec
INSERT INTO claude_integration (id, uninstalled_at)
VALUES (1, sqlc.arg(uninstalled_at))
ON CONFLICT (id) DO UPDATE SET uninstalled_at = excluded.uninstalled_at;

-- name: GetClaudeIntegration :one
SELECT id, health, cli_found, cli_version, installed, enabled, folder_version,
       status_rendered_version, errors_json, policy_blockers_json, status_changed_at,
       rendered_version, rendered_path, rendered_at, installed_version, installed_scope,
       installed_cli_version, installed_at, uninstalled_at
FROM claude_integration
WHERE id = 1;

-- UpsertClaudePluginSession records one claude.hook event. ended is 1 for
-- SessionEnd, 0 for SessionStart and 2 ("unchanged") for any other event;
-- only an event at least as new as the stored one moves plugin_version,
-- hook_version and ended, so out-of-order events never roll a session back.
-- A session is live unless ended = 1.
-- name: UpsertClaudePluginSession :exec
INSERT INTO claude_plugin_sessions (session_id, plugin_version, hook_version, first_seen, last_seen, ended)
VALUES (sqlc.arg(session_id), sqlc.arg(plugin_version), sqlc.arg(hook_version), sqlc.arg(seen_at), sqlc.arg(seen_at), sqlc.arg(ended))
ON CONFLICT (session_id) DO UPDATE SET
  plugin_version = CASE WHEN excluded.last_seen >= claude_plugin_sessions.last_seen THEN excluded.plugin_version ELSE claude_plugin_sessions.plugin_version END,
  hook_version = CASE WHEN excluded.last_seen >= claude_plugin_sessions.last_seen THEN excluded.hook_version ELSE claude_plugin_sessions.hook_version END,
  ended = CASE
    WHEN excluded.last_seen < claude_plugin_sessions.last_seen OR excluded.ended = 2 THEN claude_plugin_sessions.ended
    ELSE excluded.ended END,
  first_seen = MIN(claude_plugin_sessions.first_seen, excluded.first_seen),
  last_seen = MAX(claude_plugin_sessions.last_seen, excluded.last_seen);

-- name: LatestClaudePluginSession :one
SELECT session_id, plugin_version, hook_version, first_seen, last_seen, ended
FROM claude_plugin_sessions
ORDER BY last_seen DESC, session_id
LIMIT 1;

-- StaleClaudeSessions lists live sessions (no SessionEnd, seen since the
-- cutoff) whose latest observed plugin version differs from current.
-- name: StaleClaudeSessions :many
SELECT session_id, plugin_version, hook_version, first_seen, last_seen, ended
FROM claude_plugin_sessions
WHERE ended <> 1 AND plugin_version <> sqlc.arg(current_version) AND last_seen >= sqlc.arg(since)
ORDER BY last_seen DESC, session_id
LIMIT 50;

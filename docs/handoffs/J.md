# Handoff: WP J, integrations, system, settings (Phase 4)

| | |
|---|---|
| Branch | `wp/J`, from `origin/main` at `b185759` |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27, Node 25, pnpm 11 |

## 1. Summary

- **API (`internal/api/system`)**: every stub of the slice is real.
  - Integrations: GET status, install, repair, uninstall, retention. The body is `claudeplugin.Status` plus `manual_commands`. Without the claude CLI (or when it fails) an action is a **424** whose `errors[]` are the commands to run by hand; a concurrent action is 409; retention needs `confirm: true` (422 otherwise) and calls `SetTranscriptRetention` (which backs up settings.json).
  - System: `GET /api/system` (version/commit/date, os/arch, data dir, DB size, schema version, event count, spool backlog, quarantine, update status, backups newest first, start time), `POST backup` (`manual-<ts>.db` plus `system.backup_created`), `rebuild` (404 unknown projection, 409 while one runs), `purge` (kind/before, else the retention setting; reports bytes), `GET /api/events` paging.
  - Settings: `GET` effective settings; `PUT` validates with `Settings.Validate` (all problems in the 422, with `body.<key>` locations), then appends one `settings.changed` per changed key under one correlation id, actor user.
  - New operation `GET /api/system/doctor` runs the doctor checks inside the daemon (see deviations).
- **Composition** (`compose.Options`: `Commit`, `BuildDate`, `Doctor`): System deps wired to the store, plugin manager, settings loader and paths. `cmd/daemon.go` supplies the doctor and build metadata.
- **CLI through the daemon** (when a healthy daemon is found; else the old direct path): `tally claude status|install|repair|uninstall`, `tally update check|apply|rollback`, `tally rebuild`, `tally purge`. `--source`/`--channel` given explicitly, `update --from-file`, `rollback --db-only`, purge `--before` as an instant or kind `hook_payload` stay direct (the API cannot express them; purge says so). `internal/runtime/client` gained `DoJSON`, `StatusError`, `SetTimeout`.
- **CLAUDE_CONFIG_DIR**: new `runtime.DaemonEnv` keeps that one variable (other `CLAUDE_*`, `CLAUDECODE`, `TALLY_CHILD` still stripped); used by `EnsureDaemon` (`ensure.go`), `install.SpawnDaemon` and the takeover (passed as `Env` from `compose.restartStrategy`; `internal/update/restart.go` is untouched, per the orchestrator). Test: `TestDaemonEnvKeepsClaudeConfigDir`.
- **UI**: `#/integrations` (health, three version signals, CLI/marketplace/plugin, stale sessions, policy blockers, errors, install/repair/uninstall with a confirmed uninstall, manual commands when the CLI is missing, transcript retention with an explicit-confirmation flow), `#/system` (version, update with release notes, check/apply/rollback each confirmed, data, rebuild and purge confirmed, backups + back up now, event log with paging First/Older/Newer/Latest, on-demand doctor), `#/settings` (every Appendix B key plus work hours, grouped, with ranges, client validation, server errors per field, Reset to default, Discard), `#/live` (open sessions: repo, branch, ticking turn timer, last hook event, plugin version with an "older than the daemon" flag; refreshed by `live.changed`). Windows users without a time zone set it in Settings, Time zone (an IANA name), and the PUT path works.

## 2. Files changed

- Go: `internal/api/system/{system,integrations,sysinfo,settings}.go` + `system_test.go`, `internal/api/api_test.go` (plan ops list), `internal/app/compose/compose.go`, `cmd/{daemon,root,viaDaemon,claude*,update*,rebuild,purge}.go` + `cmd/viaDaemon_test.go`, `internal/runtime/{runtime,ensure}.go` + test, `internal/runtime/install/defaults.go`, `internal/runtime/client/client.go`.
- Generated: `api/openapi.yaml`, `ui/src/api/schema.d.ts`.
- UI: `ui/src/routes/{settings,integrations,system,live}/**` (+ Vitest unit and browser tests), `ui/tests/daemon/system.spec.ts`.

## 3. Commands run and results (macOS)

| Command | Result |
|---|---|
| `go test ./internal/api/... ./cmd/ ./internal/app/... ./internal/runtime/...` | pass |
| `task check` (gen:check, lint, test, test:ui incl. browser project) | **green** |
| `task e2e` | **41 passed** (incl. the 5 new daemon specs: settings edit/validate/reset and server-side rejection, system page with backup and doctor, integrations page, live) |

## 4. Deviations and decisions

- `runDoctor` (`GET /api/system/doctor`) is an operation not in PLAN §9 (the System page needs the doctor output); added to `planOps` in `api_test.go`. Its report types are mirrored in `system` because `runtime/doctor` imports the CLI client whose tests import the server (import cycle).
- `ClaudeStatusOutput.Body` is now `ClaudeIntegration` (Status embedded, plus `manual_commands`); `tally claude status --json` is unchanged (it decodes the embedded part).
- PUT settings has no "null = default" input: the schema rejects null, so a key is reset by sending its default value (the UI's Reset link). A stored null (hand-written event) already means default and is tested.
- Purge through the API takes one kind and a local date (settings zone); the CLI loops over kinds.
- The `Live` screen flags a session's plugin as old by comparing with the daemon version from `/api/integrations/claude`.
- Native `<select>` and `<input type=checkbox>` are used in forms (the shadcn Checkbox is a 16 px box that cannot carry a label).

## 5. `[verify]` items

- Remaining: nothing new. The Windows and Linux legs of the new tests are answered by CI. The real `claude` CLI is never run by tests (Playwright branches on whether the CLI is on PATH and never clicks an action).

## 6. Open questions

1. Should the PUT accept a partial document or nulls, so clients can reset a key without knowing its default?
2. `update.source` default is the build's, so Reset has no default for it in the UI.

## 7. Follow-ups

- V1 may want `restartStrategy` in `compose` (it now passes `Env: runtime.DaemonEnv(...)`) merged with its flag pass-through in `update/restart.go`; after that the `Env` line here can move into the default.
- Backfill coverage on `#/integrations` (PLAN §8.1) belongs with WP K's backfill service.

# Handoff: WP B, store and ingest

| | |
|---|---|
| Branch | `wp/B` (from `origin/main` at `ac90229`) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |

## 1. Summary

- **Store** (`internal/store/sqlite.go`, `envelope.go`): `store.Open(ctx, path, Options)` is the real `store.Store`.
  - It uses the §5.1 DSN with one writer connection and every write in a `BEGIN IMMEDIATE` transaction. Reads go through a separate read-only pool (`mode=ro`, `query_only`).
  - Goose migrations are embedded. When migrations are pending on an existing database, it first writes `backups/pre-migrate-<from>-<to>.db` (`VACUUM INTO`). After that upgrade it appends `system.backup_created` and `system.migrated`.
  - `Append` and `Command` follow the contract: idempotent ids, expected versions that also see earlier drafts of the same batch, an fn error returned unchanged, and staged blobs that commit only with the command. Projectors run inside the append transaction, and every commit updates the checkpoints.
  - Also: `OpenReadOnly`, `Rebuild(names...)`, `Backup(dest)`, `Skipped()` (per-projector skip counters, with unknown types under `"*"`), `ProjectionSync()`, `Migration()`, `ReadDB()` and an `OnAppend` hook (for the SSE hub).
  - `EnvelopeFromDB` / `EnvelopesFromDB` / `InsertParams` map between `db.Event` and `events.Envelope`. `FormatTime`/`ParseTime` handle the `TimeLayout` columns.
- **Services** (`internal/store/services.go`, both `app.Service`):
  - `BackupService` writes `backups/daily-YYYY-MM-DD.db` once per local day, appends `system.backup_created`, and prunes daily backups beyond `Keep` (`backups.daily_keep`).
  - `RetentionService` purges every `TextBlobKinds` blob older than `prompt_retention_days`. `-1` keeps everything and `0` purges all of them.
  - `PurgeText` is shared with `tally purge`.
- **Projection framework** (`internal/projections/framework.go`): `LoadCheckpoints`, `SaveCheckpoints`, `Reset`, `Replay`, `Registry.Sync` and `Registry.Rebuild`.
  - `Registry.Sync` rebuilds a projector that has no checkpoint, a different schema version, or a checkpoint past the log (it runs `DELETE FROM` on its tables, then replays from seq 0). A projector whose checkpoint is behind catches up.
  - `Registry.Rebuild` backs `tally rebuild`.
  - `pjutil` holds the shared projector helpers. Decode failures of any kind become `projections.Skip`.
- **Projectors**, one package each under `internal/projections/`, plus `builtin.Projectors()`/`builtin.Registry()`:
  - **sessions**.
  - **turns** (+ `interactions`): facts only, exactly the day-README derivation rules. `turns.List` and `turns.Interactions` return `model.Turn` / `model.Interaction`.
  - **repos**: `repo.discovered`, `repo.updated` (the ignore toggle) and `claude.hook` (first/last seen, in any order). `repos.List` returns `model.Repo`.
  - **entries**:
    - create, patch, split, merge, soft delete and restore;
    - `version` always equals the entry stream version, including undo/redo markers and unknown-version events;
    - deleted rows keep their fields, so `entry.restored` only clears the flag;
    - read helpers `entries.Get` and `entries.ForDate`.
  - **days**: status, approval, gap marks (soft unmark), dismissed proposals and ignored conflicts. `days.Load` returns everything the engine inputs and the 423 lock need.
  - **settings**: `settings.Load` overlays the stored keys on `DefaultSettings`, ignoring unknown keys and ill-typed values.
  - **catalog**: clients/projects/tasks with the `*UpdatedV1` patch semantics. `catalog.Load` returns `model.Catalog`.
  - **rules**: `rules.List` returns them in descending priority.
- **Spool reader** (`internal/spool/reader.go`, standard library only):
  - `Pending` returns names in ULID order.
  - `Read` parses records and sorts them by `(received_at, id)`. Malformed files come back as `*ParseError`.
  - `Remove`, `QuarantineFile` (writes `<name>.error.txt` and adds a suffix on a name collision) and `QuarantineCount`.
- **Ingester** (`internal/sources/claude`): `claude.New(Options)` is the `spool-ingester` `app.Service` (§7.1).
  - It watches with fsnotify and also polls every 30 s. It ingests in batches of 64 per `Command`; a failed batch is retried record by record, and a record that still fails keeps its file.
  - `Normalize` maps a spool record to `ClaudeHookV1`.
  - Blobs go through `Tx.PutBlob` with `created_at = received_at`, only for new event ids: one per non-empty text field plus `hook_payload`. With `StoreText` false (`prompt_retention_days = 0`) no text is stored.
  - It deletes each file after commit and quarantines malformed files.
  - `repo.discovered` is emitted once per repo:
    - the remote URL is origin's (else the first remote's) from the git config, following `.git` files and worktree `commondir`, with credentials stripped;
    - the email comes from `git -C <root> config user.email`, with a 3 s timeout and no console window on Windows.
- **CLI**:
  - `tally rebuild [--projection x]...`
  - `tally events` (help), `tally events tail [-n N] [-f]` (JSON lines)
  - `tally purge --kind <kind>|text --before <YYYY-MM-DD|RFC3339>`
  - `tally export-events --format jsonl [-o file]`

  All take `--data-dir`. Read-only commands use `OpenReadOnly`.
- **Docs**: `docs/EVENTS.md` is generated by `task gen` (`tally events types --format md`) and checked by `gen:check`.

### DoD (§15.3 row B)

| Item | Test |
|---|---|
| Replay equals incremental | `internal/projections/builtin` `TestReplayEqualsIncremental`: 40 seeds × 200 random events over every B projector. The input includes colliding ids, out-of-order times, unknown versions and types, and undecodable payloads, applied in random batch sizes. The test compares an incremental build with `Rebuild` and with a cold start that has no checkpoints. |
| Day scenarios | `internal/sources/claude` `TestIngestDayScenarios`: each scenario's `spool/*.json` → `turns`, `interactions` and `repos` match `inputs.json` exactly (JSON-equal) for all 3 scenarios |
| Crash between commit and delete | `TestCrashBetweenCommitAndDelete`: the re-ingest appends no events and no blobs, and the files are deleted |
| WAL reader during writer | `internal/store` `TestWALReaderDuringWriter`: a projector blocks inside an open write transaction while readers neither wait nor see the uncommitted row. `TestSecondWriterWaits` covers a second process. |
| Migration up | `TestMigrationUpFromOlderSchema`: a 00001-only database with an event upgrades to the full set. The pre-migrate backup has the old schema, the projections are built from the old events, and `system.backup_created` + `system.migrated` are appended. No released schemas exist yet, so `testdata/db/` is still empty. |

## 2. Files changed

- **New:**
  - `internal/store/{sqlite.go,envelope.go,services.go,sqlite_test.go,services_test.go}`
  - `internal/store/migrations/20261103185359_b_projections.sql`
  - `internal/store/queries/b.sql`
  - `internal/store/db/b.sql.go` (generated)
  - `internal/projections/framework.go`
  - `internal/projections/{pjutil,builtin,sessions,turns,repos,entries,days,settings,catalog,rules}/**`
  - `internal/spool/{reader.go,reader_test.go}`
  - `internal/sources/claude/**`
  - `cmd/eventsStore.go`, `cmd/eventsStore_test.go`
  - `docs/EVENTS.md` (generated)
  - `docs/handoffs/B.md`
- **Modified:**
  - `cmd/{rebuild,events,eventsTail,purge,exportEvents}.go`
  - `internal/store/db/models.go` (generated)
  - `Taskfile.yml` (`gen` step and `GEN_PATHS` only)
  - `go.mod`, `go.sum`: adds `github.com/fsnotify/fsnotify v1.10.1` (§3), and `spf13/pflag` becomes direct (cmd test)

## 3. Commands run and results

| Command | Result |
|---|---|
| `git fetch origin && git checkout -b wp/B origin/main` | OK |
| `task setup` | OK |
| `goose -dir internal/store/migrations create b_projections sql` | created `20261103185359_b_projections.sql` |
| `sqlc generate` | OK |
| `go get github.com/fsnotify/fsnotify@v1.10.1`, `go mod tidy` | OK |
| `go test -race ./internal/spool/ ./internal/projections/... ./internal/store/... ./internal/sources/... ./cmd/` | pass |
| **`task check` (local macOS leg)** | **green**; the only output is the existing oxlint warning in `button.tsx` |

## 4. Deviations from the plan, and why

- **Table shapes** (§5.4 lists columns; these are additions, not removals):
  - Intervals are `start_at`/`end_at`, because `end` is an SQL keyword.
  - `turns` adds `end_kind`, `attended` and `source`. `cwd_changes_json` holds the full `[]model.TurnSegment`.
  - A new `interactions` table, owned by the turns projector, feeds `Inputs.Interactions`.
  - `sessions` adds `end_reason`, `attended` and `transcript_path`.
  - `days` adds `version` and `approved_entry_ids_json`.
  - `dismissed_proposals` and `ignored_conflicts` are separate tables, owned by the days projector.
  - The catalog tables and `rules` carry `version` (stream version, for WP I's expected versions). `rules` stores the rule as `rule_json`.
- **Ingest order** within a pass is `(received_at, id)`. That is ULID order refined below the millisecond, and it is the order the day-README rules use.
- **`system.migrated`** is appended only when an existing database (version > 0) is upgraded. A fresh database is not a migration of user data. The same applies to the pre-migrate backup.
- **Daily backups** use the process's local date, not the `timezone` setting.
- **`StoreText`**: `prompt_retention_days = 0` ("don't store") stops text blobs at ingest. The retention service then purges all text.
- **Remote URLs** have their credentials stripped (`https://user:token@…` → `https://…`) before they reach the append-only log.
- **Projectors skip undecodable payloads** too, not only unknown types and versions, so a single bad event cannot block a rebuild. Skips are counted.
- **CLI data directory**: `--data-dir`, else `TALLY_DATA_DIR`, else `runtime.ResolveDataDir`. WP D's stub panics, so the panic is recovered and turned into "pass --data-dir".
  - `rebuild` and `purge` do not take `daemon.lock`; the lock is D's. They rely on `BEGIN IMMEDIATE` plus `busy_timeout`.
- **`claude.transcript_seen`** is not projected; that belongs to backfill (WP K).

## 5. `[verify]` items

- **Windows drive-letter paths in `store.DSN`**: covered by `TestDSNPaths`, which opens a database under `t.TempDir()` (a `C:\…` path on Windows) and with names containing a space, `#`, `%` and `?`. It checks that the file lands at exactly that path and reopens it read-only. The check runs on `check (windows-latest)` in CI; see the PR's CI result.

## 6. Open questions

1. `Command` functions must not call the DB's own write methods (`Append`, `PutBlob` on `*DB`). The single writer connection is held, so they would deadlock. This is documented but not enforced. Should it be?
2. P1's open question 1 (should the store enforce that `Tx.DB()` is used read-only?) is still documented only.
3. While the daemon runs, should the CLI `rebuild`/`purge` refuse (via D's lock) or call the API? Today they work offline against the live database.

## 7. Suggested follow-ups (Phase 3 wiring)

- **Composition root**:
  - `reg, _ := builtin.Registry(<calendar, commits, integration projectors>)`, then `store.Open(ctx, paths.DB, store.Options{Projections: reg, BackupDir: paths.Backups, OnAppend: hub.Publish})`.
  - Register these services:
    - `claude.New(claude.Options{Store: d, Spool: paths.Spool, StoreText: retention != 0})`
    - `&store.BackupService{DB: d, Dir: paths.Backups, Keep: settings backups.daily_keep}`
    - `&store.RetentionService{Blobs: d, Days: settings prompt_retention_days}`

    Read settings with `settings.Load(ctx, d.ReadDB(), source)`.
- **`doctor`**: show `d.Skipped()`, `ingester.Totals()` and `ingester.QuarantineCount()`.
- **Engine inputs** (WP H/C): `turns.List` + `turns.Interactions` (day ± `idle_threshold`), `entries.ForDate`, `days.Load`, `repos.List`, `rules.List`, `catalog.Load`.
- **WP K**: extend the turns projector for `claude.transcript_seen` (fill holes, ±2 s). Bump its `SchemaVersion` so existing databases rebuild.
- **Integrator**: `goose fix` renumbers `20261103185359_b_projections.sql`.

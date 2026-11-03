# Handoff: WP G Update and release

| | |
|---|---|
| Branch | `wp/G`, rebased onto `origin/main` at `10b2136` (B, C, D, A, E, F, #12 merged) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |
| PR | #8 |
| Revision | 2: security review fixes (H1–H2, M3–M5, L6–L13), §10 below |

## 1. Summary

`internal/update` implements PLAN.md §12 on go-selfupdate v1.7.0 and aead.dev/minisign v0.3.0. Phase 3 wires it into the daemon (§9 lists the hook points).

- **Sources** (`ParseSource`): `github://owner/repo`, `https://host/path/`, `file:///abs/dir`, `off` (`ErrDisabled`). Each source carries its egress rules (`Source.Rules()`), and every HTTP request goes through `egress.New(rules)` with `User-Agent: tally/<version>`.
  - GitHub: one `GET api.github.com/repos/{o}/{r}/releases?per_page=30` per check; assets download from `browser_download_url`. Rules: `api.github.com`, `github.com`, `release-assets.githubusercontent.com`, `objects.githubusercontent.com` (`GitHubHosts`).
  - https and file: the GoReleaser blob/upload layout `<base>/<tag>/<dist files>` plus a `releases.json` index (`Index`, `WriteIndex`, `ScanDir`). A file source scans the directories when there is no index. Tags and asset names cannot escape the base directory.
- **Keys**: every `release/*.pub` is embedded (package `tally/release`), plus the `TrustedKeys` ldflag for rotation keys that are not committed. A signature selects its key by key id.
- **Verification**, bound to one version:
  - The minisign signature over `checksums.txt` (signature and trusted comment) must come from a trusted key.
  - The trusted comment must be exactly `tally <version>` (`TrustedComment`).
  - The archive must be `tally_<version>_<os>_<arch>.tar.gz|zip` (`ArchiveName`).
  - Then the archive's SHA-256 must match its exact line in `checksums.txt`.

  These checks run in the preflight, before the archive is downloaded, and again in the go-selfupdate `Validator` chain, which `Validator.Expect` binds to the version and refuses everything while unbound. Every refusal wraps `ErrVerification`, and nothing is written.
- **Check and apply**:
  - `Updater.Check` reads metadata only.
  - The stable channel skips every semver pre-release, even one the source does not flag (`channelSource` plus an asset-name filter).
  - `Updater.Apply`:
    - holds `<data>/update.lock`;
    - refuses with `ErrBusy` while a switch is pending, staged, or being rolled back, or a rollback was requested;
    - refuses versions that are not newer (`ErrDowngrade`) and every rolled-back version (`State.SkipVersions`).
  - Apply order:
    1. Preflight.
    2. Write `update-state.json` as **staged**, with `from_schema` (the database schema version).
    3. Rename into place with `OldSavePath = bin/tally.prev`.
    4. Write the state `{from, to, attempts: 0, started_at, from_schema}`.

    A failed install puts the previous state back.
  - `ApplyFile` is `--from-file`. It is verified the same way; the version comes from the archive name.
- **Restart** (`restart.go`):
  - `Startup` runs first in every daemon start:
    - it resolves a staged state by the running version;
    - it resumes an unfinished rollback in any binary, and never returns `Run` while one is unfinished;
    - it rolls back after `MaxAttempts` (3) starts without update-ok, or on `RollbackRequested`, returning `Restart` (exit `ExitRestart` = 75);
    - it counts attempts, and the first start returns the `system.updated` payload.
  - `WatchHealth` writes update-ok after `HealthyAfter` (30 s).
  - `Supervised()` reads `TALLY_SUPERVISOR` (D's launchd/systemd registrations set it; a test pins it to `autostart.EnvSupervisor`).
  - `Takeover` is the unsupervised path. With a pending switch:
    1. Release the lock.
    2. Spawn `bin/tally daemon --data-dir <d> --takeover <pid>`.
    3. Wait up to 90 s for update-ok.
    4. On failure:
       - Stop the child: kill it only while it is our unreaped child, or while `runtime.ProcessIdentity` proves the pid is still the same process. Wait until it is gone.
       - Take daemon.lock back (`ReacquireLock`, retried for 10 s).
       - Roll back.
       - If the child cannot be proven gone or the lock is held by someone else, the rollback is deferred (`RollbackRequested`) instead.

    It returns `*TakeoverError{Relocked, RolledBack, Deferred}`. A cancelled ctx returns `ctx.Err()` and leaves the update alone.

    With a rollback requested (unsupervised API rollback after update-ok), it rolls back in place, still holding the lock, then spawns the restored binary.
- **Rollback** (`Rollback`): a crash-safe phase machine recorded in `update-state.json` (`State.Rollback`: phase, backup, export paths, failed-DB path, fixed event id):
  1. **planned**: preconditions are checked and the plan is recorded. Nothing is touched if a precondition fails.
  2. **exported**: events (by id difference), blobs the backup lacks, and the ids of blobs purged since the backup are saved to `backups/rollback-<ts>.jsonl` (+ `.blobs.jsonl`, `.purged.jsonl`).
  3. **restored**: the current DB is moved to `backups/failed-<ts>.db` and the backup copied into place. One transaction then re-appends the export by id, re-applies the purges and appends `system.updated {rolled_back: true}` with the fixed id.
  4. **done**: the binary is swapped last. On Unix, the failed binary is first linked to `bin/tally.failed`, then one atomic rename puts `tally.prev` in place. The state is marked rolled back and the version is added to `SkipVersions`.

  Every step is idempotent. Backup choice: the one recorded with `RecordPreMigrateBackup`, else the **oldest** `pre-migrate-*.db` since the switch (`store.Open`'s `-N` suffixes included). With no backup, a binary-only rollback is refused (`store.ErrSchemaNewer`) once the DB schema is past `from_schema`.
- **Downgrade guard**: `CheckSchema` returns `*SchemaTooNewError`, which matches `store.ErrSchemaNewer` and names the matching `pre-migrate-<binary schema>-*.db`. The recovery is `tally update rollback --db-only --backup <file>`, which refuses a backup whose schema this binary does not support.
- **`Service`** (`app.Service` "update-checker"):
  - checks every `update.check_interval` ±10 %; the first check comes after a random 1–10 min;
  - writes update-ok after a healthy 30 s;
  - `Check`/`Apply`/`Rollback`/`Status` return `apitypes.UpdateStatus`; `Rollback` = `RequestRollback` + the `Restart` callback.
- **CLI**: `tally update check [--json]`, `apply`, `rollback [--backup f] [--db-only]`, and `tally update --from-file <archive>`, with `--data-dir`, `--source` and `--channel`. Rollback takes `daemon.lock` through D's `lock.TryAcquire` and refuses while a daemon holds it.
- **Release**:
  - `.goreleaser.yaml`:
    - six `CGO_ENABLED=0` targets with `-trimpath`;
    - archives named `tally_<version>_<os>_<arch>`;
    - `checksums.txt`, signed by `go run ./release/sign -version {{ .Version }} -prev-tag {{ .PreviousTag }}`;
    - `DefaultSource` and `TrustedKeys` ldflags.
  - `release/sign`:
    - signs in-process with the trusted comment `tally <version>`;
    - refuses keys the binaries do not trust;
    - warns when the key is not in the previous tag's `release/*.pub`;
    - verifies its own output;
    - is a no-op for snapshots.
  - `.github/workflows/release.yml`:
    - on `v*` tags, uses `./.github/actions/setup`;
    - runs `task gen:check build:ui` **before** writing the key file, then `goreleaser release --clean --skip=before`;
    - pins checkout and goreleaser-action by commit SHA;
    - skips every step while `MINISIGN_SECRET_KEY` does not exist.
- **Tests** (no network; ephemeral keys in-process, `internal/update/updatetest`):
  - The stub daemon `internal/update/testdata/stubdaemon` is built once per version and behaves per `$STUB_MODE_<version>`.
  - Integration tests:
    - supervised healthy update;
    - supervised crash: exit codes `3,3,3,75,0`, then the DB is restored, newer events and the blob survive, and `system.updated{rolled_back}` is appended;
    - takeover ok, crash and hang;
    - takeover with the lock held (deferred);
    - cancelled takeover;
    - requested rollback via takeover;
    - refusal of unsigned and mismatched stub releases.
  - Review tests (`review_test.go`, `takeover_identity_test.go`): one per finding, listed in §10.

## 2. Files changed

- New:
  - `internal/update/**` (incl. `updatetest/`, `testdata/stubdaemon/`, `review_test.go`, `takeover_identity_test.go`);
  - `release/keys.go`, `release/sign/`;
  - `.github/workflows/release.yml`;
  - `cmd/update_test.go`;
  - `docs/handoffs/G.md`, `docs/ccr/G-1.md` (resolved by PR #12).
- Modified: `.goreleaser.yaml`, `cmd/update.go`, `cmd/updateCheck.go`, `cmd/updateApply.go`, `cmd/updateRollback.go`, `go.mod`, `go.sum`.
- Outside my paths: `cmd/root.go`, where I deleted the now-unused `errNotImplemented`. The update commands were its last callers, and staticcheck U1000 failed `task lint` otherwise.
- Not touched: `release/minisign.pub`, `docs/PLAN.md`, `Taskfile.yml`, `ci.yml`, `snapshot.yml`, `.github/actions/setup`, contracts.
- New direct dependencies, all from §3: `github.com/creativeprojects/go-selfupdate v1.7.0`, `aead.dev/minisign v0.3.0`, `github.com/gofrs/flock v0.13.1`.

## 3. Commands run and results (revision 2, after rebasing onto `10b2136`)

| Command | Result |
|---|---|
| **`task check` (local macOS leg)** | **green** |
| `task vet:cross` | OK |
| `go test -race -count=1 ./internal/update/... ./cmd/ ./release/...` | pass (update 12.7 s with -race, about 6 s without) |
| `goreleaser check` | OK |
| `goreleaser release --snapshot --clean` | OK (6 archives + checksums; the snapshot is not signed, and GoReleaser warns that the signer wrote no `.minisig`) |
| CI on PR #8 | see the orchestrator report (`ghx ci wait 8 --foreground`) |

Earlier (revision 1):
- `minisign -V` verifies `release/sign` output (ephemeral key).
- `-X …DefaultSource` takes effect.
- The snapshot binary defaults to `off`.
- New dependencies add about 0.9 ms of package init.
- GitHub asset hosts were checked with `curl -sI`.
- CCR G-1 (ubuntu disk exhaustion on the old CI) was resolved by #12.

## 4. Deviations from the plan, and why

1. **Own GitHub/https/file sources instead of go-selfupdate's.** Its `GitHubSource` downloads with `http.DefaultClient`, and its `HttpSource` takes a concrete `*http.Transport` and expects its own `manifest.yaml`. Both would bypass the egress allowlist. go-selfupdate is still used for detection, the validator chain, decompression and the rename with `OldSavePath`.
2. **https/file layout = GoReleaser blob layout + `releases.json`** (`WriteIndex`). A file source works without the index.
3. **Archive names** are `tally_<version>_<os>_<arch>`. The version in the name is part of the version binding (H1).
4. **Signing through `release/sign`** (`go run`, in-process aead.dev/minisign) instead of the minisign CLI. It fixes the trusted comment, checks trust, and can skip snapshots (GoReleaser OSS `signs:` has no skip). GoReleaser v3 will fail on the missing snapshot `.minisig`; CI should then pass `--skip=sign`.
5. **Trusted keys**: `release/*.pub` is embedded instead of being read into ldflags. The `TrustedKeys` ldflag (`$TALLY_EXTRA_TRUSTED_KEYS`) carries extra rotation keys.
6. **Release workflow coordinates** come from `github.repository_owner` / `github.event.repository.name`.
7. **Rollback export also saves blobs and purged blob ids**, so no prompt text is lost and none that was purged comes back.
8. **Re-append is raw SQL on the core tables**; it runs no projectors. Re-appended events get new seqs above every checkpoint, and `store.Open` catches projections up at the next start.
9. **API rollback** = `RequestRollback` + restart. A running daemon cannot swap its own database. Unsupervised hosts run it through `Takeover`.
10. **Masterminds/semver is not imported**; `semver.go` is a small parser.
11. **`update.lock`**, a new file in the data directory, serializes apply and rollback (M5).

## 5. `[verify]` items

- **Resolved:**
  - GitHub release-asset hosts (both download URLs redirect to `release-assets.githubusercontent.com`, checked 2026-11-03).
  - minisign CLI interop.
  - Windows CI runs the stub-daemon tests.
- **Remaining:** the release workflow has not run. It needs the `MINISIGN_SECRET_KEY` secret and a tag. I never read or used the real key.

## 6. Open questions

None. The orchestrator answered revision 1's three questions:
1. Supervision comes from `TALLY_SUPERVISOR` (`update.Supervised()`).
2. On a too-new schema the daemon logs and exits 0, and doctor reports it (`CheckSchema` godoc).
3. `tally update` should go through the daemon API when it runs; Phase 3/J wires that.

## 7. Suggested follow-ups

- **CI:** `--skip=sign` for the snapshot job before GoReleaser v3.
- **The composite `./.github/actions/setup`** (orchestrator-owned) still references third-party actions by tag. Pinning them by SHA would complete L11 for `release.yml`.
- **Phase 3 real update test:** build vN/vN+1 with `-X tally/internal/update.TrustedKeys=<updatetest key>.PublicLine()`, publish with `updatetest.Write` into a `file://` dir, and drive `Service.Apply` and the restart path.
- **Docs (`docs/OPERATIONS.md`):** the module rename must also update `tally/internal/update` in `.goreleaser.yaml` (`TestGoreleaserLdflagsMatchModule` guards it).

## 8. Contracts used

- `egress`.
- `runtime`: `Paths`, `SpawnDetached`, `ChildEnv`, `ResolveDataDir`, `ProcessIdentity`, `ProcessAlive`; `runtime/lock`; `runtime/autostart.EnvSupervisor` (test only).
- `events.SystemUpdatedV1`, `SystemStream`.
- `model.UpdateSettings`, channels, `DefaultSettings`.
- `apitypes.UpdateStatus`.
- `store`: `DSN`, `Migrate`, `EnvelopeFromDB`, `InsertParams`, `ErrSchemaNewer`, the `store/db` core queries, `migrations.FS`.
- `app.Service`.

## 9. Hook points for the Phase 3 integrator (`cmd/daemon.go`, not owned by G)

1. **`tally daemon --takeover <oldpid>`**: add the flag. With it, retry the lock for about 10 s instead of exiting 0 while it is still held.
2. **Start sequence** (§15.3 Phase 3 step 3):
   1. Take the lock.
   2. Run `update.Startup`. On `Restart`, log any error and exit `update.ExitRestart`. On `Run` with an error, log it and continue.
   3. `update.CheckSchema(ctx, p.DB, p.Backups, migrations.FS)`. On `store.ErrSchemaNewer`, log and **exit 0**.
   4. `store.Open` (it takes the pre-migrate backup), then `update.RecordPreMigrateBackup(p.UpdateState, db.Migration().Backup)` when that path is not empty.
   5. Append `res.Updated` as `system.updated`.
   6. Register `update.NewService(...)` with `Restart` set to the strategy below.
3. **Restart strategy** (`update.Supervised()`):
   - Supervised: graceful shutdown, then `os.Exit(update.ExitRestart)`.
   - Unsupervised:
     1. Stop the services and close the DB.
     2. Call `update.Takeover(ctx, update.TakeoverOptions{Paths: p, ReleaseLock: lk.Release, ReacquireLock: <lock.TryAcquire into lk>})`.
     3. If it returns nil, exit 0. On `*TakeoverError` with `Relocked`, restart the services and keep running. Otherwise exit; the next start honours the deferred request.
4. **API (J)**:
   - `getSystem.update` ← `Service.Status()`;
   - `checkUpdate` ← `Service.Check`;
   - `applyUpdate` ← `Service.Apply` (409 on `update.ErrBusy`);
   - `rollbackUpdate` ← `Service.Rollback` (409 on `ErrNoPrevious` / `ErrBusy`);
   - `update.ErrDisabled` → the status, no error.
5. **Settings default**: `model.DefaultSettings(update.DefaultSource)`.

## 10. Review fixes (revision 2) and their tests

| Finding | Fix | Test |
|---|---|---|
| **H1** replay of an old signed release as latest | The trusted comment must be exactly `tally <version>` and the archive `tally_<version>_<os>_<arch>.<ext>`, checked in the preflight and in the validator (bound via `Expect`). Not-newer versions are refused (`ErrDowngrade`), and so is every version in `SkipVersions` | `TestH1ReplayedReleaseRefused` (old files under a new tag, relabelled archive, unversioned signature, honest old release), `TestH1RolledBackVersionsNeverOffered`, `TestVerifyArchive` and `TestValidatorBinding` cases, `TestSign` |
| **H2** partial rollback | Phase machine in `update-state.json`: export → restore DB + re-append + event (one tx) → swap binary last. `Startup` resumes in any binary and never returns `Run` while one is unfinished | `TestH2RollbackCrashWindows` (crash after planned, exported, moved-aside, restored, bin-aside, then resume equals an uninterrupted run), `TestH2FailedDBStepNeverRuns` |
| **M3** stable channel installs unflagged pre-releases | `channelSource` marks semver pre-release tags; the asset-name filter excludes `-pre` names on stable | `TestM3StableSkipsUnflaggedPrerelease` |
| **M4** takeover rollback without the lock | Re-acquire daemon.lock (retried) before touching the DB; otherwise `RollbackRequested` | `TestIntegrationTakeoverLockHeldDefersRollback`; `TestIntegrationTakeover` checks `Relocked`/`RolledBack` |
| **M5** concurrent applies | `update.lock` around apply and rollback; `ErrBusy` while pending, staged, rolling back or requested | `TestM5ApplyBusy` (5 cases), `TestApplyFromFileSource`, `cmd` `TestUpdateCommands` |
| **L6** wrong fallback backup | The oldest pre-migrate backup since `StartedAt`; `-N` suffixes parsed | `TestL6OldestBackupSinceSwitch` |
| **L7** binary-only rollback onto a newer schema | `from_schema` recorded at apply; a binary-only rollback is refused with `store.ErrSchemaNewer` | `TestL7BinaryOnlyRollbackChecksSchema`, `TestL7ApplyRecordsSchema` |
| **L8** `--db-only` export and schema | Export by id difference; the backup's schema is checked against the binary | `TestRestoreExportsByID`, `TestDowngradeGuard` (too-new backup refused) |
| **L9** no record before the rename | A staged state is written before the rename; `Startup` resolves it; a failed install restores the previous state | `TestL9StagedState`, `TestApplyRefusesUnverified` |
| **L10** purged text returns after a restore | Purged blob ids are exported and deleted again in the re-append transaction | `TestRestoreKeepsNewerEventsAndPurges` |
| **L11** key present during build hooks; tag-pinned actions | `gen:check build:ui` runs before the key file exists; GoReleaser runs with `--skip=before`; checkout `11bd719` (v4.2.2) and goreleaser-action `e435ccd` (v6.4.0) are pinned | workflow review (it cannot run without the secret) |
| **L12** rotation slip | `release/sign -prev-tag` warns when the key is not in that tag's `release/*.pub` | `TestSign` |
| **L13** Windows Wait after Release; ctx cancel; unsupervised API rollback | A child we cannot wait on is killed only with `runtime.ProcessIdentity` proof. A cancelled ctx leaves the update alone. `Takeover` runs a requested rollback in place | `TestL13StopByIdentity` (proven: killed; reused pid: spared; no identity: refused), `TestIntegrationTakeoverCancelledKeepsUpdate`, `TestIntegrationTakeoverRunsRequestedRollback`, `TestSupervisorEnv` |

# Handoff: WP G Update and release

| | |
|---|---|
| Branch | `wp/G` (from `origin/main` at `ac90229`) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |
| PR | #8 |
| Status | Rebased onto `origin/main` after PR #12 (CI restructure) and #10. The ubuntu disk exhaustion ([CCR G-1](../ccr/G-1.md)) is resolved by #12's restructured CI. |

## 1. Summary

`internal/update` implements PLAN.md §12 on go-selfupdate v1.7.0 and aead.dev/minisign v0.3.0. Phase 3 wires it into the daemon (§9 below lists the hook points).

- **Sources** (`ParseSource`): `github://owner/repo`, `https://host/path/`, `file:///abs/dir`, `off` (`ErrDisabled`). Each source carries its egress rules (`Source.Rules()`), and every HTTP request goes through `egress.New(rules)` with `User-Agent: tally/<version>`.
  - GitHub: one `GET api.github.com/repos/{o}/{r}/releases?per_page=30` per check; assets download from `browser_download_url`. Rules: `api.github.com`, `github.com`, `release-assets.githubusercontent.com`, `objects.githubusercontent.com` (`GitHubHosts`).
  - https and file: the GoReleaser blob/upload layout `<base>/<tag>/<dist files>` plus a `releases.json` index (`Index`, `WriteIndex`, `ScanDir`). A file source scans the directories when there is no index. Tags and asset names cannot escape the base directory.
- **Keys**: every `release/*.pub` is embedded (new package `tally/release`), plus the `TrustedKeys` ldflag for rotation keys that are not committed. A signature selects its key by key id.
- **Verification**:
  - `Validator` is a go-selfupdate `RecursiveValidator` that checks the chain archive → `checksums.txt` → `checksums.txt.minisig`.
  - Before the archive is downloaded, `Apply` also verifies the signature over `checksums.txt`. So the order is signature first, then SHA-256.
  - Unsigned, untrusted-key, tampered-checksums and mismatched-archive releases are refused. Every refusal wraps `ErrVerification`, and nothing is written.
- **Check and apply**:
  - `Updater.Check` reads metadata only. Channels: `stable` skips pre-releases, `beta` includes them.
  - `Updater.Apply` refuses versions that are not newer (`ErrDowngrade`) and the version that was rolled back (`State.SkipVersion`). It then replaces `bin/tally` by rename with `OldSavePath = bin/tally.prev` and writes `update-state.json {from, to, attempts: 0, started_at}`.
  - `ApplyFile` is `--from-file`: the version comes from the archive name, and the archive is verified in the same way.
- **Restart** (`restart.go`):
  - `Startup` runs first in every daemon start. It counts attempts; after `MaxAttempts` (3) starts without update-ok, the next start rolls back and returns `Restart`, and the caller exits `ExitRestart` (75). It also honours `RollbackRequested`. The first start returns the `system.updated` payload for the caller to append.
  - `WatchHealth` writes update-ok after `HealthyAfter` (30 s).
  - `Takeover` is the unsupervised path:
    1. Release the lock.
    2. Spawn `bin/tally daemon --data-dir <d> --takeover <pid>`.
    3. Wait up to 90 s for update-ok. It fails fast if the child exits.
    4. On failure, kill the child and roll back.
- **Rollback** (`Rollback`):
  1. Export the events with seq above the backup's maximum to `backups/rollback-<ts>.jsonl`, and the blobs the backup lacks to `…blobs.jsonl`.
  2. Swap `tally.prev` back; the failed binary is kept as `bin/tally.failed`.
  3. Restore the pre-migrate DB; the replaced DB is kept as `backups/failed-<ts>.db`.
  4. Re-append the exported events by id. This is idempotent.
  5. Append `system.updated {rolled_back: true}` and mark the state rolled back.

  Backup choice: the one recorded with `RecordPreMigrateBackup`, else the newest `pre-migrate-*.db` written since the switch, else none (only the binary is swapped).
- **Downgrade guard**: `CheckSchema` returns `*SchemaTooNewError` with the matching `pre-migrate-<binary schema>-*.db`. The recovery is `RestoreBackup` (CLI: `tally update rollback --db-only --backup <file>`).
- **`Service`** (`app.Service` "update-checker"):
  - checks every `update.check_interval` ±10 %; the first check comes after a random 1–10 min;
  - writes update-ok after a healthy 30 s;
  - `Check`/`Apply`/`Rollback`/`Status` return `apitypes.UpdateStatus` for the API, with `ErrBusy` and `ErrNoPrevious` for 409;
  - `OnStatus` feeds the SSE "update.status" event.
- **CLI**: `tally update check [--json]`, `apply`, `rollback [--backup f] [--db-only]`, and `tally update --from-file <archive>`, with `--data-dir`, `--source` and `--channel`. Rollback takes `daemon.lock` (`LockOffline`) and refuses to run while a daemon holds it.
- **Release**:
  - `.goreleaser.yaml`:
    - six `CGO_ENABLED=0` targets with `-trimpath`;
    - archives named `tally_<version>_<os>_<arch>.tar.gz|zip`;
    - `checksums.txt`, and a `signs:` step that runs `go run ./release/sign` over the checksums with `MINISIGN_KEY_FILE`;
    - ldflags: `main.version/commit/date`, `DefaultSource` (`off` for snapshots and an empty `REPO_OWNER`), and `TrustedKeys`;
    - `release.prerelease: auto`.
  - `release/sign` signs in-process with a pre-hashed signature. It refuses keys that are not trusted, verifies its own output, and is a no-op for snapshots.
  - `.github/workflows/release.yml` runs on `v*` tags. It uses the shared `./.github/actions/setup` (tools + UI, no Go cache), writes the secret to `$RUNNER_TEMP/minisign.key`, exports `MINISIGN_KEY_FILE` and runs `goreleaser/goreleaser-action@v6` (the version pinned in Taskfile.yml) with `release --clean`. Every step is skipped (with a notice) while `MINISIGN_SECRET_KEY` does not exist.
- **Tests**: no network, with ephemeral keys generated in-process (`internal/update/updatetest`).
  - The stub daemon is `internal/update/testdata/stubdaemon`: a test main that runs the real `Startup`, then writes update-ok, crashes or hangs as `$STUB_MODE_<version>` says. It is built once per version (1.0.0 and 1.1.0, concurrently) per test run and served from `file://`. The integration tests run in parallel with short injected timeouts (takeover 300 ms, health 10 ms); the package takes about 4 s.
  - Integration tests:
    - supervised healthy update;
    - supervised crash: exit codes `3,3,3,75,0`, then the binary is back at 1.0.0, the DB is restored, newer events and the blob survive, and `system.updated{rolled_back}` is appended;
    - takeover ok, crash and hang (timeout);
    - refusal of unsigned and mismatched stub releases.
  - Unit tests: verification matrix and rotation; sources (GitHub API and redirects through egress, https index, file scan, traversal); channels and skip; downgrade refusal; the schema downgrade guard and its recovery; restore/re-append idempotency; state; Service status sequence; semver ordering; the goreleaser ldflags/module guard; `release/sign`; the CLI.

## 2. Files changed

- New:
  - `internal/update/` (`doc`, `source`, `github`, `index`, `keys`, `verify`, `semver`, `state`, `updater`, `db`, `rollback`, `restart`, `service`, `lock` + tests);
  - `internal/update/updatetest/`;
  - `internal/update/testdata/stubdaemon/`;
  - `release/keys.go`, `release/sign/`;
  - `.github/workflows/release.yml`;
  - `cmd/update_test.go`;
  - `docs/handoffs/G.md`.
- Modified: `.goreleaser.yaml`, `cmd/update.go`, `cmd/updateCheck.go`, `cmd/updateApply.go`, `cmd/updateRollback.go`, `go.mod`, `go.sum`.
- Also new: `docs/ccr/G-1.md` (resolved by PR #12).
- Not touched: `release/minisign.pub`, `docs/PLAN.md`, `Taskfile.yml`, `ci.yml`, `.github/actions/setup`, contracts.
- New direct dependencies, all from §3: `github.com/creativeprojects/go-selfupdate v1.7.0`, `aead.dev/minisign v0.3.0`, `github.com/gofrs/flock v0.13.1`. Everything else is indirect via go-selfupdate.

## 3. Commands run and results

| Command | Result |
|---|---|
| `task setup` | OK |
| **`task check` (local macOS leg)** | **green** (only the existing oxlint warning in `button.tsx`) |
| `go test -race -count=1 ./internal/update/ ./cmd/` | pass (update 7.9 s with -race; about 4 s without, down from 10–15 s) |
| `goreleaser check` | OK |
| `goreleaser release --snapshot --clean` | OK: 6 archives + `checksums.txt`; the snapshot binary reports `default: the build's default (off)`; GoReleaser warns "the signer did not write dist/checksums.txt.minisig: this will be an error in v3" (expected, see §4) |
| `go build -ldflags "-X tally/internal/update.DefaultSource=github://someone/tally"` then `tally update check --help` | shows `github://someone/tally`, so the -X path works |
| `minisign -G -W` (ephemeral key in the scratchpad) → `go run ./release/sign …` → `minisign -V` | "Signature and comment signature verified": `release/sign` output interoperates with the minisign CLI |
| `GODEBUG=inittrace=1 tally hook` | new dependencies add ~0.9 ms of package init (31 packages); total init 2.7 ms (input for A4) |
| `curl -sI` against a public GitHub release asset and API asset URL (research, not tests) | both 302 to `release-assets.githubusercontent.com` |
| CI on PR #8 at `dd97dc6` and `d6fcf2a` (old single-job CI; `ghx ci wait 8 --foreground` exit 10, one ubuntu rerun) | windows green (includes the stub-daemon integration tests); ubuntu ran out of disk: in the setup-go post step, then (after F merged) in the snapshot compile. CCR G-1, resolved by PR #12 |

## 4. Deviations from the plan, and why

1. **Own GitHub/https/file sources instead of go-selfupdate's.** Its `GitHubSource` downloads with `http.DefaultClient`, and its `HttpSource` takes a concrete `*http.Transport` and expects its own `manifest.yaml`. Both would bypass the egress allowlist. go-selfupdate is still used for detection, the validator chain, decompression and the rename with `OldSavePath`.
2. **https/file layout = GoReleaser blob layout + `releases.json`.** GoReleaser writes no index, so `WriteIndex(dir)` generates one. A file source works without it.
3. **Archive names** are now `tally_<version>_<os>_<arch>`; P0 had `tally_Darwin_x86_64`. The version in the name lets `--from-file` know the version, and lower-case `os_arch` is what go-selfupdate matches.
4. **Signing through `release/sign`** (`go run`, in-process aead.dev/minisign) instead of the minisign CLI:
   - the release job needs no minisign binary;
   - it refuses keys the binaries would not trust;
   - it can skip snapshots. GoReleaser OSS `signs:` has no skip/if, and `artifacts` is not templated (I tried).

   The skip leaves no `.minisig`. GoReleaser v2.19 only warns about that; v3 will fail. Then CI should run the snapshot with `--skip=sign` (orchestrator-owned CI).
5. **Trusted keys**: `release/*.pub` is embedded (package `tally/release`) instead of being read into ldflags. Dev builds and `--from-file` therefore trust the dev key too. The `TrustedKeys` ldflag (`$TALLY_EXTRA_TRUSTED_KEYS`) carries extra rotation keys.
6. **Release workflow coordinates** come from `github.repository_owner` / `github.event.repository.name`, not the Taskfile `REPO_OWNER`. The workflow by definition runs in the publishing repo; the Taskfile is orchestrator-owned and still empty.
7. **Rollback export also saves blobs** (`rollback-<ts>.blobs.jsonl`), so the prompt text of re-appended events is not lost. The event file is plain `events.Envelope` JSON lines.
8. **Re-append is raw SQL on the core tables** (sqlc core queries); it runs no projectors. It runs while no daemon is up, possibly under a binary whose projections do not match the schema. Re-appended events get new seqs above every checkpoint, so **B's projection framework must catch up from `projection_checkpoints` at start** (please confirm in B/Phase 3).
9. **API rollback** = `RequestRollback` (a flag in `update-state.json`) + restart. The next `Startup` rolls back, because a running daemon cannot swap its own database.
10. **Masterminds/semver is not imported**. It is approved only as go-selfupdate's transitive dependency, so `semver.go` is a small semver parser (tested against the semver.org precedence list).
11. **`LockOffline`** uses gofrs/flock (approved) on `daemon.lock` for offline CLI operations. That is compatible with a flock-based daemon lock from D.

## 5. `[verify]` items

- **Resolved:**
  - GitHub release-asset hosts (§10.6): `github.com/<o>/<r>/releases/download/…` and `api.github.com/repos/<o>/<r>/releases/assets/<id>` both redirect (302) to `release-assets.githubusercontent.com` (checked 2026-11-03). `objects.githubusercontent.com` (the pre-2025 CDN) is kept for old redirects. Exact hosts only, no wildcard.
  - The aead minisign CLI v0.3.0 `-W` key and signature formats interoperate with `release/sign` and the verifier.
- **Remaining:**
  - The release workflow has not run: it needs the `MINISIGN_SECRET_KEY` secret and a tag. The first real release is the end-to-end check. Signing with the P0 key was not exercised, by rule: I never read it.
  - Now resolved: Windows CI passed the stub-daemon integration tests (renaming a running exe, killing during takeover, SQLite `ATTACH` with `file:C:/…?mode=ro&immutable=1`).

## 6. Open questions

1. Supervised vs unsupervised: how does the daemon know? I suggest a `--supervised` argument in D's launchd plist / systemd unit `ProgramArguments`, and unsupervised otherwise.
2. On `*SchemaTooNewError` the daemon must not crash-loop under `KeepAlive={SuccessfulExit=false}` / `Restart=on-failure`. I suggest exiting 0 with the message (and surfacing it in `tally status`/doctor).
3. Should `tally update check|apply` call the daemon API when the daemon runs (J/Phase 3), instead of working on the data directory directly? Today they always work offline. `apply` tells the user to restart the daemon.

## 7. Suggested follow-ups

- **CI (orchestrator):** add `--skip=sign` to the snapshot job's goreleaser args before moving to GoReleaser v3.
- **Phase 3 step 5 (real update test):** build vN/vN+1 with `-X tally/internal/update.TrustedKeys=<updatetest key>.PublicLine()`, publish with `updatetest.Write` into a `file://` dir, and drive `update.Service.Apply` + the daemon's restart path.
- **Install scripts** (`install.sh`/`install.ps1`, §12.4 optional) can verify with the minisign CLI. `release/sign` signatures are standard pre-hashed minisign.
- **Docs (`docs/OPERATIONS.md`, §12.5):** the module rename must also update `tally/internal/update` in `.goreleaser.yaml`. `TestGoreleaserLdflagsMatchModule` fails until it does.

## 8. Contracts used

`egress.New`/`AllowRule`/`BlockedError`; `runtime.Paths` (`Bin`, `BinPrev`, `UpdateState`, `DB`, `Backups`, `DaemonLock`), `runtime.SpawnDetached` (default spawner of `Takeover`), `runtime.ChildEnv`, `runtime.ResolveDataDir` (CLI default data dir; WP D implements it); `events.SystemUpdatedV1`, `SystemStream`; `model.UpdateSettings`, `UpdateSourceOff`, channels, `DefaultSettings`; `apitypes.UpdateStatus` and its states; `store.DSN`, `store.Migrate`, `store.TimeLayout`, `store/db` core queries, `migrations.FS`; `app.Service`.

## 9. Hook points for the Phase 3 integrator (`cmd/daemon.go`, not owned by G)

1. **`tally daemon --takeover <oldpid>`**: add the flag. With it, retry `TryLock` for about 10 s instead of exiting 0 when the lock is still held.
2. **Start sequence** (§15.3 Phase 3 step 3):
   1. Take the lock.
   2. `res, err := update.Startup(ctx, update.StartupOptions{Paths: p, CurrentVersion: version})`. If `res.Decision == update.Restart`, exit `update.ExitRestart`. On error, log and continue.
   3. `update.CheckSchema(ctx, p.DB, p.Backups, migrations.FS)`. Refuse to start on `*update.SchemaTooNewError` (see open question 2).
   4. B's pre-migrate backup, then `update.RecordPreMigrateBackup(p.UpdateState, backupPath)`, then migrate.
   5. Once the store is open, append `res.Updated` as `system.updated` (with `system.migrated` from B).
   6. Register `update.NewService(update.ServiceOptions{Paths, Version, Settings: <settings projection>.Update, Healthy: <db ping + server up>, OnStatus: <SSE update.status>, Restart: <strategy>})`. Its `WatchHealth` writes update-ok after 30 s.
3. **Restart strategy** (the `ServiceOptions.Restart` callback):
   - Supervised: graceful shutdown, then `os.Exit(update.ExitRestart)`.
   - Unsupervised:
     1. Stop the services and close the DB.
     2. Call `update.Takeover(ctx, update.TakeoverOptions{Paths: p, ReleaseLock: lock.Unlock})`; its default `Spawn` is `runtime.SpawnDetached`.
     3. If it returns nil, exit 0. On error the binary on disk is the old one again: re-take the lock and restart the services, or exit and let the hook's lazy spawn start it.
4. **API (J)**:
   - `getSystem.update` ← `Service.Status()`;
   - `checkUpdate` ← `Service.Check`;
   - `applyUpdate` ← `Service.Apply` (409 on `update.ErrBusy`);
   - `rollbackUpdate` ← `Service.Rollback` (409 on `update.ErrNoPrevious` / `ErrBusy`);
   - `update.ErrDisabled` → return the status, no error.
5. **Settings default**: `model.DefaultSettings(update.DefaultSource)`.

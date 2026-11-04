# tally operations guide

For people who run tally day to day, or who build and release it. For the screens and the command line, see the [user guide](USER-GUIDE.md); for the design, see [PLAN.md](PLAN.md).

Contents: [Data directory](#data-directory) · [Backups](#backups) · [Retention and purge](#retention-and-purge) · [Rebuild](#rebuild) · [Logs and the doctor bundle](#logs-and-the-doctor-bundle) · [Self-update](#self-update) · [Security model](#security-model) · [Repository setup](#repository-setup) · [Release procedure](#release-procedure) · [VM checklist](#vm-checklist)

## Data directory

`<data>` is the per-user data directory:

| OS | Default |
|---|---|
| macOS | `~/Library/Application Support/tally` |
| Linux | `~/.local/share/tally` (`$XDG_DATA_HOME/tally` if set) |
| Windows | `%LOCALAPPDATA%\tally` |

Override it with `--data-dir <dir>` or `TALLY_DATA_DIR` (the flag wins). Use a separate directory whenever you test; it is the only state tally keeps.

```
<data>/
  bin/tally[.exe]          the installed binary (the self-update target)
  bin/tally.prev[.exe]     the previous binary, kept for rollback
  auth.token               256-bit secret for CLI access to the daemon
  session.key              HMAC key of the browser session cookie
  daemon.json              {pid, port, version, started_at}: how the CLI finds the daemon
  daemon.lock              held by the running daemon (single instance)
  update-state.json        update bookkeeping: start attempts, update-ok, pending rollback
  tally.db (-wal, -shm)    the SQLite database: events, blobs, projections
  backups/                 daily, pre-migrate and manual backups, rollback exports
  spool/incoming/          hook events waiting to be ingested
  spool/tmp/               hook events being written (renamed into incoming/)
  spool/quarantine/        spool files that could not be parsed
  claude-marketplace/      the generated local Claude Code marketplace
  exports/                 CSV and JSON exports
  logs/daemon.log          the daemon's log (size-rotated)
  logs/hook-errors.log     the hook's error log (size-capped)
  claude-plugin.lock       lock held during a plugin install, repair or uninstall
  secrets.json             only on headless Linux without a Secret Service (calendar secrets)
```

| File | Mode and notes |
|---|---|
| The data directory and its subdirectories | `0700` on macOS and Linux |
| `auth.token`, `session.key`, `daemon.json`, `update-state.json`, `secrets.json`, backups, exports | `0600` |
| `tally.db` | SQLite's default mode; protected by the `0700` directory above it |
| `daemon.lock` | A lock file. `daemon.json` is a separate file because Windows locks are mandatory and other processes could not read a locked file |

The data directory is never uploaded. Nothing in it is encrypted: protect it with the operating system account and full-disk encryption.

On Windows, file modes are not enforced (only the read-only bit exists); privacy comes from the ACLs of `%LOCALAPPDATA%`, which is private to your account. See [known limitations](#known-limitations) for a data directory elsewhere.

## Backups

All backups are local, full copies of the database (made with `VACUUM INTO`, so they are consistent while the daemon runs). They live in `<data>/backups/`:

| File | When | Kept |
|---|---|---|
| `daily-YYYY-MM-DD.db` | Once per local day, checked hourly while the daemon runs | The newest `backups.daily_keep` (7 by default, 1 to 60) |
| `pre-migrate-<from>-<to>.db` | Whenever migrations are pending at startup, however the binary got there (self-update, manual copy, reinstall). Written before the migration runs | The newest 3 |
| `manual-<UTC time>.db` | System page, **Back up now** | Not pruned automatically |
| `rollback-<UTC time>.jsonl` (plus `.blobs.jsonl`, `.purged.jsonl`) | A rollback exports the events newer than the restored backup first | Not pruned automatically |

Each daily and manual backup also records a `system.backup_created` event.

**Backups keep text you purged.** Because they are full copies, a daily or pre-migrate backup still holds prompts and commands that retention has since deleted, until the backup itself is pruned. Delete old backups by hand if that matters.

### Restoring a backup

Restoring replaces the whole database, so events recorded after the backup are lost from it. There is no event import command: `tally export-events` is a one-way dump for inspection and portability, and it leaves out free text.

1. Stop the daemon: `tally stop`. Also stop any Claude session you want to keep capturing; hooks keep writing to the spool, which is safe.
2. Keep the current database in case you need it: move `tally.db`, `tally.db-wal` and `tally.db-shm` aside.
3. Copy the backup to `<data>/tally.db`.
4. Start the daemon: `tally start`. If the backup is from an older schema, the daemon takes a new pre-migrate backup and migrates it, and every projection catches up from the event log. Spool files that arrived meanwhile are ingested.
5. Run `tally doctor`.

If the backup's schema is newer than the binary, the daemon refuses to start (the doctor says so). Install the newer tally, or restore an older backup. To recover after an update went wrong, prefer [`tally update rollback`](#rolling-back), which restores the right pre-migrate backup and re-appends the newer events so none are lost.

## Retention and purge

Every free-text field the hook captures is stored as a separate blob that can be deleted, never inside an event: `prompt`, `command`, `last_assistant_message`, `error`, `error_details`, `compact_summary` and `custom_instructions`. Events reference blobs by random ids, never by a content hash, so purging really removes the text. Projections and the timesheet do not need the text.

- **Automatic:** the daemon purges every text kind older than `prompt_retention_days` (90 by default) about every 6 hours. `-1` keeps everything. `0` stores no text at all from then on.
- **On demand:** `tally purge --kind text --before 2026-10-01` (a date is midnight in the `timezone` setting; an RFC 3339 instant also works). `--kind` takes one or more of the kinds above, or `text` for all of them, and `hook_payload` for the redacted raw payload (which holds no free text and is not part of automatic retention). The System page has a button that purges per the retention setting.
- A blob is dated by the time of the event that references it.
- What is never stored: tool output (`tool_response` is replaced by a size marker), file contents, and any tool-input key outside an allowlist. Calendar URLs and passwords are not in the database; they are in the OS keychain.
- Claude Code keeps its own transcripts for `cleanupPeriodDays` (30 by default). That is Claude's setting, not tally's; the Integrations page can raise it.

## Rebuild

Projections (the tables the UI reads) are derived from the event log and can be rebuilt at any time.

- The daemon rebuilds a projection by itself when its schema version changes (after an update that bumped it).
- **Manually, daemon stopped:** `tally rebuild` (all projections) or `tally rebuild --projection turns --projection sessions`. It deletes the rows and replays the whole log in one transaction.
- **Manually, daemon running:** System page, **Rebuild projections** (`POST /api/system/rebuild`).
- Rebuild never drops tables and never touches events, blobs or `backfill_offsets`.
- Cost: on a synthetic year of about 600,000 events (1.6 GB), a full rebuild takes about 27 s on a modern laptop.
- Rebuild tolerates purged text, because projections never depend on it.

## Logs and the doctor bundle

**Logs** are in `<data>/logs/`:

| File | Content |
|---|---|
| `daemon.log` | The daemon's JSON log (`log/slog`). Five files of up to 5 MB (the live file plus four rotated). Calendar URLs, tokens, prompt text and commands are redacted before they are written |
| `hook-errors.log` | Errors from `tally hook` (event name, session id, error text; never payload content). Capped at 1 MB, rotated once to `hook-errors.log.1` |

The hook never writes to stdout or stderr and always exits 0, so its errors only appear here.

**`tally doctor`** prints a report of ok, warn, fail and skip results with a suggested fix. `--json` prints it as JSON for scripts. With the daemon running it also asks the daemon for its ingest counters and, through the System page, can run on demand.

**`tally doctor --bundle <file.zip>`** writes a local zip for bug reports. It contains:

- `report.json`: the doctor report. It includes local file paths (data directory, binary, Claude CLI), version numbers, counts, time zone and plugin health.
- `logs/`: the daemon and hook logs, already redacted when written.

It does not contain the database, backups, `auth.token`, `session.key`, spool files, settings, calendar data or exports. The file is created with mode `0600` and is never uploaded; read it before you share it.

## Self-update

Only the daemon updates itself. The hook never does network or update work.

**Source and channel.** Setting `update.source` is one of `github://<owner>/<repo>`, `https://host/path/`, `file:///abs/dir` or `off`; `update.channel` is `stable` or `beta` (beta also takes pre-releases such as `v1.2.0-beta.1`). A release build defaults to GitHub Releases of the repository it was published from. Dev and snapshot builds default to `off`, so nothing contacts GitHub until a real release exists. The daemon checks every `update.check_interval` (24 h by default, with 10% jitter) and on demand; a check reads release metadata only and sends `User-Agent: tally/<version>` with no machine identifier. An `https` or `file` source is a static mirror: a `releases.json` index at its root and one directory per tag in the GoReleaser layout (`checksums.txt`, `checksums.txt.minisig` and the archives).

**Verification.** Releases publish `checksums.txt` and `checksums.txt.minisig`. The binary embeds its trusted minisign public keys (every `release/*.pub` file at build time, plus any set with the `TrustedKeys` linker flag). An update is applied only if all of these hold, and otherwise refused:

1. the minisign signature over `checksums.txt` verifies against a trusted key,
2. the signature's trusted comment is `tally <version>` for the version being installed,
3. the archive name is the expected one for this OS and architecture,
4. the archive's SHA-256 matches `checksums.txt`.

**Applying.** `<data>/bin/tally` is replaced by rename (never overwritten in place), and the old binary is kept as `bin/tally.prev`. The new daemon starts, takes a pre-migrate backup if the schema changed, migrates, re-renders the Claude plugin, and records `system.updated`. It writes `update-ok` after 30 s of health.

**Restart and takeover.**

- *Supervised* (macOS launchd, Linux systemd): the daemon exits with status 75 and the service manager starts the new binary. Each start counts as an attempt; if the new binary has had 3 starts without reaching `update-ok`, the next start rolls back instead of running.
- *Unsupervised* (Windows Run key, or a daemon started by a Claude session): the old daemon releases the lock and starts the new binary with `tally daemon --takeover <old pid>`, then waits up to 90 s for `update-ok`. If it does not arrive, the old process kills the new one and rolls back. The same daemon flags (`--port`, `--dev`, and so on) carry over.
- On Windows there is a brief window while the executable is renamed in which hook events can be lost; transcript backfill covers them.

### Rolling back

The rollback window is open as long as `bin/tally.prev` exists, that is until the next update replaces it. Roll back from the System page (**Roll back**) or with `tally update rollback` (daemon stopped). A rollback never loses data: it exports every event newer than the pre-migrate backup to `backups/rollback-<time>.jsonl`, swaps `tally.prev` back, restores the pre-migrate database, then re-appends the exported events (same ids, so it is safe to repeat). The older binary keeps events it does not understand and ignores them.

If a binary refuses to start because the database schema is newer than it supports, restore the matching backup with `tally update rollback --db-only --backup <backups/pre-migrate-….db>`, or install the newer tally.

### Offline and manual updates

`tally update --from-file <archive>` installs a release archive you downloaded, after the same verification; `checksums.txt` and `checksums.txt.minisig` must sit next to it. `tally update check`, `apply` and `rollback` work on the data directory with or without a running daemon. The `--source` and `--channel` flags override the settings for one command.

Binaries are unsigned (no Apple Developer ID or Windows certificate). Self-updates and installs that do not go through a browser avoid Gatekeeper and SmartScreen, which only check quarantined downloads; for a manual download on macOS run `xattr -d com.apple.quarantine <file>`.

### Key rotation

Generate a new key pair, ship one release that trusts both keys and is signed with the old one, then sign later releases with the new key only. Trust a key by committing its public key as another `release/*.pub` file (all are embedded) or by passing it in `TALLY_EXTRA_TRUSTED_KEYS` at release time. The secret key never goes in the repository, a log or a handoff.

## Security model

tally is a local service for a single user. The design assumes other programs on the machine may be hostile (including web pages in your browser), but not other administrators.

- **Localhost only.** The daemon binds the literal `127.0.0.1`, never `0.0.0.0`.
- **Host allowlist.** Only `127.0.0.1:<port>` and `localhost:<port>` are answered; any other `Host` header gets 421. This blocks DNS rebinding. `localhost` is redirected to `127.0.0.1`, so there is one canonical origin (cookies are per host).
- **Cross-origin protection.** All handlers are wrapped in Go's `CrossOriginProtection`. There are no CORS headers, the CSP is strict (`default-src 'self'`, the UI loads nothing from a CDN) and framing is denied.
- **Two credentials.**
  - The **bearer token** (`auth.token`, 256 bits, `0600`) is for the CLI. It is created on install and is stable across restarts and updates. `/control/*` and `POST /auth/code`, `POST /auth/sign-out-all` accept only the bearer token.
  - The **session cookie** is for browsers. `tally open` obtains a **one-time code** (valid for 60 seconds, usable once) and opens `GET /auth?code=…`; the daemon answers with an `HttpOnly`, `SameSite=Strict` cookie that is an HMAC keyed by `session.key`, valid for 30 days.
  - **Sign out everywhere:** `tally open --sign-out-all` rotates `session.key`, which invalidates every browser session. CLI access is unaffected.
  - A request without either gets a small page that says to run `tally open`.
- **Egress allowlist.** Every outbound HTTP request goes through one client with per-source allow rules. https only (loopback excepted), checked again on every redirect; a redirect from https to http is refused. The only destinations are the update source and the calendar sources you add (plus redirect hosts you approve). The dialer resolves names itself and refuses link-local, unspecified and multicast addresses, and loopback for a non-loopback name. Private (RFC 1918) addresses are allowed only for IP literals and `.local`/`.lan` names, or for a CalDAV source you gave the per-source "allow a private address" switch, and only for that source's own host. Environment proxies are ignored. Redirects drop `Referer`, and `Authorization` and cookies when the host changes.
- **The hook** opens no database and no network, redacts as described in the [README](../README.md#privacy), and never blocks or alters Claude.
- **Secrets.** Calendar URLs and passwords are in the OS keychain (on macOS through `/usr/bin/security`). Headless Linux without a Secret Service falls back to `<data>/secrets.json` (`0600`); the doctor and the Sources page warn about it. Secrets never appear in logs, API responses or the doctor bundle.
- **Exports** are written `0600` into a `0700` directory, and CSV cells that start with `=`, `+`, `-` or `@` get a leading apostrophe (spreadsheet formula injection).

### Known limitations

- **The one-time sign-in link is visible in process listings.** `tally open` passes the link (with its one-time code) to the browser on the browser's command line. Other processes of the same user can see it for the 60 seconds it is valid, and it works once. On a shared, multi-user host that means another local user could, in that window, race you to it. Use `tally open --print` and paste the link into a browser yourself if that matters.
- **On Windows, a data directory outside your profile inherits its parent's ACLs.** The default `%LOCALAPPDATA%\tally` is private to your account. If you set `--data-dir` or `TALLY_DATA_DIR` to a folder elsewhere (another drive, a shared path), the files inherit that folder's permissions, and tally's `0600`/`0700` modes do not restrict other users. Keep the data directory inside your profile, or set the ACLs yourself.
- **Backups keep purged text** until pruned (see [Backups](#backups)).
- **The data directory is not encrypted** at rest by tally.
- **A daemon tracks one Claude profile**: the `CLAUDE_CONFIG_DIR` of whatever started it.
- **Unsigned binaries** (see [Self-update](#self-update)): integrity comes from the minisign signature checked by the updater, not from the operating system.

## Repository setup

The release pipeline reads the repository's coordinates from one place. This checklist is for creating or moving the repository that tally is published from.

1. **`REPO_OWNER`.** The release workflow sets it from `github.repository_owner`, so a tagged release already bakes in `github://<owner>/tally` as the default update source. For local GoReleaser runs that are not snapshots, set `REPO_OWNER` in `Taskfile.yml` (it is empty by default); with an empty owner, or in any snapshot build, the default update source is `off`. `REPO_NAME` is `tally`.
2. **Go module path.** It is `tally` until you choose to change it; building, testing and GoReleaser all work with it. To use `github.com/<owner>/tally`: `go mod edit -module github.com/<owner>/tally`, replace `"tally/` with `"github.com/<owner>/tally/` in every Go import, replace `tally/internal/update` in the two `-X` linker flags in `.goreleaser.yaml`, then run `task check`.
3. **`MINISIGN_SECRET_KEY`.** Add the content of the minisign secret key file (passwordless) to the repository's Actions secrets. Until it exists, the release workflow skips every step and stays green, so a tag pushed early never publishes an unsigned release. The matching public key is `release/minisign.pub`. Generate a pair with `minisign -G -W -p release/minisign.pub -s <path outside the repo>`, commit only the `.pub` file, and keep the secret key out of the repository, logs and chat.
4. **Cut the first release** with the [release procedure](#release-procedure).
5. **Required checks.** The CI check names that branch protection should require are `check (ubuntu-latest)` and `check (windows-latest)`.

## Release procedure

This section is a placeholder. The release procedure (versioning, tagging, verifying the signed archives and the first-release rehearsal) belongs in `docs/RELEASING.md`, which the release work package (P5-release) writes; link it here when it merges.

What exists today:

- Pushing a tag that matches `v*` runs `.github/workflows/release.yml`, which builds the UI, runs GoReleaser for darwin, linux and windows on amd64 and arm64 (tar.gz, and zip for Windows), signs `checksums.txt` with minisign (trusted comment `tally <version>`, refusing keys that `release/*.pub` does not trust) and publishes a GitHub release.
- `task release:snapshot` (`goreleaser release --snapshot --clean`) tests packaging without signing or publishing. CI runs it on pushes to `main` and on pull requests that touch the packaging inputs.
- Archives are named `tally_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows). The updater finds its asset by that suffix, so do not rename them.

## VM checklist

Some behaviour cannot be checked in CI or in an automated sandbox: Gatekeeper, SmartScreen and Defender, the keychain's trusted-application prompt, real launchd, systemd and Run-key behaviour, real shells and PATH, a real `claude`, and upgrading from a previous release. [VM-CHECKLIST.md](VM-CHECKLIST.md) lists them. Run it once per OS before the first public release and record the results in its Record section. The automated part of the lifecycle (install, update with takeover, rollback, uninstall in an isolated sandbox) is `task lifecycle`, which is part of `task check`.

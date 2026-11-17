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
  bin/tally.prev[.exe]     the previous binary, kept for rollback (pruned 7 days after an update)
  auth.token               256-bit secret for CLI access to the daemon
  session.key              HMAC key of the browser session cookie
  daemon.json              {pid, port, version, started_at}: how the CLI finds the daemon
  daemon.lock              held by the running daemon (single instance)
  update-state.json        update bookkeeping: start attempts, update-ok, pending rollback
  tally.db (-wal, -shm)    the SQLite database: events, blobs, projections
  backups/                 daily, pre-migrate and manual backups, rollback-* and failed-* backups
  spool/incoming/          hook events waiting to be ingested
  spool/tmp/               hook events being written (renamed into incoming/)
  spool/quarantine/        spool files that could not be parsed
  claude-marketplace/      the generated local Claude Code marketplace
  exports/                 CSV and JSON exports
  logs/daemon.log          the daemon's log (size-rotated)
  logs/hook-errors.log     the hook's error log (size-capped)
  claude-plugin.lock       lock held during a plugin install, repair or uninstall, and while the daemon re-renders the plugin for mcp.enabled
  purge-state.json         time of the last purge (shown as last_purge in GET /api/system)
  secrets.json             only on headless Linux without a Secret Service (calendar secrets)
```

| File | Mode and notes |
|---|---|
| The data directory and its subdirectories | `0700` on macOS and Linux |
| `auth.token`, `session.key`, `daemon.json`, `update-state.json`, `purge-state.json`, `secrets.json`, backups, exports | `0600` |
| `tally.db`, `-wal`, `-shm` | `0600` |
| `daemon.lock` | A lock file. `daemon.json` is a separate file because Windows locks are mandatory and other processes could not read a locked file |

The data directory is never uploaded. Nothing in it is encrypted: protect it with the operating system account and full-disk encryption.

On Windows, file modes are not enforced (only the read-only bit exists); privacy comes from the ACLs of `%LOCALAPPDATA%`, which is private to your account. See [known limitations](#known-limitations) for a data directory elsewhere.

## Backups

All backups are local, full copies of the database (made with `VACUUM INTO`, so they are consistent while the daemon runs). They live in `<data>/backups/`:

| File | When | Kept |
|---|---|---|
| `daily-YYYY-MM-DD.db` | Once per local day, checked hourly while the daemon runs | The newest `backups.daily_keep` (7 by default, 1 to 60) |
| `pre-migrate-<from>-<to>.db` | Whenever migrations are pending at startup, however the binary got there (self-update, manual copy, reinstall). Written before the migration runs | The newest 3 |
| `manual-<UTC time>.db` | Settings → System, **Back up now** | Not pruned automatically |
| `rollback-<UTC time>.jsonl` (plus `.blobs.jsonl`, `.purged.jsonl`) and `failed-*` backups | A rollback exports the events newer than the restored backup first; a failed update keeps the database it failed on | Pruned with text retention (they hold free text), and removed by `tally purge` |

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

Every free-text field the hook captures is stored as a separate blob that can be deleted, never inside an event: `prompt`, `command`, `last_assistant_message`, `error`, `error_details`, `compact_summary` and `custom_instructions`. The Codex reader stores three of them the same way, from Codex's session files: `prompt`, `command` and `last_assistant_message`; it writes no raw-payload blob, and text older than the retention window is not stored when a file is first read. Events reference blobs by random ids, never by a content hash, so purging really removes the text. Projections and the timesheet do not need the text.

- **Automatic:** the daemon purges every text kind older than `prompt_retention_days` (90 by default) about every 6 hours. The redacted `hook_payload` blobs are purged on the same schedule, and so are the `rollback-*` and `failed-*` backups. `-1` keeps everything. `0` stores no text at all from then on.
- **On demand:** `tally purge --kind text --before 2026-10-01` (a date is midnight in the `timezone` setting; an RFC 3339 instant also works). `--kind` takes one or more of the kinds above, or `text` for all of them, and `hook_payload` for the redacted raw payload. `--before` must not be in the future. `GET /api/system` reports `last_purge`. Settings → System has a button that purges per the retention setting.
- A blob is dated by the time of the event that references it.
- After a purge the database runs a WAL checkpoint, and `secure_delete` is on for every connection, so deleted text is zeroed in the database file and not left in free pages.
- What is never stored: tool output (`tool_response` is replaced by a size marker), file contents, and any tool-input key outside an allowlist. Calendar URLs and passwords are not in the database; they are in the OS keychain.
- Claude Code keeps its own transcripts for `cleanupPeriodDays` (30 by default). That is Claude's setting, not tally's; Settings → Integrations can raise it.
- Codex keeps its own session files in its home (`$CODEX_HOME`, else `~/.codex`). tally only reads them; it never edits, moves or deletes them.

## Rebuild

Projections (the tables the UI reads) are derived from the event log and can be rebuilt at any time.

- The daemon rebuilds a projection by itself when its schema version changes (after an update that bumped it).
- **Manually, daemon stopped:** `tally rebuild` (all projections) or `tally rebuild --projection turns --projection sessions`. It deletes the rows and replays the whole log in one transaction.
- **Manually, daemon running:** Settings → System, **Rebuild projections** (`POST /api/system/rebuild`).
- Rebuild never drops tables and never touches events, blobs, `backfill_offsets` or `codex_offsets` (the Codex reader's per-file cursors), so a rebuild does not re-read Claude transcripts or Codex session files.
- Cost: on a synthetic year of about 600,000 events (1.6 GB), a full rebuild takes about 27 s on a modern laptop.
- Rebuild tolerates purged text, because projections never depend on it.

## Logs and the doctor bundle

**Logs** are in `<data>/logs/`:

| File | Content |
|---|---|
| `daemon.log` | The daemon's JSON log (`log/slog`). Five files of up to 5 MB (the live file plus four rotated). Calendar URLs, tokens, prompt text and commands are redacted before they are written |
| `hook-errors.log` | Errors from `tally hook` (event name, session id, error text; never payload content). Capped at 1 MB, rotated once to `hook-errors.log.1` |

The hook never writes to stdout or stderr and always exits 0, so its errors only appear here.

**`tally doctor`** prints a report of ok, warn, fail and skip results with a suggested fix. Besides the basics it checks for background panics (`background_panics`), the transcript roots in use and any that were ignored, and (on Windows) warns when the data directory is outside your profile. `--json` prints it as JSON for scripts. With the daemon running it also asks the daemon for its ingest counters and, from Settings → System, can run on demand.

Two checks cover Codex:

| Check | Result |
|---|---|
| `codex_sessions` | **skip** while `codex.enabled` is off, or with no daemon running. **ok** before the reader's first pass ("first pass not finished yet"), when the Codex home has no sessions, and otherwise with the home, file and thread counts, events, unknown and malformed lines, last activity and newest `cli_version`. **warn** when session files could not be read (fix: read `logs/daemon.log`), when the last full scan finished more than 10 minutes ago (5 rescan intervals; fix: `tally restart`), when a file was skipped after a reader panic, or when the newest `cli_version` is past `codexcli.TestedVersion` (0.169.0; fix: update tally if Codex time looks wrong) |
| `codex_mcp` | **ok** when tally's server is registered in Codex (noting an entry disabled in Codex's config, or `mcp.enabled` off), when it is not registered, and when no `codex` CLI is found. **warn** when Codex runs tally's server from another binary (fix: `tally codex mcp on`), when another server is named `tally` (fix: `tally codex mcp on --replace`), or when `codex` cannot be asked within 10 s (fix: `tally codex status`) |

The reader's counters are also in `GET /control/diagnostics` (bearer token only), under `codex`: `enabled`, `home`, `home_found`, `passes`, `last_pass`, `files` (in the last scan), `files_read`, `threads` (rows in `codex_offsets`), `lines`, `events`, `blobs` and `repos` (appended since the daemon started), `unknown`, `malformed` and `prefix` (skipped lines; `prefix` is a helper thread's replay of its parent), `rewritten`, `duplicates` and `skipped` (files), `errors` and `last_error` (a file name and an error, never content), `last_activity` and `newest_cli_version`. Settings → Integrations reads a summary of the same through `GET /api/integrations/codex`, and registers or removes the MCP entry through `POST /api/integrations/codex/mcp` (`{"action": "register"|"unregister", "replace": bool}`; 409 `codex_mcp_foreign` for another server named `tally` without `replace`, 424 `codex_cli_missing` or `codex_action_failed`).

**`tally doctor --bundle <file.zip>`** writes a local zip for bug reports. It contains:

- `report.json`: the doctor report. It includes local file paths (data directory, binary, Claude CLI), version numbers, counts, time zone and plugin health.
- `logs/`: the daemon and hook logs, already redacted when written.

It does not contain the database, backups, `auth.token`, `session.key`, spool files, settings, calendar data or exports. The file is created with mode `0600` and is never uploaded; read it before you share it.

## Self-update

Only the daemon updates itself. The hook never does network or update work.

**Source and channel.** Setting `update.source` is one of `github://<owner>/<repo>`, `https://host/path/`, `file:///abs/dir` or `off`; `update.channel` is `stable` or `beta` (beta also takes pre-releases such as `v1.2.0-beta.1`). **v0.1.0 ships with updates off:** the repository is private, so installs could not read its releases anyway, and the default source is `off` (also for dev and snapshot builds). Nothing contacts GitHub or any other host until you set a source. The default is baked in from the `TALLY_UPDATE_SOURCE` repository variable when a release is built; see [RELEASING.md](RELEASING.md#turning-updates-on). To update with updates off, [install the new archive by hand](#offline-and-manual-updates). The daemon checks every `update.check_interval` (24 h by default, with 10% jitter) and on demand; a check reads release metadata only and sends `User-Agent: tally/<version>` with no machine identifier. An `https` or `file` source is a static mirror: a `releases.json` index at its root and one directory per tag in the GoReleaser layout (`checksums.txt`, `checksums.txt.minisig` and the archives).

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

The rollback window is 7 days after an update: the API and the UI refuse a rollback after that, and `bin/tally.prev` is pruned. Roll back from Settings → System (**Roll back**) or with `tally update rollback` (daemon stopped). A manual rollback does not skip the version you rolled back from, so a later update check offers it again. A rollback never loses data: it exports every event newer than the pre-migrate backup to `backups/rollback-<time>.jsonl`, swaps `tally.prev` back, restores the pre-migrate database, then re-appends the exported events (same ids, so it is safe to repeat). The older binary keeps events it does not understand and ignores them.

If a binary refuses to start because the database schema is newer than it supports, restore the matching backup with `tally update rollback --db-only --backup <backups/pre-migrate-….db>`, or install the newer tally.

### Offline and manual updates

`tally update --from-file <archive>` installs a release archive you downloaded, after the same minisign verification (this is the update path while updates are off); `checksums.txt` and `checksums.txt.minisig` must sit next to it. `tally update check`, `apply` and `rollback` work on the data directory with or without a running daemon. The `--source` and `--channel` flags override the settings for one command.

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
  - The **session cookie** is for browsers. `tally open` obtains a **one-time code** (valid for 60 seconds, usable once) and opens `GET /auth?code=…`; the daemon answers with an `HttpOnly`, `SameSite=Strict` cookie that is an HMAC keyed by `session.key`, valid for 7 days, sliding: each use extends it, and an unused session expires after 7 days.
  - **Sign out everywhere:** `tally open --sign-out-all` rotates `session.key`, which invalidates every browser session. CLI access is unaffected.
  - A request without either gets a small page that says to run `tally open`.
- **Egress allowlist.** Every outbound HTTP request goes through one client with per-source allow rules. https only (loopback excepted), checked again on every redirect; a redirect from https to http is refused. The only destinations are the update source and the calendar sources you add (plus redirect hosts you approve). The dialer resolves names itself and refuses link-local, unspecified and multicast addresses, and loopback for a non-loopback name. Private (RFC 1918) addresses are allowed only for IP literals and `.local`/`.lan` names, or for a CalDAV source you gave the per-source "allow a private address" switch, and only for that source's own host. Environment proxies are ignored. Redirects drop `Referer`, and `Authorization` and cookies when the host changes.
- **No Anthropic traffic of tally's own.** The daemon's `claude` CLI calls (plugin install, repair, version checks) run with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` and the related variables set, so tally itself never causes traffic to Anthropic, and `tally mcp` makes no network connection beyond the loopback API. The exception is the data you ask Claude about: while MCP is on (the default with the Claude plugin), what tally's MCP tools return is part of the conversation, and Claude Code sends it to your Claude model provider. The user guide's [Claude (MCP)](USER-GUIDE.md#what-is-sent-to-your-model-provider) lists what that includes and what it never does; `tally claude mcp off` (or `tally install --no-mcp`, or the Integrations switch) turns it off.
- **Codex.** Codex is read, not hooked (CODEX-PLAN.md).
  - **Session files, read-only.** The daemon reads `<codex home>/sessions` and `archived_sessions` (`codex.home`, else `$CODEX_HOME` as the daemon sees it, else `~/.codex`) and decodes only the fields it needs: turn times, cwd, git, ids, versions, and the prompt, command and last-message text that it stores as blobs under the retention rules. It never decodes reasoning, other messages or tool output, and never opens `history.jsonl`, `auth.json`, Codex's SQLite stores or its sockets. A privacy canary over the fixtures checks that no other text reaches events, projections or the API.
  - **The `codex` CLI.** tally runs it only to manage its MCP entry, never to start a session: `codex mcp get tally --json` (falling back to `codex mcp list --json` when the reply cannot be read), `codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>` and `codex mcp remove tally`. These run from `tally install` and `uninstall`, `tally status`, `tally codex …`, `tally doctor`, and Settings → Integrations (in the daemon). Each call runs from the user's home directory (so a project's `.codex/config.toml` does not apply), with a 30 s timeout (10 s for status reads), a hidden window on Windows and the caller's environment. tally never edits Codex's `config.toml` itself.
  - **No OpenAI traffic of tally's own.** The reader opens no network connection. `codex mcp get`, `add` and `remove` only edit or read Codex's config; `codex mcp list` (the fallback) also computes OAuth status, which can reach the URL of an HTTP MCP server configured in Codex. As with Claude, what tally's MCP tools return in a Codex conversation is sent by Codex to the user's Codex model provider; `tally codex mcp off` removes the entry, and `mcp.enabled` off makes the server refuse every tool but `status`.
- **MCP server.** `tally mcp` lets the user's own Claude (and Codex, once registered) read and edit the timesheet (MCP-PLAN.md).
  - **stdio only.** Claude Code starts it as a child process and speaks MCP on its stdin and stdout. There is no new listener and no MCP endpoint in the daemon.
  - **An ordinary API client.** It reads `auth.token` and calls the local API with the bearer token, as the CLI does, so every write gets the API's validation, the approved-day lock and the version checks, and becomes an ordinary event. It starts the daemon when it is down, as `tally open` does.
  - **Server-side switch.** Besides the plugin leaving `.mcp.json` out while `mcp.enabled` is off, the server reads the setting (at most 30 s old) before every tool call and refuses every tool except `status` while it is off. That also covers clients configured by hand.
  - **Tiers.** Read tools carry `readOnlyHint`; writes set `destructiveHint` explicitly; `set_day_status` (approve, reopen) also carries `_meta["anthropic/requiresUserInteraction"]: true`, so Claude Code asks the user on every call, in every permission mode, and denies it where it cannot ask. Settings, calendars, plugin actions, updates, purge, rebuild, backups, the event log and rule deletion have no tool.
  - **Actor header.** The server sends `X-Tally-Actor: mcp`, so its events are recorded with `actor: mcp`. The header is honoured only on requests authenticated with the bearer token; on a cookie request it is ignored (the actor stays `user`), so a browser page cannot claim another actor. Only `mcp` and `cli` are accepted; any other value is a 400.
  - **No free text.** No API endpoint serves blob text (prompts, commands, Claude's messages), and the server wraps none of the raw-event endpoints. It also drops meeting links, repo git emails and remote URLs, and the settings snapshot from what it returns. A canary test plants prompt, command and assistant-message text, a meeting link and organizer, a repo's git email and remote URL, and identity emails, and checks that no tool's output contains them. Other stored text, calendar secrets and attendees, and the event log are never read by the server at all.
  - Logs go to stderr (kept by Claude Code) at warn level and never carry tool arguments.
- **Source control scans** run `git` with `GIT_NO_LAZY_FETCH` set and the other `GIT_*` variables stripped, so scanning a treeless partial clone never fetches; such repositories are skipped for `--name-only` scans.
- **Spawned daemon PATH** drops relative entries and `node_modules` directories.
- **Transcript roots** are accepted only as the `projects` directory under the daemon's or the hook-reported `CLAUDE_CONFIG_DIR`, or a deep `projects` directory; UNC and shallow paths are refused, and the doctor reports ignored roots.
- **The hook** opens no database and no network, redacts as described in the [README](../README.md#privacy), and never blocks or alters Claude.
- **Secrets.** Calendar URLs and passwords are in the OS keychain (on macOS through `/usr/bin/security`). Headless Linux without a Secret Service falls back to `<data>/secrets.json` (`0600`); the doctor and Settings → Sources warn about it. Secrets never appear in logs, API responses or the doctor bundle.
- **Exports** are written `0600` into a `0700` directory, and CSV cells that start with `=`, `+`, `-` or `@` get a leading apostrophe (spreadsheet formula injection).

### Known limitations

- **The one-time sign-in link is visible in process listings.** `tally open` passes the link (with its one-time code) to the browser on the browser's command line. Other processes of the same user can see it for the 60 seconds it is valid, and it works once. On a shared, multi-user host that means another local user could, in that window, race you to it. Use `tally open --print` and paste the link into a browser yourself if that matters.
- **On Windows, a data directory outside your profile inherits its parent's ACLs.** The default `%LOCALAPPDATA%\tally` is private to your account. If you set `--data-dir` or `TALLY_DATA_DIR` to a folder elsewhere (another drive, a shared path), the files inherit that folder's permissions, and tally's `0600`/`0700` modes do not restrict other users. Keep the data directory inside your profile, or set the ACLs yourself.
- **OneDrive placeholder files** (cloud-only files) are refused rather than downloaded.
- **A symlinked `.git` file, `HEAD` or `config`** yields no branch or remote for that repository.
- **A yarn-classic global `claude` is not found** by the daemon (see the user guide's troubleshooting).
- **Backups keep purged text** until pruned (see [Backups](#backups)).
- **The data directory is not encrypted** at rest by tally.
- **A daemon tracks one Claude profile**: the `CLAUDE_CONFIG_DIR` of whatever started it.
- **Unsigned binaries** (see [Self-update](#self-update)): integrity comes from the minisign signature checked by the updater, not from the operating system.
- **A running `tally mcp` keeps the old binary until its Claude session ends.** Each Claude session starts its own `tally mcp`. After a self-update, that process keeps running the binary it started from (on macOS and Linux the old file stays open after the rename). It still works, because the API contract is additive, and its `status` tool reports `version_skew`; a new session gets the new server.
- **On Windows, a running `tally mcp` holds `bin\tally.exe` open.** Windows does not delete a running executable. While a Claude session has `tally mcp` running, the deferred delete of `tally uninstall --purge-data` (and of `bin\` without it) cannot remove that file, so the directory is left behind until you delete it by hand. After an update, the session's server runs the old binary, now `bin\tally.prev`, and the prune of that file fails; the daemon logs a warning and tries again at its next update check. Close Claude sessions before you uninstall.
- **Linking the MCP SDK costs every hook exec a little.** `tally hook` runs the full `tally` binary, which now includes the MCP SDK: about 2 to 3.5 ms more at p95 per hook exec on macOS (measured in `docs/handoffs/mcp-read.md`; SDK package init is about 0.1 to 0.7 ms of it, and the rest is most likely the 1.9 MB larger binary under the exec scanner). A separate hook-only `tally-hook` binary, which the plugin renderer already prefers when it exists, is a follow-up.
- **The Codex session format is internal to Codex.** It has no version field and no published contract. tally decodes only the fields it needs, skips unknown line and item types (counted as `unknown`), and was tested with Codex 0.169.0; `tally doctor` and Settings → Integrations warn about newer versions, whose files are read best-effort.
- **Codex calls run in their own process group (Unix).** So a hung `codex` and its npm child can be killed together on timeout. Ctrl-C, SIGTERM and SIGHUP reach that group because tally forwards them, then the signal has its usual effect on tally: the CLI exits, the daemon shuts down on SIGINT or SIGTERM and exits at once on SIGHUP, as before. Under `nohup` an in-flight `codex` call is still killed by SIGHUP (tally itself keeps running).
- **The Codex config lock is per data directory.** `<data>/codex-mcp.lock` serialises one install's `codex mcp add|remove` calls (CLI and daemon). Two data directories sharing one Codex home are not serialised against each other.
- **Codex sessions have no end.** Codex writes nothing when a session closes, so the Live view keeps a Codex session for 12 hours after its last line. Turn time is not affected.
- **Resumed Codex threads in older date folders** are seen at the 2-minute rescan, not by the watcher, which covers only today's and yesterday's folders. A `codex.home` change also takes effect at the next rescan.
- **The daemon sees its own `CODEX_HOME`.** A daemon started by launchd, systemd or the Run key does not have a `CODEX_HOME` set only in a shell profile. Set `codex.home` for the reader. The daemon passes the same home to its `codex` calls as `CODEX_HOME`, so Register and Unregister in Settings → Integrations change that Codex home's config. `tally codex mcp on|off`, `tally install`, `uninstall`, `status` and `doctor` read `codex.home` from the data directory too, but without it they fall back to the shell's `CODEX_HOME`, which the daemon may not share.
- **The daemon's `codex` lookup.** Under launchd the daemon's PATH is minimal, so Settings → Integrations finds `codex` in fixed places besides PATH: `$CODEX_INSTALL_DIR`, `~/.local/bin`, `~/.npm-global/bin`, `~/.bun/bin`, `/opt/homebrew/bin`, `/usr/local/bin` and `/usr/bin` (on Windows `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin`). `codex.exe` is preferred over an npm `codex.cmd` shim, whose arguments go through cmd.exe; with only the shim, tally refuses an argument (such as the data directory) containing `& | ^ % < > " !` or a line break, and a data directory with spaces is untested.
- **`--data-dir` and a registered service.** When a launchd (or other supervised) registration exists, starting the daemon on demand (`tally mcp`, `tally open`, `tally start`, `tally claude mcp on|off`) asks the service manager, which starts the installed data directory's daemon, even if `--data-dir` names another one; the command then times out. The plugin always passes the installed data directory, so it is not affected. Test with another data directory under a scratch `HOME`.

## Repository setup

The release pipeline reads the repository's coordinates from one place. This checklist is for creating or moving the repository that tally is published from.

1. **`REPO_OWNER`.** It is `thegoldenmule` in `Taskfile.yml`, and the release workflow sets it from `github.repository_owner`. It names the release target only; it no longer decides the default update source (that comes from the `TALLY_UPDATE_SOURCE` repository variable, `off` when unset). `REPO_NAME` is `tally`. When you move the repository, change `REPO_OWNER` in `Taskfile.yml`.
2. **Go module path.** It is `github.com/thegoldenmule/tally`. If the repository moves, change it with `go mod edit -module <new path>`, replace the old path in every Go import and in the `-X` linker flags of `.goreleaser.yaml` and of the tests that build binaries with `-ldflags`, then run `task gen` and `task check` (`TestGoreleaserLdflagsMatchModule` guards the flags).
3. **`MINISIGN_SECRET_KEY`.** Add the content of the minisign secret key file (passwordless) to the repository's Actions secrets (or, on a paid plan, to a `release` environment; see [RELEASING.md](RELEASING.md#one-time-setup-github-free-private-repository)). The release run fails if the key is missing or empty. The matching public key is `release/minisign.pub`. Generate a pair with `minisign -G -W -p release/minisign.pub -s <path outside the repo>`, commit only the `.pub` file, and keep the secret key out of the repository, logs and chat.
4. **Cut the first release** with the [release procedure](#release-procedure).
5. **Required checks.** The CI check names that branch protection should require are `check (ubuntu-latest)` and `check (windows-latest)`.

## Release procedure

The full procedure is in [RELEASING.md](RELEASING.md): cutting a release locally (the current path, because GitHub Actions is unavailable), the pipeline (build, sign, verify, publish, each in its own job), the one-time setup (repository secret on GitHub Free, a `release` environment on paid plans), turning updates on, the dry run and the threat model.

In short:

- **Now:** the owner pushes a `v*` tag, rehearses with `task release:local -- --dry-run`, then runs `task release:local`, which builds, signs, verifies and publishes from their machine with the pipeline's checks ([RELEASING.md](RELEASING.md#cutting-a-release-locally-current-path-actions-unavailable)).
- **Once Actions is available:** pushing a tag that matches `v*` runs `.github/workflows/release.yml`, which builds archives for darwin, linux and windows on amd64 and arm64, signs `checksums.txt` with minisign, verifies the result like an installed tally would, and publishes a GitHub release.
- `task release:snapshot` (`goreleaser release --snapshot --clean`) tests packaging without signing or publishing. CI runs the pipeline as a dry run on pushes to `main` and on pull requests that touch the packaging inputs.
- Archives are named `tally_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows). The updater finds its asset by that suffix, so do not rename them.

## VM checklist

Some behaviour cannot be checked in CI or in an automated sandbox: Gatekeeper, SmartScreen and Defender, the keychain's trusted-application prompt, real launchd, systemd and Run-key behaviour, real shells and PATH, a real `claude`, and upgrading from a previous release. [VM-CHECKLIST.md](VM-CHECKLIST.md) lists them. Run it once per OS before the first public release and record the results in its Record section. The automated part of the lifecycle (install, update with takeover, rollback, uninstall in an isolated sandbox) is `task lifecycle`, which is part of `task check`.

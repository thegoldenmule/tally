# WP codex-reader handoff: the Codex session-file reader

| | |
|---|---|
| Branch | `codex/reader` (`wp/codex-reader`), from `0e42e66` on `wp/codex-plan` (the contracts) |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64) |
| Plan | docs/CODEX-PLAN.md §1, §3.1–§3.3, §4, §6 (reader and fixtures), §7 item 2 |

## 1. Summary

- **`internal/sources/codex.Reader`**, the `codex-sessions` `app.Service`, modeled on the Claude transcript backfill. It reads `<codex home>/sessions` and `archived_sessions`, plain `.jsonl` and `.jsonl.zst`, and appends `codex.rollout_seen` events on `codex:<root thread id>`. The envelope source is `backfill` for a file first imported by the reader's first full pass of its Codex home (history), and `rollout` for everything read after that pass, including the first read of a file that appears later (review fix, §4).
- **Discovery:** a full rescan every 2 min (one stat per unchanged file, newest first, so resumed threads in older date folders are caught), plus fsnotify on the sessions root and on the year, month and day folders of today and yesterday (local time). Writes are debounced 1 s per file. A new day folder is watched as soon as it appears, and its files are read.
- **Decoding** (`rollout.go`): `bufio.Reader.ReadBytes`, with no line-length limit. Each line is decoded in steps: the envelope `{timestamp, ordinal, type, payload}` with the payload kept raw, then `payload.type`, then a per-type struct that names only the plan's fields. The item of `item_completed` is decoded by type from the payload again, so other items' fields are never copied. Unknown line and `event_msg` types are counted and skipped. An unknown item type is a heartbeat (`activity`).
- **Line → event** (plan §3.2):

  | Line | Kind | `At` |
  |---|---|---|
  | line 0 `session_meta` | `session` | `session_meta.timestamp`, else the line's |
  | `task_started` (alias `turn_started`) | `turn_started` (`Trigger`, `ParentTurnID` from `turn_attribution`; `Cwd` = the thread's current cwd) | `started_at`, or the line's ms timestamp when it is in that second |
  | `turn_context` whose cwd differs from the running one | `cwd` | line |
  | `item_completed` `UserMessage` | `prompt` | `started_at_ms` |
  | `item_completed` `CommandExecution` | `activity` with its `Cwd` (from the `file:` URI) | `completed_at_ms` |
  | other `item_completed` | `activity` | `completed_at_ms` |
  | `task_complete` (alias `turn_complete`) | `turn_completed` (`Cwd` = the thread's current cwd) | `completed_at` (or the line's ms timestamp when it is in that second), else line |
  | `turn_aborted` | `turn_aborted` (`Cwd` = the thread's current cwd) | line |

  Every event carries `ThreadID`, `RootThreadID` (`session_id`, else `id`), `ParentThreadID` (`parent_thread_id`, else `source.subagent.thread_spawn.parent_thread_id`), `Originator`, `ThreadSource`, `CLIVersion` and `RolloutPath`. It also carries `TurnID`: the line's own, else the open turn. An event with a `Cwd` gets `RepoRoot`/`RepoID` from `FindGit(cwd)`. Its `Branch` is FindGit's, except for history (`backfill`) in the session's cwd, which takes `session_meta.git.branch`. A line without a usable timestamp gets the file's mtime.
- **Helper threads:** only line 0's `session_meta` counts. Lines with `ordinal < subagent_history_start_ordinal`, or with no ordinal in a helper file, are skipped and counted as `prefix`.
- **Ids:** `codex.EventID(threadKey, ordinal, line, timestamp)`, which is `"codex:" +` 32 hex characters of SHA-256 over (thread, ordinal), or over (thread, line number, line timestamp) when the line has no ordinal.
- **Text** (plan §3.3): only `UserMessage` text parts (joined with `\n`, capped at `spool.MaxPromptBytes`), `CommandExecution.command` (argv joined with spaces, `MaxCommandBytes`) and `last_agent_message` (`MaxAssistantMessageBytes`). Truncation is by bytes, backed off to a UTF-8 boundary, as in the spool. Each value is its own blob (`prompt`, `command`, `last_assistant_message` kinds, random id, `created_at` = the event's `At`) in the batch's `store.Command`. A blob is written only when the event id is new, `prompt_retention_days != 0`, and `At` is inside the window.
- **Bookkeeping** (`codex_offsets`, written through the writer connection and never inside a command):
  - The key is the thread id from the file name (see §4).
  - Plain file at its stored path, not shorter, same head hash: read from the stored byte offset. A cached parse state (cwd, open turn, meta) makes live appends cheap. After a restart, the prefix is replayed silently to rebuild the state.
  - `.zst`, a moved or renamed file, or a rewrite (shorter, or head hash changed): read from the start, emitting only lines with `ordinal > last_ordinal`. Lines without an ordinal are emitted, and their deterministic ids make the store skip the ones it has.
  - An unterminated last line of a plain file waits for the next read.
  - While another copy of a thread exists at the stored path and is not older (a `.jsonl` and its `.zst` during compression, or a copied archive), the second copy is skipped and counted as `duplicates`.
- **`repo.discovered`** for a new repository: checked against the repo stream in the transaction, with remote and email from `claude.DefaultGitInfo` (5 s timeout, outside the transaction).
- **Settings:** `codex.enabled` (default `true`) and `codex.home` (default empty: `$CODEX_HOME`, else `~/.codex`; a non-empty value must be an absolute local path, no UNC). While `codex.enabled` is false the service does nothing: no scan, no watcher.
- **Compose:** `dm.Codex` is registered right after the transcript backfill. It reads `codex.enabled`, `codex.home` and `prompt_retention_days` from the settings on every pass. `GET /control/diagnostics` gains `"codex"`. `IsolateClaude` (tests) also isolates Codex: unless `codex.home` is set, the home is `<data>/codex-home-test`.

## 2. Files

| File | What |
|---|---|
| `internal/sources/codex/reader.go` | `Reader` (`New`, `Start`, `Stop`, `Pass`, `ReadFiles`, `Totals`), `Options`, `Stats`, `ServiceName`, `DefaultInterval`, `DefaultDebounce`, `CompareVersions`; the cursor logic (`file`), commit with blobs and `repo.discovered`, the watcher loop |
| `internal/sources/codex/rollout.go` | The line decoder: per-type structs, `fileState.line`, `EventID`, `file:` URI to path, truncation |
| `internal/sources/codex/home.go` | `DefaultHome`, `Roots`, `SessionsDir`, `ArchivedSessionsDir`; file-name parsing (the key), listing, watched folders |
| `internal/sources/codex/zstd.go` | Package doc only (the helper is CODEX-2's) |
| `internal/sources/codex/reader_test.go` | The reader tests (§3) |
| `internal/model/settings.go` | `CodexSettings`, `Settings.Codex`, keys `codex.enabled` and `codex.home`, validation |
| `internal/model/model_test.go` | Defaults, `TestCodexHomeValidation` |
| `internal/engine/hash.go`, `hash_test.go` | The inputs hash leaves `codex` out, like `mcp` (§4) |
| `internal/app/compose/compose.go` | `Daemon.Codex`, registration, `Diagnostics.Codex`, `IsolateClaude` doc |
| `internal/app/compose/compose_test.go` | The diagnostics assertion: codex reported, isolated home |
| `internal/app/compose/update_e2e_test.go` | Scratch `CODEX_HOME` for the e2e daemons (they inherit the environment) |
| `testdata/fixtures/codex/` | Synthetic fixtures and their README |
| `testdata/fixtures/days/*/expected.json`, `daymodel.sample.json` | `"codex"` block in the settings snapshot (regenerated; the three hand-made samples edited by hand). `inputs_hash` is unchanged |
| `api/openapi.yaml`, `ui/src/api/schema.d.ts` | Regenerated: `CodexSettings` |
| `ui/src/routes/settings/settingsSchema.test.ts` | Key count 26; `codex.*` are not Settings-form fields |

## 3. Tests and commands (local macOS)

- `task check`: exit 0. That covers gen:check, lint (vet, staticcheck, tsc, oxlint), `go test ./...`, lifecycle PASS, and vitest (31 files, 715 tests).
- `go test -race -count=3 ./internal/sources/codex/`: ok.
- `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`: clean.
- Reader tests (`internal/sources/codex`):
  - `TestImportFixtures`: every fixture's kinds, times, blobs, provenance, repos and stats.
  - `TestHelperPrefixSkipped`: 15 prefix lines skipped; helper events go to the root's stream with `ParentTurnID`.
  - `TestIdempotentRereads`: a second pass, and a pass with `codex_offsets` wiped, append no events or blobs.
  - `TestCursor`: appends, an unterminated line, a restart without cache, truncation, and a rewrite with a changed head and a new ordinal.
  - `TestCompressionAndArchive`: a `.zst` imports like the plain file. The rename to `.zst`, both copies at once, and the move to `archived_sessions/` re-import nothing.
  - `TestLongLines`: lines over 1 MB, and text capped at the spool limits.
  - `TestRetentionGatesBlobs`: days -1, 0, 3 and 30 against the resumed file's two days.
  - `TestPrivacyCanary`: no `CANARY`/`MARKER` in any event; blobs hold only allowed markers.
  - `TestServiceWatchAndRescan`: fsnotify in today's folder; rescan of an older folder.
  - `TestDisabled`, `TestZstFixture`, `TestParseFileName`, `TestPathFromURI`, `TestCompareVersions`, `TestWatchDirs`.

## 4. Deviations from the plan, and why

- **`codex_offsets.thread_id` holds the file name's ids**: the thread id, or `<thread>_<rollout id>` for a reverted thread's file (`rollout-…-<thread>_<rollout>.jsonl`). The name's thread id is `session_meta.id` for ordinary files. Taking it from the name lets the reader skip an unchanged file without opening it. The suffix keeps a reverted file from fighting the original over one cursor. Event ids use the same key, `session_meta.id` plus that suffix, so a reverted file's ordinals cannot collide with the original's.
- **The engine's inputs hash leaves `codex` out** (`internal/engine/hash.go`, one field, same pattern as `mcp`). Adding the settings would otherwise have changed every day's `inputs_hash`, which turns open review tabs stale. The C5 goldens still change, but only by the `"codex"` block in the settings snapshot.
- **The >1 MB line is built by the test** (`TestLongLines`, about 2 MiB lines), not checked in. **The `.zst` fixture** is in `testdata/fixtures/codex/compressed/`, outside the fixture home, because a `.zst` next to its plain file is the "both copies" case. `TestZstFixture -update` regenerates it.
- **`turn_aborted` uses the line timestamp** as the plan says, although 0.169's `TurnAbortedEvent` also has an optional `completed_at`.
- **Legacy `event_msg user_message`** (`history_mode: legacy`, older files) is not mapped to `prompt`. The plan names only the `UserMessage` item. Such files still give `session`, `turn_started` and `turn_completed`.
- **The branch for historic lines** outside the session's cwd comes from `FindGit`, which reads the repository's current HEAD. `session_meta.git` only describes the session cwd.
- **Stats seeding:** on its first pass the reader reads `MAX(occurred_at)` and the session events' `cli_version`s from the event log with plain SQL. That way `last_activity` and `newest_cli_version` survive a restart without a file change. No new sqlc query was added.
- **`RetentionDays` nil means keep forever.** Compose always sets it from `prompt_retention_days`.
- **`IsolateClaude` covers Codex too**, instead of a new option, so the four test call sites need no edits.
- **Review fixes (`codex/review-reader`):**
  - **Live versus history.** A file with no `codex_offsets` row used to be `backfill` even when the running reader found it by fsnotify or rescan, so a `codex exec` run written within one debounce window never sent `live.changed` or nudged git. Now only the reader's first full pass of a home is history; it is redone after a restart, a home change, or `codex.enabled` going off and on (the run loop resets it when a rescan sees reading off: `TestOffOnInRunLoopResetsFirstPass`; an off and on within one 2-minute rescan interval is not seen, and files written in between are read as live). The rule is per pass, not per line time, so it does not depend on clocks or file mtimes and keeps a whole file on one source (`TestNewFileAfterFirstPassIsLive`).
  - **Turn lines carry the cwd.** `turn_started`, `turn_completed` and `turn_aborted` carry the thread's current cwd (session or latest `turn_context`), so they get `RepoRoot`/`RepoID` and the git scanner's nudge on a live turn end finds its repo (`TestTurnLinesCarryRepo`). The turns projector does not read a cwd from these kinds (only `cwd` lines and command activity make segments), so turns are unchanged; the repos projection's `last_seen` now reaches the turn end, and the Live view's cwd after a turn end is the thread's cwd rather than the last command's.
  - **Turn times keep milliseconds** when the line timestamp is in the `started_at`/`completed_at` second, so a turn's end no longer sorts before its last lines (`TestTurnTimesKeepMilliseconds`).
  - **Branch of live lines** is FindGit's current branch: `session_meta.git.branch` may be days old (a resumed thread) or changed by a checkout mid-session. History keeps it. Known trade-off: lines of an already-known file appended while the daemon was down are read as `rollout` on the next start, so they also take the branch at read time, not at write time. Either guess can be wrong; this one is wrong only after a checkout during the downtime.
  - **Files that fail to read** (a damaged `.zst`, a window over `MaxZstdWindow`, a read error) are remembered in memory with their size and mtime and read again only when either changes, so the 2-minute pass no longer re-decompresses them and counts the error each time. Store write errors and file system errors (`fs.PathError`, `syscall.Errno`: permissions, too many open files, I/O) are not remembered, since they may pass: the next pass retries them (`TestFileSystemFailureRetried`). The memory is lost on restart, which retries once (`TestFailedFileRetriedOnlyWhenChanged`).

  - **Known limits of the bridge reach.** A cwd, root session or non-user `turn_started` line refreshes days up to the session's `last_seen_at`, capped at 31 days by `datesFor`; a resumed thread longer than that does not push its last days (a reload is still correct). After a turn end, the git nudge targets the thread's cwd repo, not a repo the turn's commands ran in elsewhere; those repos are caught by the periodic scan.

## 5. [verify]

- **Real Codex files:** not exercised. The WP forbids running `codex` or reading `~/.codex`, so the shapes come from the 0.169.0 source (`protocol.rs`, `items.rs`, `rollout_file_name.rs`, `policy.rs`) and the plan's observations. In particular:
  - `CommandExecution.cwd` is a `file:` URI (`PathUri`).
  - `UserMessage.content` is a list of `{type: "text", text}`, among other input types.
  - `subagent_history_start_ordinal` counts from line 0's ordinal.
- **Windows:** vet only. The reader tests compare paths through `filepath.FromSlash`, and `TestPathFromURI` is POSIX-only.

- **Forks (open question).** A helper thread's replayed history is skipped by `subagent_history_start_ordinal`. A thread forked by the user (`/fork`, `forked_from_id` without that field) may copy the parent's history into its own file; the reader would then emit those lines again under the fork's thread id (new event ids), and if the fork shares the parent's `session_id` they would add to the parent's turns, or else make a second session. No real sample exists, and no signal tells copied lines apart without one (copied lines may be re-stamped, and their ordinals are the fork's own), so the reader is unchanged. Check with a real `/fork` (docs/VM-CHECKLIST.md §4.2): whether copied lines keep their timestamps or turn ids, and whether the fork keeps the parent's `session_id`.

## 6. Notes for the next packages

- **wp/codex-projections** (fixtures: `testdata/fixtures/codex/home`; run `codex.New(...).Pass` against a test store, as `reader_test.go` does):
  - Helper threads also emit a `session` event (`ThreadSource: "subagent"`, `ParentThreadID` set): count them as `SubagentCount`, not as sessions. Their turns' `ParentTurnID` is the root turn.
  - A `cwd` event comes only from a `turn_context` whose cwd changed. Every `CommandExecution` `activity` carries its own `Cwd` (it may be a subdirectory, and may sit in another repo).
  - `Trigger` is `user` for user turns. Helpers have `subagent`. Older files have none (treat that as a user turn).
  - `Originator` `codex_exec` / `source` `exec` means unattended. Only `Originator` is on the event; `source` is not.
- **wp/codex-surface** (status, doctor, API): read `compose.Daemon.Codex.Totals()` (`codex.Stats`, also served as `"codex"` by `GET /control/diagnostics`). The fields, with their JSON names:

  | Field | JSON | Meaning |
  |---|---|---|
  | `Enabled` | `enabled` | `codex.enabled` at the last pass |
  | `Home`, `HomeFound` | `home`, `home_found` | the Codex home, and whether it has `sessions/` or `archived_sessions/` |
  | `Passes`, `LastPass` | `passes`, `last_pass` | full scans |
  | `Files` | `files` | session files in the last scan |
  | `FilesRead` | `files_read` | new or changed files read |
  | `Threads` | `threads` | rows in `codex_offsets` |
  | `Lines` | `lines` | lines read |
  | `Events`, `Blobs`, `Repos` | `events`, `blobs`, `repos` | appended since start |
  | `Unknown`, `Malformed`, `Prefix` | `unknown`, `malformed`, `prefix` | skipped lines |
  | `Rewritten`, `Duplicates`, `Skipped` | `rewritten`, `duplicates`, `skipped` | file-level events |
  | `Errors`, `LastError` | `errors`, `last_error` | file name and error only |
  | `LastActivity` | `last_activity` | newest event time |
  | `NewestCLIVersion` | `newest_cli_version` | highest `cli_version` seen |

  - Compare versions with `codex.CompareVersions` for the doctor's tested-range warning. The newest version with fixtures is `0.169.0`.
  - The settings keys are `codex.enabled` and `codex.home`, JSON `{"codex":{"enabled":…,"home":…}}`, partial PUTs as for `mcp`. The UI Settings form leaves them out on purpose: they belong on the Integrations Codex panel.
  - `codex.DefaultHome(override)` and `codex.Roots(home)` give the paths to show.
- **wp/codex-docs:** PLAN.md Appendix B gains `codex.enabled` and `codex.home`.

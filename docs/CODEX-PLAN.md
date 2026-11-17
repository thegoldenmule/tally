# Codex as an activity source: implementation plan

| | |
|---|---|
| **Status** | Implemented (2026-11-17): every WP in §7 is built, plus `codex/e2e` (an end-to-end test and a dry run on real files); see "As built" below and PLAN.md §15.3 for what is merged |
| **Date** | 2026-11-17 |
| **Builds on** | `docs/PLAN.md` §4.3, §5.3–5.5, §6.1, §7.2, §8.2; `docs/MCP-PLAN.md` §2–3 |
| **Codex version studied** | Codex CLI 0.169.0 (tag `rust-v0.169.0` of github.com/openai/codex), installed on macOS |
| **Branches** | `wp/codex-contracts`, `wp/codex-reader`, `wp/codex-projections`, `wp/codex-surface`, `wp/codex-install`, `wp/codex-docs` (built as `codex/<name>` and merged into `wp/codex-plan`) |

**As built.** The code follows this plan in substance. Each WP's handoff in `docs/handoffs/` lists its deviations and why: `codex-contracts.md` (with `docs/ccr/CODEX-1.md`, `CODEX-2.md`), `codex-reader.md`, `codex-projections.md`, `codex-install.md`, `codex-e2e.md`, `codex-surface.md`, `codex-docs.md`. The ones a reader is most likely to trip over:
- **Bookkeeping key.** `codex_offsets.thread_id` holds the id from the file *name*: the thread id, or `<thread>_<rollout id>` for a reverted thread's file. That lets the reader skip an unchanged file without opening it, and keeps a reverted file off the original's cursor. Event ids use the same key (`codex-reader.md` §4).
- **Settings.** `codex.enabled` (default on) and `codex.home` (default empty: `$CODEX_HOME` as the daemon sees it, else `~/.codex`; a non-empty value must be an absolute local path). Both are left out of `engine.inputsHash`, like `mcp`, so changing them does not make open review tabs stale. `codex.home` has no UI.
- **Event payload.** `codex.rollout_seen` uses snake-case JSON names (`root_thread_id`, `cli_version`, `rollout_path`, …) and a typed `kind`. The `agent` column is on `turn_facts` and `sessions` too, not only `turns` and `interactions` (`codex-contracts.md`).
- **Source drives live work.** The envelope source is `backfill` for files the reader's first full pass of a Codex home imports (history, after a start, a home change or re-enabling), and `rollout` for everything read after it, including a file first seen later (a new `codex exec` run). Only `rollout` lines send `live.changed` and nudge the git rescan, so importing history neither floods Live nor scans every repo (`codex-projections.md` §4). Turn starts and ends carry the thread's current cwd and repo, so a live turn end can nudge its repo; live lines take FindGit's current branch, history in the session's cwd takes `session_meta.git.branch` (`codex-reader.md` §4).
- **Turns.** Only root turns triggered by the user (or with no trigger, in older files) make turns. A root turn with another trigger (an automatic continuation) makes no row; its lines count only while a user turn is open, so work after the user turn ended is not counted (a follow-up). A second prompt line in a turn (steering) is a heartbeat. `subagent_count` counts helper threads, not helper turns. Attended comes from `originator` only (`source` is not on the event).
- **Real 0.169 helpers** carry `turn_trigger: "user"` with a `parent_turn_id`, not `"subagent"`; helpers are recognised by thread, so this makes no turn. Real files also write `token_usage_record` and `inter_agent_communication_metadata` as top-level line types (now ignored, not counted unknown), and `McpToolCall` items. `CommandExecution.cwd` is a `file:` URI and `subagent_history_start_ordinal` counts from line 0 (`codex-e2e.md` §3–4).
- **Legacy `event_msg user_message`** lines are not mapped to `prompt`; such files still give sessions and turns, with the prompt time taken from `turn_started`. `turn_aborted` uses the line timestamp.
- **MCP output renames.** `get_day` with `detail: full` returns `agents[]` (one item per lane, branch and agent, each with `agent`) instead of `claude`, and `suggest_rule`'s `based_on.kind` is `agent` instead of `claude`. The server's instructions and the version-skew advice name both agents (`codex-install.md`).
- **Install and commands.** `tally codex status` and `tally codex mcp on|off [--replace]` manage the registration; they never change `mcp.enabled`, which stays shared by every agent. An entry that runs `tally mcp --data-dir <this data dir>` from another binary is tally's own and is replaced without asking; only a foreign entry asks. While `mcp.enabled` is off, install does not register, and keeps an existing entry. Lookups use `codex mcp get tally --json` (falling back to `list`), because `list` computes OAuth status. Every codex call runs from the home directory, so a project's `.codex/config.toml` cannot change it. `tally status` shows only the registration (`codex:` line, `codex_mcp` in `--json`); the reader's counters are on the Integrations page, in the doctor and in `GET /control/diagnostics` (`codex`).
- **Tested version.** `codexcli.TestedVersion` (`0.169.0`, in `internal/codexcli`, not the reader) is shared by the doctor, the API (`version_untested`) and the Integrations card. Move it with each new set of fixtures.
- **Not built:** decoding Codex `FilePaths` (`path_glob` rules do not match Codex turns), folding Codex worktrees, and a quicker watch of resumed threads in older date folders (they show on the 2-minute rescan).

tally builds its suggestions from Claude Code activity, calendar meetings and commits. This plan adds OpenAI's Codex CLI as a second coding-agent source. The goal is timing: when the user was working with Codex, in which directory and repo, so that Codex time lands on the timesheet like Claude time does.

## 0. Summary of decisions

1. **Capture by reading Codex's session files, with no hooks.** Codex writes one file per thread under `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl`, appended live. The files carry exact turn start and end times, the working directory and git info. Reading them needs no Codex config change and no trust step, it covers `codex exec`, and the pattern matches the Claude transcript backfill (`internal/sources/claude/backfill.go`). Codex hooks exist (stable in 0.169) but are left out: they add an install-time trust prompt, run every command through a login shell, and carry no timestamps. The files already give everything tally needs for timing.
2. **One agent lane with badges.** Codex turns go into the same `turns` and `interactions` tables as Claude turns, with a new `agent` field. The engine stays agent-neutral, and the day model's activity lanes carry an agent badge per block instead of a separate Codex lane.
3. **Text handled like Claude's.** The user prompt, command text and the last assistant message are stored as blobs under `prompt_retention_days`, exactly as the Claude hook path stores them (`ClaudeHookV1.PromptBlob`, `CommandBlob`, `AssistantBlob`). Nothing else from the files is decoded. The API never serves blob text, unchanged.
4. **Import all history on first run.** Every file under `sessions/` and `archived_sessions/` is read, including `.zst`-compressed ones. Text is only stored for lines inside the retention window.
5. **`tally install` registers tally's MCP server with Codex** through `codex mcp add`, with `--no-codex` to skip it. `tally uninstall` removes it with `codex mcp remove`. tally never edits `~/.codex/config.toml` itself.
6. **Helper agents count once.** Codex helper-agent threads add activity (heartbeats) to their root thread's turn. They never create turns of their own, so parallel helpers are not double-counted.

---

## 1. What Codex writes (verified on 0.169.0)

All facts below were read from a live session on this machine and checked against the Codex source.

| Fact | Where |
|---|---|
| `CODEX_HOME` (default `~/.codex`) holds `sessions/YYYY/MM/DD/` and `archived_sessions/`. The date folders and the time in the file name are **local**; every JSON `timestamp` is UTC ISO 8601 with milliseconds | `codex-rs/rollout/src/lib.rs:86`, `rollout_file_name.rs` |
| File name: `rollout-<local YYYY-MM-DDThh-mm-ss>-<thread uuid v7>.jsonl`. A reverted thread adds a `_<rollout_id>` suffix | `rollout_file_name.rs` |
| Cold files are recompressed in the background to `<name>.jsonl.zst` | `codex-rs/rollout/src/compression.rs` |
| Files are opened, appended and closed per write (not held open). The file is created at the **first user turn**, not when the TUI opens | observed; `core/src/session/turn.rs:411` |
| Line envelope: `{"timestamp", "ordinal" (int, monotonic per file, may be absent in older files), "type", "payload"}` | `codex-rs/history/src/lib.rs:397` |
| Line 0 is `session_meta`: `id` (thread), `session_id` (root thread), `timestamp`, `cwd`, `originator` (`codex-tui`, …), `cli_version`, `source` (`cli`, `vscode`, `exec`, … or `{subagent:{thread_spawn:{parent_thread_id, depth, …}}}`), `thread_source` (`user`/`subagent`), `git{commit_hash, branch, repository_url}`; helper threads add `parent_thread_id`, `forked_from_id`, `subagent_history_start_ordinal` | `codex-rs/protocol/src/protocol.rs:3485-3620` |
| `turn_context`: one per turn, with `turn_id` and `cwd` | `protocol.rs:3664` |
| `event_msg` `task_started{turn_id, root_turn_id, started_at (unix s), turn_attribution{turn_trigger, parent_turn_id}}` | `protocol.rs:1604-1614` |
| `event_msg` `task_complete{turn_id, started_at, completed_at (unix s), duration_ms, last_agent_message}` and `turn_aborted{turn_id, reason, started_at}`. Persisted in every history mode | `protocol.rs:2443-2495`; `rollout/src/policy.rs:134-140` |
| `event_msg` `item_completed{thread_id, turn_id, started_at_ms, completed_at_ms, item{type, …}}`. Item types seen: `UserMessage` (prompt text), `AgentMessage`, `Reasoning`, `CommandExecution{command, cwd, exit_code, duration, aggregated_output, …}`, `SubAgentActivity`, `Extension`, `CollabAgentToolCall` | observed |
| Helper threads **replay the parent's prefix**, including a second `session_meta` and a synthetic `turn_aborted`, with rewritten timestamps. Lines with `ordinal < subagent_history_start_ordinal` must be skipped | observed |
| Lines can exceed 64 KB (`base_instructions` about 21 KB, tool output larger) | observed |
| There is no session-end line. An idle open session writes nothing | observed |
| `history.jsonl` is raw prompt text with no cwd. `state_5.sqlite` and `thread_history_1.sqlite` are versioned internal projections of the session files | `message-history/src/lib.rs`; `state/src/sqlite.rs:53` |
| `codex mcp add <name> -- <cmd…>`, `codex mcp remove <name>`, `codex mcp list --json` | `codex-rs/cli/src/mcp_cmd.rs:73-80` |

**Stability.** The session-file format has no version field and no published contract. The plan treats it as a moving target: decode only the fields listed above, skip unknown line and item types, record `cli_version` on every event, and have the doctor warn when it sees a Codex version newer than the newest one with test fixtures.

## 2. What exists in tally

Claude is wired through about twenty places with no agent abstraction. The seam that makes this plan small is `model.Inputs` (`internal/model/inputs.go`): the engine only needs `Turn` and `Interaction` rows, and it never looks at where they came from.

| Seam | Today | Change |
|---|---|---|
| Event types | `claude.hook`, `claude.transcript_seen` (`internal/events/observations.go:11-12`) | Add `codex.rollout_seen` (§3.2) |
| Turns projector | Switch on Claude hook names (`internal/projections/turns/turns.go:130-160`) | Handle `codex.rollout_seen`; add `agent` column |
| Sessions, repos projectors | Only `claude.hook` (`projections/sessions/sessions.go:32`, `projections/repos/repos.go:38,54`) | Handle the Codex event |
| `model.Turn`, `Interaction`, `ActivityBlock`, `LiveSession` | No agent field | Add `Agent` (`claude` default, `codex`) |
| `model.Lanes.Claude` (`internal/model/daymodel.go`) | One lane family named Claude | Rename to `Agents`, badge per block (§3.5) |
| `TurnEndKind` | `stop`, `stop_failure`, none | Add `interrupted` |
| Meeting conflict text | "Prompted Claude during a meeting" (`engine/meetings.go:52`, `conflicts.go:216`) | Use the agent's display name |
| Git rescan nudge | Claude Stop only (`internal/sources/git/scanner.go:258-270`) | Also on a Codex turn end |
| Live bridge, live view | `claude.*` only (`internal/app/compose/bridge.go:250-258`, `internal/app/daymodel/live.go:88`) | Include the Codex event |
| Services wiring | `internal/app/compose/compose.go:359-382` | Register the Codex reader |
| Doctor | `ingest`, `claude_plugin`, `transcripts` (`doctorchecks/doctorchecks.go:69-73`) | Add `codex_sessions`, `codex_mcp` |
| API, UI | `/api/integrations/claude*`; "Claude turn" labels (`ui/src/timeline/model.ts`) | Codex integration panel, agent badges |
| MCP instructions | "built from Claude Code activity" (`internal/mcpserver/server.go:71`) | "built from coding-agent activity (Claude Code, Codex)" |

Reusable as they are: `hook/git.go` (`FindGit`), `sources/claude/gitinfo.go`, the blob store and retention purge, the rules engine, and the backfill bookkeeping pattern (`backfill_offsets`, migration `00006_k_sources.sql`).

## 3. Design

### 3.1 The session-file reader (`internal/sources/codex`)

An `app.Service` named `codex-sessions`, modeled on the Claude backfill.

- **Roots.** `$CODEX_HOME` as seen by the daemon, else `~/.codex`; scan `sessions/` and `archived_sessions/`. ~~A `--codex-home` override in settings covers non-default homes.~~ **As built:** the setting is `codex.home` (an absolute path; empty for the default).
- **Discovery and live updates.** Watch the `sessions/` tree with `fsnotify` (already a dependency) for the current and previous day's folders, and rescan the whole tree every 2 minutes (one stat per unchanged file). Debounce writes per file by 1 s. This gives the live view near-real-time Codex activity without hooks.
- **Reading.** Use `bufio.Reader` with no line-length limit (lines over 64 KB are normal). Decode each line into a small struct holding only `timestamp`, `ordinal`, `type` and `payload.type`, then decode the payload into a per-type struct that names only the fields in §1. Never decode `response_item`, `world_state`, `base_instructions`, `developer_instructions`, `Reasoning`, `AgentMessage` or `aggregated_output`.
- **Compressed files.** When `<name>.jsonl` disappears and `<name>.jsonl.zst` appears, the reader recognises the same thread and does not re-import it (see bookkeeping). A `.zst` file seen for the first time is decompressed as a stream. This needs `github.com/klauspost/compress/zstd`, a new dependency, so it needs a CCR (§5).
- **Bookkeeping.** A new non-event table, kept across projection rebuilds like `backfill_offsets`:

  ```sql
  CREATE TABLE codex_offsets (
    thread_id    TEXT PRIMARY KEY,
    path         TEXT    NOT NULL,  -- current path (.jsonl or .jsonl.zst)
    "offset"     INTEGER NOT NULL,  -- byte offset after the last full line (plain files)
    last_ordinal INTEGER NOT NULL,  -- highest ordinal emitted; the cursor for .zst and rewrites
    size         INTEGER NOT NULL,
    mtime        TEXT    NOT NULL,
    head_hash    TEXT    NOT NULL,  -- SHA-256 of the first 4 KiB, detects rewrites
    open_turn_id TEXT    NOT NULL DEFAULT '',
    scanned_at   TEXT    NOT NULL
  );
  ```

  Keying by thread id means a compression rename or a move to `archived_sessions/` keeps the cursor. **As built:** the key is the id from the file name, `<thread>` or `<thread>_<rollout id>` for a reverted thread (`codex-reader.md` §4). Event ids are deterministic (§3.2), so a re-read appends nothing.
- **Resumed threads** append to their original, older-dated file, so discovery is by modification time across the whole tree, never just today's folder.
- **Helper threads.** Skip every line with `ordinal < subagent_history_start_ordinal`, and trust only line 0's `session_meta`.

### 3.2 Event: `codex.rollout_seen` v1

One event per relevant line, on stream `codex:<root thread id>`, `Source: backfill` for the first import and `rollout` afterwards (new envelope source value). The event id is a hash of `(thread_id, ordinal)`, falling back to `(thread_id, line number, timestamp)` when `ordinal` is absent.

```go
type CodexRolloutSeenV1 struct {
    Kind          string    // session | turn_started | turn_completed | turn_aborted | cwd | activity | prompt
    ThreadID      string    // session_meta.id of the file's thread
    RootThreadID  string    // session_meta.session_id; the tally session id
    ParentThreadID string   `json:",omitempty"` // helper threads
    TurnID        string    `json:",omitempty"`
    ParentTurnID  string    `json:",omitempty"` // turn_attribution.parent_turn_id (helper activity → root turn)
    At            time.Time // exact: started_at / completed_at / item ms timestamps, else the line timestamp
    Cwd           string    `json:",omitempty"`
    RepoRoot, RepoID, Branch string `json:",omitempty"` // session_meta.git, else FindGit(cwd)
    Originator, ThreadSource, CLIVersion string `json:",omitempty"`
    Trigger       string    `json:",omitempty"` // turn_trigger: user | …
    PromptBlob, CommandBlob, AssistantBlob string `json:",omitempty"` // §3.3
    RolloutPath   string
}
```

Mapping from lines:

| Line | Kind | Notes |
|---|---|---|
| `session_meta` (line 0) | `session` | Also emits `repo.discovered` for a new repo root |
| `task_started` | `turn_started` | `At = started_at` |
| `turn_context` | `cwd` | Only when the cwd differs from the previous one |
| `item_completed` `UserMessage` | `prompt` | `At = started_at_ms`; prompt text → blob |
| `item_completed` `CommandExecution` | `activity` | `At = completed_at_ms`; its `cwd` starts a new segment when it differs; command → blob |
| other `item_completed`, `SubAgentActivity` | `activity` | Heartbeat only |
| `task_complete` | `turn_completed` | `At = completed_at`; `last_agent_message` → blob |
| `turn_aborted` | `turn_aborted` | `At` = line timestamp |

`token_count`, `token_usage_record` and the rest are ignored.

### 3.3 Text

Per decision 3, the reader stores text the way the Claude hook path does:

- Only three fields: `UserMessage` content (cap `MaxPromptBytes`), `CommandExecution.command` (`MaxCommandBytes`), `task_complete.last_agent_message` (`MaxAssistantMessageBytes`), truncated with the same rules as `internal/spool/record.go`.
- Each is its own blob with a random ULID id, in the same `store.Command` transaction as the event, only when the event id is new.
- Nothing is stored when `prompt_retention_days` is 0, or when the line is older than the retention window (the first import would otherwise store text the next purge deletes).
- No raw-payload blob: unlike the hook path there is no redacted payload worth keeping, because a re-read of the session file can re-normalize.

### 3.4 Projection to turns

The turns projector writes Codex rows into the existing tables with `agent = 'codex'` (schema version bump, which rebuilds the projection).

- **Session id:** `RootThreadID`. Codex ids are UUIDv7 and Claude ids are UUIDv4, so they cannot collide; the `agent` column still disambiguates for display.
- **Turn:** one per root-thread `turn_started` with `Trigger == "user"` (or no attribution in older files). `PromptID = TurnID`, `PromptAt` = the turn's `prompt` event when present, else `turn_started`.
- **End:** `turn_completed` sets `EndedAt` with `EndKind = stop`. `turn_aborted` sets `EndedAt` with the new `EndKind = interrupted`. With neither, the engine's fallbacks apply (next prompt, heartbeat + 1 min, `max_unattended_turn` cap), unchanged.
- **Heartbeats:** the latest `activity` in the turn, plus helper-thread `activity` mapped to the root turn through `ParentTurnID`. Helper threads add to `SubagentCount` and never make turns. **As built:** `SubagentCount` counts helper threads (one per helper `session` line); helper lines without a `ParentTurnID` join the root turn open at their time.
- **Segments:** the session cwd, then each `cwd` event or command cwd that differs.
- **Interactions:** a `prompt` interaction per user turn; a `session_start` interaction (`Detail: startup`) at the `session` event. There are no `session_end` or `idle_prompt` interactions for Codex; the engine's turn-close rule already handles their absence.
- **Attended:** false when `originator` ~~or `source`~~ says `exec`, true otherwise. **As built:** only `originator` is on the event.
- **Turn source** (`Turn.Source`): new value `rollout`.
- **FilePaths:** empty in v1. Codex's file edits arrive as patch items that were not seen in the study session; `path_glob` rules will not match Codex turns until a follow-up decodes them.

### 3.5 Model, engine and day model

- `Turn`, `Interaction`, `ActivityBlock` and `LiveSession` get `Agent string` (`claude` | `codex`). It enters `engine.inputsHash`.
- `Lanes.Claude` becomes `Lanes.Agents` (JSON `agents`). Lanes stay keyed by repo or `dir:<path>`, so Claude and Codex work in the same repo share one sub-lane, and each block carries its `agent` for the badge. The cross-session attention sweep (`engine/attention.go`) already splits overlapping sessions, so a Claude session and a Codex session running at once are split like two Claude sessions.
- The settings values `meeting_over_claude` and `claude_over_meeting` keep their stored names (renaming would need an event migration); the UI labels them "meeting over agent" and "agent over meeting".
- The meeting conflict text names the agent ("Prompted Codex during a meeting").

### 3.6 Install, status and MCP

- `tally install`: when `codex` is on `PATH`, run `codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>` (same binary and args as the Claude plugin's `.mcp.json`). Skip with `--no-codex`. ~~If `codex mcp list --json` already shows a `tally` entry with a different command, replace it only after confirming.~~ **As built:** the lookup is `codex mcp get tally --json`; an entry that runs `tally mcp --data-dir <this data dir>` from another binary is replaced without asking, and only a foreign entry asks (`--replace` on `tally codex mcp on`).
- `tally uninstall`: `codex mcp remove tally`.
- The reader needs no install step. A setting `codex.enabled` (default true) turns it off; it is on whether or not the MCP registration ran.
- `tally status` and the Integrations page show: Codex home found, files read, threads seen, last Codex activity, newest `cli_version`, MCP registered. **As built:** `tally status` shows only the MCP registration (`codex:`); the reader's fields are on the Integrations page (`GET /api/integrations/codex`), in `tally doctor` and in `GET /control/diagnostics`. `tally codex status` shows the registration in detail.
- `tally doctor`: `codex_sessions` (home readable, reader not stuck, version within the tested range) and `codex_mcp`.
- The MCP server's instructions become agent-neutral. MCP calls from Codex land inside a Codex turn the user started, which is honest time (same reasoning as MCP-PLAN.md §9).

### 3.7 UI

- Activity blocks show an agent badge; "Claude turn" labels become "Claude turn" or "Codex turn" from the block's agent. **Superseded by the textless timeline (PLAN.md §8.2):** spans carry no badge and are named "Activity in …"; the lane header's glyphs and the lane's name ("Codex activity in …") say which agents worked there. Turn labels still name the agent.
- The Live sessions view shows the agent per session.
- Integrations gets a Codex panel next to Claude's: reader on or off, the status fields from §3.6, and the MCP registration button.
- Worktree folding (`ui/src/timeline/projectLanes.ts:17`) folds `.claude/worktrees`; Codex's worktree layout is unknown and is a follow-up.

## 4. Privacy

- The reader decodes only the fields named in §1 and §3.2. Content-bearing fields outside §3.3 are never decoded into Go values.
- Stored text follows §3.3 and the existing blob and retention rules. No API handler returns blob bytes, unchanged.
- Events carry blob ids only, never text or content hashes.
- `history.jsonl`, `auth.json`, the SQLite stores and the `app-server` sockets are never opened.
- A canary test (like the MCP one) plants marker strings in every content field of a fixture file and asserts they never appear in events, projections, the DayModel or the API, except as blob bytes for the three allowed fields.

## 5. Dependencies and contracts

- **CCR CODEX-1** (contracts, orchestrator-owned): the `codex.rollout_seen` event type; `Agent` fields; `TurnEndKind` `interrupted`; `Turn.Source` `rollout`; envelope source `rollout`; `Lanes.Claude` → `Lanes.Agents`; the `codex_offsets` migration and the `agent` columns.
- **CCR CODEX-2** (dependency): `github.com/klauspost/compress` for zstd, pinned exactly.

## 6. Testing

- **Fixtures** under `testdata/fixtures/codex/`, synthetic files in the 0.169.0 shapes with marker text instead of real prompts: a plain session; a session with an aborted turn; a parent with three parallel helper threads (replayed prefixes); a cwd change mid-turn; a resumed thread appended to an older file; a `.zst` copy of a finished file; a line over 1 MB; a file with no `ordinal` fields; unknown line and item types.
- **Reader tests:** cursor across appends, truncation and rewrites; compression rename does not re-import; helper prefixes skipped; idempotent re-reads; fsnotify plus rescan.
- **Projection tests:** turns, heartbeats from helpers, interrupted ends, segments.
- **Engine golden days** in `testdata/fixtures/days/`: Codex alone; Claude and Codex overlapping; Codex during a meeting.
- **Lifecycle:** a fake `codex` CLI on `PATH` records `mcp add` and `mcp remove`, like the fake `claude` CLI in `internal/e2e/lifecycle`.
- **Canary** from §4.

## 7. Work packages (in dependency order)

1. **`wp/codex-contracts`** (serial, first): CCR CODEX-1 and CODEX-2, event type and docs (`docs/EVENTS.md` regenerated), model fields, migration, `Lanes` rename with the UI follow-through so the build stays green.
2. **`wp/codex-reader`** (after 1): `internal/sources/codex`: discovery, watcher, decoder, bookkeeping, text blobs, `repo.discovered`, fixtures, compose wiring.
3. **`wp/codex-projections`** (after 1; beside 2 against fixtures): turns, sessions and repos projectors; git rescan nudge; live bridge and live view.
4. **`wp/codex-surface`** (after 2 and 3): API integration endpoints and status, doctor checks, UI badges and the Codex panel, regenerated OpenAPI and UI types.
5. **`wp/codex-install`** (after 1; beside 2–4): `codex mcp add/remove`, `--no-codex`, status line, lifecycle test, agent-neutral MCP instructions.
6. **`wp/codex-docs`** (last): USER-GUIDE (Codex section, privacy note), OPERATIONS, PLAN.md status.

## 8. Risks and open points

- **Format churn.** The session files are internal to Codex. Mitigations: selective decoding, unknown types skipped, `cli_version` on every event, a doctor warning past the tested range, and fixtures per supported version.
- **No session end.** A Codex session left open but idle writes nothing; the engine's existing turn-close fallbacks and idle threshold decide when the activity stops. **As built:** the Live view keeps a Codex session for `LiveHorizon` (12 h) after its last line.
- **Opening Codex without typing** leaves no file, so that time is invisible. This matches Claude, where an idle session also produces no turn.
- **`FilePaths` for Codex** is a follow-up (§3.4).
- **Codex Desktop and the VS Code extension** write the same files (`originator`, `source` differ) and are covered, but were not exercised in the study.
- **Windows:** `CODEX_HOME` defaults to `%USERPROFILE%\.codex`; the reader uses the same root logic and the Windows CI runs the reader tests.

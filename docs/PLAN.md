# Local Time Tracker: Implementation Plan

| | |
|---|---|
| **Name** | `tally`: binary `tally` (`tally.exe` on Windows), data directory `tally`, Claude plugin `tally@tally-local` |
| **Updated** | 2026-11-17 (Codex catch-up, `docs/CODEX-PLAN.md` §7 item 6); 2026-11-13 (MCP catch-up, `docs/MCP-PLAN.md` §11) |
| **Status** | Phases 0 to 5 merged; v0.1.0 is ready to be tagged by the owner (§12.5, `docs/RELEASING.md`). See the status notes in §15.3. The MCP server (`tally mcp`) has its own plan, `docs/MCP-PLAN.md`, and so does Codex as a second coding-agent source, `docs/CODEX-PLAN.md`; their status is in §15.3 |
| **Scope** | Everything except the Bizinta integration, which gets a seam (§18) and nothing more |
| **Audience** | Implementing agents and their orchestrator |

---

## 0. How to use this document

- **Orchestrator:** read the whole thing. You own sequencing, merges, and contract changes (§15).
- **Track agents:** read §1, §2, §13, §14, §15 and §16, the sections named in your work package, and the contracts in the repo. Do not read ahead and build other tracks' work.
- **Copy into the repo:** this file goes to `docs/PLAN.md` in Phase 0. It is the source of truth. When reality disagrees with it, the orchestrator updates the plan first, then the code.
- **Facts marked `[verify]`** were not confirmed during research (2026-11-02). Confirm them before depending on them. The C0 spike (Phase 1) confirms most of them.
- **Generators first.** When a tool can create a skeleton (project, config file, migration, client code), run the tool. Only hand-edit what it produces. §14 lists the commands.

---

## 1. Goals, non-goals, constraints

### Goals
1. **Capture** Claude Code activity across every repo on the machine through user-scope hooks, without slowing Claude down. Codex CLI activity is read from Codex's own session files, with no hooks (§7.6, CODEX-PLAN.md).
2. **Infer** a best-guess timesheet per day from coding-agent activity (Claude Code, Codex), calendar meetings, git commits and system sleep.
3. **Review** in a local web UI: lanes of evidence above an editable timesheet lane. Users drag, resize, split, merge and shift blocks that snap to a configurable grid (15 minutes by default), and fill gaps and resolve conflicts.
4. **Approve** days and export approved entries (CSV and JSON now; Bizinta later).
5. **Operate** as a single self-contained, self-updating binary on Windows, macOS and Linux, with a visible and repairable Claude hook install and version.

### Non-goals (v1)
- No Bizinta API work (§18 defines the seam only).
- No multi-machine sync and no team features.
- No OS-level idle or keyboard tracking.
- No cloud or web Claude sessions. User-level hooks cannot see them.
- No OAuth calendar providers or macOS EventKit. These are Phase 6.
- No LLM-written descriptions. `claude -p` would send work summaries to Anthropic, which breaks the local-only rule. Descriptions come from deterministic templates (§6.5); opt-in summaries are a Phase 6 item.
  - **MCP is not this.** `tally mcp` (MCP-PLAN.md) lets the user's own Claude client read and edit the timesheet when the user asks it to. tally still calls no LLM: Claude Code sends the tool results to the user's model provider, as part of a conversation the user started. It is on with the Claude plugin and has an off switch (`mcp.enabled`, Appendix B). `tally install` also registers it with Codex (`codex mcp add`) when the `codex` CLI is found; the same switch applies there (CODEX-PLAN.md §3.6).
- No code-signing certificates (Apple Developer ID, Windows Azure Artifact Signing). Binaries are unsigned in v1 (§12.4). EventKit in Phase 6 will need Apple signing.

### Hard constraints
- **Local only.** Nothing leaves the machine except:
  - fetching calendar data from the user's own calendar provider;
  - fetching update artifacts from the configured update source.
  Both are enforced in code by an egress allowlist (§10.6).
  - **MCP:** `tally mcp` adds no egress of its own (it talks only to the loopback API). What its tools return enters the user's Claude (or Codex) conversation, so Claude Code (or Codex) sends it to the user's model provider (MCP-PLAN.md §7). Blob text never does.
  - **Codex:** the session-file reader opens no network connection. tally runs the `codex` CLI only for `codex mcp get|list|add|remove` (CODEX-PLAN.md §3.6).
- **No telemetry.** The UI loads nothing from a CDN.
- **The hook never blocks or alters Claude.**
  - It is async on every event except `SessionStart` and `SessionEnd`. Those two are sync, and the hook must finish in well under 1.5 s (C0: async is allowed there, but an async hook still running when the process exits can be killed).
  - It always exits 0.
  - It never writes to stdout. On `SessionStart` and `UserPromptSubmit`, stdout is injected into Claude's context.
- **Append-only event store.** Every state change is an event. Projections can be rebuilt from events at any time.

---

## 2. Architecture overview

```mermaid
flowchart LR
  subgraph Claude["Claude Code (any repo, any session)"]
    H1[hook events]
  end
  H1 -- "exec: tally hook (async)" --> HK["tally hook<br/>fast path"]
  HK -- "atomic file per event" --> SP[("spool/incoming/*.json")]

  subgraph Daemon["tally daemon (127.0.0.1)"]
    ING[spool ingester] --> ES[("SQLite<br/>events (append-only)")]
    BF[transcript backfill] --> ES
    CDX[Codex session reader] --> ES
    CAL[calendar poller] --> ES
    GIT[git scanner] --> ES
    SYS[sleep detector] --> ES
    API[REST + SSE API] -- commands --> ES
    ES --> PROJ[projections]
    PROJ --> ENG[inference engine<br/>pure, deterministic]
    ENG --> API
    PROJ --> API
    UPD[self-updater] -.-> ES
    PLG[Claude plugin manager] -.-> ES
  end
  SP --> ING
  CXF[("~/.codex/sessions/**")] -- "read only" --> CDX
  API <--> UI["Web UI (embedded SPA)<br/>timeline editor"]
  CAL -. "ICS / CalDAV (provider only)" .-> NET((network))
  UPD -. "signed releases" .-> NET
```

**Process model.** One binary, `tally`, runs in several roles:

| Role | Invoked by | Characteristics |
|---|---|---|
| `tally hook` | Claude Code, on every hook event | Opens no DB and no network. Writes one spool file. Budget: p95 under 30 ms on macOS/Linux, under 60 ms on Windows |
| `tally daemon` | Service manager or lazy spawn | Long-running and the single writer to SQLite. Serves the UI and API |
| `tally <cmd>` | User | Calls the daemon API when it is running. A few offline commands (`rebuild`, `doctor`) take the lock instead |
| `tally mcp` | Claude Code, one per session, from the plugin's `.mcp.json` | MCP over stdio. A bearer-token client of the daemon API (it starts the daemon lazily), with no listener of its own. MCP-PLAN.md |

The spool directory is the only interface between hook and daemon. This means:
- The hook works when the daemon is down.
- The daemon can be updated or restarted at any time.
- Spool files become events in the database on the daemon's next run.

---

## 3. Technology stack

Versions were checked on 2026-11-02. Agents may add only these dependencies without a contract change request (CCR, §15.4).

### Go (backend and CLI)
| Purpose | Library | Version |
|---|---|---|
| Language | Go | 1.27.x (`go 1.27` in go.mod; go-selfupdate requires 1.26+) |
| SQLite (pure Go, no cgo) | `modernc.org/sqlite` | v1.61.1 |
| Migrations | `github.com/pressly/goose/v3` | v3.29.0 |
| Typed queries (generated) | `sqlc` (tool) | v1.31.1, engine `sqlite` |
| CLI | `github.com/spf13/cobra` + `cobra-cli` (scaffolder) | v1.10.2 / v1.3.0 |
| HTTP API, OpenAPI 3.1, SSE | `github.com/danielgtaylor/huma/v2` (+ `humago` adapter, `sse`) | v2.40.0 |
| CSRF protection | `net/http.CrossOriginProtection` (stdlib, Go 1.25+) | — |
| User services, macOS/Linux | `github.com/kardianos/service` (`UserService: true`) | v1.3.0 |
| Windows autostart without admin | `golang.org/x/sys/windows/registry` (HKCU Run key) | latest |
| Self-update | `github.com/creativeprojects/go-selfupdate` | v1.7.0 |
| Update signatures | `aead.dev/minisign` | v0.3.0 |
| Data directories | `github.com/adrg/xdg` | v0.5.3 |
| Single instance | `github.com/gofrs/flock` | v0.13.1 |
| File watching | `github.com/fsnotify/fsnotify` | v1.10.1 |
| IDs | `github.com/oklog/ulid/v2` | latest |
| ICS parsing | `github.com/arran4/golang-ical` | v0.3.8 |
| RRULE expansion | `github.com/teambition/rrule-go` | v1.8.2 |
| CalDAV client | `github.com/emersion/go-webdav` | v0.7.0 |
| Secrets | `github.com/zalando/go-keyring` (headless Linux falls back to a 0600 file, §7.3) | v0.2.8 |
| OAuth (Phase 6) | `golang.org/x/oauth2` | v0.37.0 |
| MCP server (`tally mcp`; CCR MCP-1, import only `.../mcp`) | `github.com/modelcontextprotocol/go-sdk` | v1.8.0 |
| zstd for compressed Codex session files (CCR CODEX-2, import only `.../zstd`) | `github.com/klauspost/compress` | v1.20.3 |
| Releases | GoReleaser (tool) | v2.19.0 |
| Task runner | go-task (`task`) | v3 latest |
| Lint | `go vet`, `staticcheck` | latest |

### Web UI (embedded SPA)
| Purpose | Library | Version |
|---|---|---|
| Build | Vite + React + TypeScript (`react-ts` template) | Vite 8.x, React 19.x |
| Styles and components | Tailwind CSS v4 (`@tailwindcss/vite`) + shadcn/ui (React Aria base if offered) | 4.3.x / shadcn 4.x |
| Routing | TanStack Router (hash history; no server fallback needed) | 1.170.x |
| Server state | TanStack Query | 5.105.x |
| API client (generated) | `openapi-typescript` + `openapi-fetch` + `openapi-react-query` | 7.13 / 0.17 / latest |
| Dates | `date-fns` v4 + `@date-fns/tz` (`TZDate`) | 4.4 / 1.5 |
| Accessibility primitives | `react-aria` (`useMove`, `useKeyboard`), `@react-aria/live-announcer` | 3.53.x |
| Timeline | **Custom.** No permissively licensed library fits (see Appendix A.3) | — |
| API mocking (UI track only) | MSW v2 (`msw init`). Handlers are written by hand, typed against the generated `schema.d.ts`, and serve the C5 fixtures. They are **not** generated from OpenAPI | latest `[verify]` |
| Unit and browser tests | Vitest 5 (+ `@vitest/browser-playwright`); run with `--passWithNoTests` until tests exist | 5.1.x |
| End-to-end tests | Playwright | 1.64.x |
| Package manager | pnpm | 10.x |

---

## 4. Capture: Claude Code hooks

### 4.1 Hook registration

The hooks ship as a Claude Code plugin in a local-directory marketplace that the daemon generates (§11). The daemon writes `hooks/hooks.json` at install time with absolute paths filled in. Every hook uses **exec form** (`command` + `args`, no shell). On Windows, exec form needs a real `.exe`, and the Go binary is one. This avoids Git Bash and PowerShell entirely.

| Event | Mode | Why |
|---|---|---|
| `SessionStart` | sync, `timeout: 5` | Session opened, resumed, cleared, compacted or forked. Lazily starts the daemon if it is down. Only `command` and `mcp_tool` hooks are allowed here. Async is allowed (C0), but sync keeps the record ahead of the first prompt and guarantees the daemon spawn is not killed by a fast exit. `timeout` is honoured: a slow hook delays the first prompt by up to 5 s |
| `UserPromptSubmit` | async | **The human-presence signal.** Starts a turn |
| `Stop`, `StopFailure` | async | Ends a turn. **An interrupted turn (Esc) emits nothing**: the turns projection records no end for it, and the engine closes it with the single turn-close rule (§6.1 step 1). `StopFailure` replaces `Stop` (`error` is an enum) |
| `PostToolUse`, `PostToolUseFailure` | async, matcher `*` | Heartbeat inside a turn. Also gives file paths for attribution |
| `SubagentStart`, `SubagentStop` | async | Subagent work belongs to the parent turn. Internal agents (compaction, the title generator) send only `SubagentStop`, with `agent_type: ""`. Ignore those for attribution |
| `Notification` | async | `permission_prompt` (about 6 s after a dialog opens) and `idle_prompt` (60 s after a turn with no keypress, `messageIdleNotifThresholdMs`) show Claude waiting on the human. Used for away detection in v1.1 |
| `CwdChanged` | async | **Does not fire for plugin hooks** unless the user has a settings-level CwdChanged/FileChanged hook (C0). Registered for the future only. Repo switches come from the `cwd` on every event |
| `PreCompact`, `PostCompact` | async | Diagnostics only |
| `SessionEnd` | sync (no `timeout`) | The budget is 1.5 s. A plugin hook's `timeout` does **not** raise it; only a settings-level SessionEnd hook timeout or `CLAUDE_CODE_SESSIONEND_HOOKS_TIMEOUT_MS` does. The hook must finish in < 1.5 s, which makes sure the record is written before the process exits. Reasons: `clear \| resume \| logout \| prompt_input_exit \| other` |

`PreToolUse` is **not** registered. A turn already spans from `UserPromptSubmit` to `Stop`, so long tool runs are covered. Leaving it out removes any chance of blocking a tool. HTTP hooks are **not** used: they cannot be async, and a down daemon would delay turns.

Example of the generated output (do not hand-maintain; §11 renders it):
```json
{
  "description": "tally capture hooks — generated by tally v0.3.0, do not edit",
  "hooks": {
    "SessionStart": [{ "hooks": [{ "type": "command",
      "command": "/Users/me/Library/Application Support/tally/bin/tally",
      "args": ["hook", "--data-dir", "/Users/me/Library/Application Support/tally", "--plugin-version", "0.3.0"],
      "timeout": 5 }]}],
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "…/tally",
      "args": ["hook", "--data-dir", "…", "--plugin-version", "0.3.0"], "async": true }]}],
    "PostToolUse": [{ "matcher": "*", "hooks": [{ "type": "command", "command": "…/tally",
      "args": ["hook", "--data-dir", "…", "--plugin-version", "0.3.0"], "async": true }]}]
  }
}
```

### 4.2 What Claude Code sends (verified in C0, Claude Code 2.1.317)

Every event has `session_id`, `transcript_path`, `cwd` (the shell's current cwd, which follows `cd`) and `hook_event_name`.
- `prompt_id` (UUID) is absent until the first input. It changes with every input, including slash commands that emit no `UserPromptSubmit`.
- `permission_mode` appears only on prompt, tool, `Stop` and `SubagentStop` events.
- `effort` is `{level}` on tool-context events. `scratchpad_dir` appears only in interactive sessions.
- Tool events add `tool_name`, `tool_input` and `tool_use_id`.
  - `PostToolUse` adds `tool_response` and `duration_ms`.
  - `PostToolUseFailure` adds `error`, `is_interrupt` and `duration_ms`, with no `tool_response`.
- Subagent events add `agent_id` and `agent_type`; `SubagentStop` adds `agent_transcript_path`.
- `SessionStart` adds `source` (`startup|resume|clear|compact|fork`), plus `model?`. Resume and fork add `seconds_since_last_response`, `context_tokens`, `prompt_cache_likely_expired` and `estimated_cache_write_usd`. `/clear` and fork start a **new `session_id`**.
- `SessionEnd` adds `reason`.
- `UserPromptSubmit` adds `prompt`. A `source` field is declared but not emitted yet.
- `Stop` adds `last_assistant_message`, `stop_hook_active`, `background_tasks` and `session_crons`.
- `StopFailure` adds `error` (enum), `error_details?` and `last_assistant_message`.
- `Notification` adds `notification_type`, `message` and `title?`.
- `CwdChanged` adds `old_cwd` and `new_cwd`.
- `PreCompact` and `PostCompact` add `trigger` (`manual|auto`), plus `custom_instructions` or `compact_summary`.
- Fixtures: `testdata/fixtures/hooks/`.

**No timestamp is included, so the hook stamps one.** The git branch is not included either, so the hook derives it (§4.3).

### 4.3 The `tally hook` fast path

Package `internal/hook`. It must not import the store, API, calendar or UI packages.

1. If `TALLY_CHILD=1` is set (recursion guard for future `claude -p` use), exit 0.
2. Read stdin, up to 4 MB. Discard anything beyond.
3. Parse the JSON and **redact for size and privacy**:
   - Keep all top-level fields (including `old_cwd` and `new_cwd`) except `tool_input`, `tool_response`, `last_assistant_message`, `error` (kept on `StopFailure`, where it is an enum), `error_details`, `compact_summary`, `custom_instructions`, `session_crons`, `background_tasks`, `permission_suggestions` and `tool_calls`, which are handled below.
   - From `tool_input` keep only these keys: `file_path`, `path`, `notebook_path`, `pattern`, `glob`, `command` (truncated to 2 KB), `description`, `url`, `query`, `subagent_type`, `skill`. Record the names of dropped keys in `_dropped`. `tool_input.description` is model-written free text: keep it, but truncate it to 512 B.
   - Replace `tool_response` with `{ "_present": true, "_bytes": n }`.
   - Reduce `session_crons[]` and `background_tasks[]` (`Stop`, `SubagentStop`) to `{ "_count": n }`: their items can hold cron prompts and task commands.
   - Drop `permission_suggestions` (`PermissionRequest`; it repeats the command being approved).
   - `PostToolBatch` `tool_calls[]` (if it is ever registered): filter each `tool_input` with the same key list, except that `command` is dropped (listed in `_dropped`; the `PostToolUse` of the same call carries it), and remove `tool_response` entirely.
   - Truncate `last_assistant_message` (on `Stop`, `SubagentStop` and `StopFailure`), `error`, `error_details` and `custom_instructions` to 2 KB, `compact_summary` (a summary of the whole conversation) to 16 KB, and `prompt` to 16 KB.
   - Move the free-text fields (`prompt`, `tool_input.command`, `last_assistant_message`, `error` from `PostToolUseFailure` (it contains command output), `error_details` from `StopFailure`, `compact_summary` and `custom_instructions`) into a separate `text` object in the spool record. The daemon stores each one as its own blob, and the rest of the record never contains free text. That way retention purges (§5.5) really remove them.
4. **Git enrichment without spawning git.** Walk up from `cwd`, at most 64 levels, to find `.git`. It may be a directory, or a file containing `gitdir: …` (worktrees and submodules). Read `HEAD`: `ref: refs/heads/<branch>` gives the branch; anything else is detached. Record `repo_root`, `branch` and `detached`.
5. Build the spool record (§4.4). Write it to `spool/tmp/<ulid>.json`, then rename it to `spool/incoming/<ulid>.json`. The rename is atomic on all three OSes within one volume. There is no fsync. The `env` object records only an allowlist: `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_SESSION_ATTENDED`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_PID`, `CLAUDE_PROJECT_DIR`, `CLAUDE_PLUGIN_ROOT`, `CLAUDE_CONFIG_DIR`, `CLAUDE_EFFORT`, `AI_AGENT`, `CLAUDE_CODE_REMOTE`, `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`. **Never** record `CLAUDE_CODE_MESSAGING_TOKEN`.
6. On `SessionStart` only: read `daemon.json` and check whether the pid is alive. If not, start the daemon and do not wait (`runtime.EnsureDaemon`, contract C6):
   - **If an autostart service is installed**, ask the service manager: `launchctl kickstart gui/<uid>/<label>` on macOS, `systemctl --user start tally` on Linux. Then it stays supervised.
   - **Otherwise spawn `tally daemon --data-dir <data>` detached:**
     - Unix: `SysProcAttr{Setsid: true}`.
     - Windows: `DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW`.
     - stdin, stdout and stderr go to the null device.
     - The working directory is `<data>`, never the repo. Windows locks a process's working directory, so the repo could not be renamed or deleted.
     - Strip `CLAUDECODE`, `CLAUDE_*` and `TALLY_CHILD` from the environment.
7. Any error goes to `logs/hook-errors.log`, a size-capped file. Always exit 0. **Never write to stdout or stderr.**

**Cold start.** Package `init()` work in heavy dependencies (sqlite, huma) runs even for `tally hook`. A4 measures this with `GODEBUG=inittrace=1` and a benchmark. If the budget is exceeded, the fallback is a second small binary, `tally-hook`, shipped in the same archive. The plugin renderer points at whichever binary exists.

### 4.4 Spool record (contract C1)

```json
{
  "spool_v": 1,
  "id": "01JBX6Q3W8K2…",
  "received_at": "2026-11-02T21:34:07.123456Z",
  "hook_version": "0.3.0",
  "plugin_version": "0.3.0",
  "os": "darwin", "pid": 12345, "ppid": 12001,
  "env": { "CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDE_CODE_SESSION_ATTENDED": "1",
           "CLAUDE_PROJECT_DIR": "/Users/me/src/acme-api", "CLAUDE_CODE_REMOTE": "" },
  "git": { "repo_root": "/Users/me/src/acme-api", "branch": "feature/ABC-123", "detached": false },
  "payload": { "...": "Claude's stdin JSON, redacted per §4.3, with free text removed; unknown fields are kept verbatim" },
  "text": { "prompt": "…", "command": "…", "last_assistant_message": "…" }
}
```
Unknown payload fields are kept on purpose, so new Claude Code fields are captured without a release. `text` keys: `prompt`, `command`, `last_assistant_message`, `error`, `error_details`, `compact_summary`, `custom_instructions` (empty ones omitted). The contract and validator are `internal/spool/record.go`; reference records for every C0 payload are in `testdata/fixtures/hooks/spool/`.

`CLAUDE_CODE_SESSION_ATTENDED=0` means a headless session (`-p`/SDK). The engine can use it to discount unattended sessions. `CLAUDE_CODE_CHILD_SESSION` is `1` on every hook and carries no signal, so it is not recorded.

### 4.5 Coverage gaps and how the plan handles them

| Gap | Mitigation |
|---|---|
| Hooks not installed yet, or daemon down | The spool survives. Transcript backfill (§7.2) covers history within Claude's retention window |
| Managed policy blocks user hooks (`allowManagedHooksOnly`, `disableAllHooks`, `strictPluginOnlyCustomization`) | Settings → Integrations detects and explains it. Backfill still works |
| Cloud sessions, desktop-app WSL sessions | Out of scope; documented in the UI |
| Brief window during a Windows self-update when the exe is being renamed | Rare lost events; backfill reconciles them |
| Interrupted turns emit no `Stop` | Close the turn at the next prompt or `SessionEnd`, or after the idle cap |
| `CwdChanged` does not fire for plugins | Derive repos from the per-event `cwd` |
| Marketplace folder missing or mid-rename | The plugin errors with `cache-miss` and no hooks run. `doctor` shows the `errors` from `plugin list` |

---

## 5. Event store

### 5.1 Schema (contract C3, migration 0001)

```sql
CREATE TABLE events (
  seq            INTEGER PRIMARY KEY AUTOINCREMENT,
  id             TEXT    NOT NULL UNIQUE,      -- ULID; idempotency key (spool id for hook events)
  stream         TEXT    NOT NULL,             -- 'session:<uuid>', 'codex:<root thread>', 'entry:<ulid>', 'day:2026-11-02', 'calendar:<src>', 'settings', 'system'
  stream_version INTEGER NOT NULL,
  type           TEXT    NOT NULL,             -- e.g. 'claude.hook', 'entry.created'
  type_version   INTEGER NOT NULL DEFAULT 1,
  occurred_at    TEXT    NOT NULL,             -- RFC3339Nano UTC
  recorded_at    TEXT    NOT NULL,
  source         TEXT    NOT NULL,             -- hook|backfill|rollout|calendar|git|user|engine|system
  actor          TEXT,                         -- user|daemon|cli|mcp (mcp: X-Tally-Actor, MCP-PLAN.md §8)
  causation_id   TEXT,
  correlation_id TEXT,                         -- groups one user action (split = several events)
  data           TEXT    NOT NULL CHECK (json_valid(data)),
  UNIQUE (stream, stream_version)
);
CREATE INDEX events_type_time   ON events(type, occurred_at);
CREATE INDEX events_stream      ON events(stream, stream_version);
CREATE TRIGGER events_no_update BEFORE UPDATE ON events BEGIN SELECT RAISE(ABORT, 'events are append-only'); END;
CREATE TRIGGER events_no_delete BEFORE DELETE ON events BEGIN SELECT RAISE(ABORT, 'events are append-only'); END;

CREATE TABLE blobs (                      -- deletable payloads (prompts, commands, ...); events reference them by a random ULID id
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, bytes BLOB NOT NULL,
  created_at TEXT NOT NULL                -- the referencing event's occurred_at; retention purges by it
);
CREATE INDEX blobs_kind_created ON blobs(kind, created_at);
CREATE TABLE projection_checkpoints (name TEXT PRIMARY KEY, last_seq INTEGER NOT NULL, schema_version INTEGER NOT NULL);
```

**Connection settings:**
- DSN: `file:<db>?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=secure_delete(ON)&_txlock=immediate`. **Implemented as:** `secure_delete(ON)` was added so purged text is zeroed in the file; the database files are created `0600`.
- One writer connection (`SetMaxOpenConns(1)` on the writer handle) and a separate read-only pool.

### 5.2 Event envelope and typing (contract C2)

- Go envelope struct in `internal/events`. Payloads are typed through a registry: `events.Register[EntryCreatedV1]("entry.created", 1)`.
- **Versioning:**
  - Never change a published payload shape.
  - Add `type_version` 2 and an upcaster `func(v1) v2` that is applied when reading.
  - Tests replay old fixtures through the upcasters.
- **Commands:**
  - A command is validated against current projections, then appends one or more events.
  - Projections are updated in the **same transaction**.
  - Optimistic concurrency: user commands carry `expected_version` (the entry's stream version). Multi-entry commands (merge, shift, accept) carry an `expected_versions` map. A mismatch returns HTTP 409.
  - `Draft.ExpectedVersion`: `0` = no check (`events.ExpectAny`, the zero value), `-1` = the stream must be new (`events.ExpectNew`), `n > 0` = the stream must be at exactly `n`. It is checked against the stream version at the moment the draft is appended, including earlier drafts of the same batch. A draft whose id already exists is skipped and the stored envelope returned (idempotent ingest); its expected version is not checked.
  - Commands run through `store.Commander.Command(ctx, fn)`: `fn` reads projections (`Tx.DB()`) and events inside one IMMEDIATE transaction, stages blobs (`Tx.PutBlob`) and returns drafts, which are appended and projected before commit. So the 423 day-lock check and approve's `entries_hash` check stay atomic. If `fn` returns an error, nothing is written.
  - Commands that touch entries on an **approved** day are rejected with HTTP 423 (Locked). The UI offers "Reopen day", which emits `day.reopened`, and then retries.
- **Actor:** `user`, `daemon`, `cli` or `mcp`. User commands take it from the request context (`events.ActorFrom`, default `user`); the API sets `mcp` or `cli` from the `X-Tally-Actor` header on bearer-token requests only (§9, §10.5; CCR MCP-1). No projector reads it, so a new value needs no migration or upcaster.
- **Forward compatibility:** the store accepts any event type. Projectors **skip types and versions they don't know** and count them. This is what lets an older binary keep events a newer binary wrote after a rollback (§12.3).

### 5.3 Event catalog (v1)

**Observations**, produced by sensors; facts about the world:

| Type | Stream | Data |
|---|---|---|
| `claude.hook` | `session:<id>` | Normalized fields (`hook_event`, `session_id`, `prompt_id`, `cwd`, `transcript_path`, `repo_root`, `repo_id`, `branch`, `detached`, `permission_mode`, `effort`, `model`, `tool_name`, `tool_use_id`, `file_paths[]`, `duration_ms`, `is_interrupt`, `agent_id`, `agent_type`, `agent_transcript_path`, `source`, `reason`, `notification_type`, `old_cwd`, `new_cwd`, `trigger`, `stop_error` (the `StopFailure` enum), `hook_version`, `plugin_version`, `received_at`, `entrypoint`, `attended`), plus blob **ids** `prompt_blob`/`command_blob`/`assistant_blob`/`error_blob`/`error_details_blob`/`compact_summary_blob`/`custom_instructions_blob` (one per spool `text` field) and `raw_blob` (the redacted `payload`, which has no free text). Field docs: `tally events types` |
| `claude.transcript_seen` | `session:<id>` | Backfill: `uuid`, `timestamp`, `type`, `cwd`, `git_branch`, `entrypoint`, `version`. Deduplicated against hook events (§7.2) |
| `codex.rollout_seen` | `codex:<root thread id>` | One relevant line of a Codex session file (§7.6, CODEX-PLAN.md §3.2; CCR CODEX-1): `kind` (`session`, `turn_started`, `turn_completed`, `turn_aborted`, `cwd`, `activity`, `prompt`), `thread_id`, `root_thread_id`, `parent_thread_id`, `turn_id`, `parent_turn_id`, `at`, `cwd`, `repo_root`, `repo_id`, `branch`, `originator`, `thread_source`, `cli_version`, `trigger`, `rollout_path`, plus blob **ids** `prompt_blob`/`command_blob`/`assistant_blob`. Envelope source `backfill` on a file's first import, `rollout` after; id `codex:` + a hash of the file key and the line's ordinal (or its line number and timestamp) |
| `repo.discovered` | `repo:<repo_id>` | `root`, `main_root` (main checkout’s root, omitted when unknown), `remote_url` (from `.git/config`), `name`, `user_email` (from `git -C <root> config user.email`, which includes the global config) |
| `repo.main_root_resolved` | `repo:<repo_id>` | `main_root`, recorded at startup when local git metadata identifies the main checkout for an existing repo |
| `repo.updated` | `repo:<repo_id>` | `ignored` (the user's ignore toggle, `PATCH /api/repos/{id}`). `repo_id` = `model.RepoIDForRoot(root)`: the first 16 hex characters of SHA-256 over the cleaned, slash-separated root |
| `git.commit_seen` | `repo:<repo_id>` | `sha`, `author_time`, `committer_time`, `subject`, `files_changed`, `author_email` |
| `calendar.source_added` / `_updated` / `_removed` | `calendar:<src>` | Kind (`ics_url`, `ics_file`, `caldav`), display name, secret reference (keyring key, never the URL itself), non-secret `host`, `approved_hosts[]` (egress hosts the user approved). `_updated` replaces the whole configuration |
| `calendar.event_upserted` | `calendar:<src>` | Normalized occurrence (§7.3, plus `organizer` email for `calendar_organizer` rules) + content hash. Emitted **only when the hash changes** |
| `calendar.event_removed` | `calendar:<src>` | `occurrence_key` |
| `system.suspended` | `system` | `{start, end}` detected from daemon clock gaps (§7.5) |

**User actions**, produced by the user or by accepting an engine suggestion:

| Type | Stream | Data |
|---|---|---|
| `entry.created` | `entry:<ulid>` | `date`, `start`, `end`, `project_id`, `task_id`, `description`, `billable`, `origin` (`user|proposal|import`), `proposal_snapshot` (when origin is proposal: engine version, `proposal_id`, evidence refs, confidence) |
| `entry.updated` | `entry:<ulid>` | Patch of any of the above (moves and resizes are start/end patches) |
| `entry.split` | `entry:<ulid>` | `at`, `new_entry_id` (paired with an `entry.created` for the new id, same correlation id) |
| `entry.merged` | `entry:<ulid>` | `absorbed_ids[]`, plus the merged `start`/`end` (each absorbed entry also gets an `entry.deleted`, same correlation id) |
| `entry.deleted` | `entry:<ulid>` | `reason` (soft delete: the projection keeps the row's fields) |
| `entry.restored` | `entry:<ulid>` | `reason`. Undo of `entry.deleted`: clears the deleted flag, every other field keeps its value at deletion; no-op if not deleted. Undo of a merge = `entry.updated` (start/end back) on the survivor + `entry.restored` per absorbed entry, one correlation id |
| `proposal.dismissed` / `proposal.undismissed` | `day:<date>` | `proposal_ids[]` (deterministic proposal ids; the engine leaves dismissed ones out); `proposal.dismissed` also has `ranges[]` (`proposal_id`, `project_id`, `start`, `end`): the time and project of each dismissed proposal; that project is not proposed in that time again |
| `conflict.ignored` / `conflict.unignored` | `day:<date>` | `conflict_id` (deterministic; the engine leaves ignored ones out) |
| `gap.marked` / `gap.unmarked` | `day:<date>` | `gap_id` (ULID), `start`, `end`, `kind` (`break|personal|non_billable|unknown_ack`) |
| `day.approved` / `day.reopened` | `day:<date>` | `entries_hash` (snapshot of what was approved); `day.approved` also lists `entry_ids[]` |
| `export.completed` | `day:<date>` | `exporter`, `entry_ids[]`, `artifact` (file path) |
| `client.*`, `project.*`, `task.*` (`created`, `updated`, `archived`, `unarchived`) | `catalog:<id>` | `code`, `name`, `billable_default`, `external_refs{}` (for example `{"bizinta": "…"}` later). `archived` and `unarchived` have no fields and touch only their own item (no cascade); `unarchived` was added by CCR MCP-2 |
| `rule.created` / `_updated` / `_deleted` | `rule:<id>` | §6.4 |
| `settings.changed` | `settings` | `key`, `value` |
| `undo.applied` / `redo.applied` | (target stream) | `target_correlation_id`; the compensating (or re-applied) events follow with a new correlation id |

**System and integration:**
`system.daemon_started {version}`, `system.updated {from, to, rolled_back?}`, `system.migrated {from, to}`, `system.backup_created {path, reason}` (stream `system`); `integration.claude_plugin_rendered {version, path}`, `integration.claude_plugin_installed {version, scope, cli_version}`, `integration.claude_plugin_uninstalled`, `integration.claude_status_changed {health, cli_found, …}` (emitted only on change) (stream `integration:claude`).

### 5.4 Projections

Package `internal/projections` (framework, owned by B). Each projector declares its name, schema version, the event types it handles, its tables, and `Apply(tx, envelope)`. The framework:
- Applies projectors synchronously, in the same transaction as the append.
- Keeps `projection_checkpoints`.
- **Rebuilds** a projection when its schema version changes: `DELETE FROM` its tables, then replay from seq 0.

`tally rebuild [--projection x]` does the same manually, with the daemon stopped or through `POST /api/system/rebuild`.

**Where tables live.** Projection tables are created and changed **only by goose migrations**, because sqlc reads the schema from the migrations. Rebuild deletes rows; it never drops tables. File-level ownership keeps parallel tracks apart:
- Each WP adds its own migration files, named `<timestamp>_<wp>_<name>.sql` (`goose create`, no `-s`), in `internal/store/migrations/`. The integrator renumbers them with `goose fix` into sequential `<NNNNN>_<wp>_<name>.sql` at merge; Phase 3 made the Phase 2 files `00002_f_calendar`, `00003_b_projections` and `00004_a_integration`. A migration is never renumbered after a release ships it. Implemented as: `00001_init`, `00002_f_calendar`, `00003_b_projections`, `00004_a_integration`, `00005_h_undo_index` (partial indexes on `events.correlation_id` and `causation_id` for undo/redo), `00006_k_sources` (the `commits` and `backfill_offsets` tables, below), `00007_f_allow_private` (`calendar_sources.allow_private`), `00008_p5perf_prompt_fact_indexes` (partial indexes over prompt facts in `turn_facts`) and `00009_codex_contracts` (an `agent` column, default `claude`, on `turns`, `turn_facts`, `interactions` and `sessions`, and the `codex_offsets` table; CCR CODEX-1). Migration `00010_repo_main_root` adds the main checkout root to `repos`, and `00011_dismissed_ranges` adds each dismissal's recorded range and project (`start_at`, `end_at`, `project_id`) to `dismissed_proposals`. `00012_attended_turn_ends` indexes attended turns by end and start time for the long-turn evidence reads.
- Each WP keeps its own query file, `internal/store/queries/<wp>.sql`.
- Each projector's Go code lives in its own package.
- Trigger bodies need `-- +goose StatementBegin` / `-- +goose StatementEnd`.

| Projection | Tables | Projector owner |
|---|---|---|
| sessions | `sessions(session_id, started_at, ended_at, last_seen_at, surface, first_cwd, plugin_version_last)` | B |
| turns | `turns(session_id, prompt_id, started_at, ended_at NULL, end_kind, last_heartbeat_at, repo_id, branch, attended, tool_count, subagent_count, file_paths_json, cwd_changes_json, source)`. Facts only: `ended_at` is set only by a matching `Stop`/`StopFailure`; the engine closes the rest (§6.1 step 1) from the session's prompts, `SessionEnd` and `idle_prompt` interactions. **Implemented as:** a companion `turn_facts` table holds the hook and transcript events of each `(session_id, prompt_id)` and the `turns` row is recomputed from them, so the projection does not depend on ingest order; `interactions` holds the human-presence events. **Schema version 2** (WP K) adds the `transcript.prompt` and `transcript.heartbeat` facts: a transcript prompt starts a turn only when no hook `UserPromptSubmit` covers it (`source = backfill`), deduplicated by `promptId` first and by ±2 s on the same session otherwise. Appending a Stop or heartbeat that sorts after every fact of its turn updates the row incrementally (WP P5-perf); anything else recomputes. **Schema version 3** (`wp/codex-projections`) adds Codex turns from `codex.rollout_seen` (`agent = 'codex'`, `source = rollout`, `end_kind` `stop` or `interrupted`; CODEX-PLAN.md §3.4) | B, K, Codex |
| repos | `repos(id, root, remote_url, name, user_email, first_seen, last_seen, ignored, main_root)` | B |
| entries | `entries(id, version, date, start, end, project_id, task_id, description, billable, origin, deleted)` | B (projector); H (command handlers) |
| days | `days(date, status, approved_at, entries_hash)`, `gap_marks(gap_id, date, start, end, kind, deleted)` | B |
| catalog and rules | `clients`, `projects`, `tasks`, `rules` | B (projector); I (command handlers) |
| settings | `settings(key, value)` | B |
| calendar | `calendar_sources(…)`, `calendar_events(occurrence_key, source_id, start, end, all_day, title, status, my_rsvp, transparency, organizer_is_me, attendee_count, meeting_url, hash)` | F |
| commits | `commits(repo_id, sha, author_time, committer_time, subject, files_changed_json, author_email)`, primary key `(repo_id, sha)`, index on `author_time` (`00006_k_sources`) | K |
| backfill | `backfill_offsets(path, offset, size, mtime, head_hash, prompt_id, scanned_at)` (`00006_k_sources`; bookkeeping, not event-derived, so a rebuild keeps it). `head_hash` is the SHA-256 of the first (up to 4 KiB) bytes read and detects a rewritten file that did not get shorter; `prompt_id` is the turn key of the last prompt read, so lines after the offset still join their turn | K |
| codex | `codex_offsets(thread_id, path, offset, last_ordinal, size, mtime, head_hash, open_turn_id, scanned_at)` (`00009_codex_contracts`; bookkeeping, kept by a rebuild like `backfill_offsets`). `thread_id` is the key from the file name (`<thread>` or `<thread>_<rollout id>`) | Codex |
| integration | `claude_integration(…)` (latest status snapshot) | A |

Engine proposals are **not stored**. They are computed on demand (§6) and cached in memory, keyed by an inputs hash.

### 5.5 Privacy, retention, backups
- Every spool `text` field (prompt, command, last_assistant_message, error, error_details, compact_summary, custom_instructions) lives in `blobs`, not in event data. The Codex reader stores a turn's prompt, each command and the last assistant message the same way, only for lines inside the retention window (CODEX-PLAN.md §3.3). Events reference blobs by a **random ULID id**, never a content hash (a hash in the append-only log would outlive the purge), and there is no dedupe. A blob's `created_at` is its event's `occurred_at`. `tally purge --kind prompt --before <date>` and `prompt_retention_days` (default 90; it purges **every** text kind) delete blobs by `created_at`. Events remain, and projections tolerate missing blobs. **Implemented as:** the redacted `hook_payload` blobs are purged with text retention too, `rollback-*` and `failed-*` backups are pruned with text retention and removed by `tally purge`, a purge runs a WAL checkpoint afterwards, `--before` may not be in the future, and the time of the last purge is kept in `<data>/purge-state.json` (reported as `last_purge` by `GET /api/system`).
- Backups:
  - Daily `VACUUM INTO backups/daily-YYYY-MM-DD.db`, keeping 7.
  - `backups/pre-migrate-<schema_from>-<schema_to>.db` **whenever migrations are pending at startup**, however the binary got there (self-update, manual copy, reinstall).
  - All local.
  - Backups are full copies, so daily and pre-migrate backups keep purged text until they are pruned (`backups.daily_keep` daily, the newest 3 pre-migrate).
- `tally export-events --format jsonl` gives a portable dump.

---

## 6. Inference engine

Package `internal/engine`. It is a **pure function** with no I/O and no clock reads:

```
Propose(day LocalDate, tz *time.Location, in Inputs, s Settings) DayModel
Inputs   = turns, hook interactions, meetings, commits, suspended intervals,
           entries (pinned), gap marks, rules, catalog
DayModel = evidence lanes, proposals, gaps, conflicts, totals, engine_version
```

The engine depends on `internal/intervals`, an interval-algebra package: union, subtract, intersect, split, merge, snap, sweep. That package is mirrored in TypeScript and tested against **shared JSON vectors** (`testdata/vectors/intervals/*.json`).

### 6.1 Algorithm (`engine_version` 2)

1. **Turns to engaged intervals, per session.** For turn *k*:
   - `start = prompt_k − lead_in`.
   - `turn_end` (the single turn-close rule; projections record facts only) is the `Stop`/`StopFailure` with the same `prompt_id` if there is one. Otherwise it is the **earliest** of the fallbacks that exist after the prompt: the session's next `UserPromptSubmit`; the session's next `SessionEnd`; the session's next `idle_prompt` Notification − 60 s; last heartbeat + 1 min.
   - For an attended Claude or Codex turn with a recorded end, count through that end when the turn has tool, subagent, or other attributed heartbeat activity and every gap from the prompt through the last heartbeat to the end is shorter than `idle_threshold`. Otherwise use `min(turn_end, prompt_k + max_unattended_turn)`. Add `tail_after_stop` to the result. A clipped turn carries the timer marker on its timeline block. Other evidence can still cover the remaining time. Each day checks for continuous activity only for prompts starting at or after 24 hours before that day’s local midnight. Earlier turns stay capped for that day.
   - If the next prompt in the same session comes within `idle_threshold` of the effective end before the tail, bridge the gap.
   - Split at `CwdChanged` or cwd changes seen in heartbeats. Each piece is tagged with `repo_id`, or `dir:<path>` when there is no git repo, plus `branch`.
   - Every checkout of one repository shares a day lane. Catalogued checkouts group by shared main checkout root or matching remote URL. These links are transitive, so a remote-less worktree shares its main checkout’s lane with that checkout’s other clones. For remote URLs, scp, ssh and https forms of one host and path agree, ignoring case, user, port and a trailing `.git`. An absolute local remote keys by its path. The group prefers a non-ignored repo as its home, then a known main checkout, then a repo outside an agent's worktree folder (`.claude/worktrees`, `.codex/worktrees`), then the earliest known first-seen time, shortest root, lexicographically lowest root, and lowest id. Separate projects cloned from one template share a lane if they still use the template's origin. Turns in any other checkout of the group (git worktrees, Codex worktrees, clones) fold into the home's lane. A recorded absolute checkout root of exactly `<parent>/.claude/worktrees/<name>` also folds into the catalogued parent’s day lane (then into that parent's home) unless the parent is itself an agent worktree. The name is one segment and cannot begin with `~`. Relative paths, empty components, and `.` or `..` segments are ineligible. The fold matches the recorded spelling, including case, and accepts either separator on Windows paths. Only the recorded checkout’s ignore flag applies to its time. Evaluate rules on the recorded repo and cwd first. If no rule matches, retry folded activity with the parent’s repo id, root and working directory, using its root when the working directory is empty. Both evaluations use the recorded branch and file paths. File globs can still match paths relative to the recorded checkout. Folded turn and attention blocks carry the original `checkout_root`. Proposals use commits from the contributing checkouts. A checkout that contributes folded activity that day shares SHA markers with its parent, preferring the parent’s observation.
   - Activity under `claude-<uid>/<project-slug>/<session-uuid>` in an absolute path shares the owning Claude session’s lane, including work in git clones inside the scratchpad. Use the session’s latest non-scratch repo segment at or before the activity, or its latest repo segment if all came later, then follow that repo to its home checkout. A session that worked entirely outside git supplies its directory lane the same way. When the session is absent, match the slug against catalogued checkout roots (each non-alphanumeric character becomes `-`), using the home preference above to break ties. Folded blocks retain the recorded checkout root or, outside git, the scratch cwd.
2. **Resolve overlap across sessions (human attention).** Sweep the timeline. The `parallel_attribution` setting decides who gets overlapping time:
   - `last_prompt` (default): the session whose **latest human interaction** (`UserPromptSubmit` or `SessionStart` startup/resume) at or before time *t* is most recent.
   - `split_even`: the overlap is divided equally among the concurrent sessions' keys. Each gets `1/n` of the coverage weight in step 7.
   - `longest`: the session whose whole engaged interval is longest wins the overlap.
   
   The result is a non-overlapping Claude attention timeline, or weighted coverage for `split_even`.
3. **Subtract** `system.suspended` intervals.
4. **Meetings.** Qualifying occurrences are busy and accepted (tentative only if `count_tentative`). Excluded: all-day, declined, transparent/free. After mapping and subtracting entries and gap marks, apply `conflicts.prefer_client` (default on) to the meeting and its attributed coding attention. A client key is a billable (project, task, billable) key whose project belongs to a catalog client. A mapped key is internal if it is non-billable or has no catalog client.
   - A contest includes counted occurrences that overlap in available time. All occurrences must share a meeting key. An internal meeting needs remaining coding attention on exactly one client key. Any internal coding must match the meeting key. For a client meeting, all remaining coding must map to one internal key. Every other contest follows ordinary meeting precedence, with its original conflict range, candidates and ID. Persisted Ignores still apply.
   - With one client key and mapped internal work, a client meeting keeps its available time. An internal meeting yields the union of the client's attention intervals and keeps the rest. Concurrent client turns count each instant once, including under `split_even`. Where several internal meetings cover the same remaining instant, the first occurrence in canonical order supplies its evidence. Other keys keep the time they win on the ordinary grid. A contest touching a fragmented cell uses ordinary precedence throughout, since Give and Split can book the whole cell. A settled contest produces no multitasking card. Turning the preference off uses ordinary meeting precedence throughout.

   For ordinary overlaps with coding attention, `meeting_precedence` applies:
   - `meeting_over_claude` (default): the meeting wins the overlap. Prompting during the meeting raises no conflict: the calendar always wins, so there is nothing to decide.
   - `claude_over_meeting`: Claude attention wins the overlap. The rest of the meeting is kept. If a `UserPromptSubmit` happened **during** the meeting, raise a `multitasking` conflict.
   - `conflict`: neither wins. Overlapping cells get no proposal and are flagged `multitasking` for the user to decide.
5. **Map to projects** with rules (§6.4). Unmatched segments become `project = null` ("needs project").
6. **Respect user edits.** Subtract every non-deleted entry (all entries are pinned) and every gap mark. What the user entered always wins.
7. **Snap to the grid.** For each `grid_minutes` cell of the local day:
   - Add up the coverage per `(project, task, billable)` key.
   - The key with the most coverage wins if it covers at least `min_cell_fill × cell`.
   - Ties go to the meeting, then to the earliest-starting evidence.
   - **Cells partly covered by an entry or gap mark:** the free part of the cell is a "partial cell". It is eligible only if the free part is at least `min_cell_fill × cell` **and** the winner covers at least `min_cell_fill` of that free part. A winning partial cell's proposal edge sits on the entry or gap edge, not the grid line.
   - Proposal boundaries fall on grid lines, entry/gap-mark edges, or the exact boundaries of time settled by client precedence. Off-grid entries come from Alt-drags or an earlier grid size.
   - Changing `grid_minutes` never moves existing entries. The UI offers "Snap selected to grid" as an explicit action.
8. **Merge** adjacent cells with the same key into **proposals**. Proposals whose id is in a `proposal.dismissed` (not undismissed) are left out, and their time is a gap. So is every cell piece whose winning project is a dismissed proposal's project and that overlaps its recorded range: once later activity reshapes a dismissed proposal (new id), only the time outside the dismissed range is proposed for that project, and other projects stay proposable inside it; conflicts whose id is in a `conflict.ignored` are left out of step 10. Each proposal has a deterministic id `hash(date, start, end, key)` so UI selection is stable across regeneration, plus:
   - `evidence[]`: turn ids, meeting keys and commit shas, with the exact minutes each contributed.
   - `confidence`: `high | medium | low`.
   - `description`: from the template (§6.5).
9. **Gaps.** Cells inside `work_hours` with no proposal, entry or gap mark become gap regions.
10. **Conflicts:**
    - `multitasking`: prompting during a meeting under `claude_over_meeting` or `conflict`, or contested cells under `conflict`.
    - `overlap`: user entries overlapping each other.
    - `fragmented`: three or more keys competing inside one original grid cell, scored before client precedence splits proposal time.
    - `needs_project`.
    - `meeting_unmapped`.

**Confidence:**
- `high`: one source, average cell coverage of at least 0.8, no conflicts.
- `low`: tentative meetings, fragmentation, or `needs_project`.
- `medium`: otherwise.

**v1.1 refinement (not v1):** a `Notification(permission_prompt)` followed by a wait longer than `idle_threshold` before the next `PostToolUse` means the human was away. Subtract that wait.

### 6.2 Settings and defaults (Appendix B lists all of them)

`grid_minutes=15`, `min_cell_fill=0.34`, `lead_in=2m`, `tail_after_stop=3m`, `idle_threshold=10m`, `max_unattended_turn=30m`, `work_hours=Mon–Fri 08:00–18:00`, `parallel_attribution=last_prompt`, `meeting_precedence=meeting_over_claude`, `conflicts.prefer_client=true`, `count_tentative=true` (low confidence), `timezone=system`.

### 6.3 Day boundaries and time zones
- Store UTC instants. Compute days and cells in the configured IANA zone. DST days are 23 or 25 hours long, so cells follow wall-clock time.
- Entries that span midnight are split at midnight on creation.

### 6.4 Rules
```json
{ "id": "…", "priority": 100, "enabled": true,
  "match": { "kind": "repo|branch_regex|path_glob|calendar_title_regex|calendar_organizer|dir", "value": "…", "repo_id": "optional scope" },
  "then":  { "project_id": "…", "task_id": "…", "billable": true, "description_template": "optional" } }
```
- `match.value` by kind: `repo` = a repo id (`model.RepoIDForRoot`), not a path; `branch_regex`/`calendar_title_regex` = Go regexp; `path_glob` = slash-separated glob over touched files; `calendar_organizer` = email; `dir` = a directory (matches at or below it).
- Evaluate rules in descending priority; the first match wins. A tie at equal priority is a configuration error and is shown in the UI.
- When the user assigns a project to a block, the UI offers a "Remember this" option that creates a rule.

### 6.5 Descriptions (deterministic)
- Default template: `{repo} · {branch_ticket|branch} — {top_commit_subjects|top_paths}`.
- Ticket ids are extracted with a configurable regex (default `[A-Z][A-Z0-9]+-\d+`).
- The meeting template is `{title}`.
- No LLM-written descriptions in v1 (§1, Non-goals).

---

## 7. Evidence sources

### 7.1 Live Claude capture (spool ingester, package `internal/sources/claude`)
- Watch `spool/incoming/` with fsnotify, and also poll every 30 s because fsnotify events can be merged or dropped.
- Ingest files in ULID order. Each file becomes an `claude.hook` event (id = spool id, idempotent), with blobs.
- **Delete the file after commit.** If the daemon crashes between commit and delete, the file is re-ingested and deduplicated by id.
- A malformed file moves to `spool/quarantine/`. Count it and show it in `doctor`.
- On a new `repo_root`, emit `repo.discovered` with the remote URL, git user email and main checkout root when known. Resolve the main root from the checkout’s `.git` directory or its gitdir and `commondir` pointers. On startup, retry local catalogued roots missing this field and emit `repo.main_root_resolved` for each successful lookup.

### 7.2 Transcript backfill
- **Source:** `~/.claude/projects/<encoded-cwd>/<session-id>.jsonl`, plus `<session-id>/subagents/*.jsonl`. **Learn the real root from `transcript_path` in hook payloads**, because `CLAUDE_CONFIG_DIR` may relocate it and the daemon's environment may differ from the user's shell. Fall back to `$CLAUDE_CONFIG_DIR/projects`, then `~/.claude/projects`. *Implemented as:* roots come from the `sessions.transcript_path` column (`<root>/<encoded cwd>/<session>.jsonl`); the fallback is used only when no hook has reported a root. Roots are deduplicated case-insensitively on Windows and macOS, UNC roots are rejected, and only regular files whose real path stays inside the root are read.
- **Format is internal and changes between versions; parse defensively.** Observed fields per line: `timestamp` (ISO UTC), `type` (`user|assistant|…`), `sessionId`, `cwd`, `gitBranch`, `uuid`, `parentUuid`, `isSidechain`, `entrypoint`, `version`, `promptId` (joins the hook `prompt_id`; prefer it over the ±2 s tolerance below), `promptSource`, `turnOrigin`, `permissionMode`. Unknown lines are skipped and counted.
  - Human prompts are `type=user` with `promptSource: "typed"` / `turnOrigin: "human"`, while headless ones are `"sdk"`. Slash commands produce `user` lines with no `promptSource`.
  - Skip the non-message line types (`attachment`, `system`, `api-request*`, `cost-state`, `last-prompt`, `tools-used`, `atis-latch`, `queue-operation`, `mode`, `permission-mode`, `file-history-snapshot`, `ai-title`, `summary`, `pr-link`, `frame-link`, `custom-title`, `agent-name`, `file-history-delta`, `artifact-comment-monitor`).
  - Never ingest `session-owner` or `artifact-autoreact-ledger` (account/org UUIDs) or `api-request*` bodies: skip them undecoded.
  - The transcript directory is keyed by the session's *start* cwd. Each line's `cwd` follows `cd`.
  - Subagent files sit next to `agent-<id>.meta.json`.
- **Algorithm:**
  - Per file, store the byte offset (`backfill_offsets` table). If the file got shorter, treat it as truncated and rescan.
  - Turn `user` records with human text into synthetic `UserPromptSubmit`-equivalent interactions, and later `assistant` records into heartbeats. *Implemented as:* heartbeats are thinned to one per 30 s per prompt (plus the latest), and lines without a `promptId` (older Claude Code) are stamped with the key of the prompt before them, in file order.
  - Emit `claude.transcript_seen`.
  - The turns projection deduplicates: if hook events already cover a session's time range, transcript events only fill holes. The tolerance is ±2 s on the same `session_id`.
- **Retention:** Claude deletes transcripts after `cleanupPeriodDays` (default 30). Settings → Integrations shows the current value and offers a one-click change to 365. That action makes a backup of `~/.claude/settings.json`, edits only that key, and requires an explicit confirmation. Nothing is changed automatically.

### 7.3 Calendars (v1: no app registration; package `internal/sources/calendar`)
| Source | How |
|---|---|
| ICS URL (Google "secret address", Outlook published link, any webcal) | Poll every 10 min with `ETag`/`If-Modified-Since`. The URL is a secret: keep it in the keyring and never log it |
| Local `.ics` file | Watch with fsnotify |
| CalDAV (iCloud with an app-specific password, Fastmail, Nextcloud) | `go-webdav/caldav`: discovery via `/.well-known/caldav`, then time-range query over the window. Poll the calendar change tag; there is no `sync-collection` |

- **Window:** −21 days to +2 days. Only the past matters, plus today.
- **Diffing is window-scoped.** Only occurrences whose start falls inside the window just fetched can produce `calendar.event_removed`. Occurrences that age out of the window keep their last known state forever. Past meetings must not "disappear" from approved days.
- **Recurrence engine** (about 200 lines, owned by F1):
  - Parse with golang-ical and expand RRULE with rrule-go.
  - Apply EXDATE, including comma lists.
  - Merge RECURRENCE-ID overrides by UID + original start.
  - Treat `STATUS:CANCELLED` instances as removals.
  - All-day (DATE) and floating times are handled.
  - Clamp expansion to the window.
- **Time zones:**
  - Windows TZIDs map through a generated CLDR `windowsZones` table (`go generate`, §14).
  - Unknown custom VTIMEZONE definitions map by matching STANDARD/DAYLIGHT offsets, falling back to a fixed offset.
- **Normalized occurrence fields:** `occurrence_key`, `start`, `end`, `all_day`, `title`, `status`, `my_rsvp` (from `ATTENDEE;PARTSTAT` matched against the user's configured emails), `transparency` (`TRANSP` and `X-MICROSOFT-CDO-BUSYSTATUS`), `organizer_is_me`, `attendee_count`, `meeting_url` (regex over LOCATION/DESCRIPTION).
- **Secrets:**
  - `zalando/go-keyring`. On Windows, entries are limited to about 2.5 KB, so long secrets are split into chunks.
  - Headless Linux without Secret Service falls back to `<data>/secrets.json`, mode 0600, with a visible warning in `doctor` and Settings → Sources. An autostarted daemon cannot ask for a passphrase, so passphrase encryption is not offered.
  - On macOS, `go-keyring` shells out to `/usr/bin/security`, so the keychain item's trusted app is `security`, not our binary. Unsigned self-updates should therefore not trigger new keychain prompts. `[verify]` in F.

### 7.4 Git commits (package `internal/sources/git`)
- For each known repo, every `git_scan` (default 15 minutes) and about 2 s after a `Stop`/`StopFailure` in that repo: `git -C <root> log --all --since=<last_scan> --author=<email> --format=…`, running the git binary locally. *Implemented as:* `--exclude=refs/stash --exclude=refs/notes/* --exclude=refs/prefetch/* --all` (stash, notes and prefetch refs are not the user's commits), `--fixed-strings --regexp-ignore-case`, `-z` with a NUL-delimited format and a `/tally-commit` marker token so a subject can hold any character, and `--name-only` for the files. A malformed record is skipped and counted (shown in `doctor`).
- `<email>` comes from the `identity.emails[]` setting plus `git -C <root> config user.email`. Repeat `--author` once per address. **If no email is known, skip the repo and say why in `doctor`. Never run with an empty `--author`, which matches every author.**
- The first scan of a repo reaches back **30 days** (or to the newest stored commit minus 1 h); later scans start at the last scan minus 1 h. When a repo's email set grows (a new `identity.emails` entry), its next scan reaches back the full 30 days again, so earlier commits by the new address are found.
- Emit `git.commit_seen` (id `git:<repo>:<sha>`).
- Commits are point evidence. They do not create time on their own in v1, but they feed descriptions and confidence.

### 7.5 Sleep and suspend detection
- The daemon ticks every 30 s. If the **wall-clock** time between two ticks exceeds the tick interval by more than 2 minutes, emit `system.suspended {start: last_tick, end: now}`. Compare `time.Now().Round(0)` values, which strip the monotonic reading.
- Do not compare against Go's monotonic clock. Whether it pauses during sleep differs by OS: on Windows it may include sleep time.
- This works on all three OSes, but only while the daemon runs.

### 7.6 Codex session files (package `internal/sources/codex`; separate plan: docs/CODEX-PLAN.md)
- The `codex-sessions` service reads `<codex home>/sessions` and `archived_sessions` (`codex.home`, else `$CODEX_HOME`, else `~/.codex`), plain `.jsonl` and `.jsonl.zst`. fsnotify on today's and yesterday's folders (1 s debounce per file) plus a full rescan every 2 minutes. It needs no install step and is off while `codex.enabled` is false.
- Each relevant line becomes a `codex.rollout_seen` event (§5.3); per-file cursors live in `codex_offsets` (§5.4). Helper threads add activity to their root turn and never make turns.
- The turns, sessions and repos projectors write Codex rows with `agent = 'codex'`; the engine is agent-neutral (`Turn.Agent`, `ActivityBlock.Agent`, `Lanes.Agents`). A Codex turn end with source `rollout` nudges the git scan like a `Stop` (§7.4).
- The format is internal to Codex: unknown line and item types are skipped and counted, and the doctor warns past `codexcli.TestedVersion` (0.169.0).

---

## 8. Web UI

### 8.1 Screens (TanStack Router, hash history)
The top bar has Day, Week and Live, then a Settings gear (current on every `#/settings/*` route) and the theme switch; every other screen is a section of Settings.

| Route | Purpose |
|---|---|
| `#/day/:date` (home = today) | The timeline editor (§8.2) and review |
| `#/week/:isoWeek` | Days × projects totals, day status chips, unresolved counts; click through to a day |
| `#/live` | What is being tracked right now: open Claude and Codex sessions with an agent badge, repo, branch, turn timer, last hook event, plugin version per Claude session |
| `#/settings` | The Settings area: a side list of the sections below (`nav` "Settings"; a wrapping row above the page below `md`), plus a link to the Playground (`#/settings/playground`) in development builds. The top bar's gear opens it; `#/settings` itself redirects to `#/settings/preferences`. The sections' older top-level routes (`#/projects`, `#/rules`, `#/sources`, `#/integrations`, `#/system`) redirect, replacing the history entry, to `#/settings/<section>` (and `#/dev/playground` to `#/settings/playground`). An address under `#/settings/` that is no section says "No such section" beside the side list |
| `#/settings/preferences` | Grid, thresholds, work hours, time zone, retention, update channel |
| `#/settings/projects` | Clients, projects and tasks catalog (with `external_refs` for later). Internal non-billable work (admin, learning) is ordinary projects with `billable=false`. Archive is reversible: "Show archived" lists archived items with an Unarchive action |
| `#/settings/rules` | Rule list, priority ordering, test a rule against a past day |
| `#/settings/sources` | Calendars (add ICS, file or CalDAV; test; sync now) and repos (discovered; ignore toggle) |
| `#/settings/integrations` | Claude plugin status and actions (§11.4), transcript retention, backfill coverage; the Codex card (reader switch and status, MCP registration; CODEX-PLAN.md §3.7) |
| `#/settings/system` | Version, update available, release notes, install/rollback, data dir, DB size, backups, event log viewer (`/api/events`), `doctor` output |

### 8.2 Day timeline editor

**Layout (horizontal time axis):**
- **Header:** two rows. Date navigation, day status ("Open"/"Approved") and the "Ready for review" badge, undo, redo and help; then zoom ("8 am–5 pm" or "24 h", below), grid selector (5/6/10/15/30/60, matching Appendix B), review mode's summary (in the row's spacer), the Review toggle with its count, and buttons "Accept all suggestions", "Approve day"/"Reopen day" (one shared width) and "Export". No totals (the day summary under the timeline has the time per project) and no status line: the export's path is in its toast (15 s). The header's height, and so the timeline's top, never changes with the day's state (save, approve, reopen, review mode, export, counts) at any width from 320 to 1440 px; every item has one footprint. The summary's slot is always rendered (empty outside review mode) and reserves 8rem (`flex-[1_1_8rem] min-w-32`): enough for a short summary, little enough that row 2 stays one line from 1024 px up. Where the row lacks that room the slot wraps in every state, so review mode never re-wraps the row; it grows into any room left over and cuts the text with an ellipsis, the full text in `title`.
- **Lanes, top to bottom:**
  1. Calendar.
  2. One lane per repo or folder with Claude or Codex activity that day (worktrees folded in; Claude and Codex share a folder's lane). Its fixed-height main row shows coloured bars for stretches of agent activity and a lighter band for attention outside those stretches. Turns that overlap or touch merge into a run, split into pieces wherever the mapping of the time changes. Consecutive pieces with the same mapping (project, task and billable) then join into one bar (a span) across the pause between them when it is at most the `idle_threshold` setting (default 10 min), between any of the folder's sessions and whether or not the engine counted it, and no attention of another mapping overlaps it; or whatever its length when the lane's attention of each of the span's mappings covers it. The engine itself only bridges pauses within one session (§6.1 step 1, from `own.End − tail_after_stop` to the next prompt), and those are already attention. The span's "min active" shows the time with activity; an entry made from the span covers its pauses. The snap grid and its selector play no part, so changing the grid never joins or splits bars. Suggestions are built separately, from `grid_minutes` cells that the winning key must fill to `min_cell_fill` (§6.1 step 7), so a bar and a suggestion need not line up exactly. A change of mapping always ends a span; pieces of different mappings that touch sit flush. A span covers the whole stretch, pauses included, so it is one rounded bar with one accent edge; dragging it onto the timesheet or choosing "Create entry" in its popover creates an entry over that whole range with its mapping. Its minutes (hover, accessible name, block popover) are its active time, the time with Claude activity: its pieces plus its mappings' attention inside it, not the wall-clock span and not the engine's weighted minutes (under `split_even` the engine counts shared time at a weight) ("8:03–9:23 am · 14 turns · 52 min active"). The mapping of a stretch is the engine's: the lane's attention blocks are the time the §6.1 step 2 sweep gave each session under `parallel_attribution`, with the winner's key. Where several mappings share the time (`split_even`) the piece is shared and has no default project, so an entry created from it asks for one. Turn time that no attention block in the lane covers (a session in another folder won it, or it was suspended) goes to the most recently started turn, ties to the lower session id. A span carries every turn that overlaps one of its pieces, whatever its mapping: the span is flagged with those turns' conflicts that overlap a piece; "Remember this" uses its longest turn with the span's mapping. A span's id is its first piece's: that piece's first owning turn, and when the piece continues a run after a piece of another mapping, that piece's owner too, so turns joining later keep the id and a change of mapping mid-run drops ids rather than moving them. Commits are not drawn and are not keyboard stops: each span lists the commits made during it (the hover and accessible name count them, "3 commits"; the popover lists up to three with short SHA, subject and time; a commit at the instant two flush spans meet counts in the earlier one). An entry's evidence reads the day's commits directly, one per sha, so it lists commits of repos with no lane too. Every block's hover text names it (a span: project, branches, time, turn count, active minutes and commits). The header shows the folder's name (no path) with one glyph per agent with activity in it (a terminal for Claude, a code square for Codex), and the lane's accessible name names them ("Claude and Codex activity in acme-api"). Clicking the name opens a popover with the repository or folder path, a copy button, the remote when available, and any other checkouts folded into the row that day. It lists the day’s agents, branches, active minutes and session count. A span carries no badge or text and its name does not name the agent: `aria-roledescription` "activity", label "Activity in acme-api on main, 9:03–9:23 am, 1 turn, …" (CODEX-PLAN.md §3.7). The UI groups repo lanes by their engine-assigned root. Directory-only lanes group by project folder and retain nested checkout paths. Groups that share a name are labelled with their parent folder (`api (acme)`). A commit belongs to the lane with its repo id, the lane that recorded its checkout root, or the lane at its repo’s own folder, in that order. One sha counts once per lane, preferring the copy from outside a worktree. A commit in a folder with no Claude activity that day, in a repo tally does not know, or waiting on `/api/repos`, is in no span. Suggestions do not cite it either: a proposal's evidence only lists commits of repos that contributed turns to it (`internal/engine/proposal.go`). The engine assigns eligible worktree turns to their catalogued parent (§6.1). The timeline also groups lanes by folder for display. "Remember this" targets the turn’s directory project folder or engine-assigned repo key, and creates a broad directory rule (a root, home or above, or a folder holding a known repo, as the MCP server's create_rule judges it) disabled.
  3. Suggested: engine proposals as ghost blocks. Confidence shows as border style. No inline buttons: `A`, the context menu and the block popover offer accept and dismiss.
  4. Timesheet: solid, editable entries. Gap regions are hatched within work hours.
- A repo or folder lane with turns from both agents has a keyboard-accessible disclosure with `aria-expanded` and `aria-controls`. Opening it adds two compact rows labelled Claude and Codex below the main row. Within each main-row span, an agent's bar joins consecutive turn intervals with the same client colours across pauses up to `idle_threshold`. The bars carry no text, are `aria-hidden`, and stay outside pointer editing, tab order and arrow-key navigation. Expansion is local to the open day. The timeline grows by the height of the added rows, moving the Day summary down while the day header stays in place. A mixed activity popover shows each agent's actual turn time in hours and minutes by clipping its turn intervals to the span's active time.
- **Blocks carry no visible text** (`innerText` is empty): the accessible name, `aria-roledescription` and hover title say what a block is. State shows as shape and icon, never colour alone: a conflict's outline, hatch and warning icon; a capped span's timer icon; an entry that needs a project's dashed border and question mark; a gap mark's kind icon (shared with the gap popover's buttons, `ui/src/timeline/gapMarkIcons.ts`; "left unknown" is a dashed circle so it does not read as the needs-project question mark); a meeting that does not count's drawn strike line (`.tl-strike`). While an entry is moved or resized (pointer or keyboard grab) an `aria-hidden` readout above it shows its times (several entries moving together: "2 entries · 2:00–4:30 pm", the range they span); the create and drop ghosts keep their time text.
- **Output section:** Suggested and Timesheet are the output the user acts on; the lanes above are evidence. A "Your day" label in a gap above Suggested, a translucent entry-tinted background (`--lane`, so gridlines show through), a top and left rule and a semibold header set them apart. A lane header's content is measured: with larger text or text spacing the lane grows to fit it (header and track stay one height), and the gap grows with its label.
- **Suggested header button:** "Accept all" (accessible name "Accept all suggestions") runs the toolbar's command, `accept('all')`, with the same enabled state (`canAcceptAll`: the day is open and offers a suggestion no pending accept or dismiss consumed). In review mode it accepts exactly the suggestions the lane shows, by id ("Accept 2", "Accept 2 shown suggestions"); the toolbar's button still accepts all. It is not a tab stop: the toolbar's button and `A` cover keyboard users.
- A React Aria popover shows **block details** and anchors to the visible part of the block. The heading names the dialog and takes focus. An entry created on the timeline opens with its project picker focused and announces "Entry created. Choose its project." Dismissal returns focus to the block. When the block disappears, announce why and focus the nearest block in its lane or the lane. Approved days show read-only details. Review mode filters the timeline while the details use the full lanes for evidence.
  - Entry details include project and task, description, billable status, capped evidence, and start and end time inputs (the WCAG 2.5.7 non-drag alternative).
  - Suggestions show mapping, confidence and evidence, with Accept and Dismiss. Activity and meetings offer Create entry. Gap marks offer Remove mark.
  - "Remember this" opens a rule draft held by the day view so it survives refreshes of the block.
  - The selection popover and context menu show counts and bulk actions for selected entries and suggestions.
- The **Day summary** below the full-width timeline always shows time by project, a total row and the conflicts drawer. A 2 px rule separates it from the timeline. The table and drawer stack in narrow layouts.
- **Conflicts:** drawn with a red outline, a hatch pattern and an icon. Never colour alone. A conflicts drawer lists each conflict with resolution buttons: give the time to A, give it to B, split evenly, ignore.
- **Now line.** Today's view updates live over SSE.
- **Horizontal extent and zoom:** the track always covers the whole local day (`day.start` to `day.end`, 23–25 h). The default zoom, "8 am–5 pm", scales it so `WORKDAY` (wall clock 08:00–17:00, one constant in `ui/src/timeline/geometry.ts`) fills the visible track width less a 48 px margin at each end (`WORKDAY_MARGIN_PX`, twice the 24 px auto-scroll zones; it also keeps the right-hand off-screen count clear of the 5 pm label), and never narrower than 360 px (`MIN_WORKDAY_PX`). A day opens (`openingScroll`) with 8 am 48 px inside the left edge; on today with now outside 8–5, with now that far inside the left edge (before 8 am) or the right edge (after 5 pm); otherwise, when no block (gaps aside) touches 8–5 but some exist, at the first block. A resize keeps the time at the left edge. "24 h" fits the whole day into the width with no scrolling, down to a 35rem track (the old 44rem timeline minimum with the lane names); narrower, the same scroller scrolls it. The timeline fits any container at either zoom, so its scroller is the page's only horizontal one (the day view's timeline section does not scroll). The earlier "work hours" zoom (the work-hours window padded by an hour and widened to every block) is gone: with scrolling, 8–5 at a readable scale plus the rest a scroll away covers it. The zoom is a view choice for the open day, not remembered. The axis and lanes share one horizontal scroller (`overscroll-x-contain`, so a sideways swipe at either end does not navigate back); the lane-header column, and the corner above it, which masks the hour labels scrolled past, are `position: sticky` on top of the tracks, so gridlines, the now line, gap hatching, blocks and the output section scroll together under it. Axis labels thin against the whole track's width, so 8–5 gets a label every hour. At 8–5 a count of the blocks (gaps aside) wholly out of sight shows at each end of the axis ("‹ 2", "3 ›"); a click scrolls to the nearest. The counts are `aria-hidden` and not tab stops (the arrow keys reach every block and scroll it into view), and a press on one does not take focus, so shortcuts and a keyboard grab carry on. They are right from the first paint and re-render only when a count changes.
- **Scroll and pointer maths:** times are still read from the tracks' client rect (`timeAt(clientX, rect, view)`), which moves with the scroll, so drags, marquee, the timesheet drop, the context menu and hover titles need nothing extra; the last pointer x over the tracks is kept, so after a wheel scroll the cursor time (where S splits) is read again. Auto-scroll: a drag held within 24 px of the visible track's left or right edge scrolls (up to 16 px a frame) and re-samples the time under the still pointer, but only once the pointer has been outside both zones during that drag and has then stayed in one for 250 ms; with the 48 px margin, a drag to 8 am or 5 pm never scrolls, unless the visible track is under about 456 px (the 360 px minimum workday plus both margins), when the workday no longer fits. Only those keyboard moves set a follow flag that reveals the focused block on its next range change, so a range changed by anything else (a live span growing, an edit from the CLI or MCP) never pulls the track back. The visible track is clipped to any scrolling ancestor and the viewport. Keyboard focus (arrows, Tab, Home/End, a command) scrolls the block into sight, its start first when it is wider than the visible track, and a keyboard move (grab and arrows, arrows on several selected entries, G) keeps the focused block in sight; a click scrolls only a block wholly out of sight; a single block selected from outside the timeline scrolls in when out of sight. The keyboard context menu and both kinds of popover anchor to the part of their block in sight. Scrolling the timeline closes the block popover and leaves the scroll position where the user set it. The scroller's `scroll-padding-left` is the header column's width, so native focus scrolling keeps clear of it.

**Pointer interactions** (one custom state machine using `setPointerCapture`):

| Gesture | Result |
|---|---|
| Click a block | Select it and open details. A second click on the same block closes them |
| Drag a timesheet block | Move it; snaps to the grid. Hold **Alt** for 1-minute precision |
| Drag a block edge | Resize it (snapped) |
| Click-drag on an empty part of the timesheet lane | Create an entry and open the project picker |
| Drag an evidence block (calendar, activity or suggestion) onto the timesheet lane | Create an entry from it, with its mapped project |
| Click a gap | Quick-fill popover: recent projects; break; personal; non-billable; leave unknown |
| Shift-click or marquee | Multi-select; then arrow keys shift all selected blocks by one grid step |
| Context menu | Per-block actions, or count-aware actions for the selection |

An outside pointerdown closes details while the same press can start a drag. Only a press that ends as a click activates the block. Synthesized clicks also activate blocks.

**Keyboard** (React Aria `useKeyboard`; `aria-keyshortcuts`; `?` opens a help dialog):
- **Navigation:** each lane is a `role="group"` with a label and one tab stop. ←/→ move between blocks, ↑/↓ between lanes.
- **Editing:**
  - Enter and Space open details. On a block among several selected, they open the selection’s details. Esc dismisses details and returns focus to the block. Esc with the popover closed clears the selection.
  - Shift+Space toggles the focused block in the selection. Shift+F10 opens the context menu.
  - Shift+Enter grabs an entry. Then ←/→ move it one grid step, Shift+←/→ resize its end, Alt+←/→ resize its start. Enter commits and Esc cancels.
  - `S` splits at the midpoint or at the cursor time. `M` merges with the next entry. `D` duplicates, `Del` deletes or dismisses, `N` adds an entry, and `A` accepts selected suggestions.
  - Ctrl/Cmd+Z undoes; Ctrl/Cmd+Shift+Z redoes.
  - `G` snaps the selected blocks to the current grid.
- Each block has a role description and a full label such as "acme-api, 9:00–10:15, overlaps Standup". Blocks that open details expose `aria-haspopup="dialog"` and their open state through `aria-expanded`.
- **Announcements:** results are announced in a polite live region.

**Client-side model:**
- The UI computes snapping, splits and merges locally with `ui/src/lib/intervals.ts`, which passes the shared vectors, for instant feedback.
- It then sends the command to the API with `expected_version`. On 409 it refetches the day and shows a toast.
- Undo sends `POST /api/undo {correlation_id}`, and the server appends compensating events. Redo sends `POST /api/redo {correlation_id}`, and the server re-applies them. The UI keeps the undo/redo stack of correlation ids per tab.

### 8.3 End-of-day review
- At `review_time` (default 17:30 local), the daemon marks the day "ready for review": an in-app badge, plus an optional desktop notification. **Implemented as:** the badge only ("Ready for review" in the day header, the week view and the nav). The L3 desktop notification was evaluated and **deferred to Phase 6**: a clean version needs a `notifications.review` setting (a contract change), a service that wakes at `review_time`, and per-OS notifiers.
- Review mode filters the day view to unresolved items (gaps, conflicts, `needs_project`, low-confidence suggestions). Its summary (`reviewSummary` in `ui/src/timeline/review.ts`: "3 gaps and 2 conflicts left", "Nothing left to resolve: ready to approve" or "This day is approved"; no "Review mode" prefix, since the pressed toggle says so) is a `role="status"` line in the header's second row; the header's own "Approve day" approves (there is no separate "Approve anyway"), and the Review toggle leaves the mode. The summary always has at least 8rem (128 px) to itself, at any width from 320 px; the toggle's label carries the count too.
- **One definition of "unresolved":** `daymodel.Unresolved(dm)` in `internal/app/daymodel` = gaps + conflicts (`needs_project` included) + the day's own entries without a project + low-confidence proposals. The week view's `unresolved` count calls it, and review mode mirrors it in `ui/src/timeline/review.ts`.

### 8.4 Look and feel
- Dense, calm and keyboard-first.
- Light and dark themes through CSS tokens.
- All fonts and assets are bundled. CSP is `default-src 'self'`.

---

## 9. API (huma, OpenAPI 3.1; contract C4)

The API is code-first. `tally openapi > api/openapi.yaml` generates the spec, and `openapi-typescript` generates `ui/src/api/schema.d.ts`. Both are committed. CI fails on drift.

| Method and path | Purpose |
|---|---|
| `GET /api/days/{date}` | `DayModel`: lanes, proposals, entries (with versions), gaps, conflicts, totals, status, settings snapshot |
| `POST /api/entries` · `PATCH /api/entries/{id}` · `DELETE /api/entries/{id}` · `POST /api/entries/delete` | Create, patch, delete (`expected_version` in body or `If-Match`); batched delete (`entry_ids[]` + `expected_versions`, one correlation id). PATCH `project_id`/`task_id`: absent = unchanged, `null` = clear |
| `POST /api/entries/{id}/split` · `POST /api/entries/merge` · `POST /api/entries/shift` · `POST /api/entries/snap` | Split, merge, bulk shift, snap to grid (multi-entry: `expected_versions{id: v}`) |
| `POST /api/days/{date}/accept` | Accept proposals (`proposal_ids[]` or `all`, plus `inputs_hash`; a stale hash returns 409); one correlation id |
| `POST /api/days/{date}/dismiss` · `/undismiss` | Dismiss or restore proposals (`proposal_ids[]`) |
| `POST /api/days/{date}/conflicts/{id}/ignore` · `/unignore` | Ignore or restore a conflict |
| `POST /api/days/{date}/conflicts/{id}/resolve` | Resolve a conflict in one command (one undo step) with `{resolution: "give" \| "split_even", entry_id \| candidate_id \| candidate_ids}`. For candidates, the legacy selector `key` with optional `rule_id` must match exactly one candidate when `candidate_id` is omitted. For candidate splits, send the displayed `candidate_ids` to guard against changes. Omitting them splits among the current parties. A missing conflict returns 409 `conflict_gone`. A missing selected party or a mismatch with supplied `candidate_ids` returns 409 `party_gone`. Refetch the day on 409. An ambiguous legacy selector or a conflict with no parties returns 422. An approved day returns 423 |
| `POST /api/days/{date}/approve` · `/reopen` | Day status (approve sends the reviewed `entries_hash`; 409 if stale). Entry commands on approved days return 423 |
| `POST /api/gaps` · `DELETE /api/gaps/{gap_id}` | Mark or unmark gaps |
| `POST /api/undo` · `POST /api/redo` | Undo or redo by `correlation_id` |
| `GET /api/weeks/{isoWeek}` | Week totals |
| CRUD `/api/clients`, `/api/projects`, `/api/tasks`, `/api/rules` | Catalog and rules: list, create, get, `PATCH` (absent fields unchanged; a present `external_refs` replaces the map, `{}` clears), `DELETE` (archives; rules are deleted); `POST /api/clients/{id}/unarchive` (and the same for projects and tasks) reverses an archive (204; a no-op when active; 409 when an active item took the code meanwhile; CCR MCP-2). `PATCH` takes an optional `expected_version` (body) or `If-Match` (409 on a mismatch); `GET` and `PATCH` return the version as `ETag`. `POST /api/rules/{id}/test?date=` |
| `GET /api/live` | Open sessions and current turns |
| `GET/PUT /api/settings` | Settings. `PUT` takes a **partial** document: only the keys present change, `null` resets a key to its default, work hours merge by weekday; unknown keys and invalid results are a 422 listing every problem |
| `GET/POST /api/calendars`, `POST /api/calendars/{id}/sync`, `POST /api/calendars/test`, `PATCH`/`DELETE /api/calendars/{id}` | Calendar sources (PATCH renames or replaces `approved_hosts`; DELETE emits `calendar.source_removed`) |
| `GET /api/repos`, `PATCH /api/repos/{id}` | Repos (ignore toggle, emits `repo.updated`) |
| `GET /api/integrations/claude`, `POST …/install` · `…/repair` · `…/uninstall` · `…/retention` | §11 |
| `GET /api/integrations/codex`, `POST /api/integrations/codex/mcp` | The Codex reader's status and the MCP registration in Codex (`{action: register\|unregister, replace?}`; 409 `codex_mcp_foreign`, 424 `codex_cli_missing` or `codex_action_failed`). The reader's switch is `codex.enabled` through `PUT /api/settings` (CODEX-PLAN.md §3.6) |
| `GET /api/system`, `POST /api/system/update/check` · `…/apply` · `…/rollback` | §12 |
| `GET /api/system/doctor` | The doctor report, run inside the daemon (Settings → System shows it) |
| `POST /api/system/rebuild` · `POST /api/system/purge` · `POST /api/system/backup` | Rebuild projections (404 unknown projection, 409 while one runs), purge blobs (`before` is a required RFC 3339 instant; an empty `kind` means every text kind), take a backup now (`backups/manual-<ts>.db`) |
| `GET /api/events?after_seq=&limit=` | Audit log viewer |
| `POST /api/export` | `{from, to, format: csv|json}` → file in `exports/` (approved days only); the result carries the file's text in `content`. Durations are exported as stored, with no extra rounding; the grid already governs them |
| `GET /api/stream` (SSE) | Events: `day.changed {date}`, `days.changed {at}` (every day and week query is stale: settings, rule, catalog and repo changes), `live.changed`, `integration.changed`, `update.status`, `toast`; carries `Last-Event-ID` = seq |

**Layout (C4).** `internal/api/register.go` calls one `Register(api, deps)` per slice: `days/` (H: day model, entry commands, gaps, dismiss/ignore, undo/redo), `catalog/` (I: approve/reopen, weeks, catalog, rules, export), `system/` (J: integrations, system, settings, events), `sources/` (K: calendars, repos), `live/` (H0 + D: live and SSE). Shared types are in `apitypes/`. Each slice adds fields only to its own `Deps`. Spec `info.version` is the API contract version (`1`), the docs UI is off (CDN), arrays are never null (`huma.DefaultArrayNullable = false`; handlers return empty slices).

**Phase 3 wiring.** The composition root is `internal/app/compose`; the read side shared by the handlers is `internal/app/daymodel` (`Builder.Day`, `Builder.Snapshot`, `Builder.Live`; engine inputs from the projections, DayModels cached by `engine.InputsHash`, which hashes the settings without `mcp`, so toggling MCP leaves every day's hash alone). `GET /api/days/{date}` returns **409** with a problem detail when `timezone` is `system` and the system zone has no IANA name (`engine.ErrSystemZoneUnknown`). The SSE bridge (`compose.Bridge`, fed by the store's `OnAppend`) sends `day.changed` for every local date an event affects (the day padded by `idle_threshold`; settings, rules, catalog and repo changes refresh the recently served days), `live.changed` for hook events, `integration.changed` for `integration.*`, and `update.status` from the update service. `POST /api/system/update/check|apply|rollback` are wired to `update.Service` (409 when busy, nothing to apply, or no previous binary).

**Phase 4 H (day commands).** `internal/commands/day` runs every day command inside one `store.Command` (validation, the 423 lock and accept's `inputs_hash` check are atomic with the append); `internal/api/days` maps its errors: 422 (invalid, with the field as the detail location), 404, 409 (one detail per stale entry at `body.expected_versions.<id>` with the current version as value; `reason` for a stale `inputs_hash`; `stream` for a superseded undo), 423 (detail location `date`). Additive contract changes (pre-approved): `POST /api/entries/delete`, nullable PATCH ids, and `CommandResult.days[]` (`{date, inputs_hash, entries_hash}` of each changed day after the command, so the next accept or approve is not stale). Every 409 carries a `reason` detail; the UI drops an undo step on any permanent refusal and keeps it only on 423 or a network error. A patch that keeps the range keeps the entry's date and re-checks only the references it changes; snap never leaves the entry's day; `expected_version` disagreeing with `If-Match` is 400; create takes only origin `user`. Merge keeps the earliest-starting entry. Snap moves both edges to the nearest line (at least one step). Patches and shifts may not cross local midnight (422); creates are split there. Dismiss/undismiss, gap mark/unmark and every entry command are locked on approved days; conflict ignore/unignore is not. A command that changes nothing appends nothing and returns an empty `correlation_id`. **Undo/redo**: the events of the target correlation id are compensated per stream (`undo.applied`/`redo.applied` marker, then `entry.deleted`/`entry.restored`/`entry.updated` back to the earlier fields, or the inverse day event), under a new correlation id whose `causation_id` is the target; only the fields the action changed are touched. It is refused with 409 when already undone / not undone, or when a later change that is not undone altered those fields (so undoing in reverse order works). Migration `00005_h_undo_index` indexes `correlation_id` and `causation_id`.

**Phase 4 I, J, K, L (implemented as).**
- **I (catalog, week, approve, export).** `entries_hash` is the digest (sha256 over the sorted `id:version`; `""` for none) of the entries **whose `date` is that day**, exposed on every DayModel (`daymodel.EntriesHash`); approve compares it inside the command and returns 409 when stale or already approved, and 422 for a date after today in the settings zone. Rule priority 0 means the default for the kind: 100 (activity) or 110 (meeting title/organizer). An identical rule (same match and priority) is a 409; other equal priorities are allowed and reported (`ties`). Export writes one file per request to `<data>/exports/tally-<from>_<to>-<UTC time>.csv|json` (mode 0600), skips non-approved days (`skipped` lists those with entries), is idempotent (an earlier export that covers every requested day and still exists is returned with `reused: true`), and refuses a range over 366 days.
- **J (system).** Integration actions are a 424 problem with `code` `claude_cli_missing` or `claude_action_failed` and the commands to run by hand in `errors[]`; retention needs `confirm: true` and only raises `cleanupPeriodDays`. `GET /api/system/doctor` is an addition to the table above. `tally claude status|install|repair|uninstall` always run in the caller's environment (its PATH and `CLAUDE_CONFIG_DIR`); `update`, `rebuild` and `purge` go through the daemon when it is healthy.
- **K (sources).** Calendar test fetches through `egress` with exactly the source's rules and reports only the first refused redirect hop in `hosts_needing_approval`; nothing is sent to an unapproved host. `allow_private` (add, test, `PATCH`; §10.6) is per source.
- **L (conflicts).** `POST /api/days/{date}/conflicts/{id}/resolve` runs in one `store.Command`: the day lock, the conflict lookup in the in-transaction DayModel and every event, so a resolution is one undo step. An overlap gives A (B is trimmed, cut in two, or deleted) or splits evenly; a conflict with candidates (multitasking, fragmented, rule ties) turns the time no entry or gap mark covers into entries with the candidate's key. Identify overlap parties by `entry_id` and claims by their stable `candidate_id` from the DayModel.

**MCP (CCR MCP-1, MCP-2; MCP-PLAN.md).** `tally mcp` is a client of this API, not a new surface: its 25 tools wrap existing operations (and the `unarchive*` operations MCP-2 added). Header `X-Tally-Actor` (`mcp` or `cli`; anything else is a 400) sets the event actor, and is honoured only with the bearer token; a cookie request is always `user`. The setting `mcp.enabled` is read by the server before each tool call. The MCP layer wraps none of `listEvents`, `stream`, `exportEvents`, `runDoctor`, settings, calendars, integrations, updates, purge, rebuild, backup or rule delete.

**Endpoints outside the OpenAPI spec** (WP D; plain mux handlers, CLI-facing): `GET /auth?code=` (one-time code → session cookie), `POST /auth/code` and `POST /auth/sign-out-all` (bearer only; the latter rotates `session.key`), `GET /control/health`, `POST /control/stop` and `GET /control/diagnostics` (bearer only; the last serves the daemon's ingester totals and projector skip counters to `tally doctor`).

**Rules for the API:**
- Writes are REST. On an SSE event, the UI calls `invalidateQueries`.
- Use one `EventSource` per tab. Plain HTTP/1.1 on loopback allows only 6 connections per origin.
- Authentication is covered in §10.5.

---

## 10. Daemon runtime

### 10.1 Data directory layout
`<data>` is `xdg.DataHome/tally`. That is `~/Library/Application Support/tally` on macOS, `~/.local/share/tally` on Linux and `%LOCALAPPDATA%\tally` on Windows. Override with `--data-dir` or `TALLY_DATA_DIR`.

```
<data>/
  bin/tally[.exe]                 installed binary (self-update target)
  bin/tally.prev[.exe]            previous binary kept for rollback (go-selfupdate OldSavePath)
  auth.token                      256-bit per-install secret, 0600, stable across restarts and updates
  update-state.json               start attempts since last update (rollback logic)
  tally.db, tally.db-wal, -shm
  backups/                        daily + pre-update snapshots
  spool/{tmp,incoming,quarantine}/
  claude-marketplace/             generated local marketplace (§11)
  exports/
  logs/daemon.log, logs/hook-errors.log   (size-rotated)
  daemon.lock                     flock / LockFileEx (held by daemon)
  daemon.json                     {pid, port, version, started_at}, 0600, write-temp-then-rename (no secrets)
```
`daemon.json` is a **separate file** from the lock. Windows locks are mandatory, so other processes cannot read a locked file.

### 10.2 Single instance and discovery
- On start: `TryLock(daemon.lock)`. If it fails, another daemon owns the lock, so exit 0 with a message. Exit 0 means "don't restart" to the service managers, configured as in §10.3.
- Bind `127.0.0.1:<preferred_port>` (default 47615; `--port` / `TALLY_PORT` override). If that fails, bind `127.0.0.1:0`. Write the chosen port to `daemon.json`.
- **Tests always use port 0 and a temporary `--data-dir`.** Each worktree's `task dev` reads `TALLY_PORT` and `VITE_PORT`, so parallel agents never collide.
- CLI commands read `daemon.json` (port) and `auth.token` (secret) to talk to the daemon.

### 10.3 Autostart per OS (`tally install` / `tally uninstall`)
| OS | Mechanism | Notes |
|---|---|---|
| macOS | kardianos/service `UserService: true` → `~/Library/LaunchAgents/<label>.plist`, `RunAtLoad` | Supply our own plist through kardianos' `LaunchdConfig` template option `[verify]`, with `KeepAlive = {SuccessfulExit = false}`. Then exit 0 (lock lost, clean stop) is not restarted, and exit 75 (after update) or a crash is |
| Linux | kardianos/service `UserService: true` → `systemctl --user` | Supply our own unit through the `SystemdScript` option `[verify]`, with `Restart=on-failure`, `RestartSec=2`, `SuccessExitStatus=0`. Don't rely on kardianos defaults. Warn that the service stops at logout unless `loginctl enable-linger` is set. Without systemd, fall back to `~/.config/autostart/tally.desktop` |
| Windows | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` value (no admin) | No crash restart, so the hook's lazy spawn on `SessionStart` covers it. kardianos uses the Service Control Manager on Windows, which needs admin: **do not use it there** |

The launchd and systemd registrations set `TALLY_SUPERVISOR=launchd|systemd`; the daemon reads it (`update.Supervised()`) to choose between exiting 75 after an update (the manager restarts it) and the unsupervised takeover (§12.3).

What `tally install` does:
1. Copies itself to `<data>/bin/`.
2. **Puts the installed copy on PATH** so the user never keeps running the downloaded copy, which never self-updates:
   - Windows: add `<data>\bin` to the user `Path` in `HKCU\Environment`, then broadcast `WM_SETTINGCHANGE`.
   - macOS/Linux: symlink `~/.local/bin/tally` → `<data>/bin/tally` if `~/.local/bin` is on PATH. Otherwise print the one line to add. Never edit shell profiles.
   - Every CLI command warns when it isn't running from `<data>/bin`.
3. Registers autostart and starts the daemon.
4. Renders the Claude plugin.
5. Asks before installing the plugin into Claude Code (`--claude` or `--no-claude` for non-interactive use).
6. Prints the UI URL and runs `tally open`.

`tally uninstall [--purge-data]` reverses each step. The Claude plugin is uninstalled **first**, so hooks never point at a missing binary. On Windows a running exe cannot delete itself, so `--purge-data` schedules removal after exit with a detached `cmd /c` that waits a few seconds and then deletes `<data>`.

### 10.4 Lifecycle commands
`tally daemon` (foreground; what service managers run), `tally start|stop|restart|status`, `tally open`, `tally doctor` (checks everything in §11.4 plus DB integrity, spool backlog, quarantine count, clock and time zone, egress config; `--bundle` writes a local zip and never uploads it).

### 10.5 Localhost security
- Bind the literal `127.0.0.1`, never `0.0.0.0`.
- **Host header allowlist:** only `127.0.0.1:<port>` and `localhost:<port>`, otherwise 421/403. This blocks DNS rebinding.
- Wrap all handlers in `http.NewCrossOriginProtection()`. In dev mode, `AddTrustedOrigin("http://localhost:<VITE_PORT>")` and also allow `localhost:<VITE_PORT>` as a Host. The Vite proxy is configured with `changeOrigin: true`, so it forwards `Host: 127.0.0.1:<port>`.
- Requests to `localhost:<port>` are redirected to `127.0.0.1:<port>`. Cookies are per host, so this gives one canonical origin.
- **Authentication:**
  - The 256-bit token lives in `auth.token`. It is created at install and stays the same across restarts and updates. CLI requests use `Authorization: Bearer <token>`.
  - Browser: `tally open` gets a one-time code from the daemon (valid 60 seconds) and opens `GET /auth?code=…`. The daemon sets an `HttpOnly; SameSite=Strict` cookie, an HMAC keyed by a separate, rotatable `session.key` (0600; `tally open --sign-out-all` rotates it), valid 7 days, and redirects to `/`. **Implemented as:** the cookie slides: each authenticated use extends it, and a session unused for 7 days expires.
  - Because the cookie survives restarts, updates and bookmarks (on the preferred port), users rarely need `tally open` again.
  - Any unauthenticated UI request gets a small static page that says "Run `tally open`" and explains why.
- **`X-Tally-Actor`** (MCP-1): honoured only after the bearer token is accepted; ignored on cookie requests, so a browser cannot claim another actor.
- No CORS headers. Strict CSP. `X-Frame-Options: DENY`.

### 10.6 Egress allowlist
- Every outbound HTTP request goes through `runtime/egress` (contract C6).
- **Allow rules are per source.** Each calendar source and the update source registers its own host patterns, exact or `*.suffix`.
- **https only**, except for loopback hosts (127.0.0.0/8, `::1`, `localhost`), on every request and every redirect; a redirect from https to http is refused even on the same host. Refusals are `*egress.BlockedError{Host, Source, Reason}` wrapping `egress.ErrBlocked`.
- The client's `Transport` and `CheckRedirect` both enforce them, so redirects are checked too. Examples:
  - The GitHub update source needs `github.com`, `api.github.com` and the release-asset CDN hosts (`*.githubusercontent.com`; exact hosts `[verify]` in G).
  - iCloud CalDAV needs `caldav.icloud.com` plus `*.icloud.com` for the per-account `pNN-caldav` hosts returned by discovery.
  - ICS URLs allow their own host plus any redirect target the user approves the first time in the Sources UI.
  - Every followed redirect drops the `Referer` header, and a redirect to another host also drops `Authorization` and `Cookie`.
- The update check sends a plain GET with `User-Agent: tally/<version>` and no machine identifiers.
- The dialer resolves names itself and refuses link-local, unspecified and multicast addresses, and loopback for a non-loopback name. Private (RFC 1918, ULA) addresses are allowed only for IP-literal or `.local`/`.lan` rule hosts, or when the rule sets `AllowRule.AllowPrivate` (a self-hosted CalDAV server on a normal DNS name). *Implemented as:* Settings → Sources has a per-source switch, "Allow a private (LAN) address" (`allow_private` on the calendar source), that sets `AllowPrivate` on **that source's own host rule only**. Approved redirect hosts and the `*.icloud.com` wildcard never get it. Environment proxies are ignored.
- A unit test asserts that the transport rejects any other host.

### 10.7 Logging
- `log/slog`, JSON format, size-rotated, 5 × 5 MB.
- Never log calendar URLs, tokens, prompt text or commands. A redaction helper enforces this and is tested.

---

## 11. Claude plugin: install and version tracking

### 11.1 Generated local marketplace
The template is embedded in the binary (`internal/claudeplugin/template/`, Go `text/template`). It is rendered atomically (temp directory, then rename) on every daemon start and after every update:
```
<data>/claude-marketplace/
  .claude-plugin/marketplace.json   {"name":"tally-local","owner":{"name":"tally"},
                                     "description":"Local time-tracking capture (generated; do not edit)",
                                     "plugins":[{"name":"tally","source":"./plugins/tally"}]}
  plugins/tally/.claude-plugin/plugin.json   {"name":"tally","version":"<daemon version>",
                                              "description":"Local time-tracking capture (generated; do not edit)",
                                              "author":{"name":"tally"}}
  plugins/tally/hooks/hooks.json             (§4.1, absolute binary path + --data-dir + --plugin-version)
  plugins/tally/.mcp.json                    only while mcp.enabled is on: {"mcpServers":{"tally":{"command":"<data>/bin/tally",
                                              "args":["mcp","--data-dir","<data>"]}}} (MCP-PLAN.md §3)
  plugins/tally/README.md
```
- `claude plugin init` makes a skills-directory plugin, **not** a marketplace plugin, so it is not used.
- **`.mcp.json` (MCP-PLAN.md §3):** `MCPCommand(dataDir, exe)` beside `HookCommand` gives `<data>/bin/tally[.exe]`, or the absolute invoked exe before install, and never `tally-hook`. `RenderConfig.MCP` is tri-state: on renders the file, off leaves it out (`removeStale` deletes an old one), unknown keeps what is on disk (a CLI render with no running daemon cannot read the setting). The daemon re-renders when `settings.changed` touches `mcp.enabled`, under `claude-plugin.lock`; `tally install` holds the same lock around its plugin render and install, and `tally claude install|repair|uninstall` and the UI's plugin actions wait up to 2 s for it. `.mcp.json` is swapped in before `plugin.json`. Claude Code registers the server as `plugin:tally:tally`, with tools named `mcp__plugin_tally_tally__<tool>`.
- The rendered output is validated with `claude plugin validate <dir> --strict` in tests. That test is skipped when the `claude` CLI is absent.
- C0 (2.1.317): relative-path plugins in a directory marketplace **load in place**. Install copies the plugin into `~/.claude/plugins/cache/<mkt>/<plugin>/<version>/`, but sessions load the folder (`CLAUDE_PLUGIN_ROOT` = folder). A re-render, including a version bump, takes effect at the next session start with no CLI call. There is no fallback: if the folder is missing at session start, the plugin fails with `cache-miss` and no hooks run, so render without ever removing the live folder.
- Optionally run `claude plugin update tally@tally-local -s user -y --json` after a version bump, only so that `plugin list` shows the new `version`.
- `author` in plugin.json and a top-level `description` in marketplace.json are both required for `validate --strict`. `--strict` does not catch unknown hook keys, so the render test also schema-checks `hooks.json` itself.
- The "observed" signal in §11.3 shows the truth.

### 11.2 Install, upgrade, uninstall
```bash
claude plugin marketplace add "<data>/claude-marketplace" --scope user
claude plugin install tally@tally-local --scope user -y --json
# status
claude plugin list --json            # find id "tally@tally-local": version, scope, enabled, installPath, errors
claude plugin marketplace list --json
# uninstall
claude plugin uninstall tally@tally-local -s user -y --json
claude plugin marketplace remove tally-local --scope user
```
- **Discovery:** look for `claude` on `PATH` (`claude.exe` on Windows) and capture `claude --version`.
- **Fallback when the CLI is missing:** the UI shows the exact commands to run, and the user can click "Re-check".
- **Ownership:** the daemon never edits `~/.claude/settings.json` for plugin installs. It always goes through the CLI. The only direct edit is the opt-in retention change in §7.2. (`marketplace add` and `install` write `extraKnownMarketplaces` and `enabledPlugins` into `~/.claude/settings.json` themselves, "declared in user settings". That is consistent with this rule, because the CLI does it.)
- **Uninstall residue (C0):** uninstall leaves empty `{}` keys in settings and the cache directories. The Uninstall action tells the user that the cache directories remain, or tally may delete `~/.claude/plugins/cache/tally-local/` itself.

### 11.3 Version tracking (three independent signals)
1. **Rendered:** the plugin version on disk equals the daemon version (`integration.claude_plugin_rendered`).
2. **Installed:** `claude plugin list --json` reports the version, enabled flag and errors. It is checked at startup, every 30 minutes and on demand. "Installed" means `folderVersion` (the version actually loaded) and `readFromFolder` (it must equal `<data>/claude-marketplace/plugins/tally`). `version` is only the last install or update. Health is degraded when `errors` or `errorDetails` are present.
3. **Observed:** every spool record carries `hook_version` and `plugin_version`. Per session, the latest observed `plugin_version` shows which sessions still run an older plugin. They pick up the new one when they next start.

### 11.4 Integrations page and `tally claude status --json`
```json
{
  "claude_cli": {"found": true, "path": "/opt/homebrew/bin/claude", "version": "2.1.290"},
  "marketplace_registered": true,
  "plugin": {"installed": true, "enabled": true, "scope": "user", "version": "0.3.0",
             "folder_version": "0.3.0", "read_from_folder": "/Users/me/Library/Application Support/tally/claude-marketplace/plugins/tally",
             "errors": [], "error_details": []},
  "rendered_version": "0.3.0", "daemon_version": "0.3.0",
  "last_event": {"at": "2026-11-02T21:40:11Z", "plugin_version": "0.3.0", "session_id": "…"},
  "stale_sessions": [{"session_id": "…", "plugin_version": "0.2.4", "last_seen": "…"}],
  "policy_blockers": [],
  "transcripts": {"root": "/Users/me/.claude/projects", "cleanup_period_days": 30, "oldest_available": "2026-10-03"},
  "health": "ok | degraded | broken", "advice": ["…"]
}
```
- `errors` items are strings; `error_details` (from Claude's `errorDetails`) items are objects such as `{type: "marketplace-load-failed", marketplace}`.
- **Policy checks (read-only):** the managed settings files for each OS (Appendix A.1) and user settings, for `allowManagedHooksOnly`, `disableAllHooks`, `strictPluginOnlyCustomization`, `strictKnownMarketplaces`, `blockedMarketplaces`, and `enabledPlugins["tally@tally-local"] == false`.
- **Actions:** Install, Repair (re-render, re-add the marketplace, reinstall, enable), Uninstall, and Set transcript retention.

---

## 12. Self-update and releases

### 12.1 Update source and check
- **Setting `update.source`:** `github://<owner>/<repo>` | `https://host/path/` (GoReleaser HTTP layout) | `file:///abs/dir` | `off`.
- **Default:** baked in at build time as `DefaultSource` (§12.5). **Decision for v0.1.0: the repository is private, so the default is `off`** and nothing contacts GitHub or any other host until a source is set. Users update by downloading an archive and running `tally update --from-file <archive>` (verified). Dev and snapshot builds are always `off`. Updates are turned on later through the `TALLY_UPDATE_SOURCE` repository variable (`docs/RELEASING.md`, "Turning updates on").
- **Channel:** `stable | beta`.
- **Check timing:** every 24 h with jitter, and on demand. The check only reads release metadata.

### 12.2 Verification
- Releases publish `checksums.txt` and `checksums.txt.minisig`.
- The binary embeds one or more trusted minisign public keys, so keys can be rotated.
- A custom `go-selfupdate` `Validator` checks the minisign signature over `checksums.txt`, then the SHA-256 of the archive. **Unsigned or mismatched updates are refused.**

**Signing key:**
- **Phase 0 generates a development key pair** with the reference `minisign` CLI (Homebrew, apt, Scoop):
  `minisign -G -W -p release/minisign.pub -s ~/.config/tally-release/minisign.key`
  - `-W` leaves the secret key without a password so CI can sign unattended. `[verify]` the flag on the installed version.
  - Commit only `release/minisign.pub`. The secret key **never** goes in the repo, a handoff report or a log. The Phase 0 handoff states where the file is, not what it contains.
  - When the repo exists, the secret key becomes the Actions secret `MINISIGN_SECRET_KEY` (§12.5).
- The public key is embedded in the trusted-key list at build time (§12.4).
- **Rotation:** generate a new pair, ship one release that trusts **both** keys and is signed with the old one, then sign later releases with the new key only. Do this before the first release to other people if the development key is not kept.

### 12.3 Apply, restart, rollback
1. **Replace the binary.** `go-selfupdate` replaces `<data>/bin/tally` **by rename**, never by overwriting in place, with `OldSavePath = <data>/bin/tally.prev`. Without `OldSavePath`, the old binary is deleted and rollback is impossible. On macOS, a fresh file renamed into place avoids code-signature "killed 9" crashes.
2. **Record the switch.** Write `update-state.json {from, to, attempts: 0, started_at}`.
3. **Restart and confirm health.** The new process starts, backs up if migrations are pending (§5.5), migrates, re-renders the plugin, emits `system.updated` and `system.migrated`, and writes `update-ok` to `update-state.json` after 30 s of health.
   - **Supervised (macOS launchd, Linux systemd):** exit 75 and the service manager relaunches. Each start increments `attempts`. If `attempts ≥ 3` without `update-ok`, the starting process rolls back (step 4) instead of running.
   - **Unsupervised (Windows Run key, lazily spawned daemons):** the old process supervises:
     1. Release the lock and spawn `<data>/bin/tally daemon --takeover <oldpid>`.
     2. Wait up to 90 s for `update-ok`.
     3. On success, exit.
     4. On failure, kill the new process and roll back (step 4).
4. **Rollback.** It must not lose data:
   1. If the current DB opens, export every event with `seq` greater than the pre-migration backup's maximum seq to `backups/rollback-<ts>.jsonl`.
   2. Swap `tally.prev` back into place and restore the pre-migration DB.
   3. Re-append the exported events. Same ids, so this is idempotent. Projectors skip unknown types (§5.2).
   4. Emit `system.updated {rolled_back: true}`.
   **Implemented as:** the rollback window is 7 days: the API and the UI refuse a rollback after that, and `tally.prev` is pruned. A manual rollback does not skip the version it rolled back from.
5. **Downgrade guard:** if the DB schema version is newer than the binary supports, refuse to start and offer to restore the matching `pre-migrate` backup with the same event re-append.
6. Only the daemon self-updates. The hook never does network or update work.
7. `tally update check|apply|rollback` and `tally update --from-file <archive>` (offline; still verified).

### 12.4 Release pipeline (GoReleaser)
- **Targets:** `CGO_ENABLED=0`, darwin/{amd64,arm64}, linux/{amd64,arm64}, windows/{amd64,arm64}.
- **Packaging:** tar.gz or zip archives, `checksums.txt`, and a `signs:` step running minisign over the checksums (`artifacts: checksum`). The step reads the secret key path from `MINISIGN_KEY_FILE`; in CI the workflow writes the `MINISIGN_SECRET_KEY` secret to a temp file first.
- **Build steps:** `before.hooks` runs `task gen:check build:ui`. `ldflags` inject version, commit, date, `DefaultSource` (§12.5) and the trusted key list (from `release/minisign.pub`, plus any keys kept for rotation).
- **Snapshot builds** (`goreleaser release --snapshot --clean`) skip signing and publishing, so CI and local testing work before the repo or secrets exist.
- **Code signing:** none in v1 (§1, Non-goals). The Go linker's ad-hoc signature is enough to run on Apple Silicon.
- **Gatekeeper and SmartScreen:** they only check browser-downloaded files (quarantine attribute / Mark of the Web). Self-updates and `curl`/PowerShell installs avoid both. Document `xattr -d com.apple.quarantine` for manual browser downloads.
- **Optional install scripts:** `install.sh` and `install.ps1`, each about 40 lines. They download, verify minisign and run `tally install`.

### 12.5 Repo coordinates and first release
**Implemented as (Phase 5):** the repository is `thegoldenmule/tally` and it is **private**, on GitHub Free. The Go module path is `github.com/thegoldenmule/tally` (renamed in P5-final), and `REPO_OWNER: thegoldenmule` is set in `Taskfile.yml` (the release workflow takes it from `github.repository_owner`). The details are in `docs/RELEASING.md` and `docs/OPERATIONS.md`.

- **GoReleaser:** `release.github.owner` and `name` come from `REPO_OWNER` and `REPO_NAME`.
- **Default update source:** `-X github.com/thegoldenmule/tally/internal/update.DefaultSource=...`. In a release build it comes only from the `TALLY_DEFAULT_UPDATE_SOURCE` environment variable, which the workflow fills from the `TALLY_UPDATE_SOURCE` repository variable; unset or empty means `off`. Snapshots are always `off`. It no longer derives from `REPO_OWNER`. `TestDefaultSourceLdflag` runs the ldflag template.
- **Release pipeline:** a `v*` tag runs `release.yml`, which calls the reusable `release-pipeline.yml`: `build` (no secrets) then `sign` (a fresh runner that holds the key for one step) then `verify` (applies `internal/update`'s own checks to every archive) then `publish` (a write token only there). `snapshot.yml` runs the same pipeline as a dry run on packaging PRs and on `main`.
- **Signing key:** a repository secret `MINISIGN_SECRET_KEY` on GitHub Free; on a paid plan (or a public repository) a `release` environment restricted to `v*` tags, selected with the `TALLY_RELEASE_ENVIRONMENT` repository variable. The run fails when the key is missing.
- **Egress allowlist:** derived from the update source (§10.6), so there is no host list to edit.

**First release (owner steps):** add the secret, leave `TALLY_UPDATE_SOURCE` unset, push the `v0.1.0` tag. Nothing in this repository creates tags or releases by itself.

---

## 13. Repository layout and ownership

```
tally/
  main.go                       (cobra-cli)          owner: P0
  cmd/                          (cobra-cli add …)    one file per command; owner = WP that implements it (cmd/mcp.go: tally mcp; cmd/claudeMcp.go: tally claude mcp; cmd/codex.go: tally codex)
  internal/
    model/                      C6   shared types: DayModel, Proposal, Entry, Settings, Inputs, LocalDate (no logic)
    app/                        C6 interface, D skeleton, Phase 3 wiring   Service{Start,Stop} registry + RunDaemon lifecycle
    app/compose/                P3   composition root (store, projectors, plugin, services, update, API deps, SSE bridge)
    app/projectors/             P3   the one projector list for the daemon and the offline CLI
    app/daymodel/               P3   engine inputs from projections, DayModel cache, live view
    app/doctorchecks/           P3   doctor checks that need the store, plugin or calendar
    app/scenario/               P3   C5 scenarios → events + spool (E2E test support; stagecmd for Playwright)
    hook/                       A    fast path (no heavy imports)
    mcpserver/                  MCP  the tally mcp server: tools by tier, connection manager, privacy shaping, mcp.enabled gate (component `mcp`; MCP-PLAN.md)
    spool/                      C1→A,B  record type (contract), writer (A), reader (B)
    claudeplugin/               C6 interface → A  template + renderer + CLI wrapper + status (Manager interface used by D's install)
    codexcli/                   Codex  `codex mcp get|list|add|remove` wrapper, registration states, `TestedVersion` (CODEX-PLAN.md §3.6)
    events/                     C2→B catalog, envelope, registry, upcasters
    store/                      C6 interface (Appender, Reader) → B  open, pragmas, append, read
      migrations/               per-file ownership: <timestamp>_<wp>_<name>.sql, renumbered to <NNNNN>_<wp>_<name>.sql by goose fix at merge
      queries/                  per-file ownership: <wp>.sql
    projections/                C6 interface + fake → B  framework; projectors in their owners' packages (§5.4)
    sources/claude/             B (ingest), K (backfill)
    sources/codex/              Codex  session-file reader, the codex-sessions service (CODEX-PLAN.md §3.1)
    sources/calendar/           F    ics, recurrence, tz (generated table), caldav, file, keyring
    sources/git/                K
    intervals/                  C
    engine/                     C
    api/                        C4 stubs → D (server, security, SSE) → H0/H/I/J/K/L; register.go + apitypes/ + days/ (H) catalog/ (I) system/ (J) sources/ (K) live/ (H0, D)
    web/                        D    embed.go (`//go:embed all:dist`), dist/.gitkeep, dist/app/ (Vite output)
    runtime/                    C6 signatures → D   paths, lock, daemon.json, auth.token, autostart, EnsureDaemon, sleep detector, logging
    runtime/egress/             C6 signature → D    allowlisted HTTP client (used by F, G, K)
    update/                     G    selfupdate, minisign validator, backup, restart, rollback
    export/                     I    exporter interface, csv, json
  ui/                           E (foundation, timeline) → H/I/J/K/L (screens)
    src/lib/intervals.ts        E    mirrors internal/intervals; shared vectors
    src/api/schema.d.ts         generated
  api/openapi.yaml              generated (committed)
  testdata/vectors/intervals/   C5   shared Go/TS vectors
  testdata/fixtures/hooks/      C0   real (anonymized) hook payloads and spool records
  testdata/fixtures/days/       C5 → C   day scenarios and golden DayModels
  docs/PLAN.md, docs/ccr/
  release/minisign.pub          P0   development public key (§12.2); secret key lives outside the repo
  .goreleaser.yaml              (goreleaser init) G
  sqlc.yaml                     (sqlc init) B
  Taskfile.yml                  (task --init) P0; later edits via orchestrator only
  .github/workflows/ci.yml      P0, then orchestrator (lint, ui, check per OS); snapshot.yml; release.yml (G)
  .github/actions/setup/        orchestrator   composite setup action (Go, task, pinned tools, pnpm, Node, caches)
```

---

## 14. Scaffolding with generators (Phase 0)

**Rules:**
- Run each tool with `--help` first. Flags drift between versions. If a flag differs, adapt and note it in the handoff.
- Hand-edit only generated files, and only what is listed.

```bash
# Prerequisites: Go 1.27+, Node 22+ LTS, pnpm 10+, git. Run from an empty parent directory.
mkdir tally && cd tally && git init -b main
go mod init tally          # renamed to github.com/thegoldenmule/tally in P5-final (§12.5)

# Pinned developer tools (Taskfile "setup" repeats these)
go install github.com/spf13/cobra-cli@v1.3.0
go install github.com/pressly/goose/v3/cmd/goose@v3.29.0
go install github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
go install github.com/goreleaser/goreleaser/v2@v2.19.0
go install github.com/go-task/task/v3/cmd/task@latest
go install aead.dev/minisign/cmd/minisign@v0.3.0        # [verify] cmd path; else use the minisign CLI from a package manager
go install honnef.co/go/tools/cmd/staticcheck@latest

# CLI skeleton
cobra-cli init --license mit --author "tally contributors"
cobra-cli add daemon;  cobra-cli add hook;    cobra-cli add install; cobra-cli add uninstall
cobra-cli add start;   cobra-cli add stop;    cobra-cli add restart; cobra-cli add status
cobra-cli add open;    cobra-cli add doctor;  cobra-cli add rebuild; cobra-cli add purge
cobra-cli add openapi; cobra-cli add exportEvents
cobra-cli add claude;  cobra-cli add update;  cobra-cli add events
cobra-cli add claudeInstall   -p claudeCmd;  cobra-cli add claudeUninstall -p claudeCmd
cobra-cli add claudeStatus    -p claudeCmd;  cobra-cli add claudeRepair    -p claudeCmd
cobra-cli add updateCheck     -p updateCmd;  cobra-cli add updateApply     -p updateCmd
cobra-cli add updateRollback  -p updateCmd;  cobra-cli add eventsTail      -p eventsCmd
# Hand-edit: set each subcommand's Use to its short name (claudeInstall → "install", exportEvents → "export-events").

# Store
mkdir -p internal/store/migrations internal/store/queries
goose -dir internal/store/migrations -s create init sql      # 00001_init.sql (filled in by C3)
sqlc init                                                    # then edit sqlc.yaml: engine sqlite, schema=migrations, queries=queries, out=internal/store/db

# Release + tasks
goreleaser init                                              # edit per §12.4 in G1
task --init                                                  # edit tasks below

# UI
pnpm create vite@latest ui --template react-ts --no-interactive --no-immediate
cd ui
pnpm add -D tailwindcss @tailwindcss/vite
#   hand-edit vite.config.ts: tailwindcss() plugin, "@" alias, build.outDir "../internal/web/dist/app", emptyOutDir true,
#   server.port from VITE_PORT; server.proxy "/api" and "/auth" → http://127.0.0.1:${TALLY_PORT:-47615} with changeOrigin: true;
#   src/index.css: @import "tailwindcss"; tsconfig paths "@/*"
pnpm dlx shadcn@latest init --help                           # choose the React Aria base if offered (-b aria), else radix; use -y
pnpm add @tanstack/react-router @tanstack/react-query openapi-fetch openapi-react-query \
         date-fns @date-fns/tz react-aria @react-aria/live-announcer
pnpm add -D openapi-typescript vitest @vitest/browser-playwright msw
pnpm dlx msw init public --save
pnpm create playwright@latest --quiet --browser=chromium --lang=ts --no-examples   # [verify] pnpm passthrough; npm form: npm init playwright@latest -- --quiet …
cd ..

# Embed placeholder
mkdir -p internal/web/dist && touch internal/web/dist/.gitkeep   # embed.go: //go:embed all:dist ; serve dist/app or a "UI not built" page

# Development release-signing key (§12.2). Never commit, print or log the secret key.
mkdir -p release ~/.config/tally-release
minisign -G -W -p release/minisign.pub -s ~/.config/tally-release/minisign.key
```

**Taskfile tasks** (edited after `task --init`):

| Task | Does |
|---|---|
| `setup` | Pinned tool installs + `pnpm -C ui install` |
| `gen` | `sqlc generate`; `go run . openapi > api/openapi.yaml`; `pnpm -C ui exec openapi-typescript ../api/openapi.yaml -o src/api/schema.d.ts`; `go generate ./...` (Windows time zone table) |
| `gen:check` | Runs `gen`, then `git diff --exit-code` on the generated paths |
| `build:ui` | `pnpm -C ui build` |
| `build` | `build:ui` + `go build -o bin/tally .` |
| `dev` | Daemon with `--dev --data-dir ./.devdata` + `pnpm -C ui dev` |
| `test` | `go test ./...` |
| `test:ui` | `pnpm -C ui exec vitest run --passWithNoTests` |
| `e2e` | `build:ui`, Playwright Chromium, `pnpm -C ui exec playwright test`: the `daemon` project runs the real daemon on a temp data dir staged from the single-repo scenario; `app` and `csp` use the MSW mocks |
| `lint` | `go vet ./...`, `staticcheck ./...`, `pnpm -C ui exec tsc -b` (the Vite root tsconfig only holds references, so `--noEmit` would check nothing), Oxlint/ESLint from the template |
| `bench:hook` | Hook cold-start gate (exec p95 under budget), the same for SessionStart with EnsureDaemon on and a daemon running, plus inittrace and a Go benchmark |
| `check` | `gen:check` + `lint` + `test` + `test:ui`. Every agent runs this before handing off |

**Generated in later phases**, not hand-written:
- Windows time zone table: `go generate` with a small fetch-and-emit program for CLDR `windowsZones.xml` (dev-time network only).
- Golden files: `go test ./internal/engine -update`.
- The OpenAPI spec and TS client: `task gen`.

**CI** (written by hand because no generator fits):
- `.github/workflows/ci.yml` has four jobs, all using the composite action `.github/actions/setup` (Go from `go.mod`, task and the pinned tools with a binary cache, pnpm 10 and Node 22, per-job Go caches; third-party actions pinned by commit SHA):
  - `lint` (ubuntu): `task gen:check`, `task lint`, and `task vet:cross` (go vet for linux, windows and darwin, a cheap stand-in for the snapshot build);
  - `ui` (ubuntu): Playwright Chromium, `task test:ui`, `task e2e`;
  - `check (ubuntu-latest)` and `check (windows-latest)`: `task test -- -count=1` and `task bench:hook`. The names stay `check (<os>)` because they are the required checks.
- *Implemented as (WP CI2):* the same gates run as `lint`, `vet cross`, `ui` (unit tests), `e2e (1/2)` and `e2e (2/2)` (Playwright `--shard`), `check (ubuntu-latest)`, `check (windows-latest)` plus `check (windows-latest, shard 2)` (Go tests, sharded because Windows runners have 2 cores) and `gates (<os>)` (the hook benchmark and the lifecycle test). Warm runs take about 70 s.
- `.github/workflows/snapshot.yml` runs the release pipeline as a dry run (no signing, no publishing) on pushes to main and on PRs that touch the packaging inputs; `release.yml` publishes signed releases on `v*` tags through the build, sign, verify and publish jobs (§12.5).
- **No hosted macOS runners** are available for this repo (decided 2026-11-03). macOS is verified on the developer's Mac instead: every WP runs `task check` (plus `task bench:hook` and any macOS-specific checks such as `plutil -lint`) locally on macOS before handing off and reports the results in its handoff. Wherever this plan says "all three CI OSes", read "ubuntu + windows in CI, macOS locally".
- Hosted runners may not run a usable `systemctl --user` session `[verify]`. Test autostart there by generating the unit or plist and checking it (`systemd-analyze --user verify`, `plutil -lint`). Test the Windows Run key with a read-back. Real start/stop/restart belongs to the Phase 5 VM checklist.

---

## 15. Orchestration: phases, parallelism and agent protocol

### 15.1 Roles
- **Orchestrator.** One long-lived agent. It:
  - holds this plan;
  - is the only one that edits contracts: `internal/events`, `internal/spool/record.go`, `internal/model`, the C6 interface files, the `api/` operation signatures, and `testdata/vectors`;
  - is also the only one that edits `Taskfile.yml`, CI and `go.mod` conflicts;
  - merges branches one at a time.
- **Generated files are the exception to ownership.** Any WP may commit regenerated `api/openapi.yaml`, `ui/src/api/schema.d.ts` and `internal/store/db/*` (sqlc output) when its own owned sources changed them. That way its `task check`, which includes `gen:check`, passes. On merge conflicts in generated files, the orchestrator never hand-merges: it takes either side and runs `task gen`.
- **Track agents.** One per work package (WP). Each runs in its **own git worktree** (`isolation: "worktree"` in Claude Code's Agent tool) on a branch `wp/<id>`, and edits only the paths it owns.
- **Verifier agent.** A fresh agent that has not seen the implementation. After each phase it reviews the merged result against the DoD and §16. The orchestrator never grades its own merges.

### 15.2 When to go parallel and when to stay serial
| Go parallel when… | Stay serial when… |
|---|---|
| WPs own disjoint directories (§13) | A contract changes (event catalog, spool format, API shape, interval vectors) |
| WPs depend only on merged contracts, not on each other's code | Editing `Taskfile.yml`, CI, `go.mod` beyond approved deps, or migration ordering |
| The UI can work against MSW mocks typed against the generated OpenAPI types | Merging (one branch at a time, `task check` after each) |
| Research or spikes are independent | One WP needs the other's runtime behaviour to test (integration) |

**How to launch a parallel batch in Claude Code:**
- Send **one message containing several Agent tool calls**, one per WP. Each call uses `isolation: "worktree"` and the prompt template in §15.5.
- Limit each batch to the WPs listed for that phase. 7 is the maximum in Phase 2; 4–5 is comfortable.
- Wait for every handoff report before merging. Merge in the order given.
- Do not start Phase 3 while any Phase 2 WP is still open.

### 15.3 Phases and work packages

```mermaid
flowchart TD
  P0[Phase 0: Scaffold<br/>serial, 1 agent] --> C0[C0 Payload discovery spike]
  C0 --> P1[Phase 1: Contracts C1–C6<br/>serial, 1 agent]
  P1 --> A[A Capture]
  P1 --> B[B Store and ingest]
  P1 --> C[C Intervals and engine]
  P1 --> D[D Runtime and server]
  P1 --> E[E UI foundation and timeline]
  P1 --> F[F Calendar]
  P1 --> G[G Update and release]
  A & B & C & D & E & F & G --> P3[Phase 3: Integration + daemon wiring<br/>serial]
  P3 --> H[H Day editing]
  P3 --> I[I Catalog, rules, week, approve, export]
  P3 --> J[J Integrations, system, settings]
  P3 --> K[K Backfill, git, sources UI]
  H --> L[L Gaps, conflicts, review flow<br/>starts after H merges]
  H & I & J & K & L --> P5[Phase 5: Hardening<br/>serial + parallel checks]
  P5 --> P6[Phase 6: Later]
```

#### Phase 0: Scaffold (serial, 1 agent)
- **P0.1:** Run §14 exactly, including the development signing key (§12.2). Leave `REPO_OWNER` empty (§12.5). Copy this plan to `docs/PLAN.md`.
- **P0.2:** Minimal wiring:
  - `tally --version` (via `rootCmd.Version` and ldflags).
  - `tally daemon` serves the embedded placeholder UI on 127.0.0.1.
  - The Taskfile tasks exist, even as stubs.
  - The CI matrix runs.
- **DoD:** fresh clone → `task setup build` → `./bin/tally daemon` serves the page. CI is green on ubuntu and windows; macOS verified locally (§14 CI).

#### Phase 1: Contracts (serial, 1 agent; the orchestrator reviews)
- **C0, payload discovery spike. Run this first; the contracts depend on it.**
  - Render a throwaway dev plugin whose catch-all hook (every event in §4.1, matcher `*`) appends raw stdin plus a timestamp to a file.
  - Run real sessions: `claude --plugin-dir <dir>` interactively, and `claude -p "…"` in a temp git repo. Exercise tools, a subagent, `/clear`, `/compact`, a permission prompt, a cwd change and exit.
  - Commit anonymized payloads to `testdata/fixtures/hooks/`.
  - Resolve every `[verify]` in §4.2 and §11.1 (load-in-place vs cache; resolved) and record the answers in `docs/handoffs/C0.md`.
  - If Claude Code is unavailable in the agent's environment, stop and ask the user to run the provided script.
- **C1:** `internal/spool`: record type, constants, JSON example, validator.
- **C2:** `internal/events`: envelope, registry, every v1 payload type from §5.3, the upcaster mechanism, and docs generated from the registry (`tally events types`).
- **C3:** Migration `00001_init.sql` (§5.1; wrap the trigger bodies in `-- +goose StatementBegin/End`) + sqlc queries for append, read-by-stream and read-after-seq in `queries/core.sql`. Append-only triggers have tests.
- **C4:** `internal/api`: register every operation in §9 with huma, using typed request and response structs and stub handlers that return 501. Add `tally openapi`, run `task gen`, and commit the spec + TS types.
- **C5:** `testdata/vectors/intervals/*.json` (≥40 cases: union, subtract, snap, split, merge, DST days) + fixture format + 3 day scenarios (single repo; two parallel repos; meeting overlap), built from C0's real payloads where possible.
- **C6: cross-package interfaces, signatures only, in their final packages.** Each function body is a `panic("not implemented")` or a tested in-memory fake, so parallel tracks compile against real names:
  - `internal/model`: `DayModel`, `Proposal`, `Entry`, `Gap`, `Conflict`, `Evidence`, `Settings` (every Appendix B key, with defaults), `engine.Inputs`, `LocalDate`.
  - `internal/store`: `Appender` (`Append(ctx, []events.Draft) ([]Envelope, error)`) and `Reader`; `storetest.NewMemory()` fake.
  - `internal/projections`: `Projector` interface + `Registry`; `projtest` harness that replays envelopes into an in-memory SQLite with given migrations.
  - `internal/runtime`: `Paths`, `EnsureDaemon(paths)`, `SpawnDetached(...)`.
  - `internal/runtime/egress`: `New(rules []AllowRule) *http.Client`, `AllowRule`.
  - `internal/claudeplugin`: `Manager{Render, Install, Uninstall, Repair, Status}`, `Status` struct (§11.4).
  - `internal/app`: `Service{Name() string; Start(ctx) error; Stop(ctx) error}` + `Registry`; the composition root is wired in Phase 3.
  - `internal/export`: `Exporter` (§18).
- **DoD:** `task check` is green; every contract is documented in godoc; every C6 fake has a test.

#### Phase 2: Parallel tracks (7 agents, worktrees)
| WP | Owns | Builds | DoD (in addition to `task check`) |
|---|---|---|---|
| **A** Capture | `internal/hook`, spool writer, `internal/claudeplugin`, integration projector, `cmd/hook.go`, `cmd/claude*.go`, migrations/queries `*_a_*` | **A1** fast path (§4.3), driven by the C0 fixtures. **A2** plugin template + renderer + validate test. **A3** `tally claude install/status/uninstall/repair` + status JSON (§11.4) + policy checks + `integration.*` events and the integration projector. **A4** cold-start benchmark; decide whether to split out `tally-hook` | Hook p95 under budget on ubuntu and windows CI and locally on macOS (§14 CI); never writes stdout (test); every C0 fixture round-trips through the hook into a valid spool record |
| **B** Store and ingest | `internal/store` (core), `internal/projections` (framework), spool reader, `internal/sources/claude` (ingest only), `cmd/rebuild.go`, `cmd/events*.go`, `cmd/purge.go`, `cmd/exportEvents.go`, migrations/queries `*_b_*` | Store open + migrations (goose embed) + append (idempotent) + reads; projection framework + rebuild; spool ingester (§7.1); projectors for sessions, turns, repos, **entries, days/gap_marks, settings, catalog, rules** (projectors only; command handlers come in Phase 4); blobs + purge; backups (daily + pre-migrate) | **Replay equals incremental** (property test); ingesting the C0 fixtures yields the expected turns; crash-between-commit-and-delete test |
| **C** Intervals and engine | `internal/intervals`, `internal/engine` | Interval algebra passing the vectors; engine per §6.1 with evidence and confidence; golden tests for the C5 scenarios + 10 more (DST, midnight, missing `Stop`, unattended cap, tentative, declined, fragmented, partial cells around off-grid entries, each `parallel_attribution` and `meeting_precedence` value) | Deterministic: same inputs → byte-identical `DayModel` JSON; engine ≤ 20 ms for a heavy day |
| **D** Runtime and server | `internal/runtime` (+ `egress`), `internal/web`, `internal/app` (skeleton), server parts of `internal/api` (not handlers), `cmd/daemon.go`, `install`, `uninstall`, `start`, `stop`, `restart`, `status`, `open`, `doctor` | Paths, lock, `daemon.json`, `auth.token`; HTTP server with §10.5 security; SPA embed; SSE hub; autostart for all three OSes (§10.3 templates); PATH setup; `EnsureDaemon` and `SpawnDetached` (§4.3 step 6); sleep detector as an `app.Service`; egress client with redirect checks; logging + redaction | Security tests (Host header, localhost redirect, Origin, token/cookie, 401 page); install/uninstall round trip on ubuntu and windows CI and locally on macOS (§14 CI) using the `claudeplugin` fake; autostart verified per §14 CI note |
| **E** UI foundation and timeline | `ui/` (except generated) | App shell, router, Query client, typed API client, SSE hook, theme tokens; **timeline component** (§8.2: lanes, grid, snap, drag/resize/create, cross-lane drop, multi-select shift, split/merge, keyboard, ARIA, live region); `intervals.ts` passing the shared vectors; day view against **MSW mocks** using C5 fixtures; dev playground route | Playwright drag tests (`dragTo` with `steps`, plus `mouse.move/down/up` precision), keyboard tests, DST test with `timezoneId` |
| **F** Calendar | `internal/sources/calendar`, calendar projector, migrations/queries `*_f_*` | ICS URL fetch (conditional GET via `egress`), local file, CalDAV; recurrence engine; Windows time zone table (`go generate`); keyring + 0600-file fallback; normalization; window-scoped diff → `calendar.event_*` events; calendar projector (tested with `projtest`); poller as an `app.Service` | Recurrence test suite (RRULE BYDAY=2TU, COUNT+EXDATE, comma EXDATE, RECURRENCE-ID move and cancel, Windows TZID, floating, all-day, DST); provider fixtures for Google and Outlook ICS; aged-out events are not removed |
| **G** Update and release | `internal/update`, `.goreleaser.yaml`, `cmd/update*.go`, release workflow | Source abstraction (github/http/file/off) with egress rules; minisign validator; `OldSavePath`; restart strategies (§12.3), takeover, attempts counter; rollback with event re-append; downgrade guard; GoReleaser config per §12.4 | Unit/integration tests using a **stub daemon binary** (a test main that writes `update-ok` or crashes on demand) served from `file://`: apply, takeover, rollback, refusal of an unsigned or mismatched update. The full real-daemon update test moves to Phase 3 step 5 |

**Parallel-safety notes for Phase 2:**
- **Migrations:** each track creates **timestamped** goose files named `<timestamp>_<wp>_<name>.sql` (`goose create <wp>_<name> sql`, without `-s`) and its own `queries/<wp>.sql`. The integrator converts them with `goose fix` at merge.
- **Dependencies:** tracks add only approved deps (§3). The integrator runs `go mod tidy` at merge.
- **Contracts only:** every cross-track call goes through a C6 interface or fake: F's projector uses `projtest`, A calls `runtime.EnsureDaemon`, D calls `claudeplugin.Manager`, F and G call `egress.New`. No track imports another track's unmerged implementation.

#### Phase 3: Integration and daemon wiring (serial; orchestrator + 1 integrator agent)
1. Merge in this order, running `task check` after each: **D → B → C → A → F → G → E**.
2. `goose fix`, then `go mod tidy`, then `task gen`.
3. **Wire the composition root** (`internal/app`, `cmd/daemon.go`). The daemon start sequence:
   1. Take the lock.
   2. Back up the DB if migrations are pending, then migrate.
   3. Check `update-state.json`.
   4. Register projectors.
   5. Re-render the plugin (`claudeplugin.Manager.Render`), (no CLI call needed: C0 found plugins load in place, §11.1).
   6. Start the services: spool ingester, calendar poller, sleep detector, daily backup scheduler, update checker, plugin status checker. Backfill and the git scanner join in Phase 4 K.
   7. Start the HTTP server.
   8. Write `daemon.json`.
   9. Mark `update-ok` after 30 s of health.
   
   Shutdown runs in reverse with a 10 s deadline.
4. **H0:** wire the real API handlers for `GET /api/days/{date}`, `/live` and `/stream` to the projections and engine. Replace the D install round-trip's `claudeplugin` fake with the real manager.
5. **Real update test** (moved from G): build vN and vN+1, serve them from `file://`, update a running daemon with a fixture DB, verify migration, then force a failed start and verify rollback with event re-append.
6. **E2E smoke:** real hook payloads (C0 fixtures) dropped into the spool → DB → `DayModel` → UI renders the lanes. Switch the UI from MSW to the real daemon in `dev`.
7. The verifier agent reviews Phases 0–3 against §16.

Status (WP P3): steps 2–6 are done. The start sequence is lock → `update.Startup` (exit 75 while a rollback is unfinished) → `update.CheckSchema` (exit 0 on a too-new schema) → `store.Open` (pre-migrate backup, migrate, projector sync) → `RecordPreMigrateBackup`, `system.updated`, `system.daemon_started` → plugin render → services (spool ingester, calendar poller, sleep detector, daily backup, blob retention, plugin status, update checker) → HTTP server → `daemon.json`; the update service writes update-ok after 30 s. An apply or rollback request shuts down with the lock held, then exits 75 when supervised or runs `update.Takeover` (`tally daemon --takeover <pid>`); a failed takeover that took the lock back composes and serves again in the same process. The real-update test is `internal/app/compose/update_e2e_test.go` (two `tally_e2e` builds, an ephemeral key). The E2E smoke is `internal/app/compose` `TestDaemonServesScenarioDays` (all 18 scenarios) and the Playwright `daemon` project's `lanes.spec.ts`.

#### Phase 4: Vertical feature slices (4 agents in parallel, then L)
- Each slice owns its handlers in `internal/api/<slice>/`, its routes and components in `ui/src/routes/<slice>/`, and its tests.
- **H also owns the day route and the timeline component** from Phase 4 onward, because editing changes them.
- **L starts only after H is merged.** It adds gap and conflict UI into slots H leaves in the day view (a gap-popover slot, a conflicts-drawer slot, a review-mode filter prop), and it calls H's entry commands.

| WP | Builds |
|---|---|
| **H** Day editing | All entry commands (create, patch, delete, split, merge, shift, snap, accept), gap mark/unmark commands, optimistic concurrency (409 path), approved-day lock (423 + reopen), undo/redo, SSE-driven refresh; the extension slots that L uses |
| **I** Catalog, rules, week, approve, export | Clients/projects/tasks CRUD; rules CRUD + priority + "Remember this" + rule test; engine rule evaluation hook-up; week view; approve/reopen; `internal/export` (interface + CSV + JSON) |
| **J** Integrations, system, settings | `#/integrations` (§11.4 actions), `#/system` (update UI, backups, event log, doctor), `#/settings` (all of Appendix B, validated) |
| **K** Backfill, git, sources UI | Transcript backfill (§7.2, including retention action and `backfill_offsets`); git scanner (§7.4) + commits projector; both registered as `app.Service`s; `#/sources` (calendar add/test/sync, redirect-host approval, repo list/ignore, identity emails) |
| **L** Gaps, conflicts, review (after H) | Gap popover, conflict drawer and resolutions, review mode, `review_time` badge, optional notification spike (L3) |

- **Conflict hotspots:** the shared nav/router file and `internal/api/register.go`. The orchestrator pre-creates per-slice registration stubs before launching this phase, so slices only append to their own files.
- **Merge order:** H → I → K → J. L then runs as a fifth agent on the merged base and merges last.

Status (Phase 4, done):

| WP | Status | Notes |
|---|---|---|
| H Day editing | merged (#17) | Commands in `internal/commands/day`; undo/redo; 423 + reopen; `CommandResult.days[]` (§9) |
| I Catalog, rules, week, approve, export | merged (#16) | `entries_hash` semantics, conditional PATCH, idempotent export (§9) |
| J Integrations, system, settings | merged (#14) | `GET /api/system/doctor`, partial settings PUT, purge `before` (§9) |
| K Backfill, git, sources UI | merged (#19) | §5.4 `commits` and `backfill_offsets`, §7.2, §7.4 |
| K1 (CCR K-1) per-source `allow_private` | merged (#21) | §10.6 |
| L Gaps, conflicts, review | merged (#25) | `resolve` endpoint, `daymodel.Unresolved` (§8.3); the L3 notification is deferred to Phase 6 |
| V1, V2 verifier fixes for Phases 0 to 3 | merged (#18, V2) | SSE ordering, takeover flags, test stability |

#### Phase 5: Hardening (serial, with parallel independent checks)
These run in parallel as separate verifier agents, each with a fresh context:
1. **Security review:** §10.5, §10.6, secrets and logs.
2. **Privacy and egress audit:** run the daemon under a proxy or packet capture and confirm only the allowlisted hosts.
3. **Cross-OS install, update and uninstall** run-throughs (CI VMs + a manual checklist).
4. **Time correctness:** DST, time zone change, midnight, leap-day fixtures.
5. **Performance:** a synthetic year of events (≈600k), day load ≤ 150 ms, rebuild ≤ 60 s.
6. **Fuzzing:** the spool parser, ICS parser and transcript parser (`go test -fuzz`).

Then, serially: fix findings, write docs (README, user guide, `docs/OPERATIONS.md`, `docs/RELEASING.md`), and cut `v0.1.0` (the owner pushes the tag).

Status (Phase 5, done):

| WP | Status | Notes |
|---|---|---|
| P5-life lifecycle run-throughs | merged (#22) | `task lifecycle` (part of `task check`) drives the real binaries through install, update with takeover, rollback and uninstall in a sandbox; `docs/VM-CHECKLIST.md` lists what CI cannot do |
| P5-fuzz fuzzing | merged (#23) | Fuzz targets for the spool, ICS, transcript, git log and hook parsers |
| CI2 CI speed | merged (#24) | Warm CI about 70 s: sharded e2e, unit tests in their own job |
| P5-perf performance | merged (#26) | Synthetic year of 607,807 events; day load p95 under 10 ms, full rebuild 27 s; `task perf`, hidden `tally dev gen-year` |
| P5-docs documentation and this catch-up | merged (#28) | README, `docs/USER-GUIDE.md`, `docs/OPERATIONS.md` |
| P5-secfix | merged (#30) | Security review fixes (§5.1, §5.5, §10.5, §12.3) |
| P5-time | merged (#29) | Time correctness: stored dates kept across a zone change, 422 for entries that would span the new midnight, resolved zone |
| P5-release | merged (#27) | The signed release pipeline and `docs/RELEASING.md` (§12.4, §12.5) |
| P5-final | this change | Module rename to `github.com/thegoldenmule/tally`, docs catch-up before v0.1.0 |

#### MCP server (separate plan: docs/MCP-PLAN.md)

| WP | Status | Notes |
|---|---|---|
| mcp-plan | merged (#39) | `docs/MCP-PLAN.md`: stdio subcommand, 25 tools in four tiers, privacy, decisions |
| mcp-contracts | merged (#40) | go-sdk v1.8.0 (CCR MCP-1), actor `mcp` and the `X-Tally-Actor` header, setting `mcp.enabled` |
| mcp-unarchive | merged (#41) | Unarchive for clients, projects and tasks (CCR MCP-2); the Projects page's Show archived and Unarchive |
| mcp-read | merged (#42) | `tally mcp`, `internal/mcpserver`, read tools 1–6, the privacy canary and the tools golden |
| mcp-catalog | merged (#43) | `suggest_rule`, catalog and rule writes, `archive_project`, `set_day_status` (`requiresUserInteraction`), the `review_day` prompt; broad `dir` rules only disabled and tested first |
| mcp-edit | merged (#44) | Timesheet write tools 8–19, the accept retry (a second POST only after a 409 `inputs_hash`); a write that may have been applied is never repeated, and a result never fails after its write succeeded |
| mcp-plugin | merged (#45) | `.mcp.json` rendering under `claude-plugin.lock`, `tally install --no-mcp`, `tally claude mcp on\|off\|status`, the Integrations switch, doctor and status lines; `engine.inputsHash` leaves `mcp` out |
| mcp-docs | merged (#46) | User guide, operations, README, this catch-up, the VM checklist. The manual real-Claude run (§12.6) is still to do |

#### Codex as an activity source (separate plan: docs/CODEX-PLAN.md)

Built on branches `codex/<name>` and merged into `wp/codex-plan`.

| WP | Status | Notes |
|---|---|---|
| codex-plan | merged | `docs/CODEX-PLAN.md`: read Codex's session files (no hooks), one agent lane with badges, text like Claude's, MCP registration with `codex mcp add` |
| codex-contracts | merged | CCR CODEX-1 (`codex.rollout_seen`, envelope source `rollout`, `model.Agent`, `TurnEndInterrupted`, `Lanes.Claude` → `Lanes.Agents`, migration `00009_codex_contracts`) and CCR CODEX-2 (`klauspost/compress` v1.20.3 for zstd) |
| codex-install | merged | `internal/codexcli`; `tally install` registers the MCP server with Codex (`--no-codex`), `tally uninstall` removes it; `tally codex status\|mcp on\|off [--replace]`; the `codex:` status line; agent-neutral MCP text, `get_day` `agents[]`, `suggest_rule` `based_on.kind: agent` |
| codex-reader | merged | `internal/sources/codex`: discovery, watcher and rescan, decoder, `codex_offsets` keyed by the file name's id, text blobs, `repo.discovered`, fixtures; settings `codex.enabled` and `codex.home` (left out of `engine.inputsHash`) |
| codex-projections | merged | Codex turns (turns schema version 3), sessions and repos; Live and the SSE bridge; the git nudge on `rollout` turn ends; agent names in meeting conflicts; three golden days |
| codex-e2e | merged | `internal/e2e/codex` end to end; a dry run on a copy of real 0.169.0 files, which found two real line types counted as unknown (fixed) |
| codex-surface | merged | `GET/POST /api/integrations/codex*`, doctor `codex_sessions` and `codex_mcp`, `codexcli.TestedVersion`, timeline and Live agent badges, the Integrations Codex card, "Meeting over agent" labels |
| codex-docs | this change | User guide, operations, README, this catch-up, CODEX-PLAN.md "As built", the VM checklist. A real `codex mcp add` followed by a Codex session using the tally tools is still to do |

#### Phase 6: Later (separate plans)
- Google Calendar API (user-supplied Desktop OAuth client, loopback + PKCE, "In production" status to avoid 7-day tokens).
- Microsoft Graph (public client, loopback + PKCE; admin consent is often needed in work tenants).
- macOS EventKit through a signed Swift helper.
- Away detection from `Notification`.
- Opt-in LLM descriptions, with a clear warning that summaries leave the machine.
- WSL bridge (a WSL hook writing into the Windows spool over `/mnt/c`, picked up by the poll).
- **Bizinta exporter** (§18).

### 15.4 Contract change requests (CCR)
- If a WP needs a change outside the paths it owns, or to a contract, it **stops**. It writes `docs/ccr/<WP>-<n>.md` (problem, proposed change, impact on other WPs) and returns its handoff report marked `BLOCKED: CCR`.
- The orchestrator applies approved CCRs on `main` serially, then tells the affected WPs to rebase. A follow-up message to the same agent preserves its context.

### 15.5 Prompt template for track agents
```
You are implementing work package {WP} — {title} — for the tally project (repo at {path}, branch wp/{WP}).

Read first: docs/PLAN.md §1, §2, §13, §14, §15, §16 and §{sections}; contracts in internal/events,
internal/spool/record.go, internal/model, the C6 interfaces (store, projections, runtime, egress,
claudeplugin, app, export), internal/api (operation stubs), testdata/vectors, testdata/fixtures; your WP row in §15.3.

You own and may create or edit ONLY: {paths}. Do not edit anything else. If you need a change
elsewhere or to a contract, write docs/ccr/{WP}-<n>.md and stop with "BLOCKED: CCR".

Use generators and CLIs for any new skeleton (goose create, sqlc generate, cobra-cli add,
pnpm dlx shadcn add <component>, go generate, task gen). Do not hand-write boilerplate a tool can generate.
Approved dependencies are in §3; anything else needs a CCR.

Definition of done: {DoD}. Run `task check` (must pass) plus: {extra commands}.

Finish with a handoff report saved to docs/handoffs/{WP}.md and returned to me:
1) summary  2) files changed  3) commands run + results  4) deviations from plan + why
5) [verify] items resolved/remaining  6) open questions  7) suggested follow-ups.
```

### 15.6 Merge protocol (orchestrator)
For each branch, in the stated order:
1. Rebase it onto `main`.
2. Resolve `go.mod`/`go.sum` with `go mod tidy`, and migrations with `goose fix`.
3. Run `task check`, and `task e2e` once Phase 3 is reached.
4. Merge with `--no-ff`, using the WP handoff as the merge message body.
5. Update `docs/PLAN.md` if anything deviated.

After each phase, launch the verifier agent with: "Review main at <sha> against docs/PLAN.md Phase N DoD and §16; report defects with file and line; do not fix."

---

## 16. Testing and quality gates

| Layer | Tests |
|---|---|
| Hook | Unit (redaction, git HEAD parsing incl. worktree `.git` files, atomic write); "no stdout" test; cold-start benchmark gate |
| Store | Append-only triggers; idempotency; WAL concurrency (reader during writer); migration up from every released schema (fixture DBs kept under `testdata/db/`) |
| Projections | Replay equals incremental (property test over random event sequences); rebuild after schema bump |
| Engine | Shared interval vectors; golden `DayModel` per scenario (`-update` regenerates); determinism; property tests (no proposal overlaps an entry or gap mark; proposal boundaries respect the grid, entry/gap-mark edges and resolved client overlaps; totals ≤ work-day span) |
| Calendar | Recurrence suite (§15.3 F); provider fixtures; time zone mapping |
| API | huma contract tests; 409 path; security middleware |
| UI | Vitest for the interval mirror (same vectors) and reducers; Vitest browser mode for pointer logic; Playwright E2E for drag/resize/create/drop, keyboard editing, DST via `timezoneId` and `page.clock`; accessibility checks (labels, focus order) |
| System | Install/update/rollback/uninstall per OS in CI; egress allowlist test; `doctor` snapshot |
| MCP (MCP-PLAN.md §10) | Each tool against an in-process composed daemon over in-memory transports (refusals passed through verbatim, `HH:MM` and DST); the accept race; the privacy canary over every tool's output; the `tools/list` golden (`internal/mcpserver/testdata/tools.golden.json`) with tiers, annotations and `requiresUserInteraction` on `set_day_status` only; `actor=mcp` on writes; daemon down and the off switch; stdio cleanliness of the real binary; `.mcp.json` render modes and `claude plugin validate --strict`; the lifecycle `mcp` subtests (real stdio, after update, `--no-mcp`) |
| Codex (CODEX-PLAN.md §6) | Synthetic 0.169.0-shaped fixtures (`testdata/fixtures/codex/`): reader cursors across appends, truncation, rewrites, compression and archiving, helper prefixes, long lines, retention gating and a privacy canary; projection order-independence and incremental-equals-recompute; golden days `codex-alone`, `claude-codex-overlap`, `codex-meeting`; `internal/e2e/codex` through the composed daemon and HTTP API; a fake `codex` CLI in the lifecycle test |
| Capture (real `claude`) | Hooks fire without an Anthropic login, so the A track runs a real-`claude` integration test in CI with `CLAUDE_CONFIG_DIR=$(mktemp -d)` and `claude --plugin-dir <rendered> -p x`. It expects `SessionStart`, `UserPromptSubmit`, `StopFailure` (`authentication_failed`) and `SessionEnd` (`other`). The marketplace install/load-in-place test also needs no login |

**Global DoD for every WP:**
- `task check` is green.
- No TODOs without an issue reference.
- Public Go identifiers have godoc.
- No network in tests, except against local `httptest` servers.
- The handoff report is written.

---

## 17. Risks

| Risk | Mitigation |
|---|---|
| Hook payload fields differ from the docs | C0 discovery fixtures come before the contracts; spool keeps unknown fields; the normalizer tolerates missing fields |
| Hook cold start too slow because of package `init()` | A4 measures; fallback is a separate `tally-hook` binary in the same archive |
| Rollback loses data or a migration corrupts the DB | Pre-migrate backups on every pending migration; rollback re-appends newer events; projectors skip unknown types |
| Transcript format changes | Defensive parsing; counts of unknown lines surfaced in `doctor`; backfill is best-effort |
| Codex session format changes (internal, unversioned) | Decode only named fields, skip and count unknown types, `cli_version` on every event, doctor and Integrations warn past `codexcli.TestedVersion`, fixtures per tested version |
| Windows Defender heuristics flag an unsigned Go binary | Document an allow step; Azure Artifact Signing (≈ $10/month) if it becomes a real problem |
| Linux user services stop at logout | Lingering warning + lazy spawn on `SessionStart` |
| Users run Claude in WSL or the cloud | Documented blind spot; WSL bridge in Phase 6 |
| Managed policy blocks user hooks on corporate machines | Detected and explained; backfill-only mode still produces suggestions |
| Calendar ICS links disabled by Workspace or M365 admins | CalDAV or file import; OAuth in Phase 6 |
| Attention model miscounts (for example long autonomous runs) | Conservative caps, confidence levels, evidence shown, and the user edits before approving |

---

## 18. The Bizinta seam (out of scope; interface only)

```go
// internal/export/exporter.go
type ApprovedEntry struct {
    ID, Date, ClientCode, ProjectCode, TaskCode, Description string
    Start, End time.Time; Billable bool
    ExternalRefs map[string]string // e.g. "bizinta": "<id>" once mapped
}
type Exporter interface {
    Name() string
    Capabilities() Capabilities          // e.g. SupportsDrafts, SupportsUpdate
    Export(ctx context.Context, entries []ApprovedEntry, opts Options) (Result, error)
}
```
- CSV and JSON exporters implement this interface in v1.
- Catalog items carry `external_refs` so Bizinta codes can be mapped later without a schema change.
- `export.completed` events record what was sent where, for idempotent re-exports.
- A future `bizinta` exporter goes through the egress allowlist like everything else.

---

## Appendix A: Verified facts and sources (research of 2026-11-02)

### A.1 Claude Code
- **Hook events (33):** PreToolUse, PostToolUse, PostToolUseFailure, PostToolBatch, UserPromptSubmit, UserPromptExpansion, MessageDisplay, Stop, StopFailure, SubagentStart/Stop, PreCompact/PostCompact, PreModelSwitch/PostModelSwitch, PermissionRequest/Denied, SessionStart/End, Notification, Setup, TeammateIdle, TaskCreated/Completed, Elicitation/Result, ConfigChange, InstructionsLoaded, WorktreeCreate/Remove, CwdChanged, FileChanged, DirectoryAdded.
- **Command hook fields:** `command`, `args` (exec form, no shell), `async`, `asyncRewake`, `shell` (`bash|powershell`), `onFailure` (`continue|block`), `timeout`. Exec form on Windows needs a real `.exe`.
- **Defaults and semantics:**
  - The default timeout is 600 s. SessionEnd: budget 1.5 s; raised only by settings/agent SessionEnd hook timeouts or `CLAUDE_CODE_SESSIONEND_HOOKS_TIMEOUT_MS` (max 60 s). A plugin hook's `timeout` does not raise it.
  - CwdChanged/FileChanged: dispatched only when a settings-level hook for either event exists.
  - Exit 2 blocks on blocking events. Any other non-zero exit is a non-blocking error.
  - Async hooks have no enforced timeout, their output is not parsed, and they cannot block.
  - HTTP hooks have no async option and default to `continue` on errors.
- **Plain stdout is added to Claude's context** on UserPromptSubmit, UserPromptExpansion, SessionStart and PostModelSwitch.
- **Plugins:**
  - `plugin.json` requires only `name`. `version` pins cached copies. Local relative-path plugins load in place (verified C0).
  - `${CLAUDE_PLUGIN_ROOT}` changes with each version. `${CLAUDE_PLUGIN_DATA}` persists across updates.
  - User scope applies to every project.
  - `claude plugin list --json` gives `id`, `version`, `scope`, `enabled`, `installPath` and `errors`, and also `readFromFolder`, `folderVersion`, `installedAt`, `lastUpdated`, `projectEnabled` and `errorDetails` (C0).
  - `claude plugin validate <path> --strict` checks a plugin.
- **Managed settings paths:**
  - macOS: `/Library/Application Support/ClaudeCode/managed-settings.json`
  - Linux: `/etc/claude-code/managed-settings.json`
  - Windows: `C:\Program Files\ClaudeCode\managed-settings.json`
  - Each also has a `managed-settings.d/` directory beside it, plus MDM/registry `com.anthropic.claudecode` / `HKLM\SOFTWARE\Policies\ClaudeCode`.
- **Transcripts:** `~/.claude/projects/<cwd with non-alphanumerics → '-'>/<session>.jsonl`. The format is internal. Default retention is `cleanupPeriodDays` = 30.
- **Hook environment:** `CLAUDE_PROJECT_DIR`, `CLAUDE_PLUGIN_ROOT`, `CLAUDE_PLUGIN_DATA`, `CLAUDECODE=1`, `CLAUDE_CODE_CHILD_SESSION=1`, `CLAUDE_CODE_REMOTE` (cloud), `CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST`, `CLAUDE_CODE_ENTRYPOINT`, `CLAUDE_CODE_SESSION_ATTENDED`, `CLAUDE_CODE_SESSION_ID`, `CLAUDE_PID`, `CLAUDE_EFFORT`, `CLAUDE_ENV_FILE`, `AI_AGENT`, and the messaging socket and token (never record the token). The git branch is not provided.
- **Headless isolation for future summaries:** `claude --safe-mode -p … --no-session-persistence --tools "" --max-turns 1 --output-format json`, plus our own `TALLY_CHILD=1` guard.
- Sources: [hooks](https://code.claude.com/docs/en/hooks) · [hooks guide](https://code.claude.com/docs/en/hooks-guide) · [plugin manifest](https://code.claude.com/docs/en/plugins/manifest-reference) · [marketplaces](https://code.claude.com/docs/en/plugins/marketplace-reference) · [plugin CLI](https://code.claude.com/docs/en/plugins/cli-reference) · [settings](https://code.claude.com/docs/en/settings) · [sessions](https://code.claude.com/docs/en/sessions) · [env vars](https://code.claude.com/docs/en/env-vars) · [headless](https://code.claude.com/docs/en/headless)

### A.2 Go runtime and stack
- **Go was chosen over Rust and Bun/Deno:**
  - Pure-Go SQLite means one host cross-compiles every target.
  - CLI cold start is 5–11 ms, versus 170–235 ms for a Bun-compiled CLI.
  - Self-update and user-service libraries exist and are maintained.
- **kardianos/service:** user services on macOS/Linux; the Windows Service Control Manager requires admin. Hence the HKCU Run key on Windows.
- **go-selfupdate v1.7.0:**
  - Renames the running exe on Windows, with rollback.
  - Ships SHA-256/ECDSA/PGP validators plus a pluggable `Validator`.
  - Sources: GitHub, GitLab, Gitea, HTTP, or a local file via `update.Apply`.
- **Gatekeeper and SmartScreen** only check quarantine-flagged or Mark-of-the-Web files. Always replace binaries by rename on macOS.
- **Localhost security:** Host allowlist (about 10 lines) + `http.NewCrossOriginProtection` (Go 1.25+).
- Sources: [go-selfupdate](https://github.com/creativeprojects/go-selfupdate) · [kardianos/service](https://github.com/kardianos/service) · [modernc sqlite](https://gitlab.com/cznic/sqlite) · [goose](https://github.com/pressly/goose) · [sqlc](https://github.com/sqlc-dev/sqlc) · [GoReleaser notarize](https://goreleaser.com/customization/notarize) · [Apple forum: self-update killed 9](https://developer.apple.com/forums/thread/758098) · [Go CSRF protection](https://alexedwards.net/blog/preventing-csrf-in-go) · [Appwrite CLI Go vs Bun](https://appwrite.io/blog/post/rewriting-the-appwrite-cli-in-go.md)

### A.3 UI
- Timeline libraries were rejected for licence or feature reasons:
  - **FullCalendar:** timeline and resource views are paid.
  - **Schedule-X v4:** drag-and-drop and resize moved to paid packages.
  - **planby:** proprietary licence.
  - **Toast UI Calendar:** abandoned.
  - **react-calendar-timeline:** only a beta on `latest`.
  - **SVAR:** multi-segment rows are paid.
  - **DayPilot Lite:** imperative and no keyboard editing.
  - **vis-timeline:** the functional fallback, but it has no accessibility support.
- **Custom timeline:** pointer events + react-aria.
- **huma** (code-first OpenAPI 3.1, SSE) pairs well with `openapi-typescript` + `openapi-fetch`.
- **Playwright** drag tests need `steps` for pointer-capture code.
- Sources: [FullCalendar premium](https://fullcalendar.io/docs/premium) · [Schedule-X v4 migration](https://schedule-x.dev/docs/calendar/major-version-migrations) · [react-aria useMove](https://react-spectrum.adobe.com/react-aria/useMove.html) · [huma SSE](https://huma.rocks/features/server-sent-events-sse) · [WCAG 2.5.7](https://www.w3.org/WAI/WCAG22/Understanding/dragging-movements.html) · [Window Splitter pattern](https://www.w3.org/WAI/ARIA/apg/patterns/windowsplitter/)

### A.4 Calendars
- **Google secret iCal address:** still offered. It is hidden when Workspace external sharing is restricted.
- **Outlook publish:** needs the Anonymous sharing policy. Outlook ICS uses Windows TZIDs.
- **macOS EventKit for M365 is unreliable** during Microsoft's EWS shutdown (Oct 2026 to Apr 2027).
- **M365 work tenants** now often need admin consent for `Calendars.Read`. Device-code sign-in is being auto-blocked, so prefer loopback + PKCE.
- **Google device flow** does not support Calendar scopes. Testing-mode refresh tokens expire after 7 days.
- **ICS library test results:**
  - arran4/golang-ical passed Windows TZIDs, comma EXDATE and RECURRENCE-ID parsing, but does no expansion.
  - teambition/rrule-go expanded correctly.
  - apognu/gocal failed several cases: avoid it.
- Sources: [Google: share calendar / secret address](https://support.google.com/calendar/answer/37648) · [Outlook publish missing](https://learn.microsoft.com/en-us/troubleshoot/exchange/outlook-on-the-web-issues/publish-calendar-option-missing-from-calendar-settings) · [Google Calendar scopes](https://developers.google.com/calendar/api/auth) · [MS desktop app registration](https://learn.microsoft.com/entra/identity-platform/scenario-desktop-app-registration) · [M365 admin consent change](https://blog.admindroid.com/microsoft-requires-admin-consent-for-apps-accessing-exchange-teams-apis/) · [EWS shutdown](https://mc.merill.net/message/MC1227454) · [TN3152 calendar access](https://developer.apple.com/documentation/technotes/tn3152-migrating-to-the-latest-calendar-access-levels.md)

---

## Appendix B: Settings and defaults

| Key | Default | Range / options |
|---|---|---|
| `grid_minutes` | 15 | 5, 6, 10, 15, 30, 60 |
| `min_cell_fill` | 0.34 | 0.1–1.0 |
| `lead_in` | 2m | 0–10m |
| `tail_after_stop` | 3m | 0–15m |
| `idle_threshold` | 10m | 2–60m |
| `max_unattended_turn` | 30m | 5m–4h |
| `parallel_attribution` | `last_prompt` | `last_prompt`, `split_even`, `longest` |
| `conflicts.prefer_client` | true | Give a single billable client key its actual overlap with internal work before applying meeting precedence (§6.1). The day uses the version 2 settings snapshot and inputs hash only when enabling the preference changes its proposals or conflicts. Other days retain their version 1 snapshot and hash. |
| `meeting_precedence` | `meeting_over_claude` | `meeting_over_claude`, `claude_over_meeting`, `conflict`. Applies to every coding agent; the UI labels them "Meeting over agent" and "Agent over meeting" (stored names unchanged, CODEX-PLAN.md §3.5) |
| `count_tentative` | true | bool |
| `weekly_goal_hours` | 40 | 1–168 hours, including fractions. Used for weekly pace in the day view. |
| `work_hours` | Mon–Fri 08:00–18:00 | per weekday ranges |
| `timezone` | system | IANA name |
| `review_time` | 17:30 | local time |
| `ticket_regex` | `[A-Z][A-Z0-9]+-\d+` | regex |
| `identity.emails` | `[]`, plus each repo's `git config user.email` | Emails used for git `--author` and calendar RSVP matching |
| `description_template` | `{repo} · {branch_ticket\|branch} — {top_commit_subjects\|top_paths}` | template |
| `prompt_retention_days` | 90 | 0 (don't store) – N days; `-1` = keep forever. Purges every text blob kind (§5.5) |
| `calendar_poll` | 10m | 5m–1h |
| `git_scan` | 15m | 5m–1h |
| `update.source` | `DefaultSource` baked in at release: GitHub Releases of the publishing repo; `off` in dev and snapshot builds | `github://…`, `https://…`, `file://…`, `off` |
| `update.channel` | `stable` | `stable`, `beta` |
| `update.check_interval` | 24h | 1h–7d |
| `server.preferred_port` | 47615 | 1024–65535 |
| `backups.daily_keep` | 7 | 1–60 |
| `mcp.enabled` | true | bool. Lets the user's Claude read and edit the timesheet through `tally mcp` (MCP-PLAN.md §3, §6); off: the plugin does not declare the server and the server refuses every tool except `status`. Shared by every agent: `tally install` does not register the server with Codex while it is off |
| `codex.enabled` | true | bool. Reads Codex session files as activity (CODEX-PLAN.md §3.1); off: the reader does nothing. Not part of `engine.inputsHash` |
| `codex.home` | `""` | Empty: `$CODEX_HOME` as the daemon sees it, else `~/.codex`. Otherwise an absolute local path (no UNC). Not part of `engine.inputsHash`; no UI field |

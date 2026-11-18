# MCP server for tally: implementation plan

| | |
|---|---|
| **Status** | Implemented (2026-11-13): every WP in §12 is built; see "As built" below and PLAN.md §15.3 for what is merged |
| **Date** | 2026-11-13 |
| **Builds on** | `docs/PLAN.md` §4.1, §5.1–5.3, §9, §10.5, §11, §15, §16; `docs/OPERATIONS.md` "Security model" |
| **Branches** | `wp/mcp-contracts`, `wp/mcp-read`, `wp/mcp-edit`, `wp/mcp-catalog`, `wp/mcp-plugin`, `wp/mcp-docs` |

**As built.** The code follows this plan in substance. Each WP's handoff in `docs/handoffs/` lists its deviations and why: `mcp-contracts.md`, `mcp-unarchive.md`, `mcp-read.md`, `mcp-edit.md`, `mcp-catalog.md`, `mcp-plugin.md`. The ones a reader is most likely to trip over:
- Output field names differ in places (for example `get_day` totals are `entry_minutes` and friends, and `task` is left out rather than `null`); the tools golden, `internal/mcpserver/testdata/tools.golden.json`, is the contract.
- `update_project` and `archive_project` select the item with `item` (an id or code), not `id`/`code`; `suggest_rule` also returns `create_rule_args`; `update_rule` takes `test_on` too.
- CLI renders ask a running daemon for `mcp.enabled` and are `unknown` only without one (§3 had them always `unknown`); `tally install --no-mcp` turns the setting off before the plugin step, and warns rather than aborts when the daemon's re-render is slow. Renders take `claude-plugin.lock`.
- Broad `dir` rules (`/`, home or above, or at or above a known repo root) are only created disabled and tested first: `suggest_rule` drafts them disabled with `test_on` and a `warning`, `create_rule` refuses them enabled, and `update_rule` will not turn an enabled rule into one (`mcp-catalog.md`).
- `set_day_status` approves the entries as they are at call time (it reads `entries_hash` itself); the description tells the model to re-read and confirm with the user if anything changed.
- The accept retry treats a changed description or confidence as a changed suggestion; dismiss, restore, ignore and unignore check their ids first; a write that may have been applied is never repeated (the accept retry resends only after a 409 `inputs_hash` refusal), and a result never fails once its write was applied (`mcp-edit.md`).
- `engine.inputsHash` leaves `mcp` out, so toggling MCP does not make in-flight accepts and approves stale (`mcp-plugin.md` §8).
- §6's read-only snippet (deny `mcp__plugin_tally_tally__*`, allow the read tools) does not work, because deny rules beat allow rules. The user guide denies each write tool by name instead.
- The hook budget acceptance in §12.2 was waived; linking the SDK costs about 2–3.5 ms at p95 per hook exec, and a hook-only `tally-hook` binary is the follow-up (OPERATIONS.md, known limitations).

## 0. Summary of decisions

1. **Shape:** a `tally mcp` stdio subcommand. It is a thin client of the existing HTTP API: it uses the bearer token through `internal/runtime/client` and starts the daemon lazily when it is down. The daemon gets no new listener and no new MCP endpoint.
2. **Packaging:** the generated plugin `tally@tally-local` declares the server in a rendered `plugins/tally/.mcp.json`, with the absolute path to `<data>/bin/tally` and the args `["mcp", "--data-dir", "<data>"]`. `tally install` and `uninstall` handle it because the plugin carries it. Self-update keeps the path, because the binary is replaced by a rename at the same path.
3. **On with the plugin:** a new setting, `mcp.enabled` (default `true`). Installing the Claude plugin turns MCP on with no extra question; `tally install --no-mcp`, the Integrations switch and `tally claude mcp off` turn it off. The renderer writes `.mcp.json` only when the setting is on, and the server also checks it on every call.
4. **Library:** the official `github.com/modelcontextprotocol/go-sdk` at v1.8.0, pinned exactly in `go.mod`. Adding it needs a CCR (§3 of PLAN.md lists the approved dependencies).
5. **Tools:** 25 tools in four safety tiers. Operations are grouped into one tool only when they share a tier, because MCP annotations are set per tool. There are no resources. There is one prompt (`review_day`), and the server sends `instructions` on initialize.
6. **Gating:** every tool carries MCP annotations. `set_day_status` (approve or reopen) also carries `_meta["anthropic/requiresUserInteraction"]: true`, so Claude Code prompts on every call, even in `bypassPermissions` (**unverified**: confirm in `wp/mcp-contracts`, §6). Archiving becomes reversible (a new unarchive API), so `archive_project` is an ordinary catalog write. Purge, rebuild, settings, calendars, plugin actions, updates, the raw event log and rule deletion are left out entirely.
7. **Privacy:** the API never serves blob text such as prompts or commands, and MCP does not wrap the endpoints that expose raw envelopes. The MCP layer also drops `meeting_url`, repo `user_email` and the settings snapshot. A canary test enforces all of this.
8. **Event sourcing:** writes go through the existing API, so they become ordinary events. A new envelope actor value, `mcp`, is set from a bearer-only `X-Tally-Actor` request header. This is not a payload or `type_version` change.
9. **Feedback loop:** MCP calls do appear as Claude activity: `PostToolUse` heartbeats fall inside a turn the user started anyway, which is honest time. The one real effect is that on today's date, the server's own heartbeats make `accept`'s `inputs_hash` stale. `accept_suggestions` refetches and retries once to handle this.

---

## 1. What exists (verified)

| Fact | Where |
|---|---|
| One binary; cobra commands in `cmd/`, one file per command; `main.go` → `cmd.Execute()` | `main.go:34-37`, `cmd/root.go` |
| 70 operations in OpenAPI 3.1, generated by `go run . openapi`; slices registered in `internal/api/register.go:24-29` (days, catalog, system, sources, live) | `api/openapi.yaml`, `Taskfile.yml` `gen` |
| `/api/*` accepts the bearer token **or** the cookie; `/control/*`, `/auth/code` and `/auth/sign-out-all` accept only the bearer token | `internal/api/server/security.go:79-94`, `bearerOK` at `:113` |
| The CLI client reads `daemon.json` and `auth.token`, uses no proxy and does not follow redirects; `DoJSON` sets only `Authorization` and `Content-Type` | `internal/runtime/client/client.go:42-58`, `:88-129` (headers at `:101-103`) |
| Lazy daemon start used by `tally open`: `startDaemon(ctx, p)` asks the service manager or spawns, then waits until ready | `cmd/daemon.go:218-241`, used at `cmd/open.go:93` |
| A spawned daemon's env keeps `CLAUDE_CONFIG_DIR` and strips the other `CLAUDE_*` variables | `internal/runtime/runtime.go:242-275` (`DaemonEnv`) |
| Plugin renderer: embedded templates, `RenderFiles` → `RenderTo` (atomic, never removes the live folder, `removeStale` deletes files no longer rendered); hook command is absolute, exec form | `internal/claudeplugin/render.go:105-145`, `:151`, `:160`, `:255`; templates in `internal/claudeplugin/template/` |
| Hook executable choice: prefers `tally-hook`, then `<data>/bin/tally`, then the invoked exe (symlinks kept) | `render.go:308-332`; `manager.go:157-162`; compose passes `InvokedExe()` at `internal/app/compose/compose.go:273-277`; install at `cmd/install.go:58` |
| Uninstall removes the plugin and then the marketplace through the `claude` CLI | `internal/claudeplugin/manager.go:225-256` |
| Envelope `actor` column is free `TEXT` with **no CHECK** constraint; the Go enum is `user|daemon|cli` | `internal/store/migrations/00001_init.sql:16`; `internal/events/envelope.go:43-51`, `:72`; `api/openapi.yaml:776-781` |
| Commands hard-code `Source: user, Actor: user` | `internal/commands/day/day.go:400-403`; `internal/commands/catalog/service.go:94-102`; `internal/api/system/settings.go:56`; `internal/api/system/sysinfo.go:162`; `internal/api/sources/handlers.go:247` |
| Projections never read `actor`; the UI shows it only in the event log | `ui/src/routes/system/EventLog.tsx:47` |
| Free text (prompt, command, …) is stored in `blobs`, and **no API handler returns blob bytes**. The only blob code in `internal/api` is purge | `PLAN.md` §5.5; `internal/api/system/sysinfo.go:222-250` |
| Calendar URLs and passwords are write-only ("never returned"). Attendee emails are never stored (only `attendee_count`). The organizer email is stored in `calendar.event_upserted`, so it reaches the API only through `GET /api/events` | `api/openapi.yaml:198-206`; `internal/model/inputs.go:150-152` |
| `MeetingBlock.meeting_url` is served in the DayModel | `api/openapi.yaml:1225` |
| `Repo.user_email` is served by `listRepos` | `api/openapi.yaml:1642` |
| Accept checks `inputs_hash` inside the command; a stale hash returns 409 with reason `inputs_hash` | `internal/commands/day/proposals.go:25-46` |
| Rules: an identical rule (same match and priority) is a 409; `updateRule` needs the full body (`priority, enabled, match, then`) plus an optional `expected_version` or `If-Match`; the version comes from the `ETag` of `GET /api/rules/{id}`; rule delete is a hard `rule.deleted` | `internal/commands/catalog/rules.go:133-152`, `:176-209`; `api/openapi.yaml:1821-1842`; `ui/src/routes/rules/RulesView.tsx:42-80` |
| `testRule` tests a stored rule as if it were enabled, so a disabled draft can be tested | `internal/commands/catalog/rules.go` (TestRule sets `rule.Enabled = true`, around `:282-288`) |
| "Remember this" exists **only in the UI**: `ruleFrom` uses the longest overlapping Claude turn's attribution key to make a `repo` rule, or a `dir` rule for a `dir:<path>` key (priority 100), or else the meeting title to make an anchored `calendar_title_regex` rule (110), then a confirm dialog POSTs `/api/rules` | `ui/src/timeline/SelectionPanel.tsx:227-255`; `ui/src/timeline/RememberThisDialog.tsx` |
| ~~Archive is one-way~~ (true when this plan was written). **Now reversible:** `POST /api/{clients,projects,tasks}/{id}/unarchive` and the `*.unarchived` events (CCR MCP-2, `wp/mcp-unarchive`), and the Projects page's Unarchive | `docs/ccr/MCP-2.md`; `docs/handoffs/mcp-unarchive.md`; `docs/USER-GUIDE.md` "Projects" |
| Undo and redo cover entry and day events only, not catalog or rules | `PLAN.md` §9, "Phase 4 H" |
| Hook capture keeps these `tool_input` keys: `file_path, path, notebook_path, pattern, glob, command, description (≤512 B), url, query, subagent_type, skill`. `tool_response` is reduced to its size | `PLAN.md` §4.3 step 3 |
| In-process test daemon pattern: `compose.Options{Plugin: plugintest.NewFake(), IsolateClaude: true}`, `app.RunDaemon` on port 0, then `client.Connect` | `internal/app/compose/compose_test.go:40-69` |
| Lifecycle test with real binaries and a fake `claude` CLI that records calls | `internal/e2e/lifecycle/lifecycle_test.go:219-319`, `sandbox_test.go:25-52` |
| Hook cold-start gate: init is about 1.1–3.6 ms; p95 budget 30 ms (60 ms on Windows) | `docs/handoffs/A.md:98-103`; `Taskfile.yml` `bench:hook` |
| Claude Code (2.1.325 installed locally) loads `.mcp.json` from the plugin root, or `mcpServers` in plugin.json, connects the servers of enabled plugins at session start, and names their tools `mcp__plugin_<plugin>_<server>__<tool>`. Since 2.1.281, `claude plugin validate` checks MCP entries | code.claude.com/docs plugins-reference and mcp |
| Claude Code honours `readOnlyHint` (runs read-only calls in parallel), `idempotentHint`, and `_meta["anthropic/requiresUserInteraction"]` (prompt on every call, even in bypass mode, with no "don't ask again"). The limits are a warning at 10k tokens and a cap at 25k tokens (`MAX_MCP_OUTPUT_TOKENS`). MCP prompts become slash commands | code.claude.com/docs/en/mcp |

**Side finding (UI, not MCP):** `ruleFrom` (`SelectionPanel.tsx:228-231`) builds `{kind: 'repo', value: <lane key>}`. For activity outside git, the lane key is `dir:<path>` (`internal/model/catalog.go:119-121`), so the result is a `repo` rule with value `dir:/…`. That rule never matches, or is refused. The Go port below maps a `dir:` lane to `kind: dir` instead. Log this as a UI follow-up.

---

## 2. Shape: `tally mcp` over stdio (decision)

**Recommended:** `tally mcp [--data-dir <dir>]`, which speaks MCP over stdin and stdout (JSON-RPC, newline-delimited). Each tool call is one or a few authenticated HTTP calls to the daemon through `internal/runtime/client`.

| Criterion | stdio subcommand (chosen) | Streamable HTTP inside the daemon | Generic OpenAPI→MCP bridge |
|---|---|---|---|
| Auth | Reads `auth.token` itself, the same as every CLI command. No secret is written into config | Claude Code would need the token in `headers` in the rendered `.mcp.json`, which is a 0644 file in the marketplace dir, or a shell `headersHelper`, which is awkward on Windows | Same problem as HTTP |
| Daemon down | Starts it lazily with the same `startDaemon` as `tally open` | Cannot start itself; the server shows as failed until the next session | Fails |
| Port changes (preferred port busy, after an update) | Re-reads `daemon.json` on each reconnect | A URL baked into config goes stale until the next re-render and the next session | Same |
| Windows | Exec form, `tally.exe`, no shell. The same mechanism the hooks already use | Works, but auth (above) is the blocker | Works, same issues |
| Blast radius | A client of the API, so it gets exactly the API's validation, locks and 409/423 behaviour | MCP protocol churn moves into the long-running daemon, which must restart to pick up changes | 70 ops at the wrong granularity, including purge and update |
| Testability | In-memory transports against an in-process daemon | Needs HTTP tests | n/a |

Behaviour:
- **Startup must be fast and must never fail on a down daemon.** Claude Code connects at session start, and the SessionStart hook is starting the daemon at the same moment. `initialize` and `tools/list` need no daemon.
- **Before each call:** connect (`client.Connect`). On `ErrNoDaemon`, a refused connection or a failed health check, run the injected `EnsureDaemon` (cmd passes a closure over `startDaemon`) with a 10 s budget, then reconnect. A client is cached for 30 s, and on any transport error the cache is dropped and `daemon.json` is re-read, since the port may have changed after a restart or update.
- **If the daemon still cannot be reached:** the tool returns `isError: true` with the text "tally's daemon is not running and could not be started: <err>. Run `tally start` or `tally doctor`."
- **stdout is the protocol.** Nothing else may ever go to stdout: no warnings (`warnNotInstalled` already writes to stderr), no cobra output. Logs go to stderr, which Claude Code keeps as server logs, at warn level by default. Never log tool arguments, because descriptions are user text (PLAN.md §10.7).
- **Concurrency:** one `tally mcp` process per Claude session. Each process is stateless apart from small caches (catalog 30 s, settings 30 s). The daemon stays the single writer.
- **Version skew:** after a self-update, sessions that are already running keep the old `tally mcp` process. The API contract is additive (`info.version: "1"`), so that works. `status` reports both versions and adds `version_skew: true` with the advice "start a new Claude session".
- **Cross-platform specifics:** an absolute exe path in exec form; on Windows the JSON paths have escaped backslashes. Stdin EOF means a clean exit. There is no signal handling beyond context cancellation.
- **Other MCP clients** (Claude Desktop, other agents) get documented manual config: `{"command": "<data>/bin/tally", "args": ["mcp"]}`. The `mcp.enabled` check applies to them too.

---

## 3. Packaging in the plugin (decision)

Render a fifth file, `plugins/tally/.mcp.json`, from a new template, `internal/claudeplugin/template/mcp.json.tmpl`, beside `hooks/hooks.json`. Do not use inline `mcpServers` in `plugin.json`: a separate file keeps plugin.json byte-stable and follows the pattern of `HooksFile`.

```json
{
  "mcpServers": {
    "tally": {
      "command": "/Users/me/Library/Application Support/tally/bin/tally",
      "args": ["mcp", "--data-dir", "/Users/me/Library/Application Support/tally"]
    }
  }
}
```

- **Tool names in Claude Code:** `mcp__plugin_tally_tally__<tool>`. The server registers as `plugin:tally:tally`. Keep tool names at 24 characters or fewer; the 128-character limit is far away.
- **Command:** add `MCPCommand(dataDir, exe)` beside `HookCommand` (`render.go:308`). It returns `<data>/bin/tally[.exe]` if that exists, otherwise the invoked exe (absolute, symlinks kept, for the same Homebrew reason). It **never** returns `tally-hook`, because the MCP server needs the full binary. `RenderConfig` gets `MCPCommand string` and `MCP MCPMode`.
- **`MCPMode` is tri-state:** `on` renders the file, `off` leaves it out (`removeStale` deletes an old one, `render.go:255`), and `unknown` keeps whatever is on disk. A CLI render without a DB (`cmd/install.go:58`, `cmd/claude.go:66`) has no access to the setting. With `unknown` it does not flap against the daemon's render.
- **Swap order:** put `.mcp.json` before `PluginManifestFile` in `swapOrder` (`render.go:151`), so the version that announces it comes last.
- **Who reads the setting:** the daemon's manager (`compose.go:277`) gets `MCPEnabled func(ctx) (bool, error)`, which reads `mcp.enabled` from the settings projection.
- **Re-render on change:** re-render when a `settings.changed` event for `mcp.enabled` is appended. Hook this through the existing `compose.Bridge` `OnAppend` path. The change takes effect at the next Claude session, or after `/reload-plugins` in an interactive session.
- **Install, uninstall, update:**
  - Install: no question. `mcp.enabled` defaults to `true`, so installing the plugin renders `.mcp.json`. After the plugin step, `tally install` prints one line: "Claude can read and edit your timesheet through MCP; what you ask about is sent to your Claude model provider. Turn it off with `tally claude mcp off`." `--no-mcp` sends `PUT /api/settings {"mcp":{"enabled":false}}` to the daemon (already running at that step, §10.3 step 3), which re-renders. An existing explicit `false` is kept on reinstall.
  - Uninstall: needs no change. `claude plugin uninstall` removes the plugin, and the server goes with it (`manager.go:225-256`).
  - Update: `go-selfupdate` replaces `<data>/bin/tally` by rename (§12.3), so the path in `.mcp.json` stays valid. The daemon re-renders on start (plugin version bump), and `.mcp.json` is unchanged byte for byte.
- **CLI:** add `tally claude mcp on|off|status`, a thin wrapper over the settings API with the daemon lazily started, for headless users.
- **Integrations page:** a "Claude can read and edit your timesheet (MCP)" switch with one line of privacy text and a link to the user guide.

---

## 4. Go MCP library (decision)

**Use `github.com/modelcontextprotocol/go-sdk` v1.8.0**, pinned exactly in `go.mod`. Its own `go.mod` requires Go 1.25, and tally uses 1.27.

Why this one:
- It is the official SDK, at a stable v1 with a compatibility promise, and it tracks the protocol revisions Claude Code speaks (2025-11-25 and 2026-07-28).
- It has typed tools: `mcp.AddTool[In, Out]` infers the input and output JSON Schema from Go structs (via `google/jsonschema-go`) and validates input. That fits the repo's code-first, typed style (huma on the API side).
- It has `ToolAnnotations`, tool `_meta`, `ServerOptions.Instructions`, prompts, `StdioTransport`, and `NewInMemoryTransports` for tests.
- Compared with `mark3labs/mcp-go`: that is a community project with a looser API-stability record and hand-built schemas. Nothing in tally depends on it.
- Compared with hand-rolling: initialize, capabilities, tools, prompts, cancellation and two protocol revisions add up to about 600 lines that tally would then own through future protocol revisions. The SDK is cheaper.

Policy and costs:
- `go.mod` is orchestrator-owned, and §3 of PLAN.md lists the approved libraries. So `wp/mcp-contracts` adds `docs/ccr/MCP-1.md` and a §3 row.
- No new pinned *tool* is needed in `Taskfile.yml` `setup:tools`, since this is a library.
- New indirect modules: `google/jsonschema-go`, `yosida95/uritemplate/v3`, `segmentio/encoding`, `segmentio/asm`, `golang-jwt/jwt/v5` (auth subpackages; linked only if imported). Import only `github.com/modelcontextprotocol/go-sdk/mcp`.
- **Risk to the hook budget:** `cmd` imports everything, so the SDK's package `init` runs on every `tally hook`. `wp/mcp-read` must run `task bench:hook` and report the `GODEBUG=inittrace=1` delta. Keep all SDK construction inside `RunE`; no package-level `mcp.NewServer`. The current margin is about 25 ms on Linux and macOS and about 38 ms on Windows, so a regression is unlikely but must be measured.
- `[verify]` in `wp/mcp-read`: that typed tools also emit a JSON `TextContent` when the handler returns none. Claude Code reads `content`. If the SDK does not do it, set it explicitly.

---

## 5. Tool catalogue

### 5.1 Conventions (all tools)

- **Times:**
  - Outputs are RFC 3339 with the **local offset** of the day's zone (`2026-11-12T09:00:00-06:00`), plus `minutes` as an integer.
  - Inputs accept RFC 3339 or `HH:MM`. `HH:MM` is resolved on `date` in the day's `timezone`. A wall time that is skipped or repeated by DST is an error asking for an explicit offset.
  - `date` defaults to today in the daemon's zone, taken from `getSettings.timezone`. A `system` zone with no IANA name surfaces the 409 from `getDay` as a tool error with its problem text.
- **Projects and tasks in inputs:** `project` is a project id or code, matched case-insensitively among active items. `task` is a task id or code within that project. An ambiguous or unknown value is a tool error that lists the candidates (`id`, `code`, `name`, `client`).
- **Outputs name things:** `{id, code, name}` for project, task and client, so the model rarely needs a second lookup. Catalog lookups are cached for 30 s.
- **Versions:**
  - Entry outputs include `version`. Entry write tools take `date` and `entry_id` with an optional `expected_version`.
  - When `expected_version` is omitted, the tool reads the day and uses the current version. That is last-writer-wins, the same as a fresh UI action.
  - A 409 is returned as a tool error carrying the problem `detail` and "call get_day again".
- **Errors:** 4xx problem documents (`detail` plus `errors[].message`) become `isError: true` tool results with that text verbatim, so the model sees the rules API's refusal text exactly as the UI does. A 423 adds "the day is approved; ask the user before reopening it (set_day_status)".
- **Write results** always include `correlation_id`, which `undo` accepts. They also include the changed `entries` (compact form), `deleted_entry_ids` and `days[]` (`{date, status}`). They never include `inputs_hash` or `entries_hash`; the tools handle those internally.
- **Input field names:** avoid `file_path`, `path`, `notebook_path`, `command`, `pattern`, `glob` and `url`. tally's own hook keeps those keys from `tool_input` (PLAN.md §4.3), and the path keys would feed `path_glob` attribution. `description` is unavoidable and acceptable: it is kept truncated to 512 B in the purgeable hook payload blob.
- **Output budget:** `get_day` in summary mode must stay under about 6k tokens for a heavy day. Test this with the P5-perf heavy-day fixture. `detail: "full"` adds lanes, capped at 200 blocks with `truncated: true`.

### 5.2 Tiers

| Tier | Meaning | Annotations |
|---|---|---|
| **R**: read-only | No events | `readOnlyHint: true`, `openWorldHint: false` |
| **U**: undoable write | Entry and day events; reversible with `undo` | `readOnlyHint: false`, `destructiveHint: false` (set explicitly, because the MCP default is `true`), `openWorldHint: false`. `delete_entries` and `merge_entries` use `destructiveHint: true` (soft deletes, still undoable) |
| **C**: catalog write | Catalog and rule events; reversed with a compensating edit, not `undo` | `destructiveHint: false`, `openWorldHint: false` |
| **G**: gated | Locks, unlocks, or cannot be reversed | `destructiveHint: true` plus `_meta["anthropic/requiresUserInteraction"]: true` |

### 5.3 Tools (25)

| # | Tool | Wraps (operationId) | Inputs | Output | Tier |
|---|---|---|---|---|---|
| 1 | `status` | `getSettings`, `GET /control/health` | none | `tally_version` (daemon), `server_version`, `version_skew`, `timezone`, `today`, `iso_week`, `grid_minutes`, `mcp_enabled` | R |
| 2 | `get_day` | `getDay` (+ `listProjects`, `listTasks`, `listClients`, cached) | `date?`, `detail?: summary\|full` | `date`, `timezone`, `status`, `ready_for_review`, `totals` (minutes: entry, proposed, gap, marked, `by_project[]`), `unresolved` (the definition of `daymodel.Unresolved`, recomputed client-side from the same fields), `entries[]` `{id, version, start, end, minutes, project, task, description, billable, origin}`, `suggestions[]` `{id, start, end, minutes, project\|null ("needs project"), task, billable, confidence, description, evidence[] {kind, label, minutes}, conflict_ids}`, `gaps[]`, `gap_marks[] {gap_id, start, end, kind}`, `conflicts[] {id, kind, start, end, detail, entry_ids, suggestion_ids, candidates[] {project, task, billable, rule_id, label, minutes, source}}`. `full` adds `meetings[] {title, start, end, rsvp, status, counted, project}`, `agents[] {lane_key, label, branch, agent, turns, minutes}` (named `claude[]` before Codex, docs/CODEX-PLAN.md §3.6), `commits[] {repo, sha(12), subject, at}` and evidence `ref`s | R |
| 3 | `get_week` | `getWeek` | `week?` (`2026-W46`) or `date?` | `days[] {date, status, minutes, unresolved, by_project[]}`, `totals` | R |
| 4 | `list_projects` | `listClients`, `listProjects`, `listTasks` | `include_archived?` (default false) | Tree: `clients[] {id, code, name, archived, projects[] {id, code, name, billable_default, external_refs, archived, tasks[]}}`, plus `unassigned_projects[]` | R |
| 5 | `list_rules` | `listRules`, `listRepos` | none | `rules[]` in priority order `{id, priority, enabled, match {kind, value, repo_id?, repo_name?}, then {project, task, billable, description_template}, ties[]}` (ties = equal-priority enabled ids, the same as the UI's `samePriority`), `repos[] {id, name, root}` (**no `user_email`, no `remote_url`**) | R |
| 6 | `test_rule` | `testRule` | `rule_id`, `date` | `date`, `minutes`, `matches[] {kind, label, start, end, minutes, rule_id?, project_id?}`, `shadowed_by[]`, `ties[]` | R |
| 7 | `suggest_rule` ("Remember this", step 1) | `getDay`, `listRules` | `date`, exactly one of `entry_id` / `suggestion_id`, `project?`, `task?` (default: the item's own project) | `rule` (a `RuleBody` draft: `match`, `then`, `priority` 100 or 110, `enabled: true`), `based_on` (the lane or meeting it came from, with minutes), `duplicate_of?` (an existing rule with the same match and priority) | R |
| 8 | `accept_suggestions` | `getDay` → `acceptProposals` | `date?`, `suggestion_ids[]` or `all: true` | Write result (created entries). On a 409 `inputs_hash`, refetch once: if every requested id is still current, retry; otherwise return an error listing the current suggestions | U |
| 9 | `dismiss_suggestions` | `dismissProposals` / `undismissProposals` | `date?`, `suggestion_ids[]`, `restore?` | Write result | U (`idempotentHint: true`) |
| 10 | `create_entry` | `createEntry` | `date`, `start`, `end`, `project?`, `task?`, `description?`, `billable?` | Write result (an entry crossing midnight comes back split, as the API does) | U |
| 11 | `update_entry` (edit, move, resize, **assign project**) | `getDay` (version) → `patchEntry` | `date`, `entry_id`, `expected_version?`, `start?`, `end?`, `project?` (`""` clears), `task?` (`""` clears), `description?`, `billable?` | Write result | U |
| 12 | `split_entry` | `splitEntry` | `date`, `entry_id`, `at`, `expected_version?` | Write result (both halves) | U |
| 13 | `merge_entries` | `mergeEntries` | `date`, `entry_ids[≥2]` (the tool fills in `expected_versions`) | Write result (the survivor is the earliest-starting entry) | U, destructive |
| 14 | `delete_entries` | `deleteEntries` | `date`, `entry_ids[≥1]` | Write result | U, destructive |
| 15 | `fill_gap` | `createEntry` when `as = project`, otherwise `markGap` | `date`, `start`, `end`, `as: project\|break\|personal\|non_billable\|unknown` (`unknown` → `unknown_ack`), `project?`, `task?`, `description?` | Write result (entry or `gap_marks[].gap_id`) | U |
| 16 | `unmark_gap` | `unmarkGap` | `gap_id` | Write result | U (`idempotentHint: true`) |
| 17 | `resolve_conflict` | `resolveConflict` / `ignoreConflict` / `unignoreConflict` | `date`, `conflict_id`, `action: give\|split_even\|ignore\|unignore`. For `give`, use `entry_id` (overlap) or `candidate_id` from `get_day`. Legacy `candidate {project_id, task_id, billable, rule_id}` filters must match one candidate. For `split_even`, pass the optional `candidate_ids` reviewed in `get_day` to guard against changes to the set | Write result | U |
| 18 | `undo` | `undo` / `redo` | `correlation_id`, `redo?` | Write result; 409 "already undone" or "superseded" passed through | U |
| 19 | `export` | `exportEntries` | `from`, `to`, `format: csv\|json` | `file` (absolute path under `<data>/exports`), `days`, `skipped`, `already_exported`, `reused` | U (`idempotentHint: true`; approved days only; writes a local 0600 file) |
| 20 | `create_project` | `createClient` / `createProject` / `createTask` | `kind?: client\|project\|task` (default project), `code`, `name`, `client?` (project), `project?` (task), `billable_default?`, `external_refs?` | The created item | C |
| 21 | `update_project` | `getX` (ETag) → `patchClient` / `patchProject` / `patchTask` | `kind?`, `id` or `code`, `name?`, `code?`, `billable_default?`, `client?`, `external_refs?` (replaces the map) | The updated item | C |
| 22 | `create_rule` ("Remember this", step 2) | `createRule` (+ `testRule` when `test_on`) | `match {kind, value, repo?}` (`repo` takes a repo id or name and is resolved), `project`, `task?`, `billable?`, `description_template?`, `priority?` (0 = the kind's default), `enabled?` (default true), `test_on?` (a date) | `rule` and, when asked, `test` (as in `test_rule`); identical-rule 409 and invalid-regex 422 text passed through | C |
| 23 | `update_rule` (edit, **disable**, **reprioritise**) | `getRule` (ETag) → `updateRule` (full body, `expected_version` from the ETag) | `rule_id`, `enabled?`, `priority?`, `match?`, `project?`, `task?`, `billable?`, `description_template?` | `rule`, `ties[]` after the change | C (`idempotentHint: true`) |
| 24 | `set_day_status` (**approve** / **reopen**) | `getDay` (`entries_hash`) → `approveDay` / `reopenDay` | `date`, `status: approved\|open` | `{date, status, approved_at}`; 409 stale or already approved, 422 future date, passed through | **G** |
| 25 | `archive_project` (archive / **unarchive**) | `archiveClient` / `archiveProject` / `archiveTask`, and the new `unarchiveClient` / `unarchiveProject` / `unarchiveTask` (§12.1) | `kind?`, `id` or `code`, `restore?` (true unarchives) | The item with its `archived` state | C (`idempotentHint: true`) |

"Remember this" over MCP is `suggest_rule`, then the user confirms, then `create_rule`. To test a draft first, call `create_rule` with `enabled: false` and `test_on: <date>`, then `update_rule enabled: true`. This works because `testRule` evaluates a disabled rule as if it were enabled. The Go port of `ruleFrom` goes in `internal/mcpserver/remember.go`:
- Take the Claude lanes that overlap the item and pick the one with the largest overlap. A key `dir:<path>` gives `{kind: dir, value: <path>}`; any other key gives `{kind: repo, value: <repo_id>}`, priority 100.
- Otherwise take the longest overlapping counted meeting: `{kind: calendar_title_regex, value: "^" + regexp.QuoteMeta(title) + "$"}`, priority 110.
- Otherwise return an error: "no repo or meeting evidence to base a rule on".

### 5.4 Left out (with reasons)

| Operation(s) | Why |
|---|---|
| `purgeBlobs`, `rebuildProjections`, `createBackup`, `applyUpdate`, `checkUpdate`, `rollbackUpdate`, `runDoctor`, `getSystem` | System administration with irreversible effects or path-heavy output. The CLI and UI already cover them |
| `putSettings`, `getSettings` (except inside `status`) | `prompt_retention_days` triggers purges, and `timezone` and `work_hours` move every day. Too much consequence for a chat tool |
| `addCalendar`, `patchCalendar`, `removeCalendar`, `testCalendar`, `syncCalendar`, `listCalendars` | Adding a calendar puts a secret URL or password into the model's context, and the change affects egress |
| `installClaudePlugin`, `repairClaudePlugin`, `uninstallClaudePlugin`, `setTranscriptRetention`, `getClaudeIntegration` | They edit Claude Code's own config; a tool must not reconfigure the host it runs in |
| `listEvents`, `stream` | Raw envelopes expose organizer emails, absolute paths and blob ids. That is an audit surface, not a timesheet surface |
| `deleteRule` | A hard delete that `undo` cannot reverse. `update_rule enabled:false` does the same job reversibly |
| `shiftEntries`, `snapEntries` | Pointer and keyboard gestures; `update_entry` covers the intent. Add later if needed |
| `getLive`, `listRepos` (standalone), `patchRepo`, `getClient`, `getProject`, `getTask`, `getRule` | Folded into other tools (`list_rules` carries repos), or of low value |

### 5.5 Prompts, resources, instructions

- **Server `instructions`** (sent on initialize, about 150 words) cover:
  - the domain: suggestions versus entries, gaps, conflicts and approved days;
  - times are local;
  - every write returns a `correlation_id`, and `undo` reverses it;
  - **never call `set_day_status` unless the user explicitly asked for that action in this conversation**, and confirm before archiving;
  - prefer `suggest_rule`, then confirmation, then `create_rule`;
  - tally never shows prompt or command text.
- **One prompt, `review_day(date?)`:** "Review my timesheet for <date>: call get_day; walk me through gaps, conflicts, needs-project and low-confidence suggestions; propose concrete tool calls and wait for my go-ahead; do not approve the day unless I say so." It is portable to other MCP clients.
- **No resources.** Day data is mutable and parameterised, so tools serve it better. Claude Code's `@` resource mentions add nothing that `get_day` does not.
- **No plugin skills.** A skill would ship even when MCP is off, which would confuse users.

---

## 6. Safety: gating summary

- **Rely on Claude Code's permission system as the baseline.** Every tool prompts on first use unless the user allows it. The user can allow or deny individual tools, for example deny `mcp__plugin_tally_tally__set_day_status`.
- **`requiresUserInteraction` on approve and reopen only.** This is the strongest gate Claude Code offers. Clients that do not support it still see `destructiveHint: true`, plus the instruction text.
  - **Confirmed 2026-11-13** in [Claude Code's MCP docs](https://code.claude.com/docs/en/mcp#require-approval-for-a-specific-tool). The key is `_meta["anthropic/requiresUserInteraction"]` on the tool's `tools/list` entry, and the value must be the JSON Boolean `true`. Claude Code prompts on every call in default, `acceptEdits`, `auto` and `bypassPermissions` modes, offers no "don't ask again", and allow rules and PreToolUse `allow` hooks do not skip it. In `dontAsk` mode, and in `-p` runs using `--permission-prompt-tool`, the call is **denied**. The docs state no minimum version.
  - **Second layer (user guide):** suggest `"ask": ["mcp__plugin_tally_tally__set_day_status"]` in the user's settings. Ask rules beat allow rules and still prompt in `bypassPermissions`. Plugins cannot ship permission rules.
  - Annotations (`readOnlyHint`, `idempotentHint`) affect only parallelism and reconnect retries in Claude Code, not prompting. Set them correctly anyway, for other clients.
- **Server-side switch:** `mcp.enabled` (on by default). The server rechecks it every 30 s and refuses every tool except `status` when it is off. That covers manually configured third-party clients, which tally does not render for.
- **No separate "read-only mode" setting (decided, §13).** Claude Code's per-tool deny rules already provide one (`"deny": ["mcp__plugin_tally_tally__*"]` plus explicit allows for the read tools; the user guide gives the snippet).
- **Approve stays in, gated, rather than out.** Approving is the natural end of a review conversation, and reopening reverses it. Export reads only approved days, so a wrong approval surfaces at export time, and export is idempotent and local.

---

## 7. Privacy

What the MCP server returns goes to the user's model provider through Claude Code. That is a new way for tally data to leave the machine, so:

1. **Never exposed (by construction):** prompt, command, assistant-message, error, compact-summary and custom-instruction text, and redacted hook payloads. No API endpoint serves blob bytes, and MCP wraps none of `listEvents`, `stream`, `exportEvents` or `runDoctor`. A **canary test** enforces it:
   - stage a scenario whose spool records carry `text.prompt`, `text.command` and `text.last_assistant_message` with the value `CANARY-7c1e…`;
   - add a meeting with `meeting_url` `https://meet.example/x?pwd=CANARY…` and a repo whose `user_email` is a canary;
   - call every R tool (with `detail: full`) and every write tool's result;
   - assert that no response byte contains a canary.
2. **Never exposed:** calendar URLs and passwords (the API never returns them; the calendar tools are out), attendee emails (never stored), organizer emails (only in events, which are out).
3. **Dropped by the MCP layer by default:**
   - `MeetingBlock.meeting_url` (it can carry passcodes);
   - `Repo.user_email` and `remote_url`;
   - the DayModel `settings` snapshot;
   - opaque evidence refs (session and prompt ids) in summary mode;
   - `ActivityLane.repo_root` in `get_day` (the label is enough; `list_rules` gives the root where it is needed to tell repos apart).
4. **Exposed on purpose (it is the timesheet):** project, client and task names and codes, entry descriptions, meeting titles and RSVP, repo names, branch names, commit subjects and short SHAs, minutes. The user guide and OPERATIONS.md say so plainly.
5. **On by default, with an off switch:** `mcp.enabled` defaults to on, so installing the Claude plugin is the consent to item 4. `tally install` says so in one line, and the user guide, OPERATIONS.md and README say so plainly. There is **no** setting that exposes more: no tool can reach blob text, and none should be added. There are no finer opt-outs (decided, §13): meeting titles and commit subjects are sent like the rest of the timesheet.
6. **What tally itself captures about MCP use:**
   - the hook records each MCP call as a `PostToolUse` with `tool_name` `mcp__plugin_tally_tally__…`;
   - `tool_input` is reduced to the kept keys (only `description`, truncated, survives from these tools' inputs, because §5.1 avoids the path and command keys);
   - `tool_response` is reduced to its size.
   It stays local and is purged by retention.

---

## 8. Event-sourcing fit and the actor marker

- **Writes are ordinary commands.** Every MCP write is an existing API operation, so validation, the 423 day lock, 409 optimistic concurrency, `inputs_hash` and `entries_hash` checks, undo and SSE `day.changed` all apply unchanged. An open UI updates live when Claude edits the day.
- **Add `events.ActorMCP = "mcp"`** (`internal/events/envelope.go:47-51`; the Go enum tag at `:72`):
  - The `actor` column is free `TEXT` with no CHECK (`00001_init.sql:16`), and no projector reads it. So this is **not** a payload or `type_version` change and needs no migration or upcaster.
  - It *is* a C2 contract change: the enum in the Go struct tag and in `api/openapi.yaml:776-781`, followed by `task gen` (spec, `ui/src/api/schema.d.ts`). An older binary after a rollback reads `"mcp"` as an opaque string. `EventLog.tsx:47` already shows `actor` as text.
  - `source` stays `user`, because the user directed the change.
- **Transport:** the MCP client sends the request header `X-Tally-Actor: mcp`.
  - In `internal/api/server/security.go`, after `bearerOK` succeeds (`:87`, `:94`), a middleware stores the actor in the request context. Only `mcp` and `cli` are allowed; other values get a 400.
  - The header is **ignored on cookie-authenticated requests**, so a browser cannot claim to be anything but the user.
  - `internal/runtime/client` gains `Client.SetHeader(k, v)` and `DoJSONHeader` (returning response headers for `ETag`).
- **Plumbing:** `events.ActorFrom(ctx)`, defaulting to `ActorUser`, replaces the hard-coded `ActorUser` in `commands/day/day.go:401` (the tx already holds `c.ctx`), `commands/catalog/service.go:100`, `api/system/settings.go:56`, `api/system/sysinfo.go:162` and `api/sources/handlers.go:247`.
  - Optional in the same WP: the CLI's client sends `cli`, which fixes today's mislabelling of CLI-initiated user events.
- **What it buys:** an audit trail (filter the event log by actor), and a later UI badge or "undo everything Claude did today" built on existing correlation ids. Undo itself needs no change: it compensates by correlation id regardless of actor, and the compensating events carry the actor of whoever undid them.

---

## 9. Feedback loop: MCP calls as tally activity

- **Yes, they show up.** Claude Code fires `PostToolUse` (matcher `*`) for MCP tools. tally records them as heartbeats of the current turn, and the turn exists anyway because the user prompted. Time spent reviewing a timesheet in Claude is real time. It is attributed like any other Claude activity: to the session's cwd repo, or `dir:<cwd>`.
- **Is it a problem?** Mostly not:
  - **Editing a past day** creates activity today, not on the edited day.
  - **Editing today:** heartbeats extend today's open turn. The engine pins user entries and only proposes in uncovered time (§6.1 step 6), so edits are not overwritten.
  - **Real side effect 1, stale `inputs_hash`.** On today's date, the asynchronous hooks of `get_day` and later calls can change today's `inputs_hash` between read and accept, giving a 409. `accept_suggestions` reads and accepts back to back and retries once (§5.3 row 8). A suggestion that covers the ongoing activity can change id and is reported as gone.
  - **Real side effect 2, attribution.** If the user always runs Claude from one directory to do timesheets, a `dir` rule can map that time to an admin project. The user guide says so. Automatic special-casing is open question Q5.
- **No recursion:** the MCP server does not trigger hooks. Hooks fire in Claude Code, not in `tally mcp`.

---

## 10. Testing

| Layer | Test | Where |
|---|---|---|
| Tool behaviour | Each tool against an **in-process composed daemon** (the pattern at `compose_test.go:40-69`: port 0, temp data dir, `plugintest.NewFake()`, `IsolateClaude`), staged from C5 scenarios (`internal/app/scenario`), driven through go-sdk `NewInMemoryTransports` and a `ClientSession`. Happy paths, plus the 409, 422 and 423 mappings (problem text verbatim), `HH:MM` and DST resolution, project and code resolution, ambiguity errors | `internal/mcpserver/*_test.go`. Extract the daemon starter into `internal/app/compose/composetest` so both packages share it |
| Accept race | Append a `claude.hook` event between the tool's read and its accept (an injected client hook); expect one transparent retry. A second staleness case returns the "suggestions changed" error | `internal/mcpserver/accept_test.go` |
| Privacy canary | §7 item 1 | `internal/mcpserver/privacy_test.go` |
| Tool contract snapshot | Golden JSON of `tools/list`: names, annotations, `_meta`, input schemas. Any tier change shows up in review | `internal/mcpserver/testdata/tools.golden.json`, with `-update` |
| Actor | Writes through MCP have `actor: "mcp"`; cookie requests carrying the header still get `user`; unknown header values get 400 | `internal/api/server` security tests; `internal/mcpserver` |
| Daemon down | An injected `EnsureDaemon` fake: called once, then a reconnect; on failure, an `isError` result. `initialize` and `tools/list` work with no daemon | `internal/mcpserver` |
| Off switch | With `mcp.enabled` false, every tool except `status` refuses; a fresh database reads `true` | `internal/mcpserver` |
| stdio cleanliness | Run `tally mcp` (the built test binary, as `internal/hook/exec_test.go:144` does) with `initialize` and `tools/list` on stdin; every stdout line parses as JSON-RPC; stderr is free of arguments | `cmd/mcp_test.go` |
| Render | `TestRenderFiles` (`render_test.go:24`): `.mcp.json` present only when `on`, kept when `unknown`, removed when `off`; command absolute and never `tally-hook`; args exact; Windows paths escaped. `TestClaudeValidateStrict` (`:313`, skipped without `claude`) now also validates the MCP entry (Claude Code ≥ 2.1.281) | `internal/claudeplugin` |
| Lifecycle | In `TestLifecycle` (`lifecycle_test.go:219`): install with `--claude --no-open` (MCP on by default); `.mcp.json` names `s.paths.Bin` and `s.data`. A reinstall with `--no-mcp` removes `.mcp.json`. A new subtest, `mcp`, spawns `<bin> mcp --data-dir <data>`, sends initialize, tools/list and tools/call `status` over real stdio, and expects `tally_version == v1`. After `update`, `.mcp.json` still names `s.paths.Bin` and `status` reports v2. At `uninstall`, the fake claude state has no plugin (the server goes with it) | `internal/e2e/lifecycle` |
| Hook budget | `task bench:hook` p95 within budget; inittrace delta reported | Run locally on macOS (CI does not run for this repo) |
| UI | Integrations switch: Vitest plus a Playwright daemon spec that toggles `mcp.enabled` and checks that the rendered file appears | `ui/src/routes/integrations`, `ui/tests/daemon` |

**How `task check` covers it:**
- `gen:check` covers the regenerated spec, TS types and EVENTS.md for the actor and setting changes.
- `lint` covers vet, staticcheck, tsc and oxlint.
- `test` covers everything above except lifecycle; `lifecycle` covers the stdio and plugin round trip; `test:ui` covers the switch.
- GitHub Actions does not run for this repo, so verification is local on macOS: `task check`, plus `task bench:hook` and `task e2e` for the WPs that touch them. Cross-compile with `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...` to catch build breaks on the other platforms; Linux and Windows behaviour stays on the VM checklist.

**Manual (macOS, in the handoff):** a real Claude Code session:
- `/mcp` shows `plugin:tally:tally`;
- `review_day` runs;
- `set_day_status` prompts even under `--permission-mode acceptEdits`;
- the UI updates live while Claude edits.

**VM checklist additions:**
- Windows install path with a space (`C:\Users\First Last\…`): the server starts.
- `tally uninstall --purge-data` while a Claude session holds `tally mcp` open: document that the data dir deletion fails until the session closes, and check that the deferred delete retries or reports this.

---

## 11. Documentation changes

- **USER-GUIDE.md:**
  - New section "Claude (MCP)": what it is; that it is on whenever the Claude plugin is installed, and how to turn it off (`tally install --no-mcp`, Integrations switch, `tally claude mcp off`); the tool list by tier, in plain words; what is sent to the model and what never is; approve and reopen always ask; archive is reversible; `undo`; the "Remember this" flow in chat; the accept retry on today; the attribution note and the `dir` rule tip; per-tool deny snippet for a read-only setup; manual config for other MCP clients.
  - Command reference: `tally mcp`, `tally claude mcp on|off|status`, `tally install --no-mcp`.
  - "Projects": archive is no longer one-way; document **Unarchive**.
  - Troubleshooting: server missing in `/mcp` (setting off, new session needed, `tally claude status`), "daemon not running" tool errors, version skew after an update.
  - Settings: `mcp.enabled`.
- **OPERATIONS.md, "Security model":**
  - Bullet "MCP server": stdio only, no new listener; a bearer-token client of the local API; the server-side `mcp.enabled` check; tiers and `requiresUserInteraction`; the `X-Tally-Actor` header, honoured only with the bearer token; never serves blob text.
  - Rewrite "No Anthropic traffic" to say tally itself still causes none, but data the user asks Claude about through MCP is sent by Claude Code to the user's model provider.
  - Known limitations: a running `tally mcp` keeps the old binary (and on Windows blocks `--purge-data` and the `tally.prev` prune) until the Claude session ends; the per-session server can lag behind the daemon after an update.
- **README.md, "Privacy" (line 46ff) and line 5:** one sentence saying MCP is on with the Claude plugin, what it shares, and how to turn it off.
- **PLAN.md:**
  - §3: go-sdk row.
  - §5.1 and §5.2: actor values `user|daemon|cli|mcp` and the header.
  - §9: the header and the MCP surface.
  - §11.1: marketplace layout with `.mcp.json`, plus `MCPCommand`.
  - §13: `internal/mcpserver/`, `cmd/mcp.go`.
  - §15.3: an "MCP" status table.
  - §16: MCP rows.
  - Appendix B: `mcp.enabled`.
  - §1 Non-goals: clarify that MCP is user-initiated access by the user's own client, not tally calling an LLM.
- **docs/VM-CHECKLIST.md:** the two Windows items in §10.
- **docs/ccr/MCP-1.md:** dependency, actor value, header, setting.

---

## 12. Work packages (in dependency order)

Each WP follows §15.5 of PLAN.md: its own worktree on `wp/<name>`, `task check` green, macOS verified locally, a handoff in `docs/handoffs/<name>.md`.

### 12.1 `wp/mcp-contracts` (orchestrator-owned contracts; serial, first)
- **Changes:**
  - `docs/ccr/MCP-1.md`; `go get github.com/modelcontextprotocol/go-sdk@v1.8.0` with `go mod tidy`.
  - `events.ActorMCP` and `events.ActorFrom/WithActor`.
  - The header middleware in `internal/api/server/security.go`; the actor plumbing in the 5 call sites in §8.
  - `client.SetHeader` and `DoJSONHeader`.
  - Setting `mcp.enabled`, default `true` (model `Settings`, validation, Appendix B; partial PUT already merges).
  - **Unarchive:** `unarchiveClient`, `unarchiveProject` and `unarchiveTask` (`POST …/{id}/unarchive`), with new catalog events (or a new event version; decide in the CCR) and projection handling; an **Unarchive** action on the Projects page next to the show-archived view; the user guide's "archive is one-way" text removed.
  - `task gen`.
- **Acceptance:**
  - `X-Tally-Actor: mcp` with the bearer token gives events with `actor=mcp` for an entry create, a rule create and an approve.
  - A cookie request with the header gives `actor=user`; header `foo` gives 400.
  - `GET /api/settings` on a fresh database includes `mcp.enabled: true`; PUT `{"mcp":{"enabled":false}}` emits `settings.changed`.
  - Archive then unarchive of a client, a project and a task restores each one, including its tasks' visibility and its rules' targets; unarchiving an active item is a no-op.
  - `gen:check` is clean; `task check` is green.

### 12.2 `wp/mcp-read` (after 12.1)
- **Changes:**
  - `cobra-cli add mcp` → `cmd/mcp.go` (`--data-dir`; injects `EnsureDaemon` from `startDaemon`).
  - Package `internal/mcpserver`: server construction, instructions, the connection manager (lazy start, reconnect, 30 s caches), error mapping, time and project resolution, privacy shaping, the `mcp.enabled` gate.
  - Tools 1–6 (`status`, `get_day`, `get_week`, `list_projects`, `list_rules`, `test_rule`).
  - `composetest` helper extraction.
- **Acceptance:**
  - All the R-tool tests from §10, the canary test, the stdio cleanliness test, the daemon-down tests and the tools golden pass.
  - `get_day` summary on the P5-perf heavy day stays under 6k tokens (measured as bytes/4, asserted under 24 KB).
  - `task bench:hook` is within budget and the handoff reports the inittrace delta.
  - Package godoc explains the tiers.

### 12.3 `wp/mcp-edit` (after 12.2)
- **Changes:** tools 8–19 (suggestions, entries, gaps, conflicts, undo, export), with the accept retry, annotations and the actor header on every request.
- **Acceptance:**
  - Each tool's happy path and refusal paths (409 version, 409 `inputs_hash`, 422, 423 with the reopen hint) are tested against a scenario day.
  - `undo` reverses `create_entry`, `merge_entries` and `fill_gap`.
  - Accept-race test passes.
  - Each U tool's events carry `actor=mcp`.
  - Golden updated.

### 12.4 `wp/mcp-catalog` (after 12.2; can run beside 12.3, with registration split per file: `tools_day.go` and `tools_catalog.go`)
- **Changes:**
  - Tools 7 and 20–25: `suggest_rule` (Go port of `ruleFrom` with the `dir:` fix), project and rule writes with ETag handling, `archive_project` (archive and unarchive) as a C-tier write, and `set_day_status` with `requiresUserInteraction`.
  - The `review_day` prompt.
- **Acceptance:**
  - `suggest_rule` vectors: repo lane, `dir:` lane, meeting, no evidence, duplicate detection.
  - `create_rule` passes the identical-rule 409 text through verbatim.
  - The disabled-draft, `test_on`, then enable flow works end to end.
  - `update_rule` with a stale ETag gives a 409.
  - The golden shows `_meta["anthropic/requiresUserInteraction"]: true` on tool 24 only.
  - `archive_project` with `restore: true` unarchives; both directions carry `actor=mcp`.
  - Approve of a future date passes the 422 through.

### 12.5 `wp/mcp-plugin` (after 12.2 and 12.1; can run beside 12.3 and 12.4)
- **Changes:**
  - `template/mcp.json.tmpl`, `MCPCommand`, `RenderConfig.MCP` (tri-state), the `swapOrder` entry, `MCPEnabled` in the compose wiring, re-render on `settings.changed(mcp.enabled)`.
  - `tally install --no-mcp` and the one-line notice; `tally claude mcp on|off|status`.
  - The Integrations switch (UI); the lifecycle `mcp` subtest; render and validate tests; `tally claude status` and doctor report `mcp: on|off, rendered: yes|no`.
- **Acceptance:**
  - The §10 render and lifecycle rows pass locally on macOS; `GOOS=windows` and `GOOS=linux` vet is clean; Windows path escaping is covered by the render unit test.
  - A default install renders `.mcp.json`; a reinstall keeps an explicit `false`.
  - Turning the setting off removes `.mcp.json` within one render.
  - A CLI render with no DB leaves the existing state alone.
  - `claude plugin validate --strict` passes locally with Claude Code 2.1.325.

### 12.6 `wp/mcp-docs` (last)
- **Changes:** everything in §11, the PLAN.md catch-up and the VM checklist, plus the manual macOS real-Claude run recorded in the handoff.
- **Acceptance:** the docs match the shipped tool list (diffed against the golden); the security model and the README privacy text are updated; the manual run's results are recorded.

---

## 13. Decisions (2026-11-13)

| # | Question | Decision |
|---|---|---|
| 1 | Default for `mcp.enabled` | **On with the plugin.** No install question; one-line notice; `--no-mcp`, the Integrations switch and `tally claude mcp off` turn it off |
| 2 | Approve and reopen | **Allowed, always prompt:** `set_day_status` with `requiresUserInteraction` |
| 3 | Read-only mode | **No tally setting.** Claude Code's per-tool deny list; the user guide gives the snippet |
| 4 | Hide meeting titles or commit subjects | **No.** They are sent like the rest of the timesheet |
| 5 | Timesheet work done in Claude | **Normal activity.** No engine change |
| 6 | Archive | **Add unarchive first** (§12.1), so `archive_project` is a reversible C-tier write |
| 7 | Rule deletion | **Left out.** Disable with `update_rule enabled:false` |
| 10 | Undo for catalog and rules | **Compensating edits.** The undo endpoint stays entry and day only |

Still open (minor; defaults apply unless changed):
- **8. CLI actor:** default: no change; the CLI keeps `actor=user`.
- **9. Other clients:** default: document manual config for Claude Desktop and other hosts as "works, unsupported".

### Critical files for implementation
- `internal/claudeplugin/render.go`
- `internal/runtime/client/client.go`
- `internal/api/server/security.go`
- `internal/events/envelope.go`
- `internal/e2e/lifecycle/lifecycle_test.go`

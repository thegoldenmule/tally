# WP mcp-read handoff: `tally mcp` and the read-only tools

| | |
|---|---|
| Branch | `wp/mcp-read`, from `origin/main` at `631d1a6` (PR #40), rebased onto `afdc2a3` (PR #41, unarchive) |
| Date | 2026-11-13 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27 |
| Plan | docs/MCP-PLAN.md §12.2 |

## 1. Summary

- **`tally mcp [--data-dir]`** (`cmd/mcp.go`, from `cobra-cli add mcp`): serves MCP over stdio with the go-sdk `StdioTransport`. Everything SDK-related is built inside `RunE`. It injects `EnsureDaemon` as a closure over `startDaemon`, the function `tally open` and `tally start` use. Logs go to stderr at warn level; nothing else is written to stdout.
- **`internal/mcpserver`**: server construction and `instructions`, the connection manager, error mapping, time handling, project and task resolution, privacy shaping, the `mcp.enabled` gate, and tier R tools 1–6 (`status`, `get_day`, `get_week`, `list_projects`, `list_rules`, `test_rule`). The package godoc (`doc.go`) explains the tiers.
- **`internal/app/compose/composetest`**: the in-process composed daemon starter, moved out of `compose_test.go`. The compose tests and `internal/mcpserver` both use it.
- **Tests** for every §10 row that applies to read tools: tool behaviour, the privacy canary, the tools golden, daemon down, the off switch, stdio cleanliness, and the heavy-day size budget.

## 2. Files

| File | What |
|---|---|
| `cmd/mcp.go` | The command. `--data-dir`; `EnsureDaemon` = `startDaemon`; stderr logger at warn; `StdioTransport` |
| `cmd/mcp_test.go` | `TestMCPStdio`: re-execs the test binary as `tally mcp` (child mode via `TALLY_TEST_CHILD_ARGS`, daemon spawn replaced by a failure) |
| `cmd/daemon_test.go` | `TestMain` dispatches to the child mode (3 lines) |
| `internal/app/compose/composetest/composetest.go` | `Start(t, paths, now) *Daemon` (`Paths`, `Client`, `Token`, `Wired`, `Plugin`, `Stop`), `Version` |
| `internal/app/compose/compose_test.go` | Uses `composetest.Start`; the local `daemon` wrapper keeps its fields, so the other compose tests are unchanged |
| `internal/mcpserver/doc.go` | Package godoc: shape, tiers, conventions, privacy, switch. Replaces the blank-import stub |
| `internal/mcpserver/server.go` | `Options`, `Server`, `New`, `Run`; `instructions`; the `registrars` list; unexported `connect` for tests |
| `internal/mcpserver/tiers.go` | `tier` (`tierR`, `tierU`, `tierC`, `tierG`), `toolSpec`, `addTool` (annotations from the tier, `_meta` for G, the gate, error mapping) |
| `internal/mcpserver/conn.go` | Connection manager (`conn`: lazy connect, `EnsureDaemon` with 10 s, 30 s client reuse, drop on transport error, one GET retry), `cached[T]`, `settingsDoc`, `Server.settings`, `Server.zone` |
| `internal/mcpserver/errors.go` | `toolErr`, `errorf`, `toolError`, `problemText` (verbatim detail + messages; 423 hint; 5xx prefix), `statusOf` |
| `internal/mcpserver/times.go` | `loadZone`, `fmtTime`, `minutesOf`, `spanMinutes`, `parseDate`, `parseTimeOn` (RFC 3339 or `HH:MM`/`24:00`; DST-skipped and repeated wall times are errors listing the offsets), `todayIn` |
| `internal/mcpserver/resolve.go` | `catalog` (archived included, indexed by id), `Server.catalog` (30 s cache), `resolveProject`, `resolveTask` |
| `internal/mcpserver/shape.go` | Privacy notes; `ref`, `shaper`, compact `entryOut`, `gapMarkOut`, `suggestionOut` (+`evidence`), `conflictOut`, `candidateOut`, `nonNil` |
| `internal/mcpserver/gate.go` | `gate` and `offText` |
| `internal/mcpserver/tools_read.go` | Tools 1–6 and their input and output types |
| `internal/mcpserver/*_test.go` | `harness_test.go` (in-memory sessions, scenario staging, `ok`/`fails` helpers), `tools_read_test.go`, `conn_test.go`, `gate_test.go`, `golden_test.go`, `privacy_test.go`, `resolve_test.go`, `times_test.go`, `size_test.go` |
| `internal/mcpserver/testdata/tools.golden.json` | The `tools/list` snapshot |
| `docs/handoffs/mcp-read.md` | This file |

No contract, API, `go.mod` or UI change.

## 3. Tests and commands (local macOS)

| What | Result |
|---|---|
| Tools 1–6 against the composed daemon (meeting-overlap, America/Chicago): `status`, `get_day` summary/full/default date, `get_week` (week, date, default), `list_projects`, `list_rules`, `test_rule`; input errors; schema refusals (unknown or missing arguments); a 404 problem passed through verbatim | `TestReadTools` pass |
| Problem mapping: 409, 422 with messages, 423 + hint, 5xx, daemon down | `TestProblemText` pass |
| Version skew in `status` | `TestVersionSkew` pass |
| `HH:MM` and RFC 3339 parsing, `24:00`, DST spring-forward gap and fall-back repeat (New York, 2026) as errors listing the offsets, output offsets and minute rounding | `TestParseTimeOn`, `TestTimeOutputs` pass |
| Resolution: id or code, case-insensitive, active only, created-after-cache, ambiguity and unknown errors that list candidates (id, code, name, client), task within its project | `TestResolve` pass |
| Privacy canary: prompt, command and assistant-message text in every spool record, canary `meeting_url`, repo `user_email` and `remote_url`. The test first checks that the canaries are in the blobs table and in raw `GET /api/days` and `/api/repos`, then that no byte of any tool result (every R tool, `detail: full`, `test_rule` for every rule) contains one | `TestPrivacyCanary` pass. Mutation check: putting `meeting_url` into `meetings[].title` makes it fail |
| Tools golden (`testdata/tools.golden.json`); names ≤ 24 characters; `openWorldHint` false; explicit `destructiveHint` on writes; per-tier annotations and `_meta` | `TestToolsGolden`, `TestTierAnnotations` pass |
| Daemon down: initialize and tools/list need no daemon; `EnsureDaemon` runs once with a deadline, then the call succeeds; when the start fails, `isError` with the §2 text; reconnect after a daemon restart without a start; 30 s client reuse | `TestNoDaemonNeededToList`, `TestDaemonDown`, `TestReconnect`, `TestClientTTL` pass |
| Off switch: a fresh database reads `true`; with the switch off, every tool but `status` refuses after the 30 s cache, `status` reports it, and turning it back on works | `TestOffSwitch` pass |
| stdio cleanliness: the re-exec'd binary as `tally mcp`; initialize, tools/list and a `get_day` call (no daemon: `isError`); every stdout line is JSON-RPC 2.0; stderr has no argument canary; exit 0 on stdin EOF | `TestMCPStdio` (cmd) pass |
| **Heavy day** (`TestGetDayHeavyDaySize`): the P5-perf generator's crunch day (`perf.Options{From: 2026-10-14, Days: 1}`, 8,572 hook events, four parallel sessions 07:00–21:30, meetings, commits) | **As generated (reviewed: 9 entries, 3 suggestions):** summary 6,014 B (~1.5k tokens), full 10,184 B. **Unreviewed** (reopened, entries deleted: 18 suggestions, 12 conflicts): summary **21,810 B (~5.5k tokens), under the 24 KB budget**; full 57,728 B (~14k tokens; every evidence ref listed) |
| `task check` (gen:check, lint, Go tests, lifecycle, vitest), after rebasing onto `afdc2a3` | **exit 0**: 65 Go packages ok, `TestLifecycle` pass, vitest 553 passed |
| `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |
| `go list -deps .` | links `go-sdk/mcp` (with `auth`, `oauthex`, `jsonrpc`), `jsonschema-go`, `segmentio/{asm,encoding}`, `yosida95/uritemplate`; no `golang-jwt`. The only `mcp.NewServer` call is in `Server.newSDKServer`, reached only from `RunE` |

**Hook budget (`task bench:hook`) and inittrace.** This Mac is slower than usual today: Jamf Protect's security extension was at about 84 % CPU and scans each exec. `task bench:hook` on **unchanged `origin/main` fails the 30 ms budget too** (p95 36.3 ms; SessionStart with a daemon 31.5 ms). So I compared both binaries back to back with `TALLY_HOOK_EXE`, using the same test binary, `-ldflags "-s -w"`, 800 execs each, alternating:

| Binary | Size | Run 1 p50 / p95 | Run 2 p50 / p95 | inittrace (warm run) |
|---|---|---|---|---|
| base `631d1a6` | 26.4 MB | 33.1 / 35.2 ms | 33.6 / 36.0 ms | 204 packages, 1.06 ms |
| `wp/mcp-read` | 28.3 MB | 35.4 / 38.2 ms | 36.6 / 39.3 ms | 216 packages, 1.60 ms |

- **Delta:** +12 packages and about +0.5 ms of init clock (warm). The new initializers are `jsonschema-go` 0.05–0.36 ms, `go-sdk/mcp` 0.01–0.10 ms, `oauthex` 0.01–0.13 ms, and the rest under 0.07 ms. Measured directly on a `tally hook` run, the SDK packages total about 0.1 ms warm and 0.7 ms cold.
- **Exec wall time** rose by about 2–3 ms at p50 and p95, more than the init delta. The likely cause is the 1.9 MB larger binary under the exec scanner.
- Neither binary meets 30 ms on this host today. Re-measure on a quiet machine; if the budget matters there, the existing `tally-hook` preference in `HookCommand` is the lever (a hook-only binary would not link the SDK).

**Manual smoke** (`bin/tally` from `task build`, temp data dir, scratch `HOME` so the launchd registration of the real install is not used, see §6). Piped `initialize`, `notifications/initialized`, `tools/list` and `tools/call get_day {}`, then `status`, holding stdin open:
- initialize: protocol `2025-11-25`, `serverInfo {name: tally, version: c3f158e}`, capabilities `{tools}`, 856-character instructions.
- tools/list: `get_day, get_week, list_projects, list_rules, status, test_rule`.
- get_day: the daemon started lazily in the temp dir, and the call returned today (2026-11-13, America/Chicago) with one 08:00–18:00 gap (600 minutes) and `unresolved: 1`.
- status: `tally_version` = `server_version` = `c3f158e`, `version_skew: false`, `mcp_enabled: true`.
- Every stdout line was JSON, stderr was empty, and the exit code was 0. Then `bin/tally stop --data-dir <temp>` printed "tally stopped", and the pid is gone.

## 4. Deviations from the plan, and why

- **Output field names and extras.**
  - `get_day` totals are `entry_minutes`, `proposed_minutes`, `gap_minutes`, `marked_minutes` and `by_project[] {project, entry_minutes, proposed_minutes, billable_minutes}`.
  - `get_day` adds `detail` (echoes the mode), `approved_at`, and, when non-empty, `dismissed_suggestion_ids` and `ignored_conflict_ids`. `dismiss_suggestions restore` and `resolve_conflict unignore` need those ids, and nothing else exposes them.
  - Suggestions carry `needs_project: true` next to `project: null`.
  - `claude[]` rows are one per lane and branch and add `start` and `end`. `minutes` is the attention the engine attributed (weighted by the split share); `turns` counts turn blocks.
  - Meetings add `all_day` and `task`. `list_rules` repos add `ignored` (only when true).
  - `task` is left out when there is none, rather than `null`, in every output (it saved about 750 bytes on the heavy day). `project: null` stays, because it means "needs a project".
- **Summary evidence is merged:** in summary mode, evidence with the same kind and label is one row (`minutes` summed, `count` added), without refs. Full mode lists every piece with its `ref`. On a busy day a suggestion's turn evidence is dozens of rows, and the refs are opaque ids (§7 item 3).
- **No output schemas:** tools register with `Out = any`. The SDK then sends `structuredContent` plus one JSON `TextContent`; no output schema appears in `tools/list`, and no SDK output validation can fail a call. **[verify] resolved:** the SDK adds the JSON `TextContent` itself when the handler returns no content (`mcp/server.go` `toolForErr`), and `ok()` in the tests checks that `structuredContent` and the text block agree.
- **No enum in schemas:** `detail` is a plain string with the allowed values in its description and is checked in the handler. Inferred schemas cannot carry enums, and building them by hand would mean importing `jsonschema-go` directly (an indirect module today, so a `go.mod` change).
- **`logging` capability off:** `ServerOptions.Capabilities` is empty, so initialize advertises only `tools`. The server sends no log notifications.
- **Tool registration through `registrars`:** each `tools_*.go` appends its `register…` method in `init` (only a function value is appended; no SDK work happens at init). The three parallel packages can then add tools without editing a shared file. The SDK sorts tools by name, so order does not matter.
- **`list_projects` reads fresh:** it resets the catalog cache, so a listing never lags. Lookups for naming and resolution use the 30 s cache. A resolution miss reloads the catalog once, so a just-created project is found. A unique hit on a stale cache can stay valid for up to 30 s (a twin created in that window is not yet seen as ambiguous); `TestResolve` documents this.
- **`status` re-reads settings:** it resets the settings cache, so it reports the current switch and also refreshes the gate.
- **`get_day` uses `daymodel.Unresolved`** directly (`internal/app/daymodel`) instead of a copy. It is the one definition the week view and UI use.
- **`test_rule` match refs** (session/prompt ids) are not decoded. `date` is required, as in the plan.
- **Instructions name tools that do not exist yet** (`set_day_status`, `suggest_rule`, `create_rule`, `undo`). The text follows §5.5 verbatim in substance; the later packages add the tools before a release.

## 5. [verify]

- Typed tools emit a JSON `TextContent`: **resolved**, see above.
- stdin EOF: **noted.** The SDK ends the session at EOF and drops responses still in flight. A client that writes requests and closes stdin at once (`printf … | tally mcp`) gets no answers. Claude Code keeps stdin open, so it is unaffected, and `TestMCPStdio` reads every response before closing stdin. The lifecycle `mcp` subtest (`wp/mcp-plugin`) must do the same.

## 6. Open questions

- `startDaemon` uses the service manager whenever a supervised registration exists, without checking that the registration is for *this* data dir. With tally installed (launchd), `tally mcp --data-dir <other dir>` (also `tally open`/`start --data-dir`) kicks the installed daemon and then times out waiting for the other dir. This is not a problem for the plugin, which always passes the installed data dir. The manual smoke test therefore ran with a scratch `HOME`. Worth a follow-up in `cmd/daemon.go`.
- A `calendar_organizer` rule's `value` is an e-mail address the user typed into the rule. `list_rules` returns it like any rule value. §7 item 2 is about organizer addresses from calendar data, which stay out.

## 7. Notes for the next packages (`wp/mcp-edit`, `wp/mcp-catalog`, `wp/mcp-plugin`)

**File ownership.**
- `wp/mcp-edit` creates `internal/mcpserver/tools_day.go` (tools 8–19) and its tests (`accept_test.go`, `tools_day_test.go`).
- `wp/mcp-catalog` creates `tools_catalog.go` (tools 7, 20–25, and the `review_day` prompt), `remember.go`, and their tests.
- Neither needs to edit `server.go`, `tiers.go`, `conn.go`, `errors.go`, `times.go`, `resolve.go`, `shape.go` or `gate.go`. If a shared helper needs a change, keep it additive and say so in the handoff, because the two packages run in parallel.
- `tools.golden.json` changes in both; regenerate it after merging (`go test ./internal/mcpserver -run TestToolsGolden -update`) and review the diff.

**Registering tools.**
```go
func init() { registrars = append(registrars, (*Server).registerDayTools) }

func (s *Server) registerDayTools(srv *mcp.Server) {
	addTool(s, srv, toolSpec{name: "delete_entries", title: "Delete entries", tier: tierU, destructive: true,
		description: "…"}, s.deleteEntries)
}

func (s *Server) deleteEntries(ctx context.Context, in deleteEntriesIn) (any, error) { … }
```
- `addTool` sets the annotations from the tier: `tierU` (`destructive`, `idempotent`), `tierC` (`idempotent`), and `tierG`, which adds `_meta["anthropic/requiresUserInteraction"]: true`. It also runs the `mcp.enabled` gate (only `status` is `ungated`) and maps errors.
- The input schema is inferred from the `In` struct. `jsonschema:"…"` tags become descriptions; `omitempty` fields are optional and the others required. Unknown properties are refused.
- Return any JSON value as the output, or an error. Do not return `*mcp.CallToolResult`.

**Helpers.**
- **HTTP:** `s.conn.do(ctx, method, path, hdr, in, out)` returns response headers (for `ETag`). Pass `If-Match` in `hdr`. It sends `X-Tally-Actor: mcp` on every request. GETs retry once after a transport error; writes never do. Use `s.conn.get` for a plain GET and `pathEscape` for path segments.
- **Errors:** return the `*client.StatusError` as is; `addTool` turns it into the verbatim text, with the 423 hint. To add "call get_day again" to a 409, test `statusOf(err) == http.StatusConflict` and return `errorf(toolError(err).Error() + "\ncall get_day again")`. Use `errorf` for input problems.
- **Times:** `parseTimeOn(field, s, date, loc)` takes the day's zone. Use `loadZone(dm.Timezone)` from the day, or `s.zone(ctx)` when no day is at hand. Use `parseDate`, `fmtTime`, `spanMinutes` and `minutesOf` as well. `s.dateOrToday(ctx, field, in)` handles optional dates.
- **Resolution:** `s.resolveProject(ctx, in)` and `s.resolveTask(ctx, project, in)` resolve among active items and produce errors that list candidates. After a catalog write, call `s.catalogCache.reset()`.
- **Output:** `shaper{cat, loc}` with `.entry`, `.gapMark`, `.suggestion(p, full)` and `.conflict` gives the compact forms. Get `cat` from `s.catalog(ctx)`. Write results should reuse `entryOut`.
- **Settings:** `s.settings(ctx)` (30 s cache). Writes that change settings are out of scope.

**Tests.**
- `serveScenario(t, loadScenario(t, "meeting-overlap"), nil)` gives a staged in-process daemon. `f.server(version)` returns a `Server` for it, and `session(t, s)` connects an in-memory client.
- Use `ok[T](t, cs, tool, args)` and `fails(t, cs, tool, args)`.
- **Privacy:** register a `privacyProbe` from your test file's `init` for every write tool's result, so `TestPrivacyCanary` checks it on the canary day (2026-11-02). Probes run in order on one session, so a write probe should not break the read probes registered after it. Prefer probes that write and then undo.
- **Actor:** the composed daemon's `GET /api/events` shows `actor: "mcp"` for writes. `internal/app/compose/actor_test.go` has an `allEvents` helper to copy.

**wp/mcp-plugin.**
- `.mcp.json` args are `["mcp", "--data-dir", "<data>"]`. `tally mcp` resolves the data dir like every command (`--data-dir`, then `TALLY_DATA_DIR`, then the default).
- The lifecycle subtest must read each response before closing stdin (see §5).
- `status` returns `tally_version` (the daemon's) and `server_version`.
- The off text names `tally claude mcp on` and the Integrations switch. Both arrive in that package; change `offText` in `gate.go` if the names change.

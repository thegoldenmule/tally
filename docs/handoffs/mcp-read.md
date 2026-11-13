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
| `internal/mcpserver/conn.go` | Connection manager (`newConn`/`conn`: lazy, single-flight connect; `EnsureDaemon` with 10 s; failures remembered for `downTTL` (5 s); waiters honour their context; 30 s client reuse; drop and one GET retry only on transport errors; undecodable 2xx answers are never retried), `cached[T]`, `settingsDoc`, `Server.settings`, `Server.zone` |
| `internal/mcpserver/errors.go` | `toolErr`, `errorf`, `toolError`, `problemText` (verbatim detail + messages; 423 hint; a 5xx passes only its detail), `statusOf` |
| `internal/mcpserver/times.go` | `loadZone`, `fmtTime`, `minutesOf`, `spanMinutes`, `parseDate`, `parseTimeOn` (RFC 3339 or `HH:MM`/`24:00`; DST-skipped and repeated wall times are errors listing the offsets), `todayIn` |
| `internal/mcpserver/resolve.go` | `catalog` (archived included, indexed by id), `Server.catalog` (30 s cache), `Server.catalogCovering` (reloads once when an id to be named is unknown), `resolveProject`, `resolveTask` |
| `internal/mcpserver/shape.go` | Privacy notes; `ref`, `shaper`, compact `entryOut`, `gapMarkOut`, `suggestionOut` (+`evidence`), `conflictOut` (`conflictDetail` drops the prompt id of `unattended_cap`), `candidateOut`, `nonNil` |
| `internal/mcpserver/gate.go` | `gate` and `offText` |
| `internal/mcpserver/tools_read.go` | Tools 1–6 and their input and output types |
| `internal/mcpserver/*_test.go` | `harness_test.go` (in-memory sessions, scenario staging, `ok`/`fails` helpers), `fakedaemon_test.go` (an httptest daemon for the connection tests), `tools_read_test.go`, `conn_test.go`, `gate_test.go`, `golden_test.go`, `privacy_test.go`, `resolve_test.go`, `times_test.go`, `size_test.go` |
| `internal/mcpserver/testdata/tools.golden.json` | The `tools/list` snapshot |
| `docs/handoffs/mcp-read.md` | This file |

No contract, API, `go.mod` or UI change.

## 3. Tests and commands (local macOS)

| What | Result |
|---|---|
| Tools 1–6 against the composed daemon (meeting-overlap, America/Chicago): `status`, `get_day` summary/full/default date, `get_week` (week, date, default), `list_projects`, `list_rules`, `test_rule`; input errors; schema refusals (unknown or missing arguments); a 404 problem passed through verbatim | `TestReadTools` pass |
| Problem mapping: 409, 422 with messages, 423 + hint, 5xx (detail only, never `errors[]`), daemon down | `TestProblemText` pass |
| Every request (health check included) carries `Authorization: Bearer` and `X-Tally-Actor: mcp` (httptest fake daemon) | `TestRequestHeaders` pass |
| A 2xx with an undecodable body: the write is sent once and the error says it was applied ("Do not repeat the call: call get_day"); the GET is not retried; the client is kept. A transport error on a write: no retry, the client is dropped, and the error says the change may or may not have been applied | `TestUndecodableAnswer` pass |
| Single-flight connect: 8 parallel calls against a dead daemon run `EnsureDaemon` once and share the failure; a waiter with a 50 ms deadline gives up at once; the failure is remembered for `downTTL`, then retried | `TestConnectSingleFlight` pass |
| Parallel read tools (8 workers × 12 calls, all six tools) while the cache and client TTLs expire every 2 ms, under `-race` | `TestConcurrentReads` pass |
| `unattended_cap` detail: summary says "A turn ran …" with no prompt id; full keeps the engine text | `TestUnattendedCapDetail` pass |
| A project and rule created after the catalog was cached: `list_rules` names it (catalog reloaded on the miss) | `TestCatalogMissRefreshes` pass |
| Version skew in `status` | `TestVersionSkew` pass |
| `HH:MM` and RFC 3339 parsing, `24:00`, DST spring-forward gap and fall-back repeat (New York, 2026) as errors listing the offsets, output offsets and minute rounding | `TestParseTimeOn`, `TestTimeOutputs` pass |
| Resolution: id or code, case-insensitive, active only, created-after-cache, ambiguity and unknown errors that list candidates (id, code, name, client), task within its project | `TestResolve` pass |
| Privacy canary: prompt, command and assistant-message text in every spool record, canary `meeting_url` and meeting organizer, repo `user_email` and `remote_url`, and a canary address in `settings.identity.emails`. The test first checks that each canary is where it should be (the blobs table, raw `GET /api/days`, `/api/repos`, `/api/settings`, and `/api/events` for the organizer), then that no byte of any tool result (every R tool, `detail: full`, `test_rule` for every rule) contains one; `test_rule` formats times in the tested day's zone | `TestPrivacyCanary` pass. Mutation check: putting `meeting_url` into `meetings[].title` makes it fail |
| Tools golden (`testdata/tools.golden.json`); names ≤ 24 characters; `openWorldHint` false; explicit `destructiveHint` on writes; per-tier annotations and `_meta` | `TestToolsGolden`, `TestTierAnnotations` pass |
| Daemon down: initialize and tools/list need no daemon; `EnsureDaemon` runs once with a deadline (it only signals the test goroutine, which starts the daemon, so no `t.Fatal` runs on an SDK goroutine), then the call succeeds; when the start fails, `isError` with the §2 text, and three calls within `downTTL` start once; reconnect after a daemon restart without a start; 30 s client reuse | `TestNoDaemonNeededToList`, `TestDaemonDown`, `TestReconnect`, `TestClientTTL` pass |
| Off switch: a fresh database reads `true`; with the switch off, every tool but `status` refuses after the 30 s cache, `status` reports it, and turning it back on works | `TestOffSwitch` pass |
| stdio cleanliness: the re-exec'd binary as `tally mcp`; initialize, tools/list and a `get_day` call (no daemon: `isError`); every stdout line is JSON-RPC 2.0; stderr has no argument canary; exit 0 on stdin EOF | `TestMCPStdio` (cmd) pass |
| **Heavy day** (`TestGetDayHeavyDaySize`): the P5-perf generator's crunch day (`perf.Options{From: 2026-10-14, Days: 1}`, 8,572 hook events, four parallel sessions 07:00–21:30, meetings, commits) | **As generated (reviewed: 9 entries, 3 suggestions):** summary 6,014 B (~1.5k tokens), full 10,184 B. **Unreviewed** (reopened, entries deleted: 18 suggestions, 12 conflicts): summary **21,810 B (~5.5k tokens), under the 24 KB budget**; full 57,728 B (~14k tokens; every evidence ref listed) |
| `task check` (gen:check, lint, Go tests, lifecycle, vitest), after rebasing onto `afdc2a3` | **exit 0**: 65 Go packages ok, `TestLifecycle` pass, vitest 553 passed |
| `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |
| `go list -deps .` | links `go-sdk/mcp` (with `auth`, `oauthex`, `jsonrpc`), `jsonschema-go`, `segmentio/{asm,encoding}`, `yosida95/uritemplate`; no `golang-jwt`. The only `mcp.NewServer` call is in `Server.newSDKServer`, reached only from `RunE` |

**Hook budget (`task bench:hook`) and inittrace: waived by the coordinator.** `tally hook` runs the full `tally` binary (no `tally-hook` is built), so linking the SDK costs every hook exec a little. On this Mac `origin/main` itself misses the 30 ms budget today: Jamf Protect's security extension was at about 84 % CPU and scans each exec, and `task bench:hook` on unchanged main gave p95 36.3 ms (SessionStart with a daemon 31.5 ms). The coordinator **waived the §12.2 bench acceptance item** for this package and filed the follow-up below; the build is unchanged.

Measured A/B with `TALLY_HOOK_EXE`: one test binary, `-ldflags "-s -w"`, the same embedded UI (`internal/web/dist`) in both binaries, alternating runs. Per run, 800 hook execs (4 payloads) plus 200 SessionStart execs with a running daemon:

| Binary | Size | Hook p50 / p95, run 1 | run 2 | SessionStart + daemon p50 / p95, run 1 | run 2 | inittrace |
|---|---|---|---|---|---|---|
| base `afdc2a3` (main) | 27.4 MB | 34.4 / 38.9 ms | 34.3 / 37.6 ms | 34.9 / 40.0 ms | 34.7 / 38.3 ms | 204 packages, 1.2–2.3 ms |
| `wp/mcp-read` | 29.4 MB | 37.0 / 41.0 ms | 36.0 / 41.1 ms | 36.4 / 40.4 ms | 36.2 / 38.4 ms | 216 packages, 2.6–3.3 ms |

- **Delta:** hook execs +1.6 to +2.7 ms at p50 and +2.1 to +3.5 ms at p95. SessionStart with a daemon: +1.5 ms p50 and +0.1 to +0.4 ms p95. Package inits: +12. In a direct inittrace of one `tally hook` run, the SDK packages total about 0.1 ms warm and 0.7 ms cold (`jsonschema-go` 0.05–0.36 ms, `go-sdk/mcp` 0.01–0.10 ms, `oauthex` 0.01–0.13 ms, the rest under 0.07 ms). The rest of the delta is most likely the 1.9 MB larger binary under the exec scanner. Inittrace totals vary by about 2 ms between runs on this host.
- An earlier A/B against `631d1a6` (first round, before the review fixes; neither binary embedded the built UI) gave the same picture: p95 35.2/36.0 ms (base) against 38.2/39.3 ms (branch).
- **Follow-up (filed by the coordinator): a hook-only `tally-hook` binary.** `claudeplugin.HookCommand` already prefers `tally-hook` when it exists. A binary built from a small `main` that links only `internal/hook` would leave the SDK, huma and the rest out of every hook exec.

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
- **`test_rule` match refs** (session/prompt ids) are not decoded. `date` is required, as in the plan. Match times are formatted in the tested day's zone (read from `GET /api/days/{date}`, only when there are matches), and the output adds `timezone`.
- **Conflict details:** the engine's `unattended_cap` detail names the turn's prompt id. Summary output says "A turn ran …" instead (`conflictDetail`); full mode keeps the engine text, as it carries refs anyway.
- **Naming fresh items:** outputs name projects and tasks from the 30 s catalog cache, which is reloaded once when an id to be named is missing (`catalogCovering`), so an item created inside the cache window gets its code and name.
- **Instructions name tools that do not exist yet** (`set_day_status`, `suggest_rule`, `create_rule`, `undo`). The text follows §5.5 verbatim in substance; the later packages add the tools before a release.

## 5. [verify]

- Typed tools emit a JSON `TextContent`: **resolved**, see above.
- stdin EOF: **noted.** The SDK ends the session at EOF and drops responses still in flight. A client that writes requests and closes stdin at once (`printf … | tally mcp`) gets no answers. Claude Code keeps stdin open, so it is unaffected, and `TestMCPStdio` reads every response before closing stdin. The lifecycle `mcp` subtest (`wp/mcp-plugin`) must do the same.

## 6. Open questions

- Hook budget: waived for this package (§3); follow-up: a hook-only `tally-hook` binary.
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
- **HTTP:** `s.conn.do(ctx, method, path, hdr, in, out)` returns response headers (for `ETag`). Pass `If-Match` in `hdr`. It sends `X-Tally-Actor: mcp` on every request. GETs retry once after a transport error; writes never do. For a write, an undecodable 2xx answer comes back as a tool error saying it was applied (call get_day, do not repeat), and a transport error as one saying it may or may not have been applied: return those as they are. Use `s.conn.get` for a plain GET and `pathEscape` for path segments.
- **Errors:** return the `*client.StatusError` as is; `addTool` turns it into the verbatim text, with the 423 hint. To add "call get_day again" to a 409, test `statusOf(err) == http.StatusConflict` and return `errorf(toolError(err).Error() + "\ncall get_day again")`. Use `errorf` for input problems.
- **Times:** `parseTimeOn(field, s, date, loc)` takes the day's zone. Use `loadZone(dm.Timezone)` from the day, or `s.zone(ctx)` when no day is at hand. Use `parseDate`, `fmtTime`, `spanMinutes` and `minutesOf` as well. `s.dateOrToday(ctx, field, in)` handles optional dates.
- **Resolution:** `s.resolveProject(ctx, in)` and `s.resolveTask(ctx, project, in)` resolve among active items and produce errors that list candidates. After a catalog write, call `s.catalogCache.reset()`.
- **Output:** `shaper{cat, loc}` with `.entry`, `.gapMark`, `.suggestion(p, full)` and `.conflict` gives the compact forms. Get `cat` from `s.catalogCovering(ctx, ids...)` with the project and task ids you are about to name (or `s.catalog(ctx)`). Write results should reuse `entryOut`. `s.dayZone(ctx, date)` gives a day's zone when no DayModel is at hand.
- **Settings:** `s.settings(ctx)` (30 s cache). Writes that change settings are out of scope.

**Tests.**
- `serveScenario(t, loadScenario(t, "meeting-overlap"), nil)` gives a staged in-process daemon. `f.server(version)` returns a `Server` for it, and `session(t, s)` connects an in-memory client.
- Use `ok[T](t, cs, tool, args)` and `fails(t, cs, tool, args)`.
- **Privacy:** register a `privacyProbe` from your test file's `init` for every write tool's result, so `TestPrivacyCanary` checks it on the canary day (2026-11-02). Probes run in order on one session, so a write probe should not break the read probes registered after it. Prefer probes that write and then undo.
- `newFakeDaemon(t, apiHandler(extra))` is an httptest daemon for connection-level tests (it records every request's headers).
- **Actor:** the composed daemon's `GET /api/events` shows `actor: "mcp"` for writes. `internal/app/compose/actor_test.go` has an `allEvents` helper to copy.

**wp/mcp-plugin.**
- `.mcp.json` args are `["mcp", "--data-dir", "<data>"]`. `tally mcp` resolves the data dir like every command (`--data-dir`, then `TALLY_DATA_DIR`, then the default).
- The lifecycle subtest must read each response before closing stdin (see §5).
- `status` returns `tally_version` (the daemon's) and `server_version`.
- The off text names `tally claude mcp on` and the Integrations switch. Both arrive in that package; change `offText` in `gate.go` if the names change.

## 8. Review round 1

All items fixed on this branch; helper names and signatures are unchanged (`newConn` and `catalogCovering`, `dayZone` are new).

1. Hook budget: waived by the coordinator; §3 has the A/B against `afdc2a3` and the follow-up (a hook-only `tally-hook`).
2. `conn.do`: only a `*url.Error` counts as a transport error. An undecodable 2xx answer keeps the client and is never retried; for a write the tool error says it was applied and to call get_day instead of repeating it. A transport error on a write says it may or may not have been applied. `TestUndecodableAnswer`.
3. `problemText`: a 5xx passes on only `detail`, never `errors[].message`. `TestProblemText`.
4. `unattended_cap` detail without the prompt id in summary mode (`conflictDetail`); the shape.go comment says so. `TestUnattendedCapDetail`.
5. Privacy canaries for `settings.identity.emails` and the meeting organizer, each checked to be present in the raw API first. `TestPrivacyCanary`.
6. Bearer token and `X-Tally-Actor: mcp` on every request, the health check included. `TestRequestHeaders`.
7. Single-flight connect with a context-aware wait, and a 5 s negative cache for a daemon that is down and cannot be started. `TestConnectSingleFlight`; `TestDaemonDown/cannot start` now expects one start per `downTTL`.
9. `test_rule` formats matches in the tested day's zone and reports it as `timezone`.
10. `catalogCovering` reloads the catalog once when an id about to be named is missing. `TestCatalogMissRefreshes`.
11. `TestDaemonDown/started`: `EnsureDaemon` only signals the test goroutine, which starts the daemon.
- Concurrency: `TestConcurrentReads` (parallel read tools while every TTL expires), passing under `-race`.

## 9. Review round 2

1. Regression fix: `conn.health` drops the client and redials once on any failure but a daemon problem, as before round 1. Before, it did so only on transport errors. `client.Health` reports a pid mismatch (after `tally restart` or a self-update on the same port) as a plain error, so `status` kept a stale client for up to 30 s. `TestHealthPIDChange` covers this: the fake daemon's health pid changes and `daemon.json` is rewritten, and `status` succeeds after one redial. Restoring the round-1 condition makes the test fail.
2. `conn.do` reports "applied" only for a decode failure of a 2xx answer (`*json.SyntaxError`, `*json.UnmarshalTypeError`, `io.ErrUnexpectedEOF`, never under a `*json.MarshalerError`; `isDecode`). A request body that cannot be marshalled is reported as "could not send …; nothing was sent or changed". `TestUndecodableAnswer` has a case for it.
3. `cached.get` uses the same one-slot-semaphore pattern as `conn`. One caller loads while the others wait only as long as their context allows. The zero value still works. `TestCachedLoadWaitHonoursContext` covers it.

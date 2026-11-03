# Handoff: WP A, Capture

| | |
|---|---|
| Branch | `wp/A`, rebased onto `origin/main` at `0ff8daf` (after PR #5, calendar), PR #6 |
| Revision | 2: the PR #6 review fixes are applied (§8) |
| Worktree | `/Users/benjaminjordan/projects/thegoldenmule/tally/.claude/worktrees/agent-ad0f2900bd5b0da93` |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64, Apple M4 Max), Go 1.27.0, Claude Code 2.1.317 |

## 1. Summary

WP A is complete: A1 through A4 are done and there are no CCRs.

**A1: `tally hook` fast path** (`internal/hook`, `internal/spool/writer.go`, `cmd/hook.go`)
- `TALLY_CHILD=1` exits before stdin is read.
- stdin is capped at 4 MB. The rest is read and discarded so Claude never gets EPIPE. If the payload is cut mid-JSON, the leading fields are kept and `"_truncated": true` is added.
- Redaction and the `text` split follow `spool.Validate` exactly. The parser keeps key order, and values are copied verbatim.
- Only the allowlisted env vars are recorded. `CLAUDE_CODE_MESSAGING_TOKEN` never is.
- Git enrichment reads files only: `.git` directories, `gitdir:` files (worktrees and submodules, relative or absolute), detached HEAD, and non-branch refs. It walks at most 64 levels.
- The record is written to `spool/tmp/<ulid>.json` (`O_EXCL`, 0600) and then renamed into `incoming/`. Directories are created only when missing.
- `runtime.EnsureDaemon` is called on SessionStart only, after the record is written. It runs behind a seam that recovers from panics (today's stub panics) and gives up after 2 s.
- Errors go to `logs/hook-errors.log`, which is capped at 1 MiB and rotates to `.1`.
- The process always exits 0 and never writes to stdout or stderr.
- `cmd/hook.go` uses `DisableFlagParsing`, so an unknown flag from a newer hooks.json cannot make cobra print or exit 1. It also overrides root `PersistentPreRun`/`PostRun`.

**A2: plugin template and renderer** (`internal/claudeplugin/{render.go,hooksschema.go,template/}`)
- The `text/template` files are embedded: marketplace.json (with `description`), plugin.json (with `author`), hooks.json and a README.
- hooks.json uses exec form (`command` + `args`) for the 13 events of §4.1:
  - SessionStart is sync with `timeout: 5`;
  - SessionEnd is sync with no timeout;
  - every other event is async;
  - only `PostToolUse` and `PostToolUseFailure` get matcher `*`;
  - PreToolUse is not registered.
- `RenderTo` renders into a temp dir beside the target. A missing target is created with one rename. An existing target gets per-file atomic renames (hooks first, then the version, then the marketplace manifest) and then stale-file cleanup. **The live plugin folder is never removed** (C0 open question 6). On Windows a rename hit by a sharing violation is retried.
- `ValidateHooksJSON` is a strict schema check that catches what `--strict` misses: unknown keys, unknown events, PreToolUse, wrong sync/async or timeout, relative commands and missing events.
- `HookCommand` prefers `tally-hook` (in `<data>/bin`, then beside the exe), then `<data>/bin/tally`, then the running exe.

**A3: manager, commands, events, projector** (`internal/claudeplugin/{manager.go,policy.go,service.go}`, `integrationproj/`, `cmd/claude*.go`)
- `claudeplugin.New(Config) *CLIManager` implements `Manager` unchanged:
  - **Render** emits `integration.claude_plugin_rendered`.
  - **Install** adds the marketplace (or fixes its path), runs `plugin install … --scope user -y --json`, enables the plugin, and emits `…_installed` with the CLI version.
  - **Uninstall** removes the plugin, then the marketplace, then `<claude cfg>/plugins/cache/tally-local`, and emits `…_uninstalled`.
  - **Repair** re-renders, fixes the marketplace, reinstalls if the plugin is missing, failed to load or loads from the wrong folder, runs `plugin update` when the recorded version is behind, and enables the plugin.
  - **Status** follows §11.4, including `folder_version` and `read_from_folder`:
    - The three version signals are: rendered (plugin.json on disk); installed (`plugin list --json`, judged by folderVersion and readFromFolder); and observed (`last_event` and `stale_sessions` from the projection).
    - It also reports policy blockers, transcripts (root, cleanupPeriodDays, oldest .jsonl date), health and advice.
    - It emits `integration.claude_status_changed` only when the compact snapshot changes. The comparison is against the projection when a DB is set, otherwise against memory.
  - **SetTranscriptRetention** backs up settings.json and sets only `cleanupPeriodDays`, keeping key order.
- Policy checks are read-only:
  - Managed settings for the OS: `managed-settings.json` plus `managed-settings.d/*.json`.
  - User `settings.json`.
  - Keys checked: `allowManagedHooksOnly`, `disableAllHooks`, `strictPluginOnlyCustomization`, `strictKnownMarketplaces` (blocks unless it names tally-local or its dir), `blockedMarketplaces`, and `enabledPlugins["tally@tally-local"] == false`.
- `StatusService` is an `app.Service` named "claude-plugin-status". It runs Status at start (in the background) and every 30 min.
- **Integration projector** (`integrationproj`, tested with `projtest`, replay equals incremental):
  - `claude_integration` is a single row holding the status snapshot and the last render, install and uninstall.
  - `claude_plugin_sessions` holds the latest observed `plugin_version`/`hook_version` per session from `claude.hook`, plus an ended flag. Out-of-order events never roll a session back.
  - Migration `20261103190528_a_integration.sql`; queries in `queries/a.sql`.
- Commands:
  - `tally claude install|status [--json]|uninstall|repair`, with `--data-dir` (else `$TALLY_DATA_DIR`, else `runtime.ResolveDataDir`).
  - Without the claude CLI, they print the manual commands.
  - CLI-run commands emit no events: the daemon's manager does that once it is wired with an Appender and DB.

**A4: cold start.** `task bench:hook`:
- runs `TestColdStartBudget` (gated by `TALLY_HOOK_BENCH=1`). It execs the built binary as Claude would: 4 payloads × 200 runs after warm-up. It fails if the p95 is ≥ 30 ms (≥ 60 ms on Windows) and logs `GODEBUG=inittrace=1` costs;
- also runs `BenchmarkHookColdStart`.

**Decision: no split binary.** The full binary's p95 is 5.7 ms on macOS, 3.6 ms on Linux and 21.8 ms on Windows (numbers in §3). `HookCommand` still prefers a `tally-hook` if one ever ships, so no GoReleaser change or CCR is needed.

## 2. Files changed

- **New:**
  - `internal/hook/{hook.go,redact.go,git.go,errlog.go}` and tests (`golden_test.go`, `redact_test.go`, `git_test.go`, `run_test.go`, `exec_test.go`, `imports_test.go`)
  - `internal/spool/{writer.go,writer_test.go}`
  - `internal/claudeplugin/{render.go,hooksschema.go,manager.go,policy.go,service.go}`, `template/*.tmpl` and tests (`render_test.go`, `manager_test.go`, `claude_test.go`)
  - `internal/claudeplugin/integrationproj/{integrationproj.go,integrationproj_test.go}`
  - `internal/store/migrations/20261103190528_a_integration.sql` (via `goose create`), `internal/store/queries/a.sql`
  - generated: `internal/store/db/a.sql.go`, `internal/store/db/models.go`
  - `docs/handoffs/A.md`
- **Modified:**
  - `cmd/hook.go`, `cmd/claude.go`, `cmd/claudeInstall.go`, `cmd/claudeStatus.go`, `cmd/claudeUninstall.go`, `cmd/claudeRepair.go`
  - `Taskfile.yml`: only the body of `bench:hook`

Revision 2 added `cmd/claude_test.go` and `internal/hook/git_fifo_test.go`. It also made one contract edit, approved by the orchestrator: `internal/spool/record.go` now checks for free-text keys inside `tool_calls[]` (§8 item 4). There are no other contract changes and no new dependencies (`oklog/ulid` was already in go.mod).

## 3. Commands run and results

| Command | Result |
|---|---|
| `git fetch origin && git checkout -b wp/A origin/main`, `task setup` | OK |
| `goose -dir internal/store/migrations create a_integration sql`, `sqlc generate` | OK. sqlc did not rewrite `sqlc.arg` inside `ON CONFLICT … DO UPDATE`, so the query was restructured to use `excluded.*` |
| `go test ./internal/hook/` | pass: all 46 C0 fixtures match their `spool/` golden after normalizing id, received_at, pid, ppid, os and `_bytes`; `spool.Parse` accepts each; payload key order is kept |
| `TestBinaryNeverPrints` (execs the built binary) | pass: 46 fixtures plus 9 hostile cases (invalid or empty JSON, unknown flags incl. `--help`/`--version`, no args, TALLY_CHILD, bad data dir, SessionStart, more than 4 MB). Exit 0, stdout and stderr empty every time |
| `claude plugin validate <mkt> --strict` and `<plugin> --strict` (in `TestClaudeValidateStrict`, empty `CLAUDE_CONFIG_DIR`) | pass for versions `0.3.0`, `0.3.1-rc.1+abc`, `dev` and `ac90229-dirty` |
| `go test -run TestRealClaude -count=1 -v ./internal/claudeplugin/` (real claude 2.1.317, empty `CLAUDE_CONFIG_DIR`, `TALLY_HOOK_NO_DAEMON=1`) | pass. `--plugin-dir`: SessionStart, UserPromptSubmit, StopFailure(`authentication_failed`) and SessionEnd(`other`) are all in the spool with git branch, env and `text.prompt`. Marketplace install: status ok, folder_version 0.3.0, read_from_folder = the data dir; the same 4 events arrive through the installed plugin; a re-render to 0.3.1 shows folderVersion 0.3.1 with no CLI call (load in place); repair runs `plugin update`; uninstall clears everything including the cache dir |
| Smoke: `tally claude install`, then `status`, `status --json`, `uninstall`, `status` (with `CLAUDE_CONFIG_DIR` set to a scratch dir) | as expected: ok, then broken after uninstall |
| `grep tally-local ~/.claude/settings.json ~/.claude/plugins/*.json`; `ls ~/.claude/plugins/cache` | nothing found: the real Claude config was never touched |
| **`task bench:hook` (macOS arm64, local)** | **pass. ALL n=800: p50 4.98 ms, p95 5.71 ms, p99 6.09 ms, max 6.28 ms.** Per payload p95: PostToolUse.Bash 5.71, PostToolUse.Edit 5.71, SessionStart 5.60, SessionEnd 5.69 ms. Benchmark: 5.15 ms/op. inittrace: 103 packages, 1.83 ms total init (huma 0.17, huma/yaml 0.17, goose 0.10 ms) |
| `GOOS=windows go vet ./internal/... ./cmd/...`, `GOOS=linux go vet …` | OK |
| **`task check` (local macOS leg)** | **green**. The only output is the existing oxlint warning in `button.tsx` |
| CI on PR #6, run 41702004404, at `ead1717` (`task setup check bench:hook`) | **green** on `check (ubuntu-latest)` and `check (windows-latest)` |
| **bench:hook on ubuntu-latest (CI, linux/amd64)** | **ALL n=800: p50 3.39 ms, p95 3.61 ms, p99 3.79 ms, max 6.07 ms** (budget 30 ms). Benchmark: 3.41 ms/op. inittrace: 107 packages, 1.14 ms |
| **bench:hook on windows-latest (CI, windows/amd64)** | **ALL n=800: p50 18.34 ms, p95 21.75 ms, p99 25.71 ms, max 44.89 ms** (budget 60 ms). Benchmark: 19.1 ms/op. inittrace: 110 packages, 3.61 ms (net 1.40, goose 0.58 ms). Process creation dominates on Windows, not init. |

## 4. Deviations from the plan, and why

- **Renderer swap strategy.** §11.1 says "temp directory, then rename". Replacing an existing directory is remove-then-rename on some OSes, which would open a window where the folder is missing (C0 open question 6). The renderer therefore renames the whole tree only when the target does not exist. Otherwise it swaps each file atomically. A test re-renders 40 versions while another goroutine checks the files and finds them missing 0 times.
- **Matchers.** Only the tool events get `"matcher": "*"`, as in the §4.1 example. The real-claude test confirms that SessionStart, UserPromptSubmit, StopFailure and SessionEnd fire without a matcher.
- **hooks.json description** uses an ASCII hyphen instead of the em dash.
- **Truncated stdin salvage** (`"_truncated": true` in the payload) is an addition. Without it, an event with a stdin over 4 MB would be lost. It is allowed under "unknown payload fields are kept", and the record still passes `Validate`.
- **`TALLY_HOOK_NO_DAEMON=1`** is a test and CI knob. With it, `tally hook` skips EnsureDaemon, so exec tests, the bench and the real-claude test never spawn or kickstart a daemon once WP D implements EnsureDaemon. hooks.json never sets it.
- **The integration projector also handles `claude.hook`**, to keep the per-session observed `plugin_version` (signal 3 of §11.3) inside WP A's own tables. B's sessions projection also has `plugin_version_last`. The two are independent and both are deterministic.
- **Status health rules**, which the plan does not spell out:
  - **broken:** the folder is missing; the plugin is not installed or the marketplace is not registered; it is disabled; a policy blocker applies; it failed to load (errors with no readFromFolder); or there is no CLI and no observed event.
  - **degraded:** load errors; a mismatch in rendered, folder or daemon version or in the folder path; stale sessions; failing CLI calls; or no CLI while an event has been observed.
- **Repair** reinstalls (uninstall, then install) only when the plugin failed to load or loads from another folder. Otherwise it runs `plugin update` (cosmetic, it only refreshes `version`) and `enable`.
- **Uninstall** deletes `<claude cfg>/plugins/cache/tally-local/`, as §11.2 allows.
- **Not read:** the macOS MDM profile (`com.anthropic.claudecode`) and the Windows `HKLM\SOFTWARE\Policies\ClaudeCode` key. Only the JSON files and `managed-settings.d` are read.

## 5. `[verify]` items

- **Resolved:**
  - `async` is not used on SessionStart/SessionEnd, and the sync, timeout-5, no-timeout shape passes `validate --strict` and fires in real sessions.
  - `--strict` passes with non-semver versions (`dev`, `ac90229-dirty`).
  - Load in place: a re-render is picked up as folderVersion without a CLI call (real-claude test).
  - Hooks fire with an empty `CLAUDE_CONFIG_DIR` both through `--plugin-dir` and through an installed marketplace plugin.
- **Remaining:**
  - Windows rename-over-open-file behaviour with Claude Code actually reading hooks.json. There is a retry, but it is untested against a real Claude.
  - The meaning of `strictPluginOnlyCustomization`. It is treated as a blocker when truthy in managed settings, per §11.4.

## 6. Open questions

The orchestrator answered both questions from revision 1:
1. `tally claude status` exits 1 when health is `broken`, and 0 otherwise. The `--json` output is unchanged. Done.
2. Once the daemon exists, CLI `tally claude …` commands go through the daemon API when it is running. That is Phase 3 / J work and is not done here. Until then, CLI-run commands emit no `integration.*` events.

No new questions.

## 7. Suggested follow-ups

- **Phase 3 wiring:**
  - `claudeplugin.New(Config{DataDir, Version, Appender: store, DB: readPool})`;
  - register `integrationproj.New()`;
  - add `&claudeplugin.StatusService{Manager: m}` to the app registry;
  - call `Render` at daemon start (§15.3 Phase 3 step 3.5);
  - H0 swaps D's install round-trip fake for `CLIManager`.
- **D:**
  - `EnsureDaemon` must stay fast and silent; the hook gives it 2 s;
  - keep the root `PersistentPreRun` warnings away from `tally hook` (`hookCmd` already overrides them);
  - `tally install` should copy the binary to `<data>/bin` before `Render`, so `HookCommand` picks the installed copy.
  - **Phase 3 too:** the daemon's renders must point the hooks at `<data>/bin/tally` once `tally install` has copied it there, never at a downloaded or Homebrew copy. Since revision 2, `HookCommand` no longer resolves symlinks. It does pick `<data>/bin/tally` whenever that file exists, so the daemon must not run `Render` before the copy.
- **Phase 3 (deferred review finding 6):** `bench:hook` never measures `EnsureDaemon`. It runs with `TALLY_HOOK_NO_DAEMON=1` because D's implementation is not merged. Once D lands, add a SessionStart bench case with a running daemon (`daemon.json` plus a live pid) to check that the fast path stays inside the budget.
- **B:** records may carry `payload._truncated: true` (a salvaged payload over 4 MB). Treat it like any unknown field. Review finding 10 (ULIDs minted in the same millisecond are not ordered) is handled by B, which sorts by `received_at`, then id.
- **J:** read and act on `StatusService.OnStatus` for SSE; use `ManualInstallCommands` for the no-CLI fallback.
- Optional: read the macOS MDM plist and the Windows policy key in the policy checks.

## 8. Review fixes (revision 2, PR #6 review)

1. **MED: relative data dir.**
   - `tally hook` writes nothing, not even the error log, when `--data-dir` or `TALLY_DATA_DIR` is not absolute (`hook.Main` and `hook.Run`).
   - `cmd/claude.go` `resolveDataDir` and `claudeplugin.New` apply `filepath.Abs`.
   - `RenderFiles` rejects a non-absolute `DataDir`, and `RenderTo` rejects a non-absolute marketplace dir.
   - Tests: `TestNoDataDir` (relative dirs leave the cwd empty), `TestBinaryRelativeDataDir` (execs the binary with a relative flag and env, and the cwd stays empty), `TestDataDirIsAbsolute`, `TestResolveDataDirIsAbsolute`.
2. **MED: Homebrew pinning.** `HookCommand` uses the path as invoked, made absolute, with no `EvalSymlinks`. `TestHookCommandKeepsSymlinks` checks it (Unix only). §7 carries the note for WP D and Phase 3.
3. **LOW: FIFO.** `.git` must be a directory or a regular file, and HEAD and gitdir files must be regular files; this is checked with `Stat` before opening. Otherwise the repo root is returned with no branch. `git_fifo_test.go` covers it (Unix only).
4. **LOW: free text in `tool_calls[]`.** The redactor drops `error` and every `spool.FreeTextPayloadKeys` key from each call.
   - **Contract edit, approved by the orchestrator:** `internal/spool/record.go` `validatePayload` now flags `tool_calls[i].error` and `tool_calls[i].<free-text key>`, and the `ToolCallsKey` godoc says so. That is the only change to `record.go`.
   - Its test, `TestValidateBatchFreeText`, is in WP A's `writer_test.go`; the contract test file `record_test.go` is untouched.
   - All 46 goldens still validate and round-trip.
5. **LOW: Windows spool rename.** `spool.Write` retries the rename up to 5 times on Windows (5, 10, … 25 ms; about 75 ms worst case) when it hits a sharing violation from antivirus or the indexer. A missing directory is still returned at once.
6. **Deferred to Phase 3:** EnsureDaemon in the bench (§7).
7. **LOW: manual commands per action.** `explainNoCLI` takes the action's commands: `ManualInstallCommands`, `ManualRepairCommands` (marketplace remove, add, install, enable) or `ManualUninstallCommands`. `TestClaudeManualCommandsPerAction` covers it.
8. **LOW: install over an older version.** `install` lists the plugins first. If the plugin is missing it runs `plugin install`. If an older version is installed it runs `plugin update` (an install would be a no-op). `integration.claude_plugin_installed` then records the version the CLI reports afterwards. `TestInstallOverOlderVersion` covers it, including a no-op update, where the event records the CLI's old version.
9. **LOW: retention edit.**
   - A symlinked `settings.json` is resolved, and the edit is written to its target, so the link stays a link.
   - Backups are created `O_EXCL` as `settings.json.tally-backup-<UTC>`, with `-1`, `-2`, … on collision, so the pristine backup is never overwritten.
   - `TestRetentionBackupsAndSymlinks` covers both: two edits in the same second.
10. **Handled by B:** same-millisecond ULID order (§7).
- **Also done:** `tally claude status` exits 1 when health is broken (`TestClaudeStatusExitsNonZeroWhenBroken`).

**Revision 2 runs**, all local on macOS:
- **Rebase:** onto `origin/main` at `0ff8daf`. The only conflict was `internal/store/db/models.go`; I took main's side and ran `sqlc generate` (no diff afterwards). `go mod tidy` made no change.
- **`task check`:** green; the only output is the existing oxlint warning.
- **`TestRealClaude` and `TestClaudeValidateStrict`:** pass, with an empty `CLAUDE_CONFIG_DIR`. Afterwards `~/.claude` has no `tally-local` entries, no tally cache and no `settings.json.tally-backup*`.
- **`task bench:hook`:** pass. ALL n=800: p50 4.67 ms, p95 5.08 ms, p99 5.38 ms, max 5.82 ms; the benchmark gives 4.75 ms/op.

**Revision 3** (the orchestrator's CI note):
- **Rebase:** onto `origin/main` at `4631417`, which brings PR #12 (the CI split into lint, ui, check (ubuntu-latest) and check (windows-latest)) and PR #10 (UI). No conflicts; the `Taskfile.yml` changes merged cleanly and my `bench:hook` body is intact.
- **Faster hook tests:**
  - `TestMain` builds the tally binary once, with `buildLDFlags` (`-s -w -X main.version=0.0.0-test`), the flags the bench uses too. It skips the build with `-short` or when `TALLY_HOOK_EXE` is set.
  - The exec tests and `go list` run with `t.Parallel()`.
  - Outside bench mode, `TestBinaryNeverPrints` execs one fixture per hook event, plus the hostile cases. All 46 fixtures still run in process (golden test).
  - With `TALLY_HOOK_BENCH=1` it execs all 46, and `bench:hook` now runs `^(TestColdStartBudget|TestBinaryNeverPrints)$` so CI keeps that coverage.
  - `TestErrorLogIsCapped` writes 40 KB lines instead of 4 KB.
- **No `-trimpath` in the test builds:**
  - **Why:** CI on `ed17c3f` (run 41716600361) was green on all 5 checks, but `internal/hook` still took 42 s on Windows (20 s on ubuntu) while its test bodies took about 1.5 s. The cost is the build: `-trimpath` changes the build IDs, so the build cannot reuse the archives `go test ./...` already compiled.
  - **Change:** both test builds (hook `TestMain` and claudeplugin `buildTally`) now omit it.
  - **Bench on that run:** ubuntu p95 3.42 ms (3.28 ms/op); windows p95 29.61 ms (24.8 ms/op), budgets 30 and 60 ms.
- **Final CI** (run 41718084011 at `4081447`, rebased onto `origin/main` at `eabe928` after PR #11): **green on all checks**, about 2 min wall time.
  - `internal/hook` under `go test` dropped from 42.0 s to **3.5 s on Windows** and from 20.4 s to **1.4 s on ubuntu**; `internal/claudeplugin` takes 0.8 / 0.2 s.
  - **bench:hook on windows:** p95 29.35 ms, 24.4 ms/op (budget 60 ms). The step takes 25.6 s, almost all of it the 900 timed execs.
  - **bench:hook on ubuntu:** p95 5.60 ms, 5.47 ms/op (budget 30 ms).
- **Results:** locally `internal/hook` takes 1.0–1.5 s under `task check`.

**Revision 4: rebase onto `origin/main` at `137a730`** (after PR #7, WP B):
- **`models.go` conflict:** resolved by taking main's side, then `sqlc generate`, `go mod tidy` and `task gen`; the tree is clean afterwards.
- **`resolveDataDir` clash:** B added `cmd.resolveDataDir` in `cmd/eventsStore.go`, which collided with mine. `tally claude` now calls `claudeDataDirAbs`, which wraps B's function and applies `filepath.Abs`.
- **CI on `4d2e59b`** (run 41719115740) is **red, but not because of WP A.**
  - The only failures are `TestIngestDayScenarios/fragmented-cell` and `/rules-config` in B's `internal/sources/claude` (`ingest_test.go:165: repos differ`), on both OSes.
  - The cause: `repos.List` orders by name (acme-docs before acme-web), but C's `testdata/fixtures/days/{fragmented-cell,rules-config}/inputs.json` lists acme-web first.
  - **It reproduces on a pristine `git archive origin/main` (137a730)**, so main itself is red. ghx says "main-green" only because main's CI workflow has not run on 137a730 yet.
  - Every WP A package passes there: `internal/hook` 4.1 s on Windows and 1.1 s on ubuntu, plus `claudeplugin`, `integrationproj` and `spool`.
  - **Fix (for the orchestrator, B or C):** either sort the expected repos the way `repos.List` does, or make the test compare without regard to order. It is not WP A's to fix. `task check` is green and `task bench:hook` passes (macOS p95 4.80 ms, 4.31 ms/op).

**Revision 2 CI** (PR #6, run 41709663126 at `42a7772`): **green** on `check (ubuntu-latest)` and `check (windows-latest)`.
- **bench:hook on ubuntu:** ALL n=800, p50 4.25 ms, p95 4.59 ms, p99 4.94 ms, max 7.21 ms (budget 30 ms); benchmark 4.32 ms/op.
- **bench:hook on windows:** ALL n=800, p50 26.37 ms, p95 31.43 ms, p99 36.29 ms, max 41.71 ms (budget 60 ms); benchmark 27.7 ms/op.
- **Why Windows moved:** in revision 1 the Windows p95 was 21.75 ms. This run was on a slower runner: the whole job took 32 min against 15 before. The hook's init clock was 5.66 ms, so the extra time is process start, not hook code.

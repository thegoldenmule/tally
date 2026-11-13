# Handoff: WP K, backfill, git and the Sources UI (Phase 4)

| | |
|---|---|
| Branch | `wp/K`, from `origin/main` at `b185759`, rebased onto `bf9d833` (WP V2), then `origin/main` with WP I (#16) merged in (one conflict in `compose.go`: I's `Catalog` deps and K's `Sources` deps, both kept), then `origin/main` with WP J merged in (same block: J's `System` deps and K's `Sources`, both kept; after it `task gen` no diff, `task check` green, `task e2e` 44 passed) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0, git 2.50.1, pnpm 11.1.3 |
| Status | Done, except the per-source AllowPrivate toggle: **BLOCKED: CCR K-1** (that item only) |

## 1. Summary

- **Transcript backfill** (`internal/sources/claude/{transcript,backfill}.go`, service `transcript-backfill`, PLAN §7.2):
  - Roots are learned from the hooks' `transcript_path` (`sessions.transcript_path` → `<root>/<encoded cwd>/<session>.jsonl`); only when no hook reported one does it fall back to `$CLAUDE_CONFIG_DIR/projects` or `~/.claude/projects` (`DefaultTranscriptRoot`). It reads `<root>/*/*.jsonl` and `<root>/*/*/subagents/*.jsonl`.
  - `backfill_offsets(path, offset, size, mtime, prompt_id, scanned_at)`: unchanged files cost one stat; a file shorter than its offset is read again from 0 (counted as truncated; event ids deduplicate); a trailing partial line is left for the next pass; the last `promptId` is kept so assistant lines after the offset still join their turn.
  - Defensive parser: only the `type` member is decoded for the skip list (`attachment`, `system`, `api-request*`, `cost-state`, `session-owner`, `last-prompt`, `tools-used`, `atis-latch`, `queue-operation`, `mode`, `permission-mode`, `file-history-snapshot`, `ai-title`, `summary`, `pr-link`, `frame-link`, `custom-title`, `agent-name`, `file-history-delta`, `artifact-autoreact-ledger`, `artifact-comment-monitor`), so session-owner and artifact-autoreact-ledger account ids and request bodies are never decoded. user/assistant lines are decoded into metadata only (no message content). Malformed, unknown-type and incomplete lines are counted as unknown; lines over 4 MiB as oversized. Heartbeats are thinned to one per 30 s per prompt (plus the latest).
  - Each kept line becomes `claude.transcript_seen` (id `transcript:<session>:<uuid>`, source `backfill`, occurred_at = line timestamp).
- **Turns projector** (B's, extended; `SchemaVersion` 1 → 2 so existing databases rebuild; `internal/projections/turns/transcript.go`):
  - A human prompt (main-thread user line with `promptSource` typed|sdk or `turnOrigin` human|sdk) is a `transcript.prompt` fact; every other line a `transcript.heartbeat` fact of its prompt.
  - Transcripts only fill holes: a turn with a hook `UserPromptSubmit` ignores all transcript facts; otherwise the transcript prompt starts the turn (`source = backfill`, plus a prompt interaction) and transcript heartbeats count with the hook facts (a hook Stop still ends it).
  - Dedupe by `promptId` first; a transcript prompt without one is dropped when a hook prompt of the session lies within ±2 s. Both arrival orders are recomputed (a later hook prompt replaces the backfilled turn and removes its interaction); tested over every permutation.
- **Git scanner** (`internal/sources/git`, service `git-scanner`, PLAN §7.4): per known repo, every `git_scan` and ~2 s after a Claude `Stop`/`StopFailure` in that repo (it observes the store's `OnAppend`), `git -C <root> log --all --since=… --fixed-strings --regexp-ignore-case --author=<e1> --author=<e2> … --name-only`. Emails = `identity.emails` ∪ `git -C <root> config user.email` (fallback: the repo's discovered email). No email → skipped with the reason, and `Args` refuses to build a command without `--author`. Ignored and missing repos are skipped too. First scan reaches back 30 days (or to the newest stored commit − 1 h); later scans from the last scan − 1 h. `git.commit_seen` ids are `git:<repo>:<sha>`.
- **Commits projection** (`internal/sources/git/projector`, table `commits`, migration `00006_k_sources`), registered in `internal/app/projectors`. `daymodel.Builder.Snapshot` now reads the commits authored inside the padded day.
- **Sources API** (`internal/api/sources`): calendars list/add/test/sync/patch/delete and repos list/ignore, over `sources.Calendars`. `internal/api/sources/calsvc` adapts WP F's `calendar.Manager`, `Repo` and `Poller` (the API cannot import `calendar`: calendar → app → api cycles). `testCalendar` fetches through `egress.New` with exactly the rules the source would get (its host + approved hosts); a redirect to another host is refused before it is followed and only that first hop comes back in `hosts_needing_approval` (no request ever reaches a host outside the source host and the approved hosts; after approval the next Test finds the next hop); secrets never appear in responses or errors. Add/patch/remove refresh the poller.
- **Sources page** (`ui/src/routes/sources/**`): calendar list (sync status, Sync now, rename, revoke approved hosts, remove), the add form (kind, name, URL/path/CalDAV credentials, Test, explicit "Approve <host>" checkboxes, Save disabled until every reported host is approved), repo list with an "Ignore <repo>" switch, identity emails editor (GET `/api/settings`, then a partial PUT of `{"identity": {"emails": […]}}`).
- **Wiring** (`internal/app/compose`): both services registered after the calendar poller; the scanner gets the store's `OnAppend`; `sources.Deps` wired; `/control/diagnostics` gains `backfill` and `git`; the SSE bridge sends `day.changed` for `claude.transcript_seen`. In `go test` the backfill's fallback root is the scratch Claude config dir.
- **doctor**: new checks `transcripts` (lines, prompts, heartbeats, unknown/oversized → warn, file errors) and `git_scanner` (repos skipped for no email → warn with the fix).
- **P3 E2E smoke**: `scenario.Drafts` now appends each scenario's commits as `git.commit_seen`; `TestDaemonServesScenarioDays` and `TestScenariosFromProjections` compare **all 18 scenarios with `expected.json` byte for byte** (the commits exception list is gone).

## 2. Files changed

- New: `internal/sources/git/{scanner.go,scanner_test.go,hidewindow_other.go,hidewindow_windows.go}`, `internal/sources/git/projector/{projector.go,projector_test.go}`, `internal/sources/claude/{transcript.go,backfill.go,transcript_test.go}`, `internal/projections/turns/{transcript.go,transcript_test.go}`, `internal/api/sources/handlers.go`, `internal/api/sources/calsvc/{calsvc.go,calsvc_test.go}`, `internal/app/doctorchecks/{sources.go,sources_test.go}`, `internal/store/migrations/00006_k_sources.sql`, `internal/store/queries/k.sql`, generated `internal/store/db/k.sql.go`, `ui/src/routes/sources/{SourcesPage,AddCalendar,CalendarList,RepoList,IdentityEmails}.tsx`, `ui/src/routes/sources/model{,.test}.ts`, `ui/tests/daemon/sources.spec.ts`, `docs/ccr/K-1.md`, this file.
- Modified (owned): `internal/api/sources/sources.go` (Deps, `Calendars`, `ErrNotFound`, `Invalid`; operation signatures and body types unchanged, so `api/openapi.yaml` and `schema.d.ts` are unchanged), `internal/projections/turns/turns.go`, `ui/src/routes/sources/route.tsx`, `internal/app/projectors/projectors.go`, `internal/app/compose/compose.go`, generated `internal/store/db/models.go`.
- Modified outside the listed paths (small, each needed by the DoD; see §4): `internal/app/daymodel/{daymodel.go,daymodel_test.go}`, `internal/app/scenario/{scenario.go,stage.go}`, `internal/app/compose/{compose_test.go,bridge.go,e2e.go}`, `internal/app/doctorchecks/doctorchecks.go` (two list entries), `internal/projections/builtin/property_test.go` (transcript events in the generator), `ui/playwright.config.ts`.
- No new dependencies (`go-keyring` was already direct).

## 3. Commands run and results (local macOS leg)

| Command | Result |
|---|---|
| `goose -dir internal/store/migrations create k_sources sql`, later `goose … fix` | `20261103233846_k_sources.sql` → `00005_k_sources.sql`, then renamed to `00006_k_sources.sql` (WP H takes 00005) |
| `sqlc generate` | OK |
| `go test ./internal/projections/... ./internal/sources/... ./internal/api/... ./internal/app/... ./internal/store/... ./cmd/...` | pass (compose incl. `TestRealUpdate`/`Rollback` ≈ 11 s) |
| `GOOS=windows go vet` / `GOOS=linux go vet` on sources, api, app | clean |
| `staticcheck -tags tally_e2e ./internal/app/...` | clean |
| `pnpm exec vitest run --project unit src/routes/sources` | 7 passed |
| **`task check`** (after rebasing onto `bf9d833`) | **green**; only the existing oxlint warnings |
| **`task e2e`** | **38 passed**, including `[daemon] sources.spec.ts` (ICS add with redirect approval, sync, remove; repo ignore/track) |
| After merging `origin/main` (WP I): `task gen` | no diff |
| After the merge: **`task check`** | **green** (the first run hit a one-off Vite dependency-optimisation failure in WP I's browser tests, `Cannot read properties of null (reading 'useEffect')`; `task test:ui` and a second `task check` passed: 187 UI tests) |
| After the merge: **`task e2e`** | **39 passed**, incl. I's `catalog.spec.ts` and K's `sources.spec.ts`; I's Rules screen reads repo names from K's `GET /api/repos` |
| `pgrep -fl 'daemon --port'` after the runs | nothing left running |

Safety: tests use temp transcript roots, temp git repos with `GIT_CONFIG_GLOBAL` pointed at an empty file and a scratch `HOME`, and `keyring.MockInit()`. The Playwright daemon runs with `-tags tally_e2e` and `TALLY_E2E_MOCK_KEYRING=1`, so no calendar secret reaches the real keychain; its transcript roots are the fixture's nonexistent `/Users/me/...` paths and its `CLAUDE_CONFIG_DIR` is scratch. The real `~/.claude/projects` was never read.

## 4. Deviations and decisions

- **Migration renumbered in the branch** (goose fix to `00005`, then `00006`). With the timestamped name, `TestSchemaNewerIsReturned` (which inserts version 99999) and the real-update probe migration (99990) sat below the newest version and the tests hung or misbehaved. Then renamed to `00006_k_sources.sql` on the orchestrator's note, because WP H (#17) adds `00005_h_undo_index.sql` and merges first.
- **`calsvc` adapter package**: needed because of the import cycle; the handler slice only knows `sources.Calendars`.
- **Outside-ownership edits**: daymodel (commits as engine inputs) and the scenario helpers/tests are what "make the P3 smoke match expected.json for all 18 scenarios" requires; bridge (SSE for backfilled days); doctorchecks (the brief asks for doctor reporting); `compose/e2e.go` + `playwright.config.ts` (keychain safety for the e2e Sources test); the builtin property test (replay = incremental now covers transcript events).
- **"on Stop"** is read as the Claude `Stop`/`StopFailure` hook (PLAN §7.4), not the service's Stop.
- **Backfilled turns get a repo id** from the known repo whose root is the longest path prefix of the line's cwd (case-folded on Windows/macOS). This reads the repos projection, so a turns-only rebuild can attribute a line to a repo discovered after it; everywhere else it matches incremental.
- **Lines without a `promptId`** (older Claude Code) are stamped by backfill, in file order, with the key of the prompt before them (`turns.TranscriptKey(uuid)` for a prompt that had none; persisted per file in `backfill_offsets.prompt_id`), so the projection needs no lookup and is order-independent.
- **Identity emails** use WP J's `GET/PUT /api/settings`; J has merged, so the editor is live; if the endpoint fails it shows a note instead of an error.
- **Not done here**: the §7.2 retention action (`cleanupPeriodDays`, `/api/integrations/claude/retention`): it is WP J's endpoint and K.md does not list it.

## 5. `[verify]` items

- Resolved: `git log --fixed-strings --regexp-ignore-case --author=<email>` matches case-insensitively, excludes plus-addresses and other authors, and `--all` finds side-branch commits (temp-repo test, git 2.50 on macOS). Windows/Linux: this PR's CI.
- Remaining: transcript format drift is only counted (doctor `transcripts`); real long transcripts (MB-sized api-request lines) were exercised synthetically (oversized test), not on a real user's history.

## 6. Open questions

1. Decided: CCR K-1 is approved, as a separate follow-up PR after #19 merges.
2. Decided and done: backfilled turns match cwd to known repo roots.
3. Decided and done: the identity-emails editor sends a partial PUT (`{"identity": {"emails": […]}}`).

## 6b. Review fixes (PR #19 review)

1. **(high) testCalendar no longer contacts unapproved hosts.** One fetch with {source host ∪ approved hosts}; the first refused hop is reported and nothing is sent to it (the old probe loop added it to the rules and retried, which leaked the ICS URL via Referer and CalDAV Basic auth and allowed SSRF). Tests assert zero requests to the unapproved host for ICS and for CalDAV discovery. `egress` CheckRedirect now strips `Referer` on every followed redirect, and `Authorization`/`Cookie` when the host changes (`internal/runtime/egress/redirect_test.go`).
2. **(medium)** Promptless lines are stamped with their turn key in file order by the parser (persisted per file); the projector lookup is gone; `TestPromptlessHeartbeatsAnyOrder` checks every ingest order.
3. **(medium)** The git log format is NUL-separated with `-z` and a `/tally-commit` marker token (no path starts with "/"); malformed records are skipped and counted (`RepoStatus.Malformed`); errors no longer echo git output or commit text. Tests: a subject with `\x1e`, `\x1f` and newlines (parser and real git), a truncated record, bad sha and dates.
4. **(medium)** `--exclude=refs/stash --exclude=refs/notes/* --exclude=refs/prefetch/* --all`; test with a real stash.
5. **(low)** Indexes `turn_facts(session_id, hook_event, at)` and `turn_facts(prompt_id)` in `00006_k_sources`.
6. **(low)** Transcript prompts dedupe on promptId across sessions (a hook prompt anywhere wins; else the first by time, session id, event id), recomputed in both arrival orders; test with a forked session.
7. **(low)** Backfill reads only regular files (`Lstat`, so no FIFOs or symlinked files), never a file whose real path leaves the root, checks ctx in `Parse`, and detects rewrites by a SHA-256 of the head (up to 4 KiB, `backfill_offsets.head_hash`) as well as by shrinking. Tests for all four (FIFO test unix-only).
8. **(low)** UNC transcript roots are rejected; roots dedupe case-insensitively on Windows/macOS; the scanner's repo email lookup uses its own git binary and `gitEnv()`; git is resolved with `exec.LookPath` and a `.cmd`/`.bat` shim is refused on Windows.
9. **(low)** When a repo's email set grows, its next scan reaches back the full 30-day lookback (test).
10. **(low)** `NormalizeHosts` rejects wildcards over a TLD or a common public suffix (`*.com`, `*.co.uk`, `*.com.au`; fewer than two labels after `*.`, or a common second-level label under a two-letter TLD).

Plus: backfilled turns get a repo id (decision above), and a Playwright step saves an identity email and resets it. Because the daemon specs share one daemon and one settings document, that step collided with WP J's settings spec ("Unsaved changes" after J's save); the `daemon` Playwright project now runs with `workers: 1` (`ui/playwright.config.ts`).

Then `origin/main` with WP V1 (#18) and WP H (#17) merged in: one conflict in `compose.go` (V1 replaced `testing.Testing()` with `Options.IsolateClaude`; the hoisted Claude-config block now uses it, so the backfill's fallback root follows it too, and the in-process compose tests set `IsolateClaude: true`); the backfill `day.changed` case sits in V1's rewritten bridge unchanged; K's migration stays `00006_k_sources.sql` after H's `00005_h_undo_index.sql`. After it: `task gen` no diff, **`task check` green**, **`task e2e` 53 passed** (H's `editing.spec.ts` included).

Review-fix runs (local macOS): Go tests for app, sources, projections, api and egress pass; `GOOS=windows go vet` and `staticcheck` clean; **`task check` green**; **`task e2e` 45 passed**; `playwright test --project daemon --repeat-each 2`: K's specs pass both times (WP I's `catalog.spec.ts` fails on the repeat only, because it creates the same project code twice: "a project with code "E2E" already exists").

## 7. Suggested follow-ups

- After K-1: CalDAV "allow private address" switch.
- PLAN.md §5.4: document the `commits` and `backfill_offsets` columns, the turns `transcript.*` facts and schema version 2; §7.2: the 30 s heartbeat thinning; §7.4: the 30-day first-scan lookback.
- Phase 5 fuzzing (§15.3): `TranscriptParser.Parse` and `git.ParseLog` are pure and ready for `go test -fuzz`.

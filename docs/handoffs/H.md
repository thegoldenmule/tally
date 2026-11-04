# Handoff: WP H, day editing (Phase 4)

| | |
|---|---|
| Branch | `wp/H`, from `origin/main` at `b185759`, rebased onto `bf9d833` (WP V2 merged) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |
| Scope | PLAN.md §15.3 Phase 4 row H; the orchestrator's notes on DayView errors and the in-transaction 423 lock |
| Revision | 2: PR #17 review fixes (§8), merged with `origin/main` after WP I (#16) and WP J (#14) |

## 1. Summary

- **Command service** `internal/commands/day` (package `day`). Every command runs inside **one `store.Command`** (BEGIN IMMEDIATE). It reads the projections through `Tx.DB()`, validates, and returns the drafts. So the expected-version check, the approved-day lock and accept's `inputs_hash` check all hold at commit time, with no read before the transaction. Commands:
  - `Create`: split at every local midnight (one entry per day, one correlation id, at most 7 days). `billable` defaults to the project's `billable_default`. Project and task ids are checked against the catalog (the task must belong to the project).
  - `Patch`: changing the project without sending `billable` applies the new project's default. A patch that changes nothing appends nothing and returns an empty `correlation_id`.
  - `Delete` (batched, all or nothing), `Split`, `Merge` (the earliest-starting entry survives and spans from the earliest start to the latest end), `Shift`, `Snap` (both edges to the nearest grid line, at least one step; entries already on the grid get no event).
  - `Accept`: by ids or all, with an `inputs_hash` staleness check that recomputes `daymodel.Builder.Snapshot` inside the transaction. Entries get origin `proposal` and a `proposal_snapshot`.
  - `Dismiss`/`Undismiss`, `IgnoreConflict`/`UnignoreConflict`, `MarkGap` (must lie within the day)/`UnmarkGap`.
  - `Undo`/`Redo` by correlation id (see §4).
  - Typed errors: `InvalidError` (422), `NotFoundError` (404), `ConflictError` (409, reasons `version`, `inputs_hash`, `superseded`, `already_undone`, `not_undone`), `LockedError` (423). The store's `VersionConflictError` (409) is a backstop.
- **API** `internal/api/days`: the real handlers (`handlers.go`) and the problem mapping.
  - 409 has one error detail per stale entry (`location: body.expected_versions.<id>`, `value`: the current version).
  - 423 has `location: date`, and its detail says "Reopen".
  - 422 carries the field as `body.<field>`.
  - `If-Match` takes `3`, `"3"` or `W/"3"`.
  - `GET /api/days/{date}` is unchanged.
- **Pre-approved contract changes** (additive; `task gen` run; PLAN §9 notes added):
  - (a) **`POST /api/entries/delete`** (`deleteEntries`: `entry_ids` + `expected_versions`): one command, one correlation id, so a multi-delete is one undo step.
  - (b) **Nullable `project_id`/`task_id` in `PATCH /api/entries/{id}`**: absent = unchanged, `null` = clear. `""` still clears, for older clients. Implemented as `days.NullableID` (a huma `SchemaProvider` for a nullable string). The TS type is `string | null`.
- **Wiring**: `compose.go` sets `days.Deps.Commands` to `&daycmd.Service{Store: d, UpdateSource: source, Now: now}`. This is one line, outside my paths; see §4.
- **Store**: migration `00005_h_undo_index` (partial indexes on `events.correlation_id` and `events.causation_id`), plus `queries/h.sql` (`ListUndoEvents`, `GetGapMark`).
- **UI** (`ui/src/timeline`, `ui/src/routes/day`, the MSW mocks):
  - A multi-delete sends one `POST /api/entries/delete`; a single delete still uses `DELETE /api/entries/{id}`.
  - Clearing the task sends `task_id: null`, and the optimistic overlay clears it too (`applyPatch`).
  - Empty correlation ids are not recorded on the undo stack.
  - **423**: the refused command is kept. `commands.reopen()` calls WP I's `POST /api/days/{date}/reopen`, refetches the day, and retries the refused edit with fresh versions. The approved banner in the day view now has a "Reopen day" button, and the header's Reopen button goes through `commands.reopen()`.
  - **DayView load errors** (verifier finding): for a problem JSON (for example the 409 "set the timezone setting") the view shows its `detail`, else its `title` (`routes/day/problem.ts`). "Is it running? Try `tally open`" is kept only for network failures.
  - MSW: `deleteEntries` handler; `null` or `""` clears a patch id.
- **WP L slots are unchanged and still in place** (`DayViewSlots`, `ui/src/routes/day/DayView.tsx`):
  - `renderGapPopover(gap, close)`: a gap click, or Enter on a gap, opens it. L calls `POST /api/gaps` / `DELETE /api/gaps/{gap_id}` (implemented here) and the entry commands.
  - `conflictsDrawer`: shown in the side panel when nothing is selected. L calls `/api/days/{date}/conflicts/{id}/ignore|unignore` (implemented) and the entry commands for "give the time to A/B".
  - `reviewFilter`: the `?review=1` route param; the default is `unresolvedFilter`.

## 2. Files changed

- **New:**
  - `internal/commands/day/{day,state,entries,proposals,undo}.go`, plus tests `property_test.go` and `export_test.go`
  - `internal/api/days/handlers.go`, plus tests `harness_test.go`, `commands_test.go`, `bridge_test.go`
  - `internal/store/migrations/00005_h_undo_index.sql`, `internal/store/queries/h.sql`, `internal/store/db/h.sql.go` (generated)
  - `ui/src/routes/day/problem.ts` (+ `problem.test.ts`), `ui/tests/daemon/editing.spec.ts`, `ui/tests/app/locked.spec.ts`
  - `docs/handoffs/H.md`
- **Modified:**
  - `internal/api/days/days.go` (Deps.Commands, deleteEntries, NullableID, docs)
  - `internal/api/api_test.go` (one line: the new operation in the §9 list)
  - `internal/app/compose/compose.go` (one line plus an import)
  - generated: `api/openapi.yaml`, `ui/src/api/schema.d.ts`
  - `ui/src/timeline/{commands.ts,commands.test.ts,SelectionPanel.tsx,Timeline.browser.test.tsx}`
  - `ui/src/routes/day/{DayView,DayHeader}.tsx`
  - `ui/src/mocks/{db,handlers,bodies}.ts`, `ui/tests/global.d.ts`
  - `docs/PLAN.md` (§9 table row and a "Phase 4 H" paragraph)
- No new dependencies.

## 3. Commands run and results (local macOS leg)

| Command | Result |
|---|---|
| `goose -dir internal/store/migrations create h_undo_index sql`, then `goose … fix` (see §4) | `00005_h_undo_index.sql` |
| `sqlc generate`, `task gen` | spec and TS types regenerated |
| `go test ./internal/commands/... ./internal/api/... ./internal/app/... ./internal/store/... ./cmd/...` | pass |
| `go test -run TestCommandSequencesKeepVersions -v` | 12 seeds × 120 random steps. Every op type succeeds in each seed (counts are logged), and every step keeps row version == stream version |
| `staticcheck ./internal/commands/... ./internal/api/...` | clean |
| `pnpm exec tsc -b`, `oxlint`, `vitest run` | clean; 0 lint errors (existing warnings only); **158 tests pass** |
| `playwright test --project daemon` | 8 passed, 1 skipped (the 423 test; see §5) |
| **`task check`** | **exit 0** |
| **`task e2e`** | **43 passed, 1 skipped** |

## 4. Deviations and decisions

- **`internal/app/compose/compose.go` (not in my paths)**: a one-line `days.Deps{…, Commands: …}` plus an import. Without it the real daemon serves 501 for every command and the Playwright DoD cannot run. I did not touch `bridge.go` or `hub.go` (the orchestrator's note).
- **`internal/api/api_test.go`**: the §9 operation list gains `POST /api/entries/delete` (the pre-approved contract change).
- **Migration renumbered to `00005`** with `goose fix`. With the timestamped name (version 20261103233926), `compose`'s `TestSchemaNewerIsReturned`, which writes 99999 as a "newer" schema, started a daemon that never exited, so the test hung. If WP I/K/J also add migrations, the integrator's `goose fix` resolves the numbering at merge as usual.
- **Undo/redo semantics** (PLAN §5.3 left the details open):
  - The target action is the events with `correlation_id = cid`. Its undo/redo applications carry `causation_id = cid`, under a new correlation id. That is how the done/undone state is found, and why the migration indexes `causation_id`.
  - Each touched stream gets an `undo.applied`/`redo.applied` marker, then the compensating events:
    - a created entry gets `entry.deleted{reason: undo}`, and redo gets `entry.restored{reason: redo}`;
    - deleted or absorbed entries get `entry.restored`;
    - patched, split or merged entries get `entry.updated` back to the earlier values, of **only the fields the action changed**;
    - day streams get the inverse events (gap mark/unmark with the same gap id, dismiss/undismiss, ignore/unignore).
  - **Supersession is value-based**, not version-based. An undo is refused (409 `superseded`) only when a later change that is not itself undone altered a field the action changed. So undoing several steps in reverse order works, and so does undo after editing another field of the same entry. A strict version check would have made every multi-step undo fail.
  - Undo or redo of an undo/redo correlation id is a 422. So is undo of an action with event types it cannot compensate (for example `day.approved`).
- **Locks**:
  - Every entry command, accept, dismiss/undismiss, gap mark/unmark and undo/redo are locked on approved days. That covers the old date, the new date, and every piece of a create.
  - Ignore/unignore of conflicts is not locked; this matches E's mock.
  - The lock is read inside the same `store.Command`. `TestApprovedDayIsLocked` asserts a 423 **and no appended event** for create (including a midnight split landing on the day), patch, delete, batched delete, split, merge, shift, snap, accept, dismiss, undismiss, gap mark, undo, and moves onto the day.
- **Patches and shifts may not cross local midnight** (422 "split it first"). Only create splits.
- **`expected_version` is required** (422 when missing). `0` is treated as missing, because entry versions start at 1.
- `MergeEntriesBody`'s doc now says the earliest entry survives, which is what E's UI sends and the mock does. It used to say the first id.

## 5. `[verify]` items

- **Resolved:**
  - huma calls `UnmarshalJSON` for a JSON `null` on a struct field, so `NullableID` can tell null from absent.
  - The spec emits `type: [string, null]`.
  - `task_id: null` round-trips through the daemon (handler tests).
- **Remaining:**
  - Revision 2: the Playwright 423 test against the real daemon now **runs and passes**. It uses a date 21 days in the past, because WP I's approve rejects future days, and the 501 skip is gone.
  - CI on ubuntu and windows: this PR's run answers it.

## 6. Open questions

1. **WP I**: the 423 retry calls `POST /api/days/{date}/reopen` with no body (the stub's shape). If I's reopen needs a body, `commands.reopen()` must send it. Noted: I's `entries_hash` covers entries with `Date == D` only. Midnight-split creates give each piece its own `date`, so they fit that.
2. **WP V1 (bridge)**: `TestEveryCommandRefreshesItsDay` asserts `day.changed` for the new date of every command. A moved entry's old date is V1's. No bridge hook is needed from H: `CommandResult.dates` already lists both dates, and the UI refetches them.
3. Should `Snap` and the keyboard shift coalesce rapid repeats into one undo step (E's suggestion)? Not done; every step is its own correlation id.

## 7. Suggested follow-ups

- **L**: use the slots listed in §1. A conflict's "split evenly" can be done with `split` + `patch` as two commands, or a future batched command if one undo step is wanted.
- Phase 5 perf: `ListUndoEvents` uses the new partial indexes; time undo at 600k events.
- If clients ever need to group several commands into one undo step, an optional client `correlation_id` on commands (the other half of pre-approved change (a)) can be added without breaking anything.

## 8. Review fixes (revision 2, PR #17)

The branch was merged (not rebased) with `origin/main` twice: after WP I (#16) and after WP J (#14). `compose.go` keeps I's `Catalog` line, J's `System` deps and my `Commands` wiring, which now also passes `Read: d.ReadDB()`. The generated files took main's side and were regenerated with `task gen`. Migration `00005` is unchanged; WP K takes `00006`.

| # | Finding | Fix | Tests |
|---|---|---|---|
| 1 HIGH | An accept queued behind (or right after) an edit sent a stale `inputs_hash` and always got a 409 from the real daemon. The MSW constant hash hid this. | **Additive contract change:** `CommandResult.days[]` = `{date, inputs_hash}` for each changed day, read right after the commit (`day.Service.Read`). `mergeResult` takes the fresh hash, `applyResults` merges the result into every cached day it touched, and accept reads the freshest hash when it sends. The MSW hash now changes with entries, gap marks, dismissals and ignores, like the daemon's. | Go `TestResultCarriesFreshInputsHash` (create, then two accepts chained on the returned hashes). Vitest: "an accept queued right behind a create", "two quick accepts", "a stale hash is still a 409". |
| 2 HIGH | The real-daemon 423 test would fail once I's approve rejects future dates. | It uses a past date (today − 21 in Chicago), drops the 501 skip, and also checks the `date` detail and the batched delete's 423. | `task e2e`: it runs and passes |
| 3 MED | Permanent undo 409s jammed the undo stack. | Every 409 carries a `reason` detail, the first one (`version`, `inputs_hash`, `superseded`, `already_undone`, `not_undone`; also on the store's version-conflict backstop). The UI drops the step on any refusal except 423 and network errors, with a "can no longer be undone" toast, and refetches the day. | Go `TestConflictsAlwaysHaveAReason`. E's 404/409 test rewritten ("drops a step the server refuses for good"), plus "keeps a step refused because the day is approved (423)". |
| 4 MED | A description-only patch after a time zone change could 422, 423 or move the entry's date. | When start and end are unchanged, the entry keeps `st.Date`, and the placement and other-day lock checks are skipped. `checkRefs` runs only when the project or task changes, and the billable default only when the project changes. | Go `TestPatchKeepsDateAndUnchangedRefs` (zone switched to UTC, the task moved to another project, the "next" day approved; the description patch succeeds and the date stays) |
| 5 LOW | Snap could move an entry to the next day. | `snapWithinDay` clamps to the entry's own day: floor when the nearest line is the next midnight, end capped at the day's end, at least one step. | Go `TestSnapStaysOnItsDay` (23:53–23:58 → 23:45–24:00) |
| 6 LOW | The `refused` map was keyed by the queue's date and never cleared. | It is keyed by the 423's `date` detail and stores the queue it ran in. It is cleared on any later result for that date, and by the day view when the day shows up open (reopened elsewhere; `forgetRefused`). `reopen()` takes the retry before the refetch. | Vitest: "a refused edit is forgotten once the day is open again" |
| 7 LOW | If-Match vs body; create origins; stale comment; the mock's midnight behaviour. | A body `expected_version` that disagrees with `If-Match` is a 400. Create accepts only origin `user` (spec enum `user`); proposal entries come from accept, `import` is not for the API. The `undoStack.ts` header is fixed. MSW splits creates at local midnight, rejects patches and shifts across midnight (and shifts onto an approved day), takes only origin `user`, and returns `reason` / `date` / `expected_versions` problem details like the daemon. | Go `TestIfMatchAndOrigin`; the e2e and Vitest suites run on the stricter mock |

**Revision 2 commands (macOS local leg):**

| Command | Result |
|---|---|
| `git fetch origin && git merge origin/main` (twice) | conflicts in `compose.go` (kept both sides) and the generated files (main's side, then `task gen`) |
| `go test ./internal/api/... ./internal/commands/... ./internal/app/...` | pass |
| `pnpm exec vitest run` | 191 pass (all projects) |
| `playwright test --project daemon` | **10 passed, 0 skipped** (the 423 test runs) |
| **`task check`** | **exit 0** (Go, staticcheck, gen:check, tsc, oxlint, 299 Vitest tests after the J merge) |
| **`task e2e`** | **50 passed, 0 skipped** |

**Notes:**
- `days[]` is read on the read pool right after the commit. If another command commits in between, the returned hash already includes it. An accept with that hash then works on proposals the client has not seen yet. Accept still rejects ids that are not current proposals (422), and SSE refreshes the view.
- The other WP I note: I's `entries_hash` covers entries with `Date == D` only. Creates split at midnight give each piece its own date, so that fits.
- **CI follow-up (revision 2.1).** On CI, `editing.spec.ts`'s accept test failed: `catalog.spec.ts` (WP I) approves the shared staged day 2026-11-02 and leaves it approved, and with one worker it runs first, so the Accept buttons are hidden. The accept test now reopens that day when it finds it approved, and approves it again at the end. It passes with `CI=1` (serial, the CI order) and in parallel locally. Follow-up for the orchestrator: specs that mutate the one staged day still race when run in parallel locally (catalog's GET of entries_hash, then approve, against this test's accept and undo). A staged day per spec would remove that.
- The `ui` job's first failure was WP I's `WeekView.browser.test.tsx` ("week-row-Website" not found). ghx rated it a flake (it failed in 1 of the last 9 main runs), it passed 5 times in a row locally, and `ghx ci rerun 17 --flaky` cleared it.

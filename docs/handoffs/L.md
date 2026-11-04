# Handoff: WP L, gaps, conflicts, review (Phase 4)

| | |
|---|---|
| Branch | `wp/L`, from `origin/main` at `027b123` (H #17, I #16, J #14, V1 #18 merged), then merged with `origin/main` at `3f655a1` (K1 #21, P5-life #22), `d260ed4` (P5-fuzz #23) and `4fa5cfe` (CI2 #24) |
| Revision | 2: PR #25 review fixes (§8) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |
| Scope | PLAN.md §15.3 Phase 4 row L (§8.2 gap popover and conflicts drawer, §8.3 review mode, review_time badge, L3 spike); the orchestrator's extra item: repeatable daemon specs |

## 1. Summary

- **Resolve a conflict in one command** (server). `POST /api/days/{date}/conflicts/{id}/resolve` `{resolution: "give" | "split_even", entry_id | key + rule_id}` (`resolveConflict`, an additive operation in `internal/api/days`) runs `day.Service.ResolveConflict` inside **one `store.Command`**: the approved-day lock (423) is read in the transaction, the conflict is looked up in the DayModel computed in the transaction (`Builder.Snapshot` + `engine.Propose`, as accept does), and every event carries one correlation id, so each resolution is **one undo step** (H's undo compensates the creates, patches and deletes it appends).
  - Parties are named **by value** (revision 2): `entry_id` for an overlap, the candidate `key` (plus `rule_id` for a rule tie) otherwise, matched against the conflict inside the transaction.
  - **Overlap** (parties = `entry_ids`): give to A trims B by the overlap (B is cut in two when A lies inside it, deleted when A covers it); split evenly gives the earlier-starting entry the first half and the other the second half.
  - **Conflicts with candidates** (multitasking, fragmented, rule ties; parties = `candidates`): the conflict's time that no entry or gap mark covers becomes entries with the candidate's key (`description` = the candidate's label, origin `user`); split evenly gives consecutive equal shares in candidate order. Creating entries removes the conflict, because the engine skips time the user pinned.
  - A conflict that is no longer current (the day changed, or it was ignored) is a **409 with reason `conflict_gone`**; one with nothing to choose between (needs_project, unattended_cap, meeting_unmapped) is a 422; a named party that is not one of the conflict's parties any more is a **409 with reason `party_gone`**. "Ignore" stays H's `…/ignore` (allowed on approved days).
- **One definition of "unresolved"**: `daymodel.Unresolved(dm)` = gaps + conflicts (needs_project included) + **the day's own entries without a project** + low-confidence proposals. I's week `unresolved` now calls it (it lacked the project-less entries). The UI mirror is `ui/src/timeline/review.ts` (`unresolvedItems`, and `reviewFilter` for the blocks: those items plus every block a conflict involves).
- **UI** (`ui/src/routes/day`, `ui/src/timeline`):
  - **Gap quick-fill popover** (`GapPopover.tsx`, in H's `renderGapPopover` slot): click or Enter on a hatched gap. Recent projects (the latest entries of the days in the query cache, one per project/task, archived left out), "Another project" (a select of the catalog), Break, Personal, Non-billable, Leave unknown. Each fills **exactly** the gap (`create` with the gap's range, or `POST /api/gaps`) and is one command. Focus starts on the first choice, Escape returns it to the gap, and after a fill the timeline moves focus to the new entry or gap mark (a small `Timeline.tsx` effect).
  - **Conflicts drawer** (`ConflictsDrawer.tsx`, in H's `conflictsDrawer` slot; it replaces the panel's plain conflict list): one card per conflict with a red outline, a hatch strip, an icon and a text label ("Conflict: Overlapping entries, 9:30–10:00"), the parties, and "Give to A", "Give to B", "Split evenly", "Ignore". Button names say what they do ("Give 9:30–10:00 to Team standup"). Give/split are disabled on approved days; Ignore is not. After a resolution focus moves to the drawer heading.
  - **Review mode**: a "Review" toggle in the header (with the unresolved count) bound to the route's `?review=1`; the timeline shows only unresolved blocks, and a review bar says what is left and offers "Approve day" ("Approve anyway" while items remain).
  - **Header actions** (`dayActions.ts`): Approve sends `day.entries_hash` (disabled while edits are pending); 409 refetches the day and asks again (toast + announcement); 422 (a future date) shows the daemon's message. Reopen goes through `commands.reopen()` (H's retry of a refused edit). Export calls `POST /api/export` for the day and shows the file path under the header ("Exported to …" / "Already exported: …" when reused).
  - **"Remember this" dialog** (`RememberThisDialog.tsx`): shows the rule (match kind, value, target, priority 100/110, I's defaults), lets the user change the kind and value, and shows the rules API's 409/422 problem text inside the dialog.
  - **review_time badge**: "Ready for review" in the day header, per open day in the week view, and on the nav's Day link ("Day, ready for review"), when review_time has passed and the day is not approved. It follows the daemon's `ready_for_review` and also flips **at the boundary without a reload** (a timer to review_time on the day, in the day's zone: `usePassed`). Approving (SSE `day.changed`) or changing review_time (`days.changed`) refreshes today's DayModel, which the nav and the week share.
  - Day commands gained `markGap`, `unmarkGap`, `ignoreConflict`, `resolveConflict` (queued like the others, each one undo step). The MSW mock serves `resolve` and now records ignores for undo.
- **Repeatable daemon specs** (orchestrator item): `editing.spec.ts` and `review.spec.ts` move each fixed day by whole weeks per `--repeat-each` copy and retry (`runDate`; the 423 test uses `pastDate(21 + 7k)`) and empty it first (`freshDay`: reopen, batched delete, unmark gaps). `catalog.spec.ts` and editing's accept test both use the one staged day with suggestions (2026-11-02), which is safe because the daemon project runs `workers: 1` (from K1) and each CI `--shard` runs its own daemon (revision 2 dropped the file lock revision 1 used). `playwright test --project daemon --repeat-each 2` passes, in parallel and with `CI=1`.
- **L3 (desktop notification): evaluated, not built** (§4).

## 2. Files changed

- **New (Go):** `internal/commands/day/resolve.go`; tests `internal/api/days/resolve_test.go`, `internal/app/daymodel/unresolved_test.go`.
- **Modified (Go):** `internal/api/days/{days,handlers}.go` (operation, body, handler); `internal/app/daymodel/daymodel.go` (`Unresolved`); `internal/commands/catalog/days.go` (week uses it; WP I's file, as the brief allows); `internal/api/api_test.go` (one line: the new operation).
- **Generated:** `api/openapi.yaml`, `ui/src/api/schema.d.ts`.
- **New (UI):** `ui/src/routes/day/{GapPopover,ConflictsDrawer,ReviewBar}.tsx`, `dayActions.ts`, `dayItems.ts` (+ `dayItems.test.ts`), `DayView.browser.test.tsx`; `ui/src/timeline/{review.ts,review.test.ts,RememberThisDialog.tsx}`; `ui/tests/app/review.spec.ts`, `ui/tests/daemon/{review.spec.ts,helpers.ts}`.
- **Modified (UI):** `ui/src/routes/day/{DayView,DayHeader,route}.tsx`; `ui/src/timeline/{commands,commands.test,model,SelectionPanel,Timeline,Timeline.browser.test}.ts(x)`; `ui/src/routes/root.tsx` (nav badge); `ui/src/routes/week/{WeekView.tsx,WeekView.browser.test.tsx}` (week badge); `ui/src/mocks/{db,handlers,bodies}.ts`; `ui/tests/daemon/{editing,catalog}.spec.ts`.
- No new dependencies, no migrations, no new event types. Not touched: `bridge.go`, `hub.go`, `internal/sources/**`, `internal/api/sources/**`.

## 3. Commands run and results (local macOS leg)

| Command | Result |
|---|---|
| `go test ./internal/api/days -run Resolve -v` | 4 tests pass: overlap give A / give B / split each with undo + redo; contained entry (cut in two, deleted, split); refusals (bad party, bad resolution, `conflict_gone`, ignored, 423 with **no event appended**); candidates on the meeting-overlap scenario (built through the real spool ingester) give each / split, each undone in one step, and the unmapped meeting's 422 |
| `go test ./internal/app/daymodel ./internal/commands/... ./internal/api/...` | pass |
| `task gen` | spec and TS types regenerated; clean after the merge |
| `pnpm exec vitest run` | 24 files, 330 tests pass (new: `review.test.ts`, `dayItems.test.ts`, 5 command tests, `DayView.browser.test.tsx` with 15 tests, a week badge test) |
| `playwright test --project daemon --repeat-each 2` | **36 passed** (parallel), and **36 passed** with `CI=1 --retries 0` (serial); `--repeat-each 3` twice: 54 passed each |
| **`task check`** (after the merge) | **exit 0** (gen:check, lint, Go tests, 25 Vitest files / 337 tests) |
| **`task e2e`** (after the merge) | **60 passed**, 0 skipped |
| `playwright test --project daemon --repeat-each 2` (after the merge) | **42 passed** |
| Real workstation | not touched: e2e runs on a temp `--data-dir` with a scratch `CLAUDE_CONFIG_DIR`, stopped by Playwright; no notifications were sent |

## 4. Deviations from the plan, decisions, and the L3 evaluation

- **Resolve semantics are new** (PLAN §8.2 only names the buttons). Documented on `ResolveConflictBody` and `day.Service.ResolveConflict`. A multitasking conflict's range is the whole meeting, so "give to the Claude candidate" books the whole meeting's free time to it, not only the prompted minutes; a conflict range is what the engine reports and the user sees in the drawer.
- **The drawer lives in H's side-panel slot** (shown when nothing is selected), not a separate sliding drawer. It is reachable by Tab like the rest of the panel.
- **No `inputs_hash` on resolve**: the conflict id is deterministic over kind, range and refs, so finding it in the transaction's DayModel is the staleness check (409 `conflict_gone` otherwise). This also keeps a resolution on today's day from failing every time live capture changes the inputs.
- **Week ready badge is computed in the UI** from today's DayModel (zone and review_time): `WeekDay` (contract C2 model) has no `ready_for_review`. Past open days are ready; today follows the daemon's flag and the timer.
- **`internal/app/daymodel` (P3's package)** gained `Unresolved` next to `ReadyForReview` and `EntriesHash`: it is the shared read side both the week (I) and review mode use.
- **Unarchive (I's open question)** was not taken; it stays a hardening follow-up.
- **L3 desktop notification: skipped, evaluated.** The OS commands work without new dependencies (macOS `osascript -e 'display notification "…" with title "tally"'`; Linux `notify-send tally "…"` from libnotify, often missing on servers; Windows a PowerShell toast through `Windows.UI.Notifications`, which needs an AppUserModelID to show reliably for an unpackaged binary and may be blocked by execution policy). A clean version needs: (1) a new setting `notifications.review` defaulting to false, which changes `model.Settings`, the settings projection/validation and J's Settings form (contract and other tracks: a CCR); (2) an `app.Service` that wakes at review_time in the settings zone, skips approved days and notifies once per day (a `day.notified`-style marker or in-memory state, so a restart does not repeat it); (3) a `Notifier` interface with the three command implementations behind build tags and a fake for tests. That is more than a time-boxed spike inside L's paths, so the in-app badges are the v1 signal. Suggested as a small Phase 5/6 WP with the CCR for the setting.

## 5. `[verify]` items

- Resolved: entries created inside a conflict's range remove multitasking conflicts (the engine skips fully pinned meetings), and H's undo compensates a resolve's mixed create/patch/delete events in one step (Go tests, mock and real-daemon e2e).
- Resolved: `--repeat-each 2` of the daemon project passes.
- Remaining: CI on ubuntu and windows (this PR's run).

## 6. Open questions

1. Should "give to the Claude candidate" of a multitasking conflict book only the prompted minutes instead of the meeting's whole free time? The engine does not report the per-candidate intervals today (only seconds), so it would need the candidate's covered intervals in `ConflictCandidate` (a contract change).
2. Should approving with unresolved items be allowed? It is (as before); review mode labels the button "Approve anyway" while items remain.
3. The L3 setting name and default (above).

## 7. Suggested follow-ups

- PLAN.md (orchestrator): add `POST /api/days/{date}/conflicts/{id}/resolve` to the §9 table, the `conflict_gone` 409 reason to the "Phase 4 H" paragraph, and `daymodel.Unresolved` as the definition of the week's `unresolved` (§8.1/§8.3).
- `internal/model/views.go` `WeekDay.Unresolved`'s comment could say "the day's entries without a project" (contract file; not edited).
- Notification WP (§4) with its CCR.
- A "Conflicts (N)" header button that clears the selection and focuses the drawer, if users miss it while a block is selected.

## 8. Review fixes (revision 2, PR #25)

Merged (not rebased) with `origin/main` at `d260ed4` (P5-fuzz) and `4fa5cfe` (CI2: sharded e2e, more jobs). No migration added (K1 took `00007`).

| # | Finding | Fix | Tests |
|---|---|---|---|
| M1 | Parties were indexes, but the engine orders candidates by seconds, which live capture changes under the same conflict id: "Give to X" could book Y. | The body names the party by value: `entry_id` (overlap) or `key` `{project_id, task_id, billable}` plus `rule_id` (ties). `findCandidate` matches it inside the transaction; a party that is gone is 409 `party_gone`; an ambiguous key without `rule_id` is 422. The UI sends `ConflictParty` values (`dayItems.conflictParties`). | Go `TestResolveGivesTheNamedCandidateNotAPosition` (the candidates reversed as a stale client saw them), `TestFindCandidateIsByValue` (reordered list, partial key, rule tie), refusals for `party_gone` |
| M2 | Approve right after the user's own edit sent a stale `entries_hash`. | `CommandResult.days[]` carries `entries_hash` next to `inputs_hash` (additive); `mergeResult` takes it; Approve (header and review bar) also waits while edits are in flight or the day query is fetching. | Go `TestResultCarriesFreshEntriesHash`; Vitest "an edit returns the fresh entries_hash, so an approve right after it is not stale", `mergeResult` test |
| M3 | Drawer actions could run on a conflict that was about to change; a gone conflict dropped the whole queue. | The drawer disables its actions while one runs or the day settles (`busy`), with an "Updating…" status. `conflict_gone`/`party_gone` toast "That conflict was already resolved. Showing the latest version." and mark the day dirty, without bumping the queue generation or clearing optimistic edits. | Vitest "a conflict already resolved … refetches without dropping the queue" (a move queued behind it still runs), `party_gone`; browser "waits while a resolve runs", "a conflict another window already resolved" |
| L1 | `splitEvenly` drifted and could produce odd shares. | Cuts are the cumulative targets i·total/n along the free time, each rounded to the nearest minute only when both neighbouring shares keep free time, else exact. The overlap midpoint uses the same function. | `TestSplitEvenlyProbes`: 3 min at :50 s three ways (70/60/50 s), 5×90 s four ways, 3×59 s two ways, 10 min three ways (3/4/3 min), 40 s two ways (exact), 30 min two ways; every share non-empty, the free time partitioned, no share more than a minute off |
| L2 | File lock: stale-lock breaking, catch-all, removal. | Dropped. The daemon project runs `workers: 1`, and each CI shard is its own job with its own daemon and data dir, so catalog.spec.ts and the accept test never overlap. `runDate` and `freshDay` stay for retries and `--repeat-each`. | `--project daemon --repeat-each 2`: 42 passed; `CI=1 --shard=1/2` and `2/2`: 30 + 30 passed |
| L3 | A live refetch could close the Remember-this dialog mid-edit. | The dialog's state lives in `SelectionPanel` (above the selection) with a snapshot of the rule. A repo match is a select of repo names (`GET /api/repos`), keeping the id as the value; a text field when the list cannot be read. | Browser "stays open while a live refetch replaces or deselects the block", repo name shown |
| L4 | Stale pointer in `daymodel.Unresolved`'s doc. | Points at `ui/src/timeline/review.ts`. | — |
| L5 | "Today" for the badges was the browser's date. | `useTodayReview` takes today in the timezone setting (`zoneOf`: `system` → the browser's zone) and re-evaluates at local midnight (`useLocalToday`); SSE `days.changed` now also invalidates `/api/settings` (one line in `ui/src/lib/sse.ts` + its test). | `zoneOf` unit test, sse test, week badge test with `timezone: system` |
| L6 | Missing Go tests. | Added. | `TestResolveThreeEntryChain`, `TestResolveOddSecondOverlap` (09:30:20–10:00:10 → cut at 09:45), `TestResolveSplitAmongThreeCandidates` (fragmented-cell), resolving the same id twice → 409 `conflict_gone`, `TestWeekUnresolvedIsTheReviewDefinition` (week vs `daymodel.Unresolved`, an entry without a project) |

**Revision 2 commands (macOS local leg, after the merges):**

| Command | Result |
|---|---|
| `go test ./internal/api/... ./internal/commands/... ./internal/app/...` | pass |
| **`task check`** | **exit 0** (25 Vitest files, 343 tests) |
| **`task e2e`** | **60 passed** |
| `pnpm exec playwright test --project daemon --repeat-each 2` | 42 passed |
| `CI=1 pnpm exec playwright test --shard=1/2`, `--shard=2/2` | 30 passed, 30 passed |

Files touched outside revision 1's list: `internal/api/apitypes/apitypes.go` (`DayHash.entries_hash`, approved), `internal/commands/day/resolve_internal_test.go`, `internal/api/catalog/unresolved_test.go`, `ui/src/lib/sse.ts` + `sse.test.ts`, `ui/src/timeline/reducers.test.ts`.

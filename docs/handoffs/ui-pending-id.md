# WP ui-pending-id handoff: no action is dropped on an entry the UI has not confirmed yet

## Summary
- Bug (found in PR #35): in the day view, S shows the split at once, with the second half under a temporary id (`tmp-N`). Only `create` ever bound its temporary id to the server id, so an M pressed before the split's reply reached `commands.merge(a, tmp)`, `ctx.entry(tmp)` was undefined, the request function returned undefined and nothing was sent, with no toast and no announcement. D in that window copied the entry from the stale cache.
- Approach: option (a), finished. The command layer already ran a day's commands one at a time (`schedule`) and already resolved temporary ids at send time (`resolveId`); what was missing was binding them for every command that makes one, and saying so when a command still cannot act. Changes, all in `ui/src`:
  - `Command.bind(reply)`: create, split and accept bind their temporary ids from the reply. The bind runs inside `applyResults`, after the cancel and right before the cache takes the reply, so the overlay never sees a bound id over the old cache. Split: the reply's entries are both pieces; the one whose id is not the original is the new half (`CommandResult.entries`, no API change). Accept: each new entry is matched to its suggestion by range, project, task and billable (`matchCreated`), each one used once. The create and accept overlays no longer add their local entry once it is bound and in the cache, so the view never shows both.
  - A queued command aimed at `tmp-N` is sent with the server id; versions chain on any queued or running command of the same entry by either of its ids (`pendingOn`). Before, a drag of a just-created entry while its first edit (made under the temporary id) was in flight captured a stale version and got a 409.
  - D copies the entry as shown (cache plus pending edits), not the cached one. If an edit it copied then fails (for example a move refused with 422 for crossing midnight), the copy is not made, and `DUPLICATE_STALE` is toasted and announced. I picked this over re-deriving the copy from the cache at send time: it is simpler, and it never copies something the user did not see. Only failures that count are those of commands queued before the copy that touched or made the copied entry (`logFailure` / `failedSince`, matched by either of the entry's ids). Failures on other entries, dismiss errors and the info-level settled-conflict 409 do not count.
  - Day cache guard (`guardRefetches`, installed on the app's QueryClient in App.tsx): while a day has commands queued or running, its cache changes only through their replies, and the day is refetched once the queue drains. The server applies a command before its reply arrives, so day data landing early could show the split's new half under its server id before the reply bound it. The pending merge then matched nothing in the overlay, and a D pressed then copied the first half. The 30x repeat run found this (2 of 30) after the binding fix. It works in two parts:
    - When the queue goes from idle to busy (`schedule`), any day GET already in flight is cancelled.
    - Day data that lands while commands run keeps the cached data: a query-default `structuralSharing` returns the old data. This is checked when the data lands, so no timing can slip past it. (A first version cancelled fetches from a cache subscription, but react-query delivers those notifications a macrotask late, and it missed GETs started before the queue.)
    - The queue's own writes (`writeDay`) and the refetch after a 409/423 reset (`q.resetting`) are let through. So the latest day is in the cache when the reset's toast asks the user to redo the edit, not only after the dropped commands drain.
  - A request never blocks the day for good. Since the follow-up PR (wp/ui-pending-id-2), every request the queue waits on gives up after `COMMAND_TIMEOUT_MS` (30 s), and so do reopen's requests:
    - Command, undo and redo requests are aborted (AbortSignal plus a race).
    - The refetch after a reset gets the same deadline. On timeout it is cancelled and `RELOAD_LATE` is toasted and announced.
    - The forgotten-undo refetch is no longer awaited inside the queue; it runs when the queue drains.
    - reopen's POST and refetch have the same deadline. After a late refetch, reopen still retries the refused edit.
    - The only other thing the queue awaits is `cancelQueries`, which makes no request.
    - A timed-out command may have been applied, so it now resets the queue like a 409: the generation is bumped, the edits behind it are dropped and reported once, and the day is refetched at once through `resetting`. The toast says Undo cannot revert the edit if it did save.
    - A request that rejects because we aborted it counts as a timeout, not a network error.
    - A command running for longer than `GUARD_MAX_MS` (10 s) lets its day's data through.
    - A network failure is now announced as well as toasted.
  - Nothing is silent any more: a command whose entry is gone when it runs (deleted elsewhere, or the edit that made it failed) is not sent, and `notSaved` toasts and announces `ENTRY_GONE`. A multi-entry edit with some entries gone applies to the rest and says so. The commands dropped behind a 409/423 queue reset are reported once ("The edits made after it were not saved either."). Accept with nothing to accept says why. Edit keys (S, M, D, G, N, A, Del, Enter) on an approved day toast and announce "Not changed: this day is approved. Choose “Reopen day” to edit it." instead of doing nothing. The wording differs from the banner on purpose: when it matched the banner, a test for it passed on origin/main.
  - Focus and selection follow a confirmed id: a focused `entry:tmp-N` block that is replaced by `entry:<server id>` gets focus back (otherwise focus fell to `<body>` and the next key was lost), and the selection maps it too (`prune` with `resolve`).
  - The selection panel's fields stay disabled for the moment an entry is unconfirmed (they are keyed by block id, so typing would be lost when the id changes). They now show a visible `role=status` line, "Still saving…".
- Why (a) and not (b): (b) would have to disable the keyboard, the pointer and the menu on pending entries, which are exactly the ones a user acts on next (S then M). A gesture made in that window would be refused. With (a), the queue and the `resolveId` hook already existed, so binding the ids and announcing the paths that still can't act was a small change. Undo and redo are unchanged: still one correlation id per user action, recorded only when the server applied it.

## Command paths audited
Every `DayCommands` method and every call site (Timeline keys, pointer outcomes, context menu, SelectionPanel, DayHeader, GapPopover, ConflictsDrawer, dayActions):
- create (drag on the timesheet, N, Enter on a gap, drop of a meeting/turn, the gap popover, the panel's "create entry"): binds its id (it already did; it now binds before the cache merge).
- patch / setRange (panel project/task/description/billable/times, keyboard grab + Enter, pointer edge resize): the id resolves at send time; if the entry is gone, it says so.
- move (pointer drag of one or more entries, multi-select arrows): as above. With several entries, the missing ones are reported.
- remove (Del, Backspace, the menu, the panel's multi-delete): as above. With several entries, the missing ones are reported.
- split (S, the menu): now binds the new half.
- merge (M, the menu): resolves both ids.
- duplicate (D, the menu): copies the entry as shown; if it is gone, it says so.
- snap (G, the menu, the panel): as for move.
- accept (A, Enter or drop on a suggestion, the inline button, "Accept all"): binds the new entries; if the day is not loaded or the suggestion is gone, it says so.
- dismiss, markGap, unmarkGap, ignoreConflict, resolveConflict: these carry no overlay entry ids. Their failures already toasted.
- undo / redo: queued as before. The step semantics are unchanged; "Nothing to undo/redo" was already announced.
- reopen: retries the edit refused with 423, as before. The commands dropped behind that refusal are now reported.
- approve (dayActions): not queued. If pressed while edits are in flight, it may 409 and toasts (not silent). See the follow-ups.
- Approved day: keys are now announced (see above). The menu items were already disabled. Pointer drags on an approved day still do nothing: the blocks show no edges and the cursor is the default, and a banner is up.

## Files changed
ui/src/timeline/{commands.ts,commands.test.ts,selection.ts,reducers.test.ts,Timeline.tsx,SelectionPanel.tsx}, ui/src/routes/day/DayView.tsx, ui/src/App.tsx, ui/tests/app/{keyboard,locked}.spec.ts, ui/tests/daemon/editing.spec.ts, docs/handoffs/ui-pending-id.md.

## Review of #36 ("merge after fixes"), one line per finding
1. (medium) A GET in flight before S could land: the queue now cancels in-flight day GETs when it starts, and day data landing while it runs keeps the cache (structuralSharing). Test: "a day GET already in flight when S is pressed does not land under the queued merge".
2. (medium) A hung command blocked reads for good: requests are aborted after 30 s and reported, and the guard lets data through after 10 s. Tests (fake timers): "is given up after COMMAND_TIMEOUT_MS…" and "holds back refetches of its day for GUARD_MAX_MS at most".
3. (low) The reset refetch waited for the queue to drain: `q.resetting` lets it in. Test: "the refetch after a 409 reset lands at once…" (the fresh version is in the cache when the toast fires).
4. (low) Accept binding by range only: `matchCreated` also compares project_id, task_id and billable. Test: "accept binds each temporary id to the created entry with the same range and key".
5. (low) D after an edit that then fails: the copy is not made, and a toast and an announcement say so (`DUPLICATE_STALE`). Test: "D does not copy a pending edit that then fails; it says so".
6. (low) Missing UI tests: an app e2e test covers "Still saving…", focus following tmp to the server id, the selection staying on the server id through DayView, and the next key reaching it. locked.spec.ts checks the approved-day key toast and announcement.
7. (low) Bind moved into `applyResults`, after the cancel, right before `setQueryData`. Test: "binds a reply’s temporary ids in the same task as the cache takes it".
- Before-evidence for the review fixes: the new unit tests run against the previous head's commands.ts (89d4464, with shim exports for the new names) fail 7 of 8. The eighth, "a GET that lands while a command runs keeps the cached data…", guards the new mechanism and already passed. Against origin/main's ui/src, the new focus/"Still saving…" e2e test and the approved-day key test both fail.

## Commands run
CI (GitHub Actions) is unavailable, so every result here is local (macOS).
- Before the fix (origin/main code with the new tests; tests committed first as 2bb8429):
  - `pnpm exec playwright test -g "pressed before any reply" --project=app --project=daemon`: 2 failed. Both servers ended with the split halves plus the copy (`19:00–19:30, 19:30–20:00, 20:00–21:00`; daemon: `15:00–16:00, 16:00–17:00, 17:00–19:00`) instead of the merged entry plus its copy. The M was dropped.
  - `vitest run --project unit src/timeline` with `commands.ts` and `selection.ts` from origin/main (plus an `ENTRY_GONE` export so the file imports): 11 of the 11 new tests failed, 51 passed.
  - With only the guard removed (`guardRefetches` commented out): the new refetch test fails.
- After:
  - `pnpm exec vitest run` (ui): 533 passed.
  - `pnpm exec playwright test tests/app/keyboard.spec.ts tests/daemon/editing.spec.ts --project=app --repeat-each=30 --workers=10`: 300/300 passed (10 tests x 30). An earlier run, before the refetch guard, failed 2 of 30 on the new test: D copied the first half. That was the SSE race described above.
  - `pnpm exec playwright test tests/app/keyboard.spec.ts tests/daemon/editing.spec.ts --project=daemon --repeat-each=30 --workers=10`: 240/240 passed (8 tests x 30; the daemon project caps itself at one worker).
  - `task setup`: ok. `local-gate.sh`: gen-check, lint, vet-cross, test-ui, test-go, e2e (67 passed), bench-hook, lifecycle and snapshot all PASS, OVERALL PASS.
- After the review fixes:
  - `pnpm exec vitest run` (ui): 541 passed.
  - The same repeat runs: app 330/330 (11 tests x 30), daemon 240/240.
  - `local-gate.sh`: every step PASS (e2e 68 passed), OVERALL PASS.

## Deviations
- None from the brief. No server or API change: `CommandResult.entries` already holds both split pieces.

## [verify]
None remaining.

## Open questions
None.

## Second review of #36 (follow-up PR wp/ui-pending-id-2), one line per finding
1. A timeout now resets the queue like a 409: generation bump, refetch through `resetting`, and the dropped edits are reported once. The toast says Undo cannot revert the edit if it saved. Test: "a timed-out split resets the queue: the merge behind it is reported as dropped, not as ENTRY_GONE". It fails on 788d2cb, which reports ENTRY_GONE.
2. The reset refetch and reopen's POST and refetch now have the same 30 s deadline (`refreshWithin`, `RELOAD_LATE`), and the forgotten-undo refetch is no longer awaited inside the queue. Tests: "a hung refetch after a 409 reset gives up…" and "reopen() with a hung refetch gives up…". Both hang on 788d2cb.
3. `DUPLICATE_STALE` now counts only failures of commands that touched or made the copied entry, and skips the settled-conflict 409. Test: "DUPLICATE_STALE only for a failure of an edit on the copied entry…". It fails on 788d2cb.
- The request mock now honours `signal`: a held request rejects with AbortError when it is aborted. Test: "a timeout aborts the request through its signal…" asserts the abort reached the request and was reported as a timeout. It passes on 788d2cb too: the race already won there. It is a regression test for `thrown(e, ctrl)`, which now classifies our own abort as a timeout whichever promise settles first.
- Review of #37 (merge, two small issues):
  1. reopen() runs outside the queue, so a refetch that timed out with no edit to retry was only marked dirty, and nothing ever drained it. The reload RELOAD_LATE promises never happened, and the banner could stay "Approved". `refreshWithin` now refetches at once when the queue is idle. Test: "reopen() whose refetch timed out, with no edit to retry, still reloads the day". It fails on d46a6a5.
  2. `q.failed` was never pruned. It is now cleared when the queue drains, which is safe because no precondition can be waiting then. Test: "forgets the failure log once the queue drains" (via the test helper `failureLogSize`). It fails on d46a6a5.
- Results: `pnpm exec vitest run` 548 passed. `local-gate.sh`: see the PR.

## Follow-ups
- Approve is not queued behind in-flight edits. Pressed right after an edit, it sends the entries_hash from before the edit and gets a 409 with a toast. It could join the day queue.
- The selection panel could keep its fields editable through the temporary-to-server id change if it were keyed by a stable client id instead of the block id.

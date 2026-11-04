# Handoff: WP P5-time, time correctness (Phase 5)

Branch `wp/P5-time` from `origin/main` (origin/main merged in after P5-perf #26 landed; no conflicts). Local OS macOS (Darwin 25.3.0 arm64). Revision 2 addresses the review of PR #29 (section 8).

## 1. Summary

Fixture tests across every layer that handles time: DST transitions (Chicago, London, Lord Howe's 30-minute shift), zones whose offsets changed in the past (Samoa skipped 2011-12-30, Kiritimati skipped 1994-12-31, Moscow 2011/2014), half-hour and 45-minute offsets, UTC+14/UTC−12 and the date line, changes to the timezone setting, midnight, leap days, ISO week 53, clock skew and sleep. They found **eight bugs**, all fixed outside the contracts. No CCR was needed, no contract or vector changed, and no golden changed.

`testdata/time/days.json` is a new shared fixture of hand-computed local-day facts: the bounds, the number of 15-minute grid lines, and wall times mapped to instants for work hours and review_time. It covers 26 (zone, date) pairs. The Go intervals package and the TypeScript mirror both check it, and the TypeScript side runs it under six process zones.

### Findings and fixes

| # | Layer | Bug | Fix |
|---|---|---|---|
| F1 | commands (snap) | After a timezone change, snap clamped an entry to the bounds of its **stored** date in the new zone. An entry at 10:00 IST Wed, still dated Tue, was moved to Tue 23:45–24:00. | `snapDay`: snap within the local day the entry lies on in the current zone. If the range changes, the entry is placed on that day, the same way a patch re-places it. An entry that spans midnight in the new zone is never moved: alone and off the grid it is refused (422); on the grid it is a no-op; in a multi-entry snap it is skipped while the others snap (revision 2; `CommandResult` has no field for skipped ids, so it is just absent from `entries`). |
| F2 | commands (merge) | After a timezone change, merge could create an entry across local midnight. This bypassed the no-crossing rule that patch and shift enforce. | 422 "the merged entry would span local midnight in the current time zone". |
| F3 | daymodel / approve | `DayModel.entries_hash` was computed from `dm.Entries`, which the engine filters by the day's bounds. Approve hashes every entry **dated** D. After a zone change moved a D-dated entry out of D's bounds, approving D returned **409 forever**. | `Builder.Day` hashes `snap.Inputs.Entries`, which holds every entry dated D. That is the same set approve uses. |
| F4 | daymodel snapshot | The snapshot read entries and gap marks from D±1 only. A zone change across the date line (UTC−11 to UTC+14) moves local dates by two. The entry then vanished from its day and the engine proposed time over it. | The snapshot reads D±2 (`neighbourDays`). Offsets span 26 h. |
| F5 | calendar | Go's `time.Date` chooses the first occurrence of a repeated local time west of UTC, but the second east of UTC (and in London). For a skipped local time west of UTC, it uses the offset after the jump. So a daily 02:30 Chicago meeting landed at 01:30 CST on the spring-forward day, and a 02:30 Berlin meeting landed at the second 02:30. | Recurrences are expanded on wall times held in UTC. Each wall time is then mapped with RFC 5545 §3.3.5: a repeated time is its first occurrence, and a skipped time uses the offset before the jump (`wall.go`). The same mapping applies to DTSTART, DTEND, EXDATE, RDATE and RECURRENCE-ID. A UTC UNTIL is converted to the series' wall time. |
| F6 | engine (zone) | `ResolveZone("system")` took the first candidate even when it did not load. A POSIX `TZ=EST+5` produced an opaque load error instead of `ErrSystemZoneUnknown`, which drives the 409 that asks the user for the setting. (Revision 1 only skipped such a TZ; on macOS and Linux it then fell through to `/etc/localtime` or `time.Local` and silently used another zone. The reviewer caught it.) | A set, non-empty TZ decides: if it names no loadable zone, the zone is unknown (`ErrSystemZoneUnknown`); a TZ file path such as `:/etc/localtime` resolves through its symlink. Without TZ, a link or `time.Local` name that does not load is skipped. The sources are injectable (`sysZone`) so the chain is unit-tested. |
| F7 | intervals | `Grid` returned a skipped day's start line twice (Apia 2011-12-31). | `Grid` deduplicates the lines. |
| F8 | UI | The browser zone leaked in several places: the day header's "Today", `#/` and malformed day URLs, the week view's "This week" and its error text, the rule test date, the Live page's session start, and the System, event log and Integrations timestamps. The review badge timer, a single long `setTimeout`, fired late by the length of a sleep: browser timers run on a monotonic clock that stops during sleep. `fromWallClock` mapped a skipped review_time 30 minutes later than the daemon (08:30Z against 08:00Z for 02:30 on 2026-03-08). | `useSettingsZone()`. `useLocalToday(tz)` in the header. `#/` asks `/api/settings` first and falls back to the browser zone. `formatDateTime(iso, tz)`, with a `tz` prop on the presentational panels. `usePassed` and `useLocalToday` re-read the wall clock at least once a minute (`whenPassed`) and re-render only when the boundary passes. `fromWallClock` now returns the end of the gap, matching `intervals.WallTime`. |

### Cases → tests

| Case (brief) | Tests |
|---|---|
| DST spring/fall in Chicago, London and Lord Howe; 23, 25, 23.5 and 24.5 h days | `intervals.TestTimeDays` + `intervals.time.test.ts` (days.json); `engine.TestDSTDayTotals`, `TestTimeMatrixProperties`; `api/days.TestSpringForwardCommands`, `TestFallBackCommands`; existing `dst-*` goldens and `dst.spec.ts` |
| Zone with a historical offset change | days.json (Apia 2011-12-29/30/31, Kiritimati 1994-12-30/31, Moscow 2011-03-27, 2014-10-26); `engine.TestSkippedDayIsEmpty`, matrix |
| Entry across the repeated or skipped hour | `engine.TestDSTDayTotals`; `api/days.TestSpringForwardCommands`/`TestFallBackCommands` (create, split, shift, merge, snap, accept); `api/catalog.TestExportAfterTimezoneChange` (7200 s across 01:00 CDT/CST) |
| Recurring meeting across the transition (wall clock stable) | `calendar.TestRecurrenceAcrossTransitions`, `TestRepeatedHourEastOfUTCAndUntil`, `TestFromWall`, `TestAllDayBeforeASkippedMidnight`, `TestHourlyAcrossSpringForward`; `engine.TestRecurringMeetingAcrossDST`; existing `TestDSTKeepsWallClock` |
| review_time in the skipped hour | days.json `wall` (02:30 Chicago, 02:15 Lord Howe, 00:00 Santiago) in Go and TS; `daymodel.TestReadyForReviewTimes`; TS `reviewInstant` in `intervals.time.test.ts` |
| Half-hour and 45-minute offsets, UTC+14, UTC−12, the date line | days.json; `engine.TestOddOffsetWorkHours` (also Chatham +13:45), `TestTurnAcrossMidnight`; `api/days.TestMidnightCreatesAndEdges`; `api/catalog.TestApproveFutureAcrossTheDateLine`; `calendar.TestWindowsZonesForOddOffsets`; `zone.spec.ts` (browser in Kiritimati) |
| Timezone change with existing entries: every command, week boundaries, export | `api/days.TestTimezoneChangeKeepsEntries` (patch description/billable/project, split, merge, snap, shift, totals), `TestTimezoneChangeMergeAcrossNewMidnight`, `TestTimezoneChangeSnapAcrossNewMidnight` (422, no-op, multi-entry skip), `TestTimezoneChangeAcrossTheDateLine`; `api/catalog.TestApproveAfterTimezoneChange`, `TestWeekAcrossDST`, `TestExportAfterTimezoneChange`; existing H `TestPatchKeepsDateAndUnchangedRefs` |
| "system" vs explicit; Windows without an IANA name (409 path) | `engine.TestResolveZoneFallbacks` (16 simulated machines, incl. `TZ=EST+5` and a bad TZ with a valid link → unknown); `system.TestSettingsResolvedTimezone`; existing `TestResolveZone` and the `getday_test` 409 path |
| Midnight: 24:00 ends, 00:00 starts, splits, turns across midnight | `engine.TestEntriesAtMidnightEdges`, `TestTurnAcrossMidnight`; `api/days.TestMidnightCreatesAndEdges` (5 zones × 7 dates, including DST eves and leap day); `daymodel.TestHookTurnsAcrossMidnight` (spool → ingester → turns projection → both days); `calendar.TestEventAcrossMidnightKeepsItsLength` |
| Leap day 2028-02-29, 2100 not leap, ISO week 53, year boundaries | days.json; `intervals.TestNonLeapCenturyDates`; `api/catalog.TestWeek53AndYearBoundary` (2026-W53, 2027-W01, 2020-W53, 2028-W09); `calendar` yearly leap-day and monthly-2100 rules; TS `isoWeekOf`/`addDays`; `zone.spec.ts` week 53 |
| Clock skew: future and out-of-order hooks | `engine.TestClockSkewedTurns`; `daymodel.TestLiveIgnoresFactsStampedAfterNow`; existing `turns.TestTurnRowsIndependentOfIngestOrder` (all orders of the same events give the same rows) |
| Daemon clock jumps (sleep/wake): turn close, review_time timers | `sleep.TestDetectorClockJumps` (backwards jump, DST, other locations); `daymodel.TestReadyForReviewFollowsClockJumps`; `zone.spec.ts` "review badge appears soon after the machine wakes" |
| UI: browser zone ≠ settings zone everywhere | `zone.spec.ts` (today, `#/`, malformed URL, axis, entry label, Start/End inputs, ready badge and nav badge, This week, invalid-week text); `LiveSessions.browser.test.tsx` (tz); `RulesView.browser.test.tsx` (test day in the daemon's zone); `review.test.ts` (`zoneOf` prefers `resolved_timezone`); `intervals.time.test.ts` (six process zones); keyboard move across the gap in `zone.spec.ts` |

## 2. Files changed

- Fixes: `internal/intervals/grid.go`, `internal/engine/zone.go`, `internal/api/system/{system,settings}.go` (revision 2, `resolved_timezone`; `api/openapi.yaml` and `ui/src/api/schema.d.ts` regenerated), `internal/app/daymodel/daymodel.go`, `internal/commands/day/entries.go`, `internal/sources/calendar/recur.go`, `internal/sources/calendar/wall.go` (new); UI `ui/src/lib/time.ts`, `ui/src/timeline/review.ts`, `ui/src/routes/day/{route,DayHeader}.tsx`, `ui/src/routes/week/WeekView.tsx`, `ui/src/routes/rules/RulesView.tsx`, `ui/src/routes/live/{route,LiveSessions}.tsx`, `ui/src/routes/system/{SystemView,SystemPanel,EventLog}.tsx`, `ui/src/routes/integrations/{IntegrationsView,IntegrationsPanel}.tsx`.
- Tests: `testdata/time/days.json`; `internal/intervals/time_test.go`, `internal/engine/{time,zone_time}_test.go`, `internal/api/days/time_test.go`, `internal/api/catalog/time_test.go`, `internal/app/daymodel/time_test.go`, `internal/sources/calendar/time_test.go`, `internal/runtime/sleep/time_test.go`, `internal/api/system/time_test.go`; `ui/src/lib/intervals.time.test.ts`, `ui/src/lib/time.test.ts` (gap expectation), `ui/src/routes/live/LiveSessions.browser.test.tsx`, `ui/src/routes/rules/RulesView.browser.test.tsx`, `ui/src/timeline/review.test.ts`, `ui/tests/app/zone.spec.ts`.
- `docs/handoffs/P5-time.md`.

P5-perf files (store, projections) were not touched.

## 3. Commands run and results (macOS, the local leg of CI)

- `task check` (gen:check, lint, test, lifecycle, test:ui): **green**, both before and after merging origin/main (Vitest 26 files / 518 tests; all Go packages ok; TestLifecycle passes).
- `task vet:cross` (linux, windows, darwin): green.
- `pnpm -C ui exec playwright test` (all projects: daemon, app, csp, after `pnpm build`): 65 passed, both before and after the merge.
- Revision 2: `task check` green again (Vitest 26 files / 520 tests); `pnpm exec playwright test` 65 passed after `pnpm build`.
- Targeted runs while working: `go test ./internal/engine ./internal/intervals ./internal/api/... ./internal/app/... ./internal/commands/... ./internal/sources/calendar/... ./internal/runtime/sleep -count=1`, all ok; `vitest run`: 26 files, 518 tests.

## 4. Deviations from the plan, and why

- **Calendar skipped times follow RFC 5545 §3.3.5** (offset before the jump, so 02:30 → 03:30 CDT), which is what Google and Outlook show. RFC 5545 §3.3.10 says recurrence instances at nonexistent local times "MUST be ignored". Dropping a meeting instance felt worse for a time tracker than showing it an hour later. If the stricter reading is wanted, it is one check in `expandMaster`.
- **Work hours and review_time** keep the daemon's existing semantics (`intervals.WallTime`): a skipped wall time maps to the end of the gap (03:00), not the RFC instant (03:30). The UI was aligned to the daemon, not the other way round. These are settings boundaries, not events.
- **Entry dates after a timezone change** keep the existing design (H: entries keep their stored date). An entry shows on the timeline of the day its instants fall on in the current zone, while approval, export, the 423 lock and `Unresolved` use its stored date. The fixes make that design consistent (F1–F4). They do not re-date entries.
- **Engine vectors and day goldens** were not changed. All new engine cases are programmatic tests that use the existing helpers.

## 5. [verify] items

- Resolved: the daemon embeds `time/tzdata` through `internal/sources/calendar` (C's open question), so Windows has zone data. The engine tests use historical zones from Go's tzdata.
- Remaining: none of my own. Windows was not run locally; CI's `check (windows-latest)` covers it.

## 6. Open questions

- `daymodel.Unresolved` counts an entry without a project only on the day it is **dated**, and only if it lies within that day's bounds. After a timezone change, an entry that moves out of its dated day is counted nowhere. This is minor and left as is. A fix would count from the snapshot as F3 does.
- `ICU` names some zones by legacy aliases (`Asia/Katmandu`, `Asia/Calcutta`). This is harmless today: the UI now takes the daemon's `resolved_timezone` and uses the browser's zone only as a fallback, and only for Intl. A future "use my browser's zone" button in Settings should canonicalize before sending.

## 7. Suggested follow-ups

- A small Settings note when the timezone changes ("existing entries keep their dates; days already approved are not re-dated").
- Consider re-dating entries on an explicit user action ("move to the day they now fall on") if users change zones often.

## 8. Revision 2: review of PR #29

| Item | Change | Test |
|---|---|---|
| 1 (medium) snap crossing guard untested; multi-entry snap failed the batch | A crossing entry is skipped in a multi-entry snap; alone and off the grid it is still a 422, on the grid a no-op. `CommandResult` has no field for skipped ids (that would be an API change), so they are only absent from `entries`. | `api/days.TestTimezoneChangeSnapAcrossNewMidnight` (fails when the guard is a no-op) |
| 2 (medium) F6 did not reach `ErrSystemZoneUnknown` on macOS/Linux | A set, non-empty TZ that does not load returns not-ok; `:/etc/localtime`-style TZ paths resolve through the link. F6 above is corrected. | `engine.TestResolveZoneFallbacks` (the "bad TZ falls through to the link" case now expects unknown, plus `EST+5` with a link) |
| 3 (low) all-day events at a skipped midnight ended early | `addWallDays`: ends from the wall date + n days, mapped with `fromWall`; DATE series recur at midnight. | `calendar.TestAllDayBeforeASkippedMidnight` (Santiago 2026-09-05/06) |
| 4 (low) hourly rules across spring forward lose an instance | **Known limitation, documented.** The 02:00 wall instance maps onto 03:00 CDT and collapses with the real 03:00 one. Keying by wall time would change every recurring occurrence key (`uid@<UTC start>`) again; the collapse matches RFC 5545 §3.3.10 (nonexistent instances are ignored), except that COUNT is not extended. | `calendar.TestHourlyAcrossSpringForward` pins the behaviour |
| 5 (low) "system" used the browser's zone in the UI | Additive: GET/PUT `/api/settings` return `resolved_timezone` (the zone `engine.ResolveZone` finds; empty when unknown; PUT ignores it). `zoneOf(setting, resolved)`, `useSettingsZone` and `#/` prefer it and fall back to the browser only without it. | `system.TestSettingsResolvedTimezone`; `review.test.ts` |
| 6 (low) rule test date captured the zone at mount | The day is derived from the current settings zone until the user picks one. | `RulesView.browser.test.tsx` |
| 8 (accepted) occurrence keys churn once on upgrade | Recurring instances whose start moved under the RFC 5545 mapping (repeated or skipped local times, east-of-UTC repeated hours) get a new `uid@<UTC start>` key once after upgrading: the next poll removes the old-key occurrence (inside the window only) and upserts the new one. Past days outside the window keep their old occurrence. | none (accepted) |

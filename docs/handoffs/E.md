# Handoff: WP E, UI foundation and timeline

| | |
|---|---|
| Branch | `wp/E` (from `origin/main` at `ac90229`) |
| Owned paths | `ui/**` except the generated `ui/src/api/schema.d.ts` (not touched) |
| Local OS | macOS (Darwin 25.3.0 arm64), Node 25.5, pnpm 11.1.3 |

## 1. Summary

- **Shell and plumbing.**
  - TanStack Router uses hash history. Every §8.1 route exists, one file per slice (`ui/src/routes/<slice>/route.tsx`): placeholders for week, live, projects, rules, sources, integrations, settings and system, plus the real day view and `#/dev/playground`. `router.tsx` is the only shared file, with one line per route.
  - TanStack Query client and a typed client (`openapi-fetch` + `openapi-react-query`, `src/api/client.ts`). Type aliases are in `src/api/types.ts`.
  - **One `EventSource` per tab** (`src/lib/sse.ts`), shared and reference-counted:
    - `day.changed` invalidates only `GET /api/days/{date}` for that date, plus weeks;
    - `live.changed`, `integration.changed` and `update.status` invalidate their screens;
    - `toast` shows a toast;
    - a reconnect after an error invalidates everything.
  - Toasts use React Aria's toast queue.
- **Theme and CSP.**
  - Light and dark tokens live in `index.css`; the timeline has its own tokens and the hatch patterns. Fonts are bundled.
  - Production builds get a `<meta http-equiv="Content-Security-Policy" content="default-src 'self'">` (Vite plugin) and `assetsInlineLimit: 0`. MSW's worker file is removed from production output.
  - React Aria's `usePress` injects a `<style>` tag, which would violate CSP. It is pre-empted with a marker element, and the same rule is in `index.css`.
  - A Playwright project runs the whole timeline from a production build under that CSP and finds **no violations**.
- **`src/lib/intervals.ts`** mirrors `internal/intervals`. It passes **all 89 shared vectors** (Vitest reads `testdata/vectors/intervals` directly) and handles DST gaps, repeated hours and Santiago's missing midnight.
- **Timeline (`src/timeline/`)**:
  - **Lanes:** calendar (all-day events as chips), Claude activity per repo (turns, with bridged attention as an underlay), commit markers, suggestions (confidence shown as solid, dashed or dotted borders; ✓/✕ buttons), and the timesheet (entries, gap marks, hatched gaps).
  - **Grid and snap:** follow the day's zone. Alt gives 1-minute precision.
  - **One pointer state machine** (`pointer.ts`, pure) using `setPointerCapture`. It handles move (a multi-selection moves together), edge resize, click-drag create (then focuses the project picker), cross-lane drop (a meeting or turn becomes an entry with the block's `key`; a suggestion is accepted), and shift-click or shift-drag marquee.
  - **Context menu:** split at cursor, merge with next, duplicate, snap, delete. Suggestions get accept/dismiss; evidence blocks get "create entry".
  - **Keyboard:**
    - lanes are `role="group"` with one tab stop each (roving);
    - ←/→ move between blocks and ↑/↓ between lanes; Home/End; Space toggles selection;
    - Enter grabs; then ←/→ move, Shift+←/→ resize the end, Alt+←/→ resize the start, Enter commits and Esc cancels;
    - S, M, D, Del, A, G and N; with several entries selected, arrows shift them all;
    - Shift+F10 or the ContextMenu key opens the menu;
    - Cmd/Ctrl+Z undoes and Cmd/Ctrl+Shift+Z (or Ctrl+Y) redoes, from anywhere on the page;
    - `?` opens the help dialog.
  - **ARIA:** `aria-roledescription`, full labels (for example "Acme API · Development, 13:00–14:00, 1 h, billable, …, overlaps …"), `aria-keyshortcuts`, `aria-pressed` for selection, and polite live-region announcements.
  - **Conflicts** get an outline, a hatch and an icon. The now-line updates every 30 s.
- **Selection panel:**
  - project and task pickers, description, billable switch;
  - start and end `<input type="time">` fields in the day's zone (WCAG 2.5.7), with validation;
  - an evidence list (overlapping lanes for entries; `evidence[]` for suggestions);
  - "Remember this", which `POST`s `/api/rules` with a `repo` match from turn evidence or a `calendar_title_regex` match from a meeting;
  - a multi-select summary and a day summary with a read-only conflicts list.
- **Commands (`commands.ts`, `overlay.ts`, `undoStack.ts`):**
  - Edits are optimistic. Each pending op knows how to apply itself to the entry list, so the UI updates instantly.
  - Each day has a serial queue. Every command builds `expected_version`/`expected_versions` from the latest confirmed versions at send time, and temporary ids resolve to server ids.
  - A **409** clears the queue, refetches the day and shows a toast. A **423** (approved day) shows a toast.
  - Each tab keeps an undo/redo stack of correlation ids, which `POST /api/undo` and `/api/redo` consume.
- **Slots for WP L:**
  - `DayViewSlots.renderGapPopover`: a gap click (or Enter on a gap) opens it in a React Aria popover dialog;
  - `conflictsDrawer`: rendered in the panel when nothing is selected;
  - `reviewFilter`, plus `?review=1` on the day route. The default `unresolvedFilter` keeps gaps, conflicts, entries that need a project, and low-confidence suggestions.
- **MSW (`src/mocks/`):**
  - Handlers are hand-written and typed against `schema.d.ts`. They serve the C5 `daymodel.sample.json` fixtures, selected with `?scenario=`; the default is `meeting-overlap`.
  - Other dates are synthesized with DST-correct bounds and work hours.
  - Every day command is handled in memory: versions (409), approve (423), correlation ids, and undo/redo from per-entry before/after snapshots.
  - Proposals, gaps and totals are re-derived with `intervals.ts`. This is not the engine.
  - SSE `day.changed` is pushed after each command.
  - `window.__tallyMock` exposes test hooks.
- **P0 review finding fixed:** `playwright.config.ts` now picks free ports in the runner (passed to workers through env).
  - The fixture daemon gets `--port` and a temp `--data-dir`.
  - The Vite dev server with MSW gets its own port.
  - A third server (production build with MSW, served by `vite preview`) also gets its own port.
  - `baseURL` is set per project: `daemon`, `app` and `csp`.

## 2. Files changed

- `ui/src/lib/{intervals,time,sse,toast,theme}.ts` and tests `intervals.test.ts`, `sse.test.ts`.
- `ui/src/api/{client,types,queryKeys}.ts`.
- `ui/src/app/Toaster.tsx`.
- `ui/src/router.tsx`, `ui/src/App.tsx`, `ui/src/main.tsx`, `ui/src/vite-env.d.ts`, `ui/src/index.css`.
- `ui/src/routes/{root.tsx,Placeholder.tsx}`, `ui/src/routes/day/{route,DayView,DayHeader}.tsx`, `ui/src/routes/dev/route.tsx`, and `ui/src/routes/{week,live,projects,rules,sources,integrations,settings,system}/route.tsx`.
- `ui/src/timeline/`:
  - `model.ts`, `geometry.ts`, `entryOps.ts`, `pointer.ts`, `selection.ts`, `overlay.ts`, `undoStack.ts`, `commands.ts`;
  - `Timeline.tsx`, `SelectionPanel.tsx`, `HelpDialog.tsx`;
  - tests `reducers.test.ts` and `Timeline.browser.test.tsx`.
- `ui/src/mocks/{fixtures,db,handlers,bodies,browser}.ts` and `db.test.ts`.
- `ui/src/components/ui/*`, generated by `pnpm exec shadcn add` (aria-nova): badge, checkbox, combobox, context-menu, dialog, dropdown-menu, field, input, input-group, kbd, label, popover, select, separator, switch, textarea, toggle, toggle-group, tooltip. The only hand edit is an unused `React` import removed from `label.tsx`.
- Tests:
  - `ui/tests/daemon/smoke.spec.ts` (moved from `tests/smoke.spec.ts`);
  - `ui/tests/app/{helpers,drag.spec,keyboard.spec,dst.spec,a11y.spec}.ts`;
  - `ui/tests/csp/timeline-csp.spec.ts`;
  - `ui/tests/{browser-launch,global.d}.ts`.
- Config:
  - `ui/playwright.config.ts`, `ui/vite.config.ts`;
  - `ui/tsconfig{,.app,.node,.test,.e2e}.json`;
  - `ui/.env.development`, `ui/.gitignore`.
- `docs/handoffs/E.md`.
- No new dependencies: `package.json` and the lockfile are unchanged.

## 3. Commands run and results

| Command | Result |
|---|---|
| `task setup` | OK |
| `pnpm exec shadcn add -y … ` / `-y -o …` | 19 components; no new deps |
| `pnpm exec vitest run` | 5 files, **135 tests pass**: 105 vectors and helpers, reducers and the pointer machine, MockDb, SSE, and 6 browser-mode pointer and keyboard tests in Chromium |
| `pnpm exec tsc -b` | clean (`strict` is now on in the app and node configs) |
| `pnpm exec oxlint` | 0 errors, 13 warnings (see §4) |
| **`task check` (macOS local leg)** | **exit 0** |
| **`task e2e`** (macOS) | **29 passed**: daemon smoke + CSP, 27 app specs, CSP timeline spec. Also passed with `TZ=UTC` set on the host to mimic CI |
| `pnpm exec vite build` | the bundle contains no mock code, and `mockServiceWorker.js` is dropped |

## 4. Deviations from the plan, and why

- **Vitest browser project.** `task check` runs before `playwright install` in CI. `tests/browser-launch.ts` therefore uses Playwright's bundled Chromium when it is present, otherwise **system Google Chrome** (`channel: 'chrome'`), which the ubuntu and windows runners ship. In CI it never skips silently. Locally, with no browser at all, it warns and skips; `VITEST_BROWSER=off` skips explicitly.
- **TS configs.** `strict` is now enabled; the template had dropped it, and TanStack Router needs `strictNullChecks`. Tests are split into `tsconfig.test.json` (Vitest: node + browser types) and `tsconfig.e2e.json` (Playwright with DOM lib), and both are still covered by `tsc -b`.
- **`.env.development` sets `VITE_MSW=1`.** `pnpm dev` uses mocks until Phase 3 step 6 flips it to `0`, or removes the file.
- **Clock times are formatted with `intervals.wallTime` (Intl), not `TZDate`.** Under Playwright's `page.clock`, `TZDate` formatted in the browser's zone. `TZDate` and date-fns remain in use for calendar-date formatting.
- **Keyboard additions beyond §8.2:**
  - `D` duplicates;
  - `N` adds an entry; Enter on a gap without the WP L slot fills it (a keyboard create);
  - Space toggles selection;
  - Enter on a meeting, turn or suggestion creates or accepts (the keyboard alternative to cross-lane drop);
  - Del on a suggestion dismisses it;
  - Shift+F10 opens the context menu.
- **Cross-lane drop keeps the evidence block's own time range,** snapped. The horizontal drop position is ignored. Dropping a suggestion accepts it rather than creating a copy.
- **Changing an entry's project to one without the current task sends `task_id: ""`** to clear the task. `PatchEntryBody` has no explicit clear. **H should confirm** that `""` means clear.
- **`#/` uses the browser's zone for "today",** because the settings time zone is unknown before any request.
- **oxlint warnings:**
  - 10 are `only-export-components` (fast refresh only), including the existing shadcn ones;
  - 3 are `react(refs)` false positives on callback-ref props in `Timeline.tsx`.

  None are errors.
- **Not fixed:** React Aria's `usePreventScroll` also injects a `<style>`, but only on iOS Safari (inactive on desktop). The CSP blocks it harmlessly.

## 5. `[verify]` items

- **Resolved:**
  - MSW is **v3.0.3**: `worker.start({ onUnhandledFrame })` and `sse()` both work. Handlers are hand-written as the plan says.
  - shadcn aria-nova components install only `react-aria-components`.
  - Playwright `dragTo` with `steps` drives the pointer-capture code.
  - Vitest 5 browser mode works with `@vitest/browser-playwright`.
- **Remaining:**
  - CI green on windows for the browser project, which uses system Chrome. The PR's CI run answers this.
  - Node 22 / pnpm 10 behaviour; only CI exercises them.

## 6. Open questions

1. Is `task_id: ""` the right way to clear a task in `PATCH /api/entries/{id}`, or should the contract gain an explicit clear (H / orchestrator)?
2. "Remember this" creates rules at priority 100 (repo) or 110 (meeting title). WP I owns rule priorities and may want a different default or a confirmation dialog.
3. Should approve/reopen/export remain in the day header (they call I's endpoints), or should I's slice own those buttons from Phase 4?

## 7. Suggested follow-ups

- **Orchestrator (Taskfile/CI):** move `pnpm -C ui exec playwright install chromium` into `task setup`. The browser project would then use the bundled Chromium everywhere instead of system Chrome.
- **Phase 3:**
  - set `VITE_MSW=0` in dev;
  - switch the mock fixtures from `daymodel.sample.json` to `expected.json` once WP C writes it (`src/mocks/fixtures.ts`);
  - D's CSP header should match the meta tag.
- **H:**
  - the server should treat `delta_seconds` in `POST /api/entries/shift` as one grid step for keyboard shifts; the UI sends `grid × 60`;
  - consider coalescing rapid arrow-key shifts into one command, to keep the undo stack shorter.
- **L:** plug into `DayViewSlots` (`renderGapPopover`, `conflictsDrawer`, `reviewFilter`). The day route already parses `?review=1`.

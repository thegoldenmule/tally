# Handoff: WP I, catalog, rules, week, approve, export

| | |
|---|---|
| Branch | `wp/I`, from `origin/main` at `b185759` |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0, Node 25.5, pnpm 11.1.3 |
| Scope | PLAN.md §15.3 Phase 4 row I |

## 1. Summary

The catalog, rules, week, approve/reopen and export operations of the C4 spec are real; the Projects, Rules and Week screens replace their placeholders.

- **Command package** `internal/commands/catalog` (`Service`, on `store.Store`): every state change is one `Commander.Command`, so validation and uniqueness hold at commit time.
  - **Clients, projects, tasks.** Codes are unique among active items (client: global; project: per client; task: per project; case-insensitive) and give 409. Unknown or archived parents give 422, unknown ids 404. Patches follow the `*UpdatedV1` semantics (`external_refs` replaces the whole map only when present; `{}` clears). A patch that changes nothing appends nothing. DELETE archives (idempotent).
  - **Rules.** Validation (422) by kind: `repo` value must be a known repo id (not a path); regexes must compile; organizer must be an email; `repo_id` only on `branch_regex`/`path_glob` and must be known; the project must exist and be active; the task must belong to it. Priority 0 means the default for the kind: **100** (activity), **110** (meeting title/organizer), the values "Remember this" already used. An identical rule (same match and priority) is a 409. Other equal priorities are allowed and reported (below).
  - **Rule test** `POST /api/rules/{id}/test?date=`: runs the engine on the day with the rule alone (forced enabled) to list the turns and meetings it maps and their seconds, then with the day's real rules to fill `shadowed_by` (higher priority wins that evidence) and the new `ties` (equal-priority rules that also match, from the engine's `rule_tie` conflict detail).
  - **Approve / reopen.** `entries_hash` is now the DayModel's *current* digest of the entries **whose `date` is that day** (`daymodel.EntriesHash(date, entries)`: sha256 over sorted `id:version`; `""` for none). The snapshot also holds overlapping entries of D-1/D+1; both `Builder.Day` and approve go through this one function, which ignores them, so a cross-midnight neighbour no longer causes a permanent 409 and editing a neighbour does not change D's hash. Approve compares it inside the command (409 if stale or already approved) and returns 422 for a date after today in the settings time zone (empty days may be approved); it appends `day.approved {entries_hash, entry_ids}`. Reopen 409s when not approved and appends `day.reopened`.
  - **Lost-update protection.** PATCH on clients, projects, tasks and rules accepts an optional `expected_version` (body) or `If-Match`; a mismatch is a 409. GET and PATCH of these items return the version as `ETag`. The models have no version field (contract), so the UI reads the ETag with one GET: edit dialogs fetch it when they open, and the Rules screen fetches the listed rows' versions for reorder and the enable switch. On 409 the UI reloads and shows a toast.
  - **Rule updates** re-validate references (project, task, repo) only when the match or target changes, so a rule whose project was archived can still be disabled or reprioritised.
  - **Week.** `GET /api/weeks/{isoWeek}`: seven `Builder.Day` calls; per day status, entry seconds, by-project totals and `unresolved` = gaps + conflicts (needs_project included) + low-confidence proposals; week totals merged by project.
  - **Export.** `POST /api/export {from,to,format}`: only approved days (the rest are `skipped`), 422 when none is approved, range at most 366 days. One file per request in `<data>/exports/tally-<from>_<to>-<UTC time>.csv|json` plus one `export.completed` per exported day (file name stored). `skipped` lists non-approved days that have entries. **Idempotent**: when a single earlier export by the same exporter (made since each day's last `day.approved`) covers *all* requested approved days and its file still exists (`os.Stat`), that file is returned with `reused: true` and nothing is written or appended. Otherwise a full file of all approved days in the range is written (including days exported before, which `already_exported` still lists); never a partial file named for the range. The `export.completed` events are appended with `ExpectAny` after re-checking, inside the same `store.Command`, that each day is still approved, so concurrent CSV and JSON exports of a day do not 409 each other (a reopen does).
- **Exporters** `internal/export`: `CSV` and `JSON` implement the C6 `Exporter`. Durations are `end - start` exactly as stored (`450.5` stays `450.5`), times RFC 3339 in the configured zone, codes and merged external refs (task over project over client) resolved from the catalog. CSV cells that start with `= + - @` get a leading apostrophe (formula injection). Files are created `0600` in a `0700` directory with `O_EXCL` (a suffix keeps same-second names unique).
- **"All days changed" event (pre-approved contract change).** New SSE event `days.changed {at}` (`apitypes.DaysChangedEvent`, registered in `live.StreamEvents`). The P3 bridge publishes it for settings, rule, catalog and repo-toggle events (in addition to the old served-date `day.changed`s, which stay for compatibility). `ui/src/lib/sse.ts` invalidates every day and week query on it.
- **UI.** `#/projects` (client → project → task tree, create/edit/archive dialogs, external ids as `exporter=id` lines, duplicate-code errors from the server), `#/rules` (priority-ordered list, enable switch, raise/lower, create/edit/delete, a same-priority warning badge, a "Test on a day" dialog showing matches, shadowing and ties), `#/week/:isoWeek` (project × day hours, status chip and unresolved count per day, links to the day, previous/next/this week, export of the week's approved days with CSV/JSON choice).

## 2. Files changed

- **New:** `internal/commands/catalog/{service,catalog,rules,days,export}.go`; `internal/export/{csv,json,files}.go`, `export_test.go`, `testdata/export.{csv,json}`; `internal/api/catalog/catalog_test.go`; `internal/app/compose/bridge_test.go`; `ui/src/components/form.tsx`; `ui/src/routes/{projects,rules,week}/{*View.tsx,*Model.ts,*.test.ts,*.browser.test.tsx}`; `ui/tests/daemon/catalog.spec.ts`; `docs/handoffs/I.md`.
- **Modified (owned):** `internal/api/catalog/catalog.go` (handlers; additive fields below), `ui/src/routes/{projects,rules,week}/route.tsx`.
- **Modified (outside my paths, small, as pre-approved or required):**
  - `internal/app/compose/bridge.go` (days.changed), `internal/app/compose/compose.go` (wires `catalog.Deps`), `internal/api/apitypes/apitypes.go` + `internal/api/live/live.go` (the event type), `ui/src/lib/sse.ts` + `sse.test.ts`.
  - `internal/app/daymodel/daymodel.go`: `EntriesHash` and `Builder.Day` sets `DayModel.entries_hash`. Needed so a client can know the hash approve checks (nothing computed it before; the engine only echoed the stored one). `daymodel_test.go` and `compose_test.go` clear it before the byte-for-byte comparison with the engine/goldens (it is not engine output) and assert it equals the digest of `entries`.
- **Generated:** `api/openapi.yaml`, `ui/src/api/schema.d.ts`.
- No new dependencies, no migrations, no new event types.

## 3. Commands run and results (local macOS leg)

| Command | Result |
|---|---|
| `task gen` | regenerated openapi + schema (committed); clean afterwards |
| `go test ./internal/api/catalog ./internal/export ./internal/app/... ./internal/commands/...` | pass |
| `go test -race -count=3 ./internal/api/catalog ./internal/export ./internal/app/daymodel` | pass |
| `pnpm exec vitest run --project browser` (cold vite cache) | 4 files, 18 tests pass |
| `pnpm exec playwright test --project=daemon` | 3 pass incl. the new `catalog.spec.ts` |
| `pnpm exec playwright test` (all projects) | 37 passed |
| **`task check`** | **green** (one earlier run failed in `task test` with no package named in the tail; the same tree passed on two reruns and under `go test ./...`, `-race` and `-count=3` on my packages; I could not reproduce it) |
| Real workstation | not touched: tests use temp data dirs; the e2e daemon runs on a temp `--data-dir` with a scratch `CLAUDE_CONFIG_DIR`; stopped by Playwright |

## 3b. Review fixes (PR #16)

All seven review points are addressed (hash scope with tests for a cross-midnight neighbour and neighbour edits; re-export rules with tests for reuse, missing file and full range; conditional PATCH with tests and UI; rule re-validation with a test; future-date approve; export concurrency; `skipped`). `task check` and the Playwright suite were re-run (section 3 results updated below in the PR).

## 4. Deviations from the plan and why

- **`entries_hash` semantics** (above): defined here as the digest of `id:version` of the day's entries, exposed on every DayModel. The C6 contract only said "snapshot of what was approved".
- **Additive fields in my API types:** `RuleTestResult.ties`, `ExportResult.already_exported` and `reused`; `billable_default` is now optional (default false) on the three create bodies so clients can omit it. All in `internal/api/catalog/catalog.go`; operation signatures and paths are unchanged.
- **"Remember this" confirmation not built.** The button lives in `ui/src/timeline/SelectionPanel.tsx` (WP H's path); its toast is the confirmation. My part is the server side: priority defaults (above), and an identical rule at the same priority is a 409 with a clear message (E's toast only shows the status code). Suggested for H: show the problem text, and offer to open `#/rules`.
- **Priority reorder** has no endpoint of its own: the Rules screen PATCHes the priorities that must change (`moveRule`, keeps them strictly descending, so reordering also repairs ties).
- **Playwright e2e covers approve with an empty day.** Entry commands (H) are not in this branch, so no entry can be created through the API; the spec creates a project (UI), deletes the fixture's repo rule and re-teaches it with "Remember this" (UI), tests it, reads the week, approves the day over the API (the day header button is H's; a stale hash is a 409; the open week page flips to Approved over SSE) and exports the week from its page (second click reuses the file). CSV/JSON contents with entries are covered by the Go tests (golden files, approved-only, idempotency, re-approval).
- **Reorder/enable are conditional through per-row version GETs**, not through a field on the listed rows (the model has no `version`; adding one to the C6 models would remove those GETs).
- **Week screen has no approve button** (the brief puts approve/reopen/export buttons in the day header, which is H's). Export is on the week page.

## 5. `[verify]` items

- Resolved: approve's stale-hash 409 and the 423 lock input (`days` projection) work end to end on the real store.
- Remaining: Windows path handling of the export directory (CI answers it); `ExportResult.artifact` is an absolute path.

## 6. Open questions

1. Should H's day header read `day.entries_hash` for approve exactly as the mock does? It does now (the real daemon sets it); an empty string is valid for a day with no entries.
2. (Decided by the coordinator: `skipped` lists only non-approved days with entries.)
3. Unarchiving is deferred (archive is one way); follow-up.

## 7. Suggested follow-ups

- **H:** approve/reopen/export buttons call `POST /api/days/{date}/approve|reopen` and `POST /api/export`; handle 409 (stale hash) by refetching the day and asking again; show the problem text of a rule 409/422 from "Remember this".
- **K:** `GET /api/repos` is used by the Rules screen to show repo names and offer a repo picker; it falls back to raw ids when the endpoint answers an error.
- **L:** the unresolved count of the week uses gaps + conflicts + low-confidence proposals; adjust if L's review flow defines it differently.
- Unarchive (deferred): PATCH `archived: false`.
- Add the three screens to PLAN.md §8.1/§15.3 status and the `days.changed` event to §9 (orchestrator-owned; not edited here).

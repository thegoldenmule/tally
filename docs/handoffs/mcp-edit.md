# WP mcp-edit handoff: the timesheet write tools

| | |
|---|---|
| Branch | `wp/mcp-edit`, on `origin/main` at `52e18c8` (PR #43, wp/mcp-catalog; PR #42, wp/mcp-read, before it). Rebuilt as two commits on that base (see §4, "History") |
| Date | 2026-11-13 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27 |
| Plan | docs/MCP-PLAN.md §12.3 |

## 1. Summary

- **Tools 8–19** in `internal/mcpserver/tools_day.go`, tier U: `accept_suggestions`, `dismiss_suggestions`, `create_entry`, `update_entry` (move, resize, assign or clear project and task, description, billable), `split_entry`, `merge_entries`, `delete_entries`, `fill_gap`, `unmark_gap`, `resolve_conflict`, `undo` (and redo), `export`. They are registered through `registrars` from `init`.
- **Annotations (§5.2, §5.3):** every tool is `readOnlyHint: false`, `openWorldHint: false`, with `destructiveHint` set explicitly. `merge_entries` and `delete_entries` are `destructiveHint: true`. `dismiss_suggestions`, `unmark_gap` and `export` are `idempotentHint: true`.
- **Write result (§5.1):** `correlation_id`, the changed `entries` (the shared compact `entryOut`), `deleted_entry_ids`, `gap_marks` (when any) and `days[] {date, status, unresolved}`. `inputs_hash` and `entries_hash` are never decoded into an output type; a test checks that.
- **A write never fails after it succeeded.** `writeResult` reads back each changed day (status, plus the zone for times) and the catalog (through `catalogCovering`, so a project created moments ago is named). If a read fails, the result falls back: no status, then the settings zone or UTC, then raw ids. The `note` then says "tally applied the write (correlation_id …) … Do not repeat the call: call get_day …", matching `conn.do`'s wording. The catalog is read only when the result has entries, and a call that wrote nothing (no correlation id) never claims "applied".
- **Versions:** `update_entry` and `split_entry` take an optional `expected_version`. Without it they read the day and use the entry's current version (last writer wins). `merge_entries` and `delete_entries` fill in `expected_versions` from the day.
  - A 409 that names a reason (stale version, stale suggestions, a conflict that is gone) becomes the API's problem text verbatim plus `call get_day again`.
  - A 409 with no reason detail, such as "the system time zone has no IANA name", gets no hint.
  - A 423 gets the shared reopen hint through `addTool`.
- **Ids are checked before writes the API would accept blindly.** The API records any id for dismiss, undismiss, ignore and unignore. So the tool loads the day and requires each id in `Proposals` (dismiss), `DismissedProposalIDs` (restore), `Conflicts` (ignore) or `IgnoredConflictIDs` (unignore). A refusal lists the valid ids, says to dismiss (or accept) by the current ids, and appends nothing. Ids already in the asked-for state (dismissed, shown, ignored, unignored) are a no-op: no write, no correlation id, a `note` saying "already …; nothing to do", and the day's status. In a mixed call only the remaining ids are written. On an approved day the tool skips the check for unknown ids: ids still to be written go to the API, which refuses with 423. Ids already in the asked-for state are settled before that, so a restore of an id that is not dismissed (shown, or unknown) and a dismiss of an already dismissed id return the no-op result even on an approved day; nothing reaches the API.
- **Accept retry (§9):** `accept_suggestions` reads the day and accepts with its `inputs_hash`. On a 409 with reason `inputs_hash` it re-reads once.
  - If every requested id is still current with the same description and confidence, it retries with the fresh hash and the ids from the first read, and adds a `note`.
  - Otherwise it returns the "suggestions changed" error: the changed ids and the current suggestions.
  - A second stale hash returns the API's 409 with the hint.
- **Times:** `HH:MM` inputs resolve in the day's zone in every tool (`create_entry` and `fill_gap` through `Server.dayZone`).
- **Actor:** every request goes through `conn.do`, which sends `X-Tally-Actor: mcp`. The tests check `actor=mcp` on every user event of every write tool call.

## 2. Files

| File | What |
|---|---|
| `internal/mcpserver/tools_day.go` | Tools 8–19, their input and output types, the write plumbing (`commandDoc`, `writeOut`, `writeErr`, `Server.command/write/writeResult/loadDay`), the accept retry (`changedProposals`), id checks for dismiss and ignore, and candidate matching for `resolve_conflict` |
| `internal/mcpserver/tools_day_test.go` | `TestDayTools`, `TestUndoAfterApprove`, `TestWriteResultNeverFails`, `TestWriteResultNamesNewProjects`, `TestWriteErr`, `TestCreateEntryDST`, `TestCommandDocsMatchAPI`, `TestInputNames`, `TestExportPrivacy`, and the write tools' `privacyProbe` |
| `internal/mcpserver/accept_test.go` | `TestAcceptRace` (§10) and `TestChangedProposals`. It uses wp/mcp-catalog's `setHook` |
| `internal/mcpserver/testdata/tools.golden.json` | Regenerated with `-update` on `52e18c8`: 12 tools added, 25 in all |
| `docs/handoffs/mcp-edit.md` | This file |

No shared file changes: the `testHook` field (`server.go`), `hook` (`tools_catalog.go`), `setHook`, `fixture.eventsSince` and `fixture.lastSeq` (`tools_catalog_test.go`) are wp/mcp-catalog's, now on main. No server `instructions`, contract, API, `go.mod` or UI change.

## 3. Tests and commands (local macOS)

| What | Result |
|---|---|
| `TestDayTools` on meeting-overlap (America/Chicago, 2026-11-02): create (with project and task codes, without a project, crossing midnight into two entries and two days), update (assigning a project clears the old task and applies the new billable default; `""` clears the project; a task within the entry's project), split, merge, delete, undo, redo; fill_gap as break, unknown (`unknown_ack`) and project; unmark_gap; accept by id and `all`; dismiss and restore; resolve_conflict give (candidate by project code), split_even, ignore, unignore, give on an overlap by `entry_id`; export (csv, then reused) | pass |
| Refusals, with the API's text verbatim: 409 stale `expected_version` on update and on split (+ hint), 409 `conflict_gone` (+ hint), 422 `start must be before end`, 422 `the split point must be strictly inside the entry`, 422 on a conflict with no parties, 404 gap mark, 409 undo twice (no hint), 422 export with no approved day; 423 with the reopen hint from accept, dismiss, create, update, split, merge, delete, fill_gap, unmark_gap and resolve_conflict on an approved day; ignore is still allowed there; undo of a write on a day approved since is a 423 (`TestUndoAfterApprove`) | pass |
| Id checks: dismissing another day's id (`date` 2026-11-03), a `p-bogus` id, restoring `p-bogus`, ignoring `c-bogus` and unignoring `c-bogus` are each refused with the valid ids listed, and no event is appended. A refused dismiss ends "call get_day again and dismiss by the current ids" (a hard-coded "accept" tail fails the test) | pass |
| Idempotence: dismissing twice, restoring a shown suggestion, ignoring twice and unignoring a shown conflict return a no-op result (no correlation id, "already …; nothing to do") and append no event; a dismiss of one dismissed and one new id writes only the new one and names the other in the note | pass |
| Tool-side input errors: nothing to change, task without project, unknown project (lists candidates), entry not on the day, unknown time format, `fill_gap` `as` and its project rules, candidate matching none (lists candidates with ids, codes, billable, rule_id) | pass |
| `undo` reverses `create_entry`, `merge_entries`, `delete_entries` and `fill_gap` (mark and project) | pass |
| `actor=mcp`: every source=user event of every write tool call (the `wrote` helper; at least one event per call) | pass |
| `TestAcceptRace` (hook point `accept_suggestions.before_write`). A user entry created elsewhere before the first accept gives one transparent retry, by id and with `all`. **`all` never takes a suggestion that appeared:** the 10:15 suggestion is dismissed at the read and restored in the hook; the retry accepts exactly the suggestions read, and 10:15 is not among them. An entry over the requested suggestion gives "gone or changed" with the current suggestions, and nothing is accepted. Inputs that change before every attempt give one retry, then the 409 with the hint | pass |
| `TestChangedProposals`: a gone id, a changed description and a changed confidence under the same id all count as changed | pass |
| `TestWriteResultNeverFails`: with no daemon at all, `writeResult` still returns the correlation id, raw ids, UTC times and the "applied … Do not repeat" note | pass |
| `TestWriteResultNamesNewProjects`: with the catalog cached, a project created through the API, an entry on it deleted, then `undo` through MCP; the result names the new project (code and name) | pass |
| `TestWriteErr`: the refetch hint only on a 409 with a reason | pass |
| `TestCreateEntryDST`: `create_entry` with `HH:MM` across the spring-forward (01:30–03:30 gives 60 minutes, `-06:00` to `-05:00`) and fall-back (00:30–03:00 gives 210 minutes) changes in America/Chicago; 02:30 (skipped) and 01:30 (repeated) are refused with the offsets to choose from | pass |
| Privacy: one probe covers every write tool except export on the canary day, then checks the day reads as before (`TestPrivacyCanary`). `TestExportPrivacy` covers export at the same level: canary prompt, command and message blobs, `meeting_url`, `user_email` and `remote_url`; it first checks that the canaries are in the blobs table and in raw `GET /api/days` and `/api/repos` | pass |
| `TestCommandDocsMatchAPI`: `apitypes.CommandResult` and `catalog.ExportResult` round-trip into the tools' decode types; `writeOut` and `exportOut` have no hash field | pass |
| `TestInputNames`: no input property of any tool is `file_path`, `path`, `notebook_path`, `command`, `pattern`, `glob` or `url` | pass |
| Mutation checks, each failing as expected: disabling the retry; skipping the missing-id check; dropping the 409 hint; retrying with the old hash; **retrying with `{all: true}`** (fails "all never takes a suggestion that appeared"); dropping the description and confidence comparison; failing `writeResult` on a catalog error; `s.catalog` instead of `catalogCovering` | as expected |
| `go test -race ./internal/mcpserver/...` | ok |
| `task check` | exit 0 (§8) |
| `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |

**Manual smoke** (first round; a `go build` binary in the session scratchpad, a temp data dir and a scratch `HOME`, see mcp-read §6). A Python driver held stdin open and piped `initialize`, `notifications/initialized`, `tools/list`, `status`, `create_entry` (today 09:00–09:30), `update_entry` (end 10:00, new description), `undo` of the update, `get_day`, `undo` of the create, then `get_day`:
- The daemon started lazily. `tools/list` returned 18 tools, and every stdout line was JSON-RPC 2.0.
- The update came back as version 2, 60 minutes. Undoing it restored 09:30 and the old description. Undoing the create deleted the entry, and the day was back to one 600-minute gap.
- The temp `tally.db` shows `entry.created`, `entry.updated`, `undo.applied`, `entry.updated`, `undo.applied` and `entry.deleted`, all with source `user` and actor `mcp`.
- stderr was empty and the exit code was 0. `tally stop --data-dir <temp>` printed "tally stopped"; no temp daemon is left, and the installed daemon kept running.

## 4. Deviations from the plan, and why

- **Write result extras:**
  - `days[]` adds `unresolved`, read back with a `GET /api/days/{date}` for each changed day after the write, since the command result has no status. That read also supplies the zone for the result's times.
  - `note` reports a no-op `update_entry` (the API appends nothing and returns no correlation id), the accept retry, and any read-back that failed after an applied write.
- **`accept_suggestions`:**
  - Requested ids are checked against the day before the accept. An unknown id gets the "suggestions changed" error with the current list, not the API's bare 422.
  - "Unchanged" for the retry means the id is still current (the id hashes date, span and project key) and its description and confidence are the same as at the first read.
  - With `all`, the retry sends the ids from the first read, so it never accepts suggestions that appeared after the read.
- **Accept race test:** the inputs change through a user entry created (or a suggestion restored) through the API, not an appended `claude.hook` event. It goes through the same code path (any input change alters `inputs_hash`), and it is deterministic, with no wait for spool ingestion.
- **Test seam:** wp/mcp-catalog's `testHook` and `hook` (coordinator's decision), with the point `accept_suggestions.before_write`. The test counts attempts itself.
- **History:** a plain `git rebase` onto `52e18c8` would have left every replayed commit unbuildable. wp/mcp-catalog declares `dayStatusOut`, `span`, `setHook`, `fixture.lastSeq` and `suggestionAt` too, and each later commit edits those same lines. So the branch was rebuilt on main from the final reviewed files (old head `5e4de87`), with the clashes resolved once, as two commits: code, then this handoff.
  - `dayStatusOut` became `writeDayOut` (catalog's has a different shape).
  - `span` became `parseSpan` (catalog's is a type in `remember.go`).
  - `suggestionAt` became `suggestionStarting` (catalog's takes an exact RFC 3339 start).
  - The duplicate `setHook`, `fixture.events` and `fixture.lastSeq` were deleted in favour of catalog's `setHook`, `eventsSince` and `lastSeq`.
- **`dismiss_suggestions`, `resolve_conflict` `ignore`/`unignore`:** these read the day first (one extra GET) to check the ids, because the API records any id.
- **`update_entry`:** changing the project clears the old task unless `task` is given; otherwise the API would refuse a task from another project. A `task` without `project` resolves within the entry's current project.
- **`resolve_conflict` `give`** uses the `candidate` fields as filters (`project_id` and `task_id` also accept codes, and `billable` and `rule_id` are optional). Pass `candidate_id` from `get_day` to select a claim directly. For legacy filters, the tool reads the day and sends the ID of the one matching candidate. No match, or several, is an error that lists the candidates. An unknown conflict on that path is the tool's own "not a current conflict … call get_day again". For `split_even`, pass the optional `candidate_ids` you reviewed in `get_day`. The API checks that set when it applies the split. Omitting the field splits among the current parties.
- **`undo`:** its 409s (already undone, not undone, superseded) pass through verbatim without "call get_day again", because a refetch does not change them.
- **`create_entry`:** an entry across midnight needs `end` in RFC 3339 on the next day, because `HH:MM` is on `date` and `23:30` to `00:30` is an empty range (422). The tool description says so.
- **`export`:**
  - The output is `file` (the API's absolute `artifact` path), `format`, `entries` (a count, not the ids), `days`, `skipped`, `already_exported` and `reused`. `format` is checked in the tool, case-insensitively.
  - It has no `correlation_id`, because the API returns none.
  - It is not in the privacy probe: it needs an approved day, and when this package was written `set_day_status` was not yet on its base. `set_day_status` has since merged (#43); `TestExportPrivacy` still covers export separately (see §7).
- **`unmark_gap`, `dismiss_suggestions`:** they keep `idempotentHint: true`, as in §5.3. A repeated unmark is a 404 (no further effect). A repeated dismiss, restore, ignore or unignore is a no-op result, not an error.
- **Dates:** `accept_suggestions` and `dismiss_suggestions` default `date` to today. The entry, gap and conflict tools require it, as in the §5.3 table.
- **No enums in schemas** (as mcp-read): `as`, `action` and `format` are strings, with the allowed values in the description, checked by the handler.

## 5. [verify]

None open. Read-back of statuses, the 409 reason detail (`errors[0].message`, `inputs_hash`) and the CommandResult shape were all checked against the running daemon.

## 6. Open questions

- `days[]` costs one DayModel read per changed day after each write. Dismiss, ignore and the entry tools also read the day before writing. That is cheap on the fixture and on a normal day. If the heavy-day DayModel ever proves slow, `status` could come from `getWeek` instead.

## 7. Suggested follow-ups

- Now that `set_day_status` is on main, add an export probe that approves with it, exports and reopens, so `TestPrivacyCanary` covers every write tool. `TestExportPrivacy` can then go. (Not done in this round: not in the review's scope.)

## 8. `task check`

**exit 0** in one run on the rebuilt head (`cdea77a`, on `52e18c8`): gen:check, lint, 65 Go packages ok, `TestLifecycle` pass, vitest 26 files and 553 tests passed. `go test -race ./internal/mcpserver/...` ok; `GOOS=windows` and `GOOS=linux` `go vet ./...` clean.

Earlier rounds on this machine saw vitest time out while it was overloaded (load about 14, Jamf at about 66 % CPU): timing tests in `ui/src/timeline/commands.test.ts`, and once vitest workers that failed to start. The first lone `task test:ui` rerun also failed that way; a later one, with less load, passed. No file under `ui/` differs from main.

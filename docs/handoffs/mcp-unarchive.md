# WP mcp-unarchive handoff: archive is reversible

## Summary
- Clients, projects and tasks can now be unarchived (MCP-PLAN.md §12.1 "Unarchive", decision 6), so the future MCP `archive_project` tool (§5.3 tool 25) is an ordinary reversible write. The contract change is CCR [MCP-2](../ccr/MCP-2.md).
- **Events:** three new v1 types on `catalog:<id>`: `client.unarchived`, `project.unarchived` and `task.unarchived`, each with an empty payload. They are new types rather than a v2 of `*.archived` (reasons in the CCR): a reversal is its own fact (like `entry.restored`, `proposal.undismissed`, `conflict.unignored`), and the change stays additive with no upcaster.
- **Semantics:** the reverse of what archive does. Archive only sets the item's own flag. It does not cascade to a client's projects or a project's tasks, and rules keep their targets. So unarchive only clears the item's own flag:
  - A task archived on its own stays archived when its project is unarchived.
  - Rules that pointed at the item never lost their target. While it is archived, a new or retargeted rule cannot point at it (422); after unarchive it can again.
  - Unarchiving an active item is a no-op (204, no event).
  - Unarchive is a 409 if an active item took the same code meanwhile (codes are unique among active items).
  - An unarchive under an archived parent is allowed, because archive leaves active children under archived parents anyway.
  - Moving an item into an archived parent is refused (found in review): `PatchProject` answers 422 "client X is archived" when `client_id` changes to an archived client, and `PatchTask` does the same for a task moved into an archived project. These are the create wordings. Keeping the current parent, archived or not, still works.
- **Projector:** the catalog projector's schema version goes from 1 to 2, so the catalog projection rebuilds once at first start. The rebuild replays the whole event log, so it costs time in proportion to the log's size, once. The bump is there for rollback: an older binary skips `*.unarchived`, so items unarchived on the newer binary show as archived after a rollback. The version mismatch then makes the next upgrade rebuild and re-apply those events.
- **Rollback caveat (duplicate codes).** Because an unarchived item looks archived on the older binary, its code looks free there. Example: unarchive client ACME, roll back, create `acme` on the older binary (accepted), then upgrade. You now have two active clients with one code. Code cannot prevent this. **Remedy:** rename or re-archive one of them. The CCR's "Rollback" section has the details.
- **API:** `POST /api/{clients,projects,tasks}/{id}/unarchive` (`unarchiveClient`, `unarchiveProject`, `unarchiveTask`) mirror the archive operations:
  - 204; 404 for an unknown id; 409 for a code clash.
  - The same auth middleware as every `/api` route.
  - No `If-Match`, like archive.
  - One event with a fresh correlation id, appended through `Service.draft(ctx, …)`, so the actor comes from the request (MCP-1). `TestActorHeader` checks that archive and unarchive with the bearer token and `X-Tally-Actor: mcp` record `actor=mcp`.
  - No undo integration: undo stays entry and day only (decision 10).
- **UI:** the Projects page has a **Show archived** switch, which loads the lists with `include_archived=true`. Archived items show an **Archived** badge and an **Unarchive** button in place of add, edit and archive. Unarchive asks for no confirmation; it toasts "Unarchived …" or the server's problem text.
  - While the request runs, the button is disabled ("Unarchiving…"), so a double press sends one request.
  - Afterwards, focus moves to the item's new Archive button.
  - The switch's text is its own label, so clicking the text toggles it.
  - The project dialog's client picker leaves archived clients out, except the project's current one.
  - With the switch off and no active item, the empty state points to Show archived.
  - The archive dialog now says the item can be unarchived later.

## Files changed
- `internal/events/actions.go`: the three types, payload structs and registrations. `events_test.go`: catalog list.
- `internal/projections/catalog/catalog.go`: handles the new types (`archivedFlag`); `SchemaVersion` 2. `catalog_test.go`: projector unarchive test (no cascade, idempotent, unknown id ignored).
- `internal/projections/builtin/property_test.go`: the replay-equals-incremental generator emits the unarchive events.
- `internal/commands/catalog/catalog.go`: `UnarchiveClient`, `UnarchiveProject`, `UnarchiveTask`.
- `internal/commands/catalog/catalog.go`: `PatchProject` and `PatchTask` refuse a move into an archived parent.
- `internal/api/catalog/catalog.go`: the three operations. `catalog_test.go`: `TestUnarchive` and `TestNoMoveIntoArchivedParent`. `internal/api/api_test.go`: the planned-operations list.
- `internal/app/compose/actor_test.go`: `TestActorHeader` archives and unarchives a project as `mcp`.
- `ui/src/routes/projects/ProjectsView.tsx` and `ProjectsView.browser.test.tsx`; `ui/tests/daemon/catalog.spec.ts` (new test "archive and unarchive a project on the real daemon").
- Generated: `api/openapi.yaml`, `ui/src/api/schema.d.ts`, `docs/EVENTS.md`.
- Docs: `docs/ccr/MCP-2.md` (new), `docs/USER-GUIDE.md` "Projects", `docs/PLAN.md` (§5.3 catalog row, the §8.1 `#/projects` row, the §9 catalog API row), this handoff.

## Tests
- `TestUnarchive` (API level, `internal/api/catalog`) runs against a real store with all projectors:
  - **No-op:** unarchive of an active client, project and task appends nothing; 404 for unknown ids.
  - **Client:** archive hides it from the list but not its project; creating a project under it is 422. After unarchive: listed, not archived, the ETag moved, the event is `client.unarchived` with a correlation id, and a second unarchive appends nothing.
  - **Project:** while archived, the rule keeps its project and task target, and a new rule or task on it is 422. After unarchive it is listed, its active task is listed, its separately archived task stays archived, the rule's target is unchanged, and a new rule and task on it are accepted.
  - **Task:** while archived, the rule keeps its task target, and retargeting a rule to it is 422. After unarchive the retarget is accepted.
  - **Code clash:** 409 for a client, a project and a task whose code was taken while archived; it succeeds once the other code changes or the other item is archived.
  - **Scope and parents:** the same project code under another client, and the same task code in another project, do not block an unarchive (204). A task under an archived project and a project under an archived client unarchive (204).
  - **Rebuild:** the catalog rebuild reproduces the same archived flags.
- `TestNoMoveIntoArchivedParent`:
  - Moving a project under an archived client is a 422, and so is moving a task into an archived project.
  - Patching an item in place under its archived parent is a 200.
  - Moving an item to an active parent is a 200.
- `TestActorHeader` (`internal/app/compose`): `project.archived` and `project.unarchived` sent through MCP carry `actor=mcp`.
- Vitest (`ProjectsView.browser.test.tsx`): the mock API now filters archived items unless `include_archived=true`, as the daemon does. New tests:
  - Show archived lists an archived client, project and task with badges and no edit or archive buttons. Unarchive POSTs the right paths and toasts, and turning the switch off still lists the restored items.
  - A 409 shows the server's problem text and leaves the item archived.
  - Two presses before the reply send one request and give one toast; the button shows "Unarchiving…", disabled; focus then lands on "Archive project Old".
  - The project dialog offers no archived client for a new project, but offers the current archived client when editing a project under it.
  - The empty state mentions Show archived when every item is archived.
  - The switch is toggled by clicking its text.
- Playwright (`tests/daemon/catalog.spec.ts`), on the real daemon: create a project with a task, archive it in the UI, find it under Show archived (badge, task shown), unarchive it, then check it is active through the API and listed with the switch off.

## Commands run
- First round: `task check` passed (`test:ui` 550 passed); `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...` were clean; `task e2e` gave 69 passed.
- After the review fixes, rebased on main with #40 (`wp/mcp-contracts`):
  - `task gen`: no diff.
  - `task check`: pass (`test:ui` 553 passed, lifecycle passed).
  - `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`: clean.
  - `task e2e -- tests/daemon/catalog.spec.ts`: 2 passed.

## Deviations
- **CCR name:** `docs/ccr/MCP-2.md`, not `MCP-2-unarchive.md`, to match the existing `<WP>-<n>.md` names (`D-1.md`, `G-1.md`, `K-1.md`).
- **Planned in `wp/mcp-contracts`, done on its own branch.** MCP-PLAN.md §12.1 lists unarchive under `wp/mcp-contracts`. Here it is a separate branch, rebased onto main after #40 merged. The generated files merged cleanly, and `task gen` leaves no diff.
- **`PatchTask` changed as well as `PatchProject`.** The review asked for `PatchProject` only. A task moved into an archived project is the same gap, so it got the same check.
- **Unarchive returns 204, not the item.** This mirrors archive (`DELETE` returns 204). Tool 25 reads the item back with `GET`, as it must after an archive anyway.
- MCP-PLAN.md §1 still lists "Archive is one-way" as a fact about the code before this work. I left the plan unchanged; `wp/mcp-docs` can update it.

## [verify]
- None remaining.

## Open questions
- None blocking. Possible later choice: should Unarchive also be offered from the archived item's places outside the Projects page (for example a project shown on an old entry)? Not needed for MCP.

## Suggested follow-ups
- None.

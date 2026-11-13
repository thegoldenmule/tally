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
- **Projector:** the catalog projector's schema version goes from 1 to 2, so the catalog rebuilds once at first start. The bump is there for rollback: an older binary skips `*.unarchived`, so items unarchived on the newer binary show as archived after a rollback (the safe direction). The version mismatch then makes the next upgrade rebuild and re-apply those events.
- **API:** `POST /api/{clients,projects,tasks}/{id}/unarchive` (`unarchiveClient`, `unarchiveProject`, `unarchiveTask`) mirror the archive operations:
  - 204; 404 for an unknown id; 409 for a code clash.
  - The same auth middleware as every `/api` route.
  - No `If-Match`, like archive.
  - One event with a fresh correlation id, appended through `Service.meta`, which is the call site MCP-1's actor plumbing replaces (so `actor=mcp` comes for free later).
  - No undo integration: undo stays entry and day only (decision 10).
- **UI:** the Projects page has a **Show archived** switch, which loads the lists with `include_archived=true`. Archived items show an **Archived** badge and an **Unarchive** button in place of add, edit and archive. Unarchive asks for no confirmation; it toasts "Unarchived …" or the server's problem text. The archive dialog now says the item can be unarchived later.

## Files changed
- `internal/events/actions.go`: the three types, payload structs and registrations. `events_test.go`: catalog list.
- `internal/projections/catalog/catalog.go`: handles the new types (`archivedFlag`); `SchemaVersion` 2. `catalog_test.go`: projector unarchive test (no cascade, idempotent, unknown id ignored).
- `internal/projections/builtin/property_test.go`: the replay-equals-incremental generator emits the unarchive events.
- `internal/commands/catalog/catalog.go`: `UnarchiveClient`, `UnarchiveProject`, `UnarchiveTask`.
- `internal/api/catalog/catalog.go`: the three operations. `catalog_test.go`: `TestUnarchive`. `internal/api/api_test.go`: the planned-operations list.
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
  - **Rebuild:** the catalog rebuild reproduces the same archived flags.
- Vitest (`ProjectsView.browser.test.tsx`): the mock API now filters archived items unless `include_archived=true`, as the daemon does. New tests:
  - Show archived lists an archived client, project and task with badges and no edit or archive buttons. Unarchive POSTs the right paths and toasts, and turning the switch off still lists the restored items.
  - A 409 shows the server's problem text and leaves the item archived.
- Playwright (`tests/daemon/catalog.spec.ts`), on the real daemon: create a project with a task, archive it in the UI, find it under Show archived (badge, task shown), unarchive it, then check it is active through the API and listed with the switch off.

## Commands run
- `task check`: pass (gen:check, lint, `go test ./...`, lifecycle, `test:ui` 550 passed).
- `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`: clean.
- `task e2e`: 69 passed.

## Deviations
- **CCR name:** `docs/ccr/MCP-2.md`, not `MCP-2-unarchive.md`, to match the existing `<WP>-<n>.md` names (`D-1.md`, `G-1.md`, `K-1.md`).
- **Planned in `wp/mcp-contracts`, done on its own branch.** MCP-PLAN.md §12.1 lists unarchive under `wp/mcp-contracts`. Here it is a separate branch, and the actor header, `mcp.enabled` and go-sdk are left to `wp/mcp-contracts`. The generated files (`api/openapi.yaml`, `ui/src/api/schema.d.ts`, `docs/EVENTS.md`) will conflict at merge time; resolve them with `task gen`.
- **Unarchive returns 204, not the item.** This mirrors archive (`DELETE` returns 204). Tool 25 reads the item back with `GET`, as it must after an archive anyway.
- MCP-PLAN.md §1 still lists "Archive is one-way" as a fact about the code before this work. I left the plan unchanged; `wp/mcp-docs` can update it.

## [verify]
- None remaining.

## Open questions
- None blocking. Possible later choice: should Unarchive also be offered from the archived item's places outside the Projects page (for example a project shown on an old entry)? Not needed for MCP.

## Suggested follow-ups
- When `wp/mcp-contracts` lands, add `actor=mcp` assertions for unarchive to its actor tests (no code change needed here).

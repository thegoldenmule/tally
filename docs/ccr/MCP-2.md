# CCR MCP-2: archive is reversible (unarchive for clients, projects and tasks)

| | |
|---|---|
| From | `wp/mcp-unarchive` (MCP-PLAN.md §12.1, decision 6 in §13) |
| Affects | contracts `internal/events` (three new catalog event types); the catalog projector `internal/projections/catalog` (schema version 2); `internal/commands/catalog`; the catalog API slice `internal/api/catalog` (three new operations, C4); the Projects page (`ui/src/routes/projects`); generated `api/openapi.yaml`, `ui/src/api/schema.d.ts`, `docs/EVENTS.md` |
| Status | **implemented on `wp/mcp-unarchive`** |

## Problem

Clients, projects and tasks can be archived (`DELETE /api/{clients,projects,tasks}/{id}`, events `*.archived`), but nothing can bring one back: the patch bodies have no `archived` field, there is no event that clears the flag, and the user guide said "There is no way to unarchive in the UI yet". The MCP plan wants an `archive_project` tool that is an ordinary, reversible catalog write (MCP-PLAN.md §5.3 tool 25). The user decided to add unarchive first (decision 6).

## What archive does today (and so what unarchive must reverse)

- `*.archived` sets the item's own `archived` column to 1. **Nothing cascades.** Archiving a client leaves its projects active, archiving a project leaves its tasks active (`ArchiveProject`: "its tasks stay (old entries use them)").
- Lists (`GET /api/clients|projects|tasks`) leave archived items out unless `include_archived=true`. `GET` by id still returns them.
- Codes are unique among **active** items only, so a new item can take an archived item's code.
- Creating a project under an archived client, a task under an archived project, or a rule (or a changed rule target) pointing at an archived project or task is a 422.
- Existing rules are not touched. A rule whose target is archived keeps its target and keeps mapping time (`TestRuleKeepsWorkingWhenItsProjectIsArchived`); the engine does not read `archived` except in the inputs hash.
- Visibility of a project's tasks follows the project only in the UI: the Projects tree and the pickers group tasks under their (listed) project.
- Archive has no correlation-based undo (the undo endpoint is entry and day only; MCP-PLAN.md decision 10). It is idempotent (a second archive appends nothing) and takes no `If-Match`.

## Proposed change

1. **Events** (`internal/events/actions.go`): three new user-action types on `catalog:<id>`, each v1 with an empty payload, like the `*.archived` ones:
   - `client.unarchived` (`ClientUnarchivedV1{}`)
   - `project.unarchived` (`ProjectUnarchivedV1{}`)
   - `task.unarchived` (`TaskUnarchivedV1{}`)
2. **Projector** (`internal/projections/catalog`): handles the three types by clearing the item's own `archived` flag and setting its version; an id that was never created is ignored, as for archive. No cascade, mirroring archive. `SchemaVersion` goes from 1 to 2 (see "Rollback" below). No migration: the `archived` column exists.
3. **Commands** (`internal/commands/catalog`): `UnarchiveClient`, `UnarchiveProject`, `UnarchiveTask`, mirroring the archive commands (one command, one event, a fresh correlation id, and the actor from the request context via `Service.draft(ctx, …)`: `user` from the UI, `mcp` through the MCP server; `TestActorHeader` covers it):
   - 404 for an unknown id.
   - **No-op** when the item is already active: nothing is appended (idempotent, like a second archive).
   - **409** when an active item now has the same code in the same scope (any client; projects of the same client; tasks of the same project), because the item would break the active-code uniqueness. The message names the code. Archived items have no Edit button, so the user renames (or archives) the active item, then unarchives.
   - Unarchiving a project whose client is archived, or a task whose project is archived, is allowed. Archive leaves exactly that state behind for the children of an archived parent, so it is already a valid state.
   - **Moving into an archived parent is refused** (found in review). With archived clients listed, the project dialog could move a project under an archived client, and `PatchProject` only checked that the client existed. `PatchProject` now answers 422 "client X is archived" (the create wording) when `client_id` changes to an archived client, and `PatchTask` does the same for a task moved into an archived project. Keeping the current parent, archived or not, still works.
4. **API** (`internal/api/catalog`): `unarchiveClient`, `unarchiveProject`, `unarchiveTask` as `POST /api/{clients,projects,tasks}/{id}/unarchive`, tag `catalog`, `204 No Content`, errors 400/404/409 (huma adds 422). Same auth as every `/api` route (bearer or session cookie, through the existing security middleware). Like archive, no `If-Match`/`expected_version`: the operation is idempotent and depends only on the flag, so there is no lost update to guard. The item's version (its `ETag` on `GET`) moves when an event is appended.
5. **UI**: the Projects page gets a **Show archived** switch (lists with `include_archived=true`). Archived items carry an **Archived** badge and an **Unarchive** button in place of add, edit and archive. Unarchive needs no confirmation; it toasts the result or the server's problem text. The project dialog's client picker leaves archived clients out, except the project's current one.
6. `task gen`.

## Event design: new `*.unarchived` types, not a v2 of `*.archived`

PLAN.md §5.2 says a published payload shape is never changed: a new shape is `type_version` 2 with an upcaster. The alternative to new types was `client.archived` v2 `{archived: bool}` with an upcaster `v1 → {archived: true}`. Rejected:

- **Unarchive is a new fact, not a new shape of an old one.** A `client.archived` event that means "unarchived" misreads in the event log and in `tally events tail`. The catalog already names reversals as their own types: `entry.restored` (of `entry.deleted`), `proposal.undismissed`, `conflict.unignored`, `gap.unmarked`, `day.reopened`.
- **Purely additive.** No upcaster, no change to the registered latest version of an existing type, and nothing for other readers of `*.archived` to adapt to. `TestCatalogComplete` keeps "every type at v1".
- **Same forward compatibility.** An older binary skips both unknown types and unknown versions (§5.2), so neither option behaves better after a rollback.

## Rollback

After a rollback, the older binary's catalog projector skips `*.unarchived` (it counts the skip; `doctor` shows it). Items unarchived on the newer binary therefore show as archived again on the older one. No event is lost, and old entries still show the item, but this is **not** free of side effects:

- **Duplicate active codes.** On the older binary the item looks archived, so its code looks free. Example: unarchive client ACME on the newer binary, roll back, create client `acme` on the older binary (accepted), upgrade again. The rebuild re-applies the unarchive, and two active clients now share the code. The same applies to project codes per client and task codes per project. No code can prevent this: the older binary does not know the item is active. Uniqueness is only checked on create, patch and unarchive, so nothing fails, but pickers and exports show two items with one code. **Remedy:** rename or re-archive one of them (`PATCH` its `code`, or `DELETE` to archive it). The handoff repeats this.
- Anything else done on the older binary that the archived look prevents (a new project under a client that looks archived, a rule pointing at a project that looks archived) is refused there with a 422; nothing is written.

When the newer binary runs again, the projector's checkpoint is already past those events. Without help they would stay skipped. The catalog projector's `SchemaVersion` therefore goes from 1 to 2:
- On the first start of this binary, the catalog projection rebuilds once. A rebuild clears three small tables but replays the whole event log through the projector, so it costs time proportional to the log's size, once.
- After a rollback, the older binary sees version 2, not its 1, and rebuilds with version 1.
- On the next upgrade, the newer binary sees 1, rebuilds, and applies the unarchives.

K-1 used the same mechanism, a schema-version bump that forces a rebuild, for the calendar projector.

## Impact on other WPs

- **`wp/mcp-contracts` (merged first, #40):** the new commands take the actor from the request context through `Service.draft(ctx, …)` (`commands/catalog/service.go`), so unarchive records `actor=mcp` through the MCP server; `TestActorHeader` covers it. The generated files were regenerated with `task gen` after rebasing.
- **`wp/mcp-catalog`:** tool 25 (`archive_project` with `restore: true`) calls these operations. They return 204, so the tool reads the item back with `GET` for its result, as it would after an archive.
- **Undo:** unchanged (decision 10). Archive and unarchive are each other's compensating edit.

## Alternatives rejected

- **An `archived` field in the PATCH bodies** (`{"archived": false}`): it mixes a state transition with a field patch, needs `ClientUpdatedV1` (and the other two) to carry a new field, and would make "unarchive" depend on `expected_version` handling that archive does not have.
- **Cascading unarchive** (unarchiving a project also unarchives its tasks): archive does not cascade, so a cascade would bring back tasks the user archived on their own, which is not "the reverse of archive".
- **Refusing to unarchive under an archived parent** (422): archive itself leaves active children under archived parents, so it would be an asymmetric rule with no invariant behind it.

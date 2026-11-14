# WP mcp-contracts handoff: the contracts MCP needs

## Summary
This is MCP-PLAN.md §12.1 without unarchive (`wp/mcp-unarchive`) and without the `requiresUserInteraction` check (done separately; main now records it as confirmed). It adds:
- **Dependency:** `github.com/modelcontextprotocol/go-sdk` v1.8.0, pinned exactly. v1.8.0 exists and is the newest stable release (`go list -m -versions`). The pin, its new indirect modules and the other contract changes are recorded in `docs/ccr/MCP-1.md`. A §3 row was added to PLAN.md.
- **Actor `mcp`:** `events.ActorMCP`, with `events.WithActor` and `events.ActorFrom` (default `user`) to carry it through the request context. The five hard-coded `ActorUser` call sites from §8 now read the context.
- **Header `X-Tally-Actor`:** honoured only with the bearer token. `mcp` and `cli` are accepted; any other value is a 400 problem. A cookie request is always `user`, whatever the header says.
- **Client:** `client.SetHeader`, `client.DoJSONHeader` and `client.HeaderActor`.
- **Setting `mcp.enabled`:** default `true`, in the model, `SettingKeys` and PLAN.md Appendix B. The partial PUT needed no change.
- **`task gen`:** the spec and TS types are regenerated and committed. `docs/EVENTS.md` is unchanged, because it does not list actors.

## Key pieces (file:line)
- `internal/events/envelope.go:55` `ActorMCP`; `:64` `WithActor`; `:70` `ActorFrom`; `:96` enum tag `user,daemon,cli,mcp`.
- `internal/api/server/security.go:15` `HeaderActor`; `:18` allowed values; `:102`/`:106` bearer branches call `serveBearer`; `:108` cookie branch ignores the header; `:127` `serveBearer` (400 on an unknown value, otherwise `WithActor`).
- Call sites: `internal/commands/day/day.go:401` (`tx.meta`, uses `c.ctx`); `internal/commands/catalog/service.go:101` (`Service.meta(ctx, …)`; `Service.draft` now takes `ctx` first, and all 15 callers pass the command closure's ctx); `internal/api/system/settings.go:56`; `internal/api/system/sysinfo.go:162`; `internal/api/sources/handlers.go:247`.
- `internal/runtime/client/client.go:37` `HeaderActor`; `:94` `SetHeader`; `:112` `DoJSON` (now a wrapper); `:121` `DoJSONHeader`.
- `internal/model/settings.go:116` `MCPSettings`; `:149` `Settings.MCP`; `:191` default `true`; `:203` key `mcp.enabled`.
- `internal/mcpserver/doc.go`: a package doc stub with a blank import of `go-sdk/mcp`.
- Tests:
  - `internal/app/compose/actor_test.go:86` `TestActorHeader` and `:202` `TestMCPEnabledSetting` (in-process composed daemon).
  - `internal/api/server/actor_test.go:16` (middleware table).
  - `internal/runtime/client/header_test.go:19`.
  - `internal/events/actor_test.go:8`.
  - `internal/model/model_test.go` asserts the default.

## Acceptance
- **Bearer with `X-Tally-Actor: mcp` gives `actor=mcp`:** `TestActorHeader` (compose) creates a project, an entry and a rule, approves the day, changes a setting, takes a manual backup and ignores a seeded repo (`PATCH /api/repos/{id}`), so every §8 call site is exercised. It asserts that every `project.created`, `entry.created`, `rule.created`, `day.approved`, `settings.changed`, `system.backup_created` and `repo.updated` event, and every `source=user` event from those calls, has `actor=mcp`. The daemon's own events (a daily backup, source `system`) are left out of the check.
- **Cookie with the header gives `user`; `foo` gives 400:**
  - The same test sends a cookie POST with `X-Tally-Actor: mcp` and gets `entry.created` with actor `user`.
  - A cookie GET with `foo` returns 200.
  - A bearer request with `foo` returns 400 and appends no events.
  - A bearer request without the header gives `user`.
  - The server unit table also covers `cli`, `/control/*`, and refusals of `user`, `daemon`, `MCP` and an empty value.
- **Fresh settings and the PUT:** `TestMCPEnabledSetting` checks that `GET /api/settings` on a fresh database has `"mcp":{"enabled":true}`. `PUT {"mcp":{"enabled":false}}` appends exactly one `settings.changed` (`mcp.enabled`, `false`), and GET reads it back. A non-bool value returns 422, and `null` resets to `true`.

## Deviations from the plan, and why
- **Blank-import stub (`internal/mcpserver/doc.go`):** `go mod tidy` drops an unused requirement. The stub sits in the package `wp/mcp-read` creates anyway, and nothing imports it, so the SDK is not linked into the binary and its `init` does not run on `tally hook` before `wp/mcp-read` measures the cost (§4). I did not use `cmd` (linked into the binary) or a `//go:build tools` file (hidden from vet and staticcheck). The CCR says the same.
- **C5 fixtures changed (component `engine`/testdata):**
  - Every DayModel carries a settings snapshot, and `engine.inputsHash` hashes the settings JSON. So every `expected.json` was regenerated with `go test ./internal/engine -update`, which also rewrites the generated `daymodel.sample.json` files.
  - The three illustrative C5 samples (`meeting-overlap`, `single-repo`, `two-parallel-repos`) got the `mcp` block by hand.
  - Only the settings block and `inputs_hash` changed. The hash is not persisted, so after an upgrade each day just misses the proposal cache once. (Superseded by `wp/mcp-plugin`, review round 1: `engine.inputsHash` now leaves `mcp` out, so toggling `mcp.enabled` changes no day's hash, and the fixtures' hashes are back to their values before the setting existed.)
- **UI:**
  - `settingsSchema.test.ts` now counts 24 Appendix B keys, and asserts that `mcp.enabled` is not a Settings-form field: its switch belongs on the Integrations page (`wp/mcp-plugin`).
  - No other UI change. The form's save sends only the `FIELDS` keys the user changed (`draftPatch`, `ui/src/routes/settings/settingsSchema.ts:291`), so it never sends `mcp`, and a stale Settings tab cannot turn MCP back on.
- **Header strictness:** the plan allows only `mcp` and `cli`, so `user` and `daemon` are refused too. An empty header value is also a 400. `SetHeader(k, "")` removes the header, so the client never sends one.
- **`client.HeaderActor`:** it mirrors `server.HeaderActor` so `internal/mcpserver` does not have to import the server package. The CLI already mirrors the server's paths the same way.
- **CLI actor (decision 8):** unchanged. The CLI does not send `X-Tally-Actor: cli`.
- **PLAN.md:** besides §3 and Appendix B, I updated the §5.1 table comment on `actor` to list `mcp`. The rest of the PLAN.md catch-up stays with `wp/mcp-docs`.
- **Calendar source commands:** `internal/sources/calendar/manager.go` still hard-codes `ActorUser` (source `calendar`). It is not in the §8 list, and MCP wraps no calendar tools.

## Commands run (macOS, local)
- `go list -m -versions github.com/modelcontextprotocol/go-sdk`: lists v1.8.0 (newest stable).
- `go get github.com/modelcontextprotocol/go-sdk@v1.8.0`, then `go mod tidy`. No existing requirement changed version.
- `go test ./internal/engine -update`, then `task gen`.
- Mutation check: each of the five §8 call sites was reverted to `events.ActorUser` in turn. Each time, the compose `TestActorHeader` failed: `sysinfo.go` (manual backup) 2 "want mcp" errors, `sources/handlers.go` (`patchRepo`) 2, `system/settings.go` 2, `catalog/service.go` 6, `day/day.go` 2. Each file was restored afterwards. (Review finding: the backup and repo sites had no coverage before this.)
- `go test -count=3 -run 'TestActorHeader|TestMCPEnabledSetting' ./internal/app/compose`: pass.
- `task check` after rebasing onto origin/main (2ae79ea): **exit 0**. It covers gen:check (clean), lint (vet, staticcheck, tsc, oxlint), 64 Go packages ok, lifecycle PASS and vitest 548 passed.
- `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`: clean.

## [verify]
None remaining in this scope. The `requiresUserInteraction` check was handled outside this WP.

## Notes for the next packages
- **wp/mcp-read:**
  - Replace the blank import in `internal/mcpserver/doc.go` with real use, keeping the package doc. Keep all SDK construction inside `RunE` (§4).
  - Build the client with `client.Connect(p)`, then `c.SetHeader(client.HeaderActor, string(events.ActorMCP))`.
  - Use `DoJSONHeader` for ETag reads and If-Match writes. On a non-2xx response it returns the headers together with the `*client.StatusError`; `Detail` and `Messages` carry the problem text verbatim.
  - The `mcp.enabled` gate reads `GET /api/settings` → `mcp.enabled`.
  - `Settings` (and the DayModel `settings` snapshot that the MCP layer drops) now has the `mcp` object.
- **wp/mcp-plugin:**
  - `MCPEnabled` reads `model.Settings.MCP.Enabled` from the settings projection.
  - The settings key in `settings.changed` is `mcp.enabled`, which is what the re-render hook should match.
  - `tally install --no-mcp` and `tally claude mcp off` send `PUT /api/settings {"mcp":{"enabled":false}}`; `null` resets it to the default (`true`).
  - The Integrations switch should send the same partial `PUT /api/settings`.
- **Merge note:** `api/openapi.yaml` and `ui/src/api/schema.d.ts` will conflict with `wp/mcp-unarchive`; regenerate with `task gen`. `.github/ghx.json` now maps `internal/mcpserver/**` to the `mcp` component.

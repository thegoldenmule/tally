# CCR MCP-1: the MCP SDK dependency, the `mcp` actor, the `X-Tally-Actor` header and the `mcp.enabled` setting

| | |
|---|---|
| From | `wp/mcp-contracts` (docs/MCP-PLAN.md §12.1) |
| Affects | `go.mod` (PLAN.md §3); contracts `internal/events` (envelope `actor` enum, C2) and `internal/model` (`Settings`, `SettingKeys`); `internal/api/server` (security middleware); `internal/runtime/client`; the generated `api/openapi.yaml` and `ui/src/api/schema.d.ts`; the C5 day fixtures (`settings` snapshot and `inputs_hash`) |
| Status | **approved** (decisions of 2026-11-13, MCP-PLAN.md §13), implemented in `wp/mcp-contracts` |

## Problem

`tally mcp` (MCP-PLAN.md §2) is a client of the local API that lets the user's Claude read and edit the timesheet. Four things it needs are contracts:

- An MCP library. PLAN.md §3 lists the approved dependencies and has none for MCP.
- A way to tell its writes apart in the event log. Today every user command hard-codes `actor: user` (`commands/day/day.go`, `commands/catalog/service.go`, and the settings, backup and repo handlers).
- A way for the server process to say who it is on each request, which the browser must not be able to copy: a request header honoured only with the bearer token, and client support for sending it (plus `If-Match` in and `ETag` out, for the catalog and rule writes).
- A server-side switch. Installing the Claude plugin turns MCP on (§13 decision 1), so the user needs a setting to turn it off, and the plugin renderer and the server both read it.

## Change

1. **Dependency:** `github.com/modelcontextprotocol/go-sdk` **v1.8.0**, pinned exactly (it exists: `go list -m -versions` lists it as the newest stable release). Import only `github.com/modelcontextprotocol/go-sdk/mcp`. New indirect modules: `google/jsonschema-go` v0.4.3, `segmentio/encoding` v0.5.4, `segmentio/asm` v1.2.1, `yosida95/uritemplate/v3` v3.0.2. No existing requirement changes version. PLAN.md §3 gets a row. Until `wp/mcp-read` uses it, `internal/mcpserver/doc.go` holds a blank import so `go mod tidy` keeps the pin; nothing imports that package, so the SDK is not linked into the binary yet.
2. **Actor `mcp`:** `events.ActorMCP = "mcp"`, and the envelope's `enum` tag becomes `user,daemon,cli,mcp` (spec and TS types regenerated). The `actor` column is free `TEXT` with no CHECK and no projector reads it, so there is no migration, no payload change and no `type_version` bump. An older binary after a rollback reads `"mcp"` as an opaque string. `source` stays `user`.
3. **Context plumbing:** `events.WithActor(ctx, a)` and `events.ActorFrom(ctx)` (default `user`). The five user-command call sites read `ActorFrom` instead of the constant: `commands/day` (`tx.meta`), `commands/catalog` (`Service.meta`, which now takes the command's ctx), `api/system/settings.go`, `api/system/sysinfo.go` (manual backup), `api/sources/handlers.go` (`patchRepo`).
4. **Header `X-Tally-Actor`** (`server.HeaderActor`, mirrored as `client.HeaderActor`): on a request admitted by the bearer token, `mcp` or `cli` is stored with `WithActor`; any other value (including `user`, `daemon`, a different case or an empty value) is a 400 problem and nothing runs. On a request admitted by the cookie the header is ignored, so a browser is always the user. A request with no header keeps the default, `user`.
5. **Client:** `Client.SetHeader(k, v)` (sent with every request; empty `v` removes it; it cannot replace `Authorization` or `Content-Type`) and `Client.DoJSONHeader(ctx, method, path, reqHeader, in, out) (http.Header, error)`, which adds per-request headers (for `If-Match`) and returns the response headers (for `ETag`), also alongside a `*StatusError`.
6. **Setting `mcp.enabled`:** `model.MCPSettings{Enabled bool}` at `Settings.MCP` (JSON `mcp`), default **true**, key `mcp.enabled` appended to `SettingKeys`, PLAN.md Appendix B row. It is a bool, so `Validate` needs no new rule (a non-bool is a 422 from the decoder). `putSettings` already merges partial bodies, so `PUT {"mcp":{"enabled":false}}` appends one `settings.changed`.

## Impact

- **Every day's `inputs_hash` changes once.** The engine hashes the settings JSON (`engine/hash.go`), which now includes `mcp`. The hash is not stored anywhere (only the in-memory proposal cache and the accept check use it), so the effect is one cache miss per day after the upgrade. Like any other settings change, toggling `mcp.enabled` also changes every day's hash, so an accept racing the toggle gets the normal 409.
- **C5 fixtures:** every `expected.json` (regenerated with `go test ./internal/engine -update`) and every `daymodel.sample.json` carry `"mcp": {"enabled": true}` in the settings snapshot. The three illustrative C5 samples were edited by hand (one block each), as `-update` does not write them.
- **UI:** the generated `Settings` type gains a required `mcp`. The Settings form does not show the key (its switch goes on the Integrations page in `wp/mcp-plugin`); the form's save sends only the `FIELDS` keys the user changed (`draftPatch`), so it never sends `mcp` and a stale Settings tab cannot turn MCP back on. The "Appendix B has N keys" test now counts 24.
- **CLI:** unchanged. Decision 8 (the CLI keeps `actor=user`) stands, so the CLI does not send the header yet.

## Alternatives rejected

- `mark3labs/mcp-go` or a hand-rolled protocol: MCP-PLAN.md §4.
- A blank import in a package the binary links (for example `cmd`): it would run the SDK's package `init` on every `tally hook` before `wp/mcp-read` can measure it.
- A `//go:build tools` file: it also survives `go mod tidy`, but `go vet` and staticcheck would skip the stub, and `wp/mcp-read` would have to drop the tag anyway. A plain package doc file is the package `wp/mcp-read` fills in.
- Putting the actor in the request body or a query parameter: every write operation's body would change, and the UI could set it. A header honoured only with the bearer token keeps the browser out.

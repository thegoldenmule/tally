// Package mcpserver is `tally mcp`: the MCP server that lets the user's
// Claude read and edit their timesheet (docs/MCP-PLAN.md). It speaks MCP
// over stdio and is a thin client of the daemon's HTTP API: every tool is
// one or a few bearer-token requests through internal/runtime/client, sent
// with X-Tally-Actor: mcp so the events they cause carry actor "mcp". The
// daemon gets no new listener and the server holds no state beyond 30 s
// caches; the daemon stays the single writer.
//
// # Safety tiers
//
// Every tool belongs to exactly one tier, and its MCP annotations come from
// the tier ([tierR], [tierU], [tierC], [tierG]); operations share a tool
// only when they share a tier, because annotations are per tool (§5.2):
//
//   - R, read-only: no events. readOnlyHint true, openWorldHint false.
//     Claude Code may run these in parallel.
//   - U, undoable write: entry and day events, reversible with the undo
//     tool. readOnlyHint false, destructiveHint false (set explicitly; the
//     MCP default is true), openWorldHint false. Soft deletes and merges
//     set destructiveHint true and stay undoable.
//   - C, catalog write: catalog and rule events, reversed by a
//     compensating edit rather than undo. destructiveHint false,
//     openWorldHint false.
//   - G, gated: locks, unlocks or cannot be reversed. destructiveHint true
//     plus _meta["anthropic/requiresUserInteraction"]: true, so Claude Code
//     asks the user on every call, even in bypassPermissions mode.
//
// Operations with irreversible or host-changing effects (purge, rebuild,
// settings, calendars, plugin actions, updates, the raw event log, rule
// deletion) have no tool at all (§5.4). The tool list is pinned by
// testdata/tools.golden.json, so a tier change shows up in review.
//
// # Conventions
//
// Times go out as RFC 3339 with the day zone's local offset, plus integer
// minutes; times come in as RFC 3339 or HH:MM on the tool's date, and a
// wall time that DST skips or repeats is an error asking for an offset
// (times.go). Projects and tasks come in as an id or a code, matched
// case-insensitively; an unknown or ambiguous value is an error listing the
// candidates (resolve.go). The daemon's 4xx problem text reaches the model
// verbatim as an isError result (errors.go).
//
// # Privacy
//
// The API never serves blob text (prompts, commands, assistant messages),
// and no tool wraps the endpoints that expose raw envelopes. On top of that
// the shaping in shape.go builds every output from scratch, so meeting
// URLs, repo e-mail addresses and remotes, the DayModel settings snapshot,
// repo roots in day lanes and (in summary mode) evidence refs are left out
// by construction (§7). privacy_test.go enforces it with canaries.
//
// # Switch
//
// The mcp.enabled setting (default on) is read through GET /api/settings at
// most every 30 s; when it is off every tool except status refuses
// (gate.go). When the daemon is down a tool call starts it through the
// injected [Options.EnsureDaemon] (conn.go); initialize and tools/list never
// need the daemon.
package mcpserver

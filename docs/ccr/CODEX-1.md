# CCR CODEX-1: contracts for Codex as a second coding-agent source

| | |
|---|---|
| From | `wp/codex-contracts` (docs/CODEX-PLAN.md §3.1, §3.2, §3.5, §5, §7 item 1) |
| Affects | contracts `internal/events` (new type, envelope `source` enum, stream helper, C2); `internal/model` (`Agent`, `TurnEndKind`, `Turn.Source`, `Lanes`, C1/C3); the store schema (migration `00009_codex_contracts.sql`) and its sqlc queries; the turns and sessions projectors (the new column only); `internal/engine` (inputs hash, block agent); the DayModel and Live API shapes; the UI timeline model; generated `api/openapi.yaml`, `ui/src/api/schema.d.ts`, `docs/EVENTS.md`; the C5 day fixtures |
| Status | **implemented on `codex/contracts`** (`wp/codex-contracts`) |

## Problem

The plan adds Codex CLI as a second coding-agent source next to Claude Code. Its later work packages (reader, projections, surface, install) run partly in parallel, so they need to compile against one set of contracts first:

- an event for what the reader sees in a session file, its stream and its envelope source;
- a way to tell a Claude turn from a Codex turn in the projections, the engine inputs, the DayModel and the Live view;
- an end kind for a turn Codex records as aborted, and a turn source for session files;
- a lane family that is not named after one agent;
- bookkeeping for the reader that a projection rebuild does not clear.

## Change

1. **Event `codex.rollout_seen` v1** (`events.TypeCodexRolloutSeen`, payload `events.CodexRolloutSeenV1`, category observation) with the fields of plan §3.2, each with a `doc` tag. `Kind` is `events.CodexRolloutKind` with constants `CodexKindSession`, `CodexKindTurnStarted`, `CodexKindTurnCompleted`, `CodexKindTurnAborted`, `CodexKindCwd`, `CodexKindActivity`, `CodexKindPrompt`. JSON names are snake case like the other payloads (`root_thread_id`, `cli_version`, `rollout_path`, …). The payload holds blob ids only, never text.
2. **Stream** `events.CodexStream(rootThreadID)` = `codex:<root thread id>`; helper threads' lines go to their root's stream.
3. **Envelope source `rollout`** (`events.SourceRollout`): the reader after the first import of a file. The `source` column is free `TEXT` with no CHECK, so there is no migration for it; the envelope's `enum` tag (spec, TS types, PLAN.md §5.1 comment) lists it.
4. **`model.Agent`** (`string`), constants `model.AgentClaude` (`claude`) and `model.AgentCodex` (`codex`), and `Agent.OrClaude()`. New fields:
   - `Turn.Agent`, `Interaction.Agent`: `json:"agent,omitempty"`, engine inputs.
   - `ActivityBlock.Agent`, `LiveSession.Agent`: `json:"agent"`, always set, required in the OpenAPI schema.
5. **The empty agent is claude, everywhere.** Code compares through `OrClaude()`:
   - The projections store the agent explicitly (`'claude'` for every row made from `claude.*` events) and the readers (`turns.List`, `turns.Interactions`, `sessions.SeenSince`) return it through `OrClaude()`, so a projection row is never empty.
   - Hand-built inputs and the C5 `inputs.json` fixtures may leave it out; the engine treats that as claude.
   - `engine.inputsHash` hashes `OrClaude()`, so `""` and `"claude"` give the same hash, and `"codex"` a different one.
   - The engine sets `ActivityBlock.Agent` to the turn's `OrClaude()`, and the Live view sets `LiveSession.Agent` the same way, so API consumers never see an empty agent.
6. **`model.TurnEndInterrupted`** (`interrupted`), in `Turn.EndKind`'s enum. A Codex `turn_aborted` sets `EndedAt` with it. The engine already closes any turn with `EndedAt` at that instant, so it needs no change; only `conflicts.go` reads `stop_failure` specially, and `interrupted` does not need that.
7. **Turn sources** `model.TurnSourceHook`, `model.TurnSourceBackfill`, `model.TurnSourceRollout` (`rollout`), in `Turn.Source`'s enum. `turns.SourceHook` and `turns.SourceBackfill` now alias them, and `turns.SourceRollout` is added.
8. **`Lanes.Claude` → `Lanes.Agents`**, JSON `claude` → `agents`. Followed through the engine, `commands/catalog` (rule test), `mcpserver` (Go field access only, see below), the UI timeline model (`ui/src/timeline/model.ts`), the UI mocks and tests, and the three hand-made C5 samples.
9. **Migration `00009_codex_contracts.sql`:**
   - `agent TEXT NOT NULL DEFAULT 'claude'` on `turns`, `turn_facts`, `interactions` and `sessions`. Existing rows are all Claude's, so the default is their correct value and **no projector schema version changes**: nothing has to rebuild for the column.
   - `codex_offsets`, exactly as plan §3.1. Like `backfill_offsets` and `calendar_sync_state`, no projector lists it in `Tables()`, so a rebuild never clears it (`TestCodexOffsetsSurviveRebuild`).
   - The Down migration drops the table and the four columns.
10. **sqlc:** the turns, turn-facts, interactions and sessions queries read and write `agent` (it is the last column, so `db.UpsertTurnParams(t)` and `db.UpsertSessionParams(s)` conversions still hold). New `queries/codex.sql`: `GetCodexOffset`, `UpsertCodexOffset`, `ListCodexOffsets`, `CountCodexThreads` (generated `db.CodexOffset`, `db.UpsertCodexOffsetParams`).

## Impact

- **Every day's `inputs_hash` changes once.** The hash now has one more string per turn and interaction. The hash is not stored (only the in-memory proposal cache and the accept check use it), so after the upgrade each day misses the cache once, and an accept from a review tab opened before the upgrade gets the normal 409 and reloads. Same as MCP-1.
- **C5 fixtures:** every `expected.json` and generated `daymodel.sample.json` is regenerated (`go test ./internal/engine -update`): `lanes.agents`, `"agent": "claude"` on every block, and the new `inputs_hash`. The three hand-made samples were edited the same way by hand. `inputs.json` files are unchanged: an absent agent is claude. `internal/sources/claude`'s ingest test, which compares projection rows with `inputs.json` as raw JSON, fills the absent agent with `claude` before comparing.
- **API:** `DayModel.lanes.claude` is renamed to `lanes.agents`. That is a breaking rename of a response field, but the only client is the bundled UI, which ships in the same binary and is updated here. `ActivityBlock.agent`, `LiveSession.agent` and the `rollout` source value are additive.
- **MCP:** `get_day` with `detail: full` keeps its `claude` output key for now (`internal/mcpserver/tools_read.go`). Renaming a tool's output is an MCP contract change for the user's agents, and the agent-neutral MCP wording belongs to `wp/codex-install` (plan §3.6), which can rename it together with the instructions.
- **Settings:** `meeting_over_claude` and `claude_over_meeting` keep their stored values (plan §3.5). Nothing changes here; the UI labels are `wp/codex-surface`'s.
- **Rollback:** a binary from before this migration sees a newer schema and stops with the recovery message (`update.CheckSchema`, PLAN.md §12.3), as for every earlier migration. Events of type `codex.rollout_seen` are unknown to it and counted as skipped, which `doctor` shows.

## Impact on other WPs

- **`wp/codex-reader`:** emit `events.CodexRolloutSeenV1` drafts on `events.CodexStream(root)`, `Source: events.SourceBackfill` for the first import of a file and `events.SourceRollout` after. Write `codex_offsets` through `store.DB.WriteDB()` with `db.UpsertCodexOffset` / `db.GetCodexOffset`, never inside a `store.Command`. Decompress `.zst` with `codex.OpenZstd` (CCR CODEX-2).
- **`wp/codex-projections`:** handle `events.TypeCodexRolloutSeen` in the turns, sessions and repos projectors. Write `agent = string(model.AgentCodex)` on `turn_facts`, `turns`, `interactions` and `sessions`; set `turns.source = turns.SourceRollout` and `end_kind = model.TurnEndInterrupted` for `turn_aborted`. Bump the turns (and sessions, repos) projector `SchemaVersion` there, so existing logs replay through the new handling (plan §3.4). `recompute` already copies the prompt fact's agent to the turn row.
- **`wp/codex-surface`:** read `ActivityBlock.agent` and `LiveSession.agent` for the badges; both are always set.
- **`wp/codex-install`:** see MCP above.

## Alternatives rejected

- **A separate `lanes.codex`:** plan decision 2. Claude and Codex in one repo would get two sub-lanes for one stretch of work, and the UI grouping by folder would have to merge them again.
- **Leaving `agent` empty for Claude rows (`""` is claude in the database too):** fewer bytes, but a query for "Claude turns" would need `agent IN ('', 'claude')` forever, and a projector bug that forgets the field would be invisible. Explicit values in storage, with `OrClaude()` at the edges for hand-built inputs, keep both simple.
- **Bumping the turns and sessions projector versions now:** a full rebuild on upgrade, only to write the value the column default already gives. The bump belongs to the WP that changes what the projectors do.
- **Hashing the raw agent:** `""` and `"claude"` would hash differently for the same day, so a hand-built input and a projection read of the same facts would disagree.

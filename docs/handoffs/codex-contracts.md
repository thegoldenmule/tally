# WP codex-contracts handoff: the contracts Codex needs

## Summary
This is docs/CODEX-PLAN.md §7 item 1: CCR CODEX-1 (contracts) and CCR CODEX-2 (the zstd dependency). It adds no Codex behaviour. Nothing reads session files, and no projector handles the new event yet. It adds:
- **Dependency:** `github.com/klauspost/compress` v1.20.3, pinned exactly, kept in `go.mod` by a small tested helper `codex.OpenZstd` (CCR CODEX-2). PLAN.md §3 has a row for it.
- **Event:** `codex.rollout_seen` v1 (`events.CodexRolloutSeenV1`) on stream `codex:<root thread id>`, plus the envelope source `rollout`. `docs/EVENTS.md` is regenerated.
- **Model:** `model.Agent` (`claude` | `codex`) on `Turn`, `Interaction`, `ActivityBlock` and `LiveSession`; `TurnEndInterrupted`; turn source `rollout`.
- **Lanes rename:** `Lanes.Claude` is now `Lanes.Agents` (JSON `agents`). The rename is followed through the engine, the API spec and TS types, the UI timeline model, the mocks and tests, and the C5 fixtures.
- **Store:** migration `00009_codex_contracts.sql` adds an `agent` column (default `claude`) to `turns`, `turn_facts`, `interactions` and `sessions`, and creates the `codex_offsets` table. It also adds sqlc queries for both.

## Key pieces (file:line)
- `internal/events/observations.go:13` `TypeCodexRolloutSeen`; `:123` `CodexRolloutKind` and the `CodexKind*` constants; `:156` `CodexRolloutSeenV1`; `:252` registration.
- `internal/events/streams.go:21` `CodexStream`. `internal/events/envelope.go:39` `SourceRollout`, and the envelope `enum` tag.
- `internal/model/inputs.go:22` `TurnEndInterrupted`; `:32` `Agent`, `AgentClaude`, `AgentCodex`; `:41` `OrClaude`; `:48-56` `TurnSourceHook`, `TurnSourceBackfill`, `TurnSourceRollout`; `:108` `Turn.Agent`; `:142` `Interaction.Agent`.
- `internal/model/daymodel.go:164` `ActivityBlock.Agent`; `:203` `Lanes.Agents`. `internal/model/views.go:35` `LiveSession.Agent`.
- `internal/engine/hash.go:69,75` hash `OrClaude()`. `internal/engine/engine.go:338,358` set the agent on turn and attention blocks (the attention merge key includes it).
- `internal/projections/turns/turns.go:85-97` `SourceHook`/`SourceBackfill`/`SourceRollout` (aliases of the model constants) and `agentClaude`. The Claude paths write it on every fact and interaction, and `recompute` copies the prompt fact's agent to the turn. `:450,475` readers.
- `internal/projections/sessions/sessions.go`: `Session.Agent`; new rows get `claude`; `SeenSince` returns `OrClaude()`. `internal/app/daymodel/live.go:61` sets `LiveSession.Agent`.
- `internal/store/migrations/00009_codex_contracts.sql`; `internal/store/queries/codex.sql`. The `agent` column was added to the turns, facts, interactions and sessions queries in `b.sql`, `k.sql` and `p5perf.sql`.
- `internal/sources/codex/zstd.go:18` `MaxZstdWindow`; `:25` `OpenZstd`.
- Tests:
  - `internal/projections/builtin/codex_test.go`: `TestCodexOffsetsSurviveRebuild` and `TestClaudeRowsAreClaude` (all four tables; a row without the column reads back as claude).
  - `internal/engine/agent_test.go`: `TestEmptyAgentIsClaude` (hash and blocks), `TestAgentOrClaude`.
  - `internal/sources/codex/zstd_test.go`.
  - `TestCatalogComplete` lists the new type.
  - The Live test asserts agent claude.

## Acceptance
- `task check` on `codex/contracts` exits 0. It covers gen:check (clean), lint (vet, staticcheck, tsc, oxlint; only the existing oxlint warnings), `go test ./...` (66 packages ok), lifecycle PASS, and vitest (31 files, 715 tests).
- `GOOS=windows go vet ./...` and `GOOS=linux go vet ./...`: clean.

## Deviations from the plan, and why
- **JSON names are snake case.** Plan §3.2 shows the Go struct without tags. The payload uses `kind`, `thread_id`, `root_thread_id`, `parent_thread_id`, `turn_id`, `parent_turn_id`, `at`, `cwd`, `repo_root`, `repo_id`, `branch`, `originator`, `thread_source`, `cli_version`, `trigger`, `prompt_blob`, `command_blob`, `assistant_blob` and `rollout_path`, like the other payloads. `Kind` is a typed string (`events.CodexRolloutKind`) with constants, not a bare `string`.
- **`agent` column on `turn_facts` too.** The plan names the turns and interactions tables. The turns row is recomputed from its facts, so the fact has to carry the agent for `recompute` to know it.
- **No projector schema-version bump.** The column default (`claude`) is the right value for every existing row, so nothing has to rebuild. The plan's turns-projector bump (§3.4) belongs to `wp/codex-projections`, together with the Codex handling it exists for.
- **`inputs_hash` changes once for every day**, because the agent is hashed. The hash is not persisted (same as MCP-1). The C5 goldens were regenerated with `go test ./internal/engine -update`, and the three hand-made samples were edited by hand (`lanes.agents`, `"agent": "claude"` per block).
- **`inputs.json` fixtures are unchanged.** An absent agent is claude. `internal/sources/claude/ingest_test.go` compares projection rows with `inputs.json` as raw JSON, so it fills `"agent": "claude"` into the fixture side first (`claudeByDefault`).
- **The MCP `get_day` full output keeps its `claude` key.** Only the Go field access changed (`dm.Lanes.Agents`). Renaming tool output is an MCP-facing change; it fits `wp/codex-install`'s agent-neutral MCP work.
- **UI:** only the renamed field. The timeline model's internal group field `claude` became `agents`. The lane header's `badge: 'claude'` is unchanged; badges are `wp/codex-surface`'s.
- **CODEX-2 version:** v1.20.3, not the newest v1.20.4. v1.20.4 was tagged 2026-11-09, under two weeks ago. The CCR explains this.
- **PLAN.md:** besides the §3 row, the §5.1 `source` column comment lists `rollout`. The rest of the PLAN.md catch-up stays with `wp/codex-docs`.

## [verify]
None in this scope.

## Notes for the next packages
- **How an empty agent is treated:** `""` means claude everywhere. Compare with `a.OrClaude()`, never with `""`.
  - The database always holds an explicit value. Claude rows get `'claude'`, and Codex rows must get `'codex'`.
  - sqlc writes the Go value, so an insert that leaves `Agent` empty stores `''`, not the column default. The readers still map that to claude, but set it anyway.
  - The engine output (`ActivityBlock.Agent`) and the Live view (`LiveSession.Agent`) are never empty.
- **wp/codex-reader:**
  - Drafts: `events.NewDraft(events.CodexStream(root), events.CodexRolloutSeenV1{Kind: events.CodexKindTurnStarted, …}, events.Meta{ID: <hash id>, Source: events.SourceBackfill | events.SourceRollout, OccurredAt: …})`.
  - Bookkeeping goes through `db.New(store.WriteDB())`, never inside a `store.Command`:
    - `GetCodexOffset(ctx, threadID) (db.CodexOffset, error)`
    - `UpsertCodexOffset(ctx, db.UpsertCodexOffsetParams{ThreadID, Path, Offset, LastOrdinal, Size, Mtime, HeadHash, OpenTurnID, ScannedAt})`
    - `ListCodexOffsets(ctx) ([]db.CodexOffset, error)`
    - `CountCodexThreads(ctx) (int64, error)`

    The times are TEXT in `store.TimeLayout`.
  - Decompress with `codex.OpenZstd(f)` and close it.
  - The package `internal/sources/codex` exists; add the reader files beside `zstd.go`.
- **wp/codex-projections:**
  - Handle `events.TypeCodexRolloutSeen` in the turns, sessions and repos projectors, and add it to their `Handles()`.
  - Write `Agent: string(model.AgentCodex)` on `db.InsertTurnFactParams`, `db.InsertInteractionParams` and the session row (`db.Session.Agent`).
  - `recompute` takes the turn's agent from its prompt fact (`p.Agent`). Make sure the Codex prompt fact carries it, and that its `hook_event` value is not one of the Claude prompt kinds unless you mean it, since the partial indexes and the transcript dedupe key on `'UserPromptSubmit'` and `'transcript.prompt'`.
  - Use `turns.SourceRollout` and `model.TurnEndInterrupted`. Bump the projectors' `SchemaVersion`.
  - The live bridge and the git rescan nudge are also yours (plan §2).
- **wp/codex-surface:** `DayModel.lanes.agents[].blocks[].agent` and `LiveModel.sessions[].agent` are required fields in `schema.d.ts`. Badge from them. "Claude turn" labels are in `ui/src/timeline/model.ts` (`badge: 'claude'`, around line 367).
- **wp/codex-install:** the MCP output key `claude` in `internal/mcpserver/tools_read.go` (`dayOut.Claude`, around line 174) is still named after Claude; rename it with the agent-neutral instructions if wanted.
- **Merge note:** `api/openapi.yaml`, `ui/src/api/schema.d.ts`, `docs/EVENTS.md` and the C5 `expected.json` / `daymodel.sample.json` files will conflict with any branch that touches them. Regenerate with `task gen` and `go test ./internal/engine -update`, and re-apply the hand edits to the three hand-made samples.

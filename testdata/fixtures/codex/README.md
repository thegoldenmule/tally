# Codex session-file fixtures

Synthetic files in the shapes Codex CLI 0.169.0 writes (docs/CODEX-PLAN.md §1, §6). Nothing here was copied from a real `~/.codex`. Text fields carry marker strings instead of real content:

- `MARKER_PROMPT_*`, `MARKER_COMMAND_*`, `MARKER_ASSISTANT_*` (and `MARKER_HELPER_*`) sit in the three fields the reader may store as blobs: `UserMessage` text, `CommandExecution.command` and `task_complete.last_agent_message`.
- `CANARY_*` and `MARKER_REPLAYED_PROMPT` sit in fields the reader must never decode or store: `base_instructions`, `developer_instructions`, `response_item`, `world_state`, `compacted`, `Reasoning` and `AgentMessage` items, `aggregated_output`, `parsed_cmd`, legacy `user_message`, unknown types, and a helper thread's replayed prefix. `internal/sources/codex` `TestPrivacyCanary` asserts they reach no event and no blob.

`home/` is a Codex home. All times are UTC on 2026-11-16 unless noted; cwds are under `/work/acme-api` and `/work/acme-web` (the tests' `fakeGit` treats `/work/<repo>` as a repository).

| Thread (suffix) | File | What it covers |
|---|---|---|
| `…000a` | `sessions/2026/11/16/rollout-2026-11-16T09-00-00-…` | A plain turn: prompt, reasoning, a command, an agent message, `task_complete`, and every content-bearing line type |
| `…000b` | `…T10-00-00-…` | A turn interrupted by the user (`turn_aborted`) |
| `…0001` | `…T11-00-00-…` | A parent turn that spawns three helpers |
| `…0002`–`…0004` | `…T11-00-20/21/22-…` | Three parallel helper threads. Each replays the parent's prefix (ordinals 1–5: a second `session_meta`, a `turn_context` in `/work/replayed-cwd`, the parent's prompt, a synthetic `turn_aborted`) before `subagent_history_start_ordinal` 6 |
| `…000c` | `…T12-00-00-…` | The cwd moves to another repo mid-turn (a `turn_context` and a command in a subdirectory) |
| `…000d` | `sessions/2026/11/10/rollout-2026-11-10T08-00-00-…` | A thread resumed on 11-16, appended to its 11-10 file |
| `…000e` | `…T13-00-00-…` | An older file (cli 0.40.0) with no `ordinal` fields, no `session_id` and no git block |
| `…000f` | `…T14-00-00-…` | Unknown line, event and item types; a `codex_exec` session |

`compressed/` holds the `.jsonl.zst` of thread `…000a`, byte for byte the plain file compressed. `go test ./internal/sources/codex -run TestZstFixture -update` rewrites it. The line over 1 MB is built by `TestLongLines` instead of being checked in.

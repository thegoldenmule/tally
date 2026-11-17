# WP codex-e2e handoff: the Codex source end to end, and on real files

| | |
|---|---|
| Branch | `codex/e2e`, from `b33e6f9` (tip of `wp/codex-plan`: contracts, reader, projections, install) |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27.4 |
| Plan | docs/CODEX-PLAN.md §3, §4, §6; the `[verify]` items of codex-reader.md and codex-projections.md |

## 1. Summary

- **`internal/e2e/codex` `TestCodexEndToEnd`** runs the composed daemon in process (`composetest.Start`, so `IsolateClaude`) on a scratch copy of `testdata/fixtures/codex/home` and checks the whole path, reader → events → projectors → engine → HTTP API, against what the files say. It runs in `go test ./...` (about 2 s).
- **One bug fixed** (§3): two top-level line types of real 0.169.0 files counted as unknown.
- **Real-data dry run** (§4) on a copy of the user's `~/.codex/sessions`: five files, two sessions, three helper threads. Every turn lands on the right repo lane with the files' times. Helpers add no turn and no time. Re-reads, compression, archiving and appends cut mid-line add nothing. No errors and no malformed lines. After the fix, no unknown lines.
- No other integration bug was found between the reader, the projectors and the compose wiring.

## 2. What the e2e test covers

Setup:
- The fixture home is copied to `<data>/codex-home-test` (the Codex home under `IsolateClaude`) before the daemon starts.
- `/work/…` paths are rewritten, plain and as `file:` URIs, into a temp dir. There `acme-api` is a git repository (`.git/HEAD` on `main`) and `acme-web` is not one, so both lane kinds occur.
- The daemon clock starts at 2026-11-16 21:00Z and advances in real time, so the reader's debounce comes due.
- Settings: `timezone` America/Chicago (the fixtures' local zone), and `lead_in` and `tail_after_stop` both `0s`, so a turn block is exactly the turn.

Assertions, all through `GET /api/days/{date}` and `/api/live`, plus event counts and a table scan in the store:

| Case | What is checked |
|---|---|
| Turns | Every turn block of 11-16 and 11-10 is compared as the set (lane key, session, prompt id, start, end, branch). Every block has `agent: codex`. Starts are the UserMessage `started_at_ms` (the `turn_started` for the legacy 000e file). Ends are `task_complete.completed_at`, or the `turn_aborted` line for 000b (16:04:30) |
| Lane keys | `RepoIDForRoot(acme-api)` with label and root. 000c's mid-turn moves give `dir:<…>/acme-web` (turn_context cwd) and `dir:<…>/acme-web/packages/client` (command cwd). No lane comes from a helper's replayed `/work/replayed-cwd` |
| Helpers | The parent thread has exactly one turn block and 419 s of attention (17:00:01–17:07:00). No helper thread id appears in any day or Live response |
| Live | The seven root sessions, all `codex`. 000f (`codex_exec`) is unattended. 000c's cwd is the client subdirectory, with no repo |
| Resumed thread | 000d's turns appear once on 11-10 and once on 11-16. A third turn appended to its 11-10 file is read by the rescan (that folder is not watched) and adds only its own events |
| `.zst` and archive | The checked-in `.zst` is checked to be the plain fixture compressed. Its path-mapped recompression goes in beside the plain file, then the plain file is removed, then the `.zst` moves to `archived_sessions/`. A pass follows each step. The event count does not change, and the day's `lanes.agents` JSON stays byte-identical |
| Watcher | A turn is appended to 000b in today's folder with no `Pass` call (the rescan is 2 min off). The last line is written without its newline first. The day then shows the turn open (right start, end not yet the completion) and Live shows `current_turn` = that turn. Once the newline is written, the block ends at `completed_at` and Live's current turn clears |
| Totals | No errors, skipped or malformed lines. `unknown` is 2 (000f's invented types) |
| Privacy | `MARKER_*` and `CANARY_*` (fixtures plus the appended turns, whose `aggregated_output` carries a canary) appear in no response: days, Live, week, repos, `/control/diagnostics` and the whole `/api/events` log. They appear in no column of any table except `blobs`. Each blob holds only markers of its own kind (prompt, command, last assistant message, root or helper). Every allowed marker in the files is stored, and nothing else is |

## 3. Bugs found and fixed

| Commit | Bug | Fix and test |
|---|---|---|
| `fix(codex): real 0.169 line types are not unknown` | Real 0.169.0 files write `token_usage_record` and `inter_agent_communication_metadata` as top-level line types, not `event_msg` types. The plan names `token_usage_record` as ignored. The reader counted all 83 such lines (of 620) as `unknown`, the stat a doctor version check would read | Both added to `knownLineTypes` (ignored, never decoded). `TestRealLineTypesAreKnown` checks the real types are ignored and an invented one is still unknown |

## 4. Real-data dry run (not committed)

How it was run:
- `~/.codex/sessions` was copied, not moved, into the session scratchpad (`…/scratchpad/codex-real/home`). There is no `archived_sessions`.
- A throwaway in-process test ran the composed daemon from this worktree, with `codex.home` set to the copy and a scratch data dir.
- Nothing was written to `~/.codex` or `~/.claude`, and codex was never run.
- Only counts, types, times and paths are reported here.

**Files and shapes** (Codex 0.169.0):

- **Files:** 5, all in `sessions/2026/11/17/`, 0.47–0.69 MB each.
- **Root threads:** 2. Both have originator `codex-tui`, source `"vscode"` and thread_source `user`, with a `git` block (`branch`, `commit_hash`, `repository_url`).
- **Helper threads:** 3, all of one root.
  - Each has `thread_source: subagent`, `parent_thread_id` and `forked_from_id`. `source` is `{subagent:{thread_spawn:{parent_thread_id, depth, agent_path, agent_nickname, agent_role}}}`.
  - `subagent_history_start_ordinal` is 22, 25 and 28.
- **Ordinals:** present on every line, starting at 0 and monotonic, equal to the line number. This confirms the reader's `[verify]`: the start ordinal counts from line 0.
- **Replayed prefix:** it starts at line 1 with the parent's `session_meta`, followed by the parent turn's lines. It ends in a synthetic `turn_aborted` (`reason: interrupted`).
- **Line types:** `session_meta`, `turn_context`, `event_msg`, `response_item`, `world_state`, `token_usage_record` (72) and `inter_agent_communication_metadata` (11).
- **event_msg types:** `task_started`, `task_complete`, `turn_aborted` (only in helper prefixes), `item_completed`, `token_count` and `thread_settings_applied`.
- **Item types:** `UserMessage` (content parts all `text`), `AgentMessage`, `Reasoning`, `CommandExecution`, `SubAgentActivity`, `CollabAgentToolCall`, `Extension` and `McpToolCall`.
  - `CommandExecution.command` is an argv list and `cwd` is a `file:` URI. This confirms the reader's `[verify]`.
- **Turn fields:**
  - `task_started` has `started_at` (unix seconds) and `turn_attribution{turn_id, turn_trigger, parent_turn_id, initiating_agent_path, root_turn_id}`.
  - `task_complete` adds `completed_at` (unix seconds), `duration_ms` and `time_to_first_token_ms`.
- **A helper's own `task_started`** has `turn_trigger: "user"`, not `"subagent"` as in the fixtures, with `parent_turn_id` = the root turn. The projector keys helpers by thread, not trigger, so this makes no turn.

**Reader totals:**

| Field | Before the fix | After |
|---|---|---|
| files, files_read, threads | 5, 5, 5 | same |
| lines | 620 | same |
| events, blobs, repos | 161, 58, 2 | same |
| unknown | 83 | **0** |
| malformed, prefix | 0, 72 | same |
| rewritten, duplicates, skipped, errors | 0, 0, 0, 0 | same |
| newest_cli_version | 0.169.0 | same |

A second pass read 0 files and appended 0 events.

**Events by kind:**
- Root threads: session 2, turn_started 6, prompt 6, activity 88, turn_completed 6.
- Helper threads: session 3, turn_started 3, activity 44, turn_completed 3.
- There are no `cwd` events, because the cwd never changed.
- The 58 blobs are 6 prompts, 43 commands and 9 last assistant messages.

**Turns projection:** 6 Codex turns, all `end_kind: stop`.
- The helper session's root turn has `subagent_count` 3 and `tool_count` 28 (10 root and 18 helper commands).
- The other session has 5 turns.

**Day model** 2026-11-17 (America/Chicago, default 2 min lead-in and 3 min tail):

| Lane | Blocks |
|---|---|
| Repo lane `tally` | 1 turn block, 09:16:36–09:23:22. The prompt was at 09:18:36 and `completed_at` at 09:20:22 |
| Repo lane `gh-for-agents` | 5 turn blocks. Prompts at 10:21:58, 10:23:33, 10:26:05, 10:27:28 and 10:28:05; ends at 10:22:47, 10:23:55, 10:27:03, 10:27:42 and 10:28:20. One attention block, 10:19:58–10:31:20 |

- Every block has `agent: codex` and branch `main`.
- There are 2 `needs_project` conflicts (no rules in the scratch data dir).
- Helper threads were handled: no helper turns, sessions or lanes.

**Live:** 2 sessions, both `codex`, `codex-tui`, attended, branch `main`, `last_hook_event: turn_completed`, with no current turn.

**Further checks on copies:**

| Check | Result |
|---|---|
| Compression: a `.zst` beside each file | 5 duplicates, 0 new events |
| Plain files removed | 0 new events |
| `.zst` files moved to `archived_sessions/` | 0 new events, 0 errors |
| Appends: each file rewritten in 7 byte chunks, cut mid-line, with the watcher running and a pass after each chunk | Event ids and `turns` rows identical to a one-shot import (35 file reads, 0 rewrites) |

## 5. Observations, not changed

- **Resumed threads** append to their original, older date folder. The watcher covers only today's and yesterday's folders, so a resumed session reaches the day and Live on the 2-minute rescan, not within a second. This is per plan §3.1. Watching the folders of recently modified files would close the gap.
- **A `codex.home` change** takes effect at the next rescan, up to 2 minutes later. The watcher follows it then.
- **Codex sessions stay in Live** for `LiveHorizon` (12 h) after their last line, because Codex writes no session end. The real-data copy showed both sessions as live.
- **Turn ends have one-second precision.** `task_complete.completed_at` is whole seconds, while prompts carry milliseconds, so a real turn's end is truncated by up to 1 s.
- **The fixtures' helpers** use `turn_trigger: "subagent"`, and real 0.169 helpers use `"user"` with a `parent_turn_id`. Both work. A fixture refresh could mirror the real shape.

## 6. Tests and commands (local macOS)

- `go test ./internal/e2e/codex/ -count=3`: ok. `go test -race ./internal/e2e/codex/`: ok.
- `go test ./internal/sources/codex/`: ok.
- `task check`: exit 0 (§7).

## 7. Acceptance

`task check` on `codex/e2e` exits 0:
- gen:check is clean, and lint passes.
- `go test ./...` passes, with 68 packages ok, including `internal/e2e/codex`.
- `TestLifecycle` passes, every subtest.
- Vitest: 31 files and 715 tests pass.

`internal/api/**`, `ui/**` and `internal/app/doctorchecks/**` are untouched.

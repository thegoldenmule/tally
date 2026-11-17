# WP codex-projections handoff: Codex turns, sessions, repos, live and the git nudge

| | |
|---|---|
| Branch | `codex/projections`, from `0e42e66` (contracts) |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27.4 |
| Plan | docs/CODEX-PLAN.md §2 (seam rows: projectors, live and bridge, git nudge, meeting text), §3.4, §3.5, §6 (projection and engine golden tests), §7 item 3 |

## 1. Summary

- **Turns projector** (`internal/projections/turns/codex.go`, schema version 2 → 3). Each `codex.rollout_seen` line becomes a `turn_facts` row with `agent = 'codex'`. The rows are a function of the facts, never of seq, so any ingest order of the same lines gives the same rows. Facts are keyed per session (the root thread id):
  - a root-thread line of a turn: its `TurnID`;
  - a helper line with a `ParentTurnID` (the reader sets it on a helper's `turn_started`): that root turn;
  - the session line and the cwd lines: `codex:ctx` (a cwd line is also kept under its turn, and its `codex:ctx` copy has event id `<id>#ctx`);
  - a root turn whose trigger is not `user` (and every line of it): `codex:other:<turn id>`;
  - everything else, such as a helper's session line and its other lines (they carry the helper's own turn id): `codex:open`.

  The rows are derived like this:
  - **Turn:** one per root `turn_started` with trigger `user` or none. `PromptID` = turn id. `PromptAt` = its first `prompt` line, else its `turn_started` (legacy files without `prompt`).
  - **End:** `turn_completed` gives `end_kind` `stop`, and `turn_aborted` gives `interrupted`.
  - **Heartbeats:** the turn's own activity and helper lines up to its end. Session-level lines (`codex:open`, `codex:other:*`) count for the root turn that was open at their time: from its prompt to its end, or, while it is open, to the next turn's prompt. Helpers never make turns.
  - **Counts:** `tool_count` = activity lines with a cwd or a command blob (CommandExecution), root and helper. `subagent_count` = helper `session` lines, one per helper thread.
  - **Segments:** the first segment, at the prompt, is the turn's own cwd line when that comes before its first root activity. Otherwise it is the latest session or cwd line before the turn. Each later root command whose cwd differs starts a new segment. Helper lines never change segments.
  - **Attended:** false when the `turn_started`'s originator (else the session line's) names exec.
  - **Source:** `rollout`. **FilePaths:** `[]`.
  - **Interactions:** `session_start` (detail `startup`) at a root session line, and one `prompt` per turn at `PromptAt`.

  Incremental paths: an in-order own heartbeat updates the row in place, and a session-level line updates the turn open at its time. Both equal the full recompute (`TestCodexIncrementalEqualsRecompute`). A start or prompt recomputes its turn and the previous one. A cwd line recomputes the turn open at its time and every later turn. A session line recomputes every turn of its session. A non-user `turn_started` re-keys that turn's lines. New sqlc queries are in `internal/store/queries/codex_turns.sql`. The turn windows come from the session's Codex `turns` rows (PK prefix), so no migration was needed.
- **Sessions projector** (version 2): one row per root thread id with `agent = 'codex'`. `started_at`/`first_cwd` come from the earliest line and `last_seen_at` from the latest. `surface` (originator) and `attended` come from the root session line. There is no `ended_at` (Codex writes no end) and no `transcript_path`, which lists Claude transcripts for the backfill.
- **Repos projector** (version 2): a Codex line with a `repo_root` widens first/last seen at the line's `At` (`TouchRepo`).
- **Engine:** the multitasking detail names the agents of the sessions involved: "Prompted Codex during a meeting", "Prompted Claude and Codex during a meeting", and "<agents> activity overlaps a meeting …" for the conflict-precedence variant. An `interrupted` turn closes at `EndedAt` exactly like a Stop (`TestInterruptedEndsLikeStop`); only `stop_failure` has special text. The unattended-cap text says "its interruption" or, for a Codex stop, "its completion".
- **Bridge:** `codex.rollout_seen` refreshes the days around the line's `At` (the reach window, as for hooks). A cwd line, a root session line and a root `turn_started` no user triggered also refresh up to the session's `last_seen_at`, since they recompute later turns (review fix; `datesFor` caps the range at 31 days). It sends `live.changed` unless the envelope source is `backfill`.
- **Live view:** a Codex session gets `agent: codex`. `last_hook_event` is the newest line's kind; cwd, repo and branch come from the newest root-thread line with a cwd (last 64 events of `codex:<root>`); after a turn ends that is the thread's cwd, which the turn end carries, as a Claude Stop carries the session's. The current turn comes from the turns projection, between `turn_started` and its end. Sessions age out after `LiveHorizon` (no session end).
- **Git nudge:** a Codex `turn_completed`/`turn_aborted` with source other than `backfill` and a repo (`RepoID`, else `RepoIDForRoot(RepoRoot)`) schedules a rescan like a Claude Stop.
- **Golden days:** `codex-alone`, `claude-codex-overlap` and `codex-meeting`. They are generated from `builder.codex*` specs (`internal/engine/fixturecodex_test.go`) into `codex/NNN.json`, and `deriveCodex` is the reference for the README's new Codex rules. `scenario.Drafts` appends the lines, so the daymodel, compose and days API scenario tests run them through every projector and match the goldens byte for byte. Regenerating every scenario left the existing ones byte-identical.

## 2. Files

| File | What |
|---|---|
| `internal/projections/turns/codex.go` | The Codex rules (keys, recompute, incremental paths) |
| `internal/projections/turns/turns.go` | Dispatch, `Handles`, schema version 3 |
| `internal/projections/turns/codex_test.go` | `TestCodexTurns` (exact rows and interactions), `TestCodexIndependentOfIngestOrder` (150 shuffles, both paths), `TestCodexIncrementalEqualsRecompute` (random sessions, swapped and reversed), `TestCodexAttended` |
| `internal/store/queries/codex_turns.sql`, `internal/store/db/codex_turns.sql.go` | `CodexTurnOwning`, `CodexTurnAfter`, `CodexTurnBefore`, `ListCodexTurnsFrom`, `ListTurnFactsBetween`, `ListCodexOtherFactsBetween`, `LatestCodexCwdBefore`, `FirstCodexSessionFact`, `RekeyTurnFacts`, `TurnFactExists` |
| `internal/projections/sessions/sessions.go`, `_test.go` | Codex sessions; `TestCodexSessions` |
| `internal/projections/repos/repos.go`, `_test.go` | Codex repo touches; `TestCodexTouchesRepo` |
| `internal/projections/builtin/property_test.go` | The replay-equals-incremental generator also emits Codex lines |
| `internal/engine/conflicts.go`, `meetings.go`, `agent_test.go` | Agent names in conflict text; `TestMeetingConflictNamesAgent`, `TestInterruptedEndsLikeStop` |
| `internal/engine/fixturecodex_test.go`, `fixturegen_test.go`, `fixturespecs_test.go`, `derive_test.go` | Codex fixture generator, `deriveCodex`, the three specs |
| `testdata/fixtures/days/{codex-alone,claude-codex-overlap,codex-meeting}/`, `README.md` | The goldens; the `codex/` file format and its derivation rules |
| `internal/app/scenario/scenario.go` | `CodexRecord`, `CodexRecords`; `Drafts` appends the Codex lines |
| `internal/app/compose/bridge.go`, `bridge_test.go` | Codex lines as day and live signals; `TestBridgeCodexLines` |
| `internal/app/daymodel/live.go`, `time_test.go` | Codex sessions in Live; `TestLiveCodexSessions` |
| `internal/sources/git/scanner.go`, `scanner_test.go` | The nudge; `TestScannerScansOnCodexTurnEnd` (backfill does not nudge; checked past the 2 s debounce) |
| `internal/model/testdata_test.go` | Fixture checks accept `codex/` and Codex-only scenarios |
| `internal/sources/claude/ingest_test.go` | Skips scenarios with Codex lines (the spool alone cannot give their inputs) |

## 3. Tests and commands

- `task check`: **exit 0**. That covers gen:check, lint, Go tests (66 packages ok), lifecycle PASS, and vitest (31 files, 715 tests).
- `GOOS=windows` and `GOOS=linux` `go vet` on the touched packages: clean.
- Mutation checks:
  - Dropping the "after the turn's end" check in the session-level path fails both order tests.
  - Letting a backfill turn end nudge git fails the scanner test.

## 4. What the reader's events must guarantee

Checked against `docs/handoffs/codex-reader.md` (`codex/reader`); it already does all of this.

- `RootThreadID` on every event. Events without one are skipped (counted).
- Helper lines identifiable: `ParentThreadID` set, or `ThreadSource: "subagent"`, or `ThreadID != RootThreadID`.
- `TurnID` on every root-thread line of a turn (its own, or the open turn's), and `Trigger` on `turn_started` (`user`, or none for older files; anything else is not a user turn).
- `At` is the exact instant. The projectors use `At` and fall back to `OccurredAt` only when it is zero.
- A `cwd` event only when the turn_context cwd changes, with its `TurnID`, and after its `turn_started` (it then sets the turn's starting cwd). Commands carry their own `Cwd`. Non-command activity should carry no `Cwd`, or it counts as a tool.
- `RepoRoot` (and ideally `RepoID`) on events with a cwd. `RepoID` is computed from the root when absent.
- A helper's `turn_started` carries `ParentTurnID` = the root turn. Other helper lines may omit it; they map to the root turn open at their time. A helper's own session line counts one subagent.
- `Originator` on the session line at least (on every line is fine). An originator containing `exec` is unattended.
- Source `backfill` for a file the reader's first full pass imports, `rollout` after (a file first seen later is `rollout` too). Only `rollout` lines send `live.changed` or nudge git.
- Turn starts, ends and aborts carry the thread's current cwd and its repo (review fix), so a turn end can nudge git. The turns projector reads no cwd from these kinds.
- Ordering is free: any order across files, and re-reads with the same event ids, give the same rows.

## 5. Deviations from the plan, and why

- **`subagent_count` counts helper threads** (their session lines), not helper turns, as the reader handoff asks. A helper's `turn_started` is a heartbeat.
- **Helper lines without a `ParentTurnID` join the root turn open at their time** (the task's fallback). With the reader's shapes, that is every helper line except its `turn_started`. A helper line after its root turn ended counts for nothing, like a Claude hook after its Stop.
- **Root turns started by a trigger other than `user`** (e.g. an automatic continuation) make no row. Their lines count only while a user turn is open, so work in such a turn after the user turn ended is not counted. Follow-up below.
- **Interactions:** exactly one `prompt` per turn. A second `prompt` line in a turn (steering) is a heartbeat, so it does not close the turn in the engine.
- **The scenario-level window anchor is the turn's prompt time** (`turns.started_at`), not its `turn_started`. A helper line between a turn's `turn_started` and its prompt line (milliseconds apart) belongs to the previous turn's window.
- **`codex:ctx` duplicate rows:** a cwd line is stored twice in `turn_facts` (`<id>` under its turn, `<id>#ctx` under `codex:ctx`). That way both "the turn's own cwd" and "the latest cwd before a turn" are index lookups, with no migration.
- **Sessions:** `surface` and `attended` come only from the root session line, so they do not depend on ingest order.
- **The Claude spool-ingest test skips the Codex scenarios.** `claude-codex-overlap` has a Claude spool too, but its inputs need the Codex lines. The daymodel and compose scenario tests cover all three through every projector.
- **The Live view's cwd** for a Codex session comes from the newest root-thread line with a cwd among the stream's last 64 events, regardless of the clock. The Claude path does the same with its last hook.

## 6. [verify]

- Not run against real Codex files (the WP forbids it). The shapes follow the reader's handoff and `TestImportFixtures`. Once both branches are merged, worth checking: import the reader's `testdata/fixtures/codex/` through the projector and compare the turns with what the files show. That needs both branches.
- `task perf` (synthetic year) has no Codex events, so the Codex paths are not in it. A long helper-heavy session costs one indexed owner lookup per session-level line, and in-order own heartbeats are O(1). Out-of-order lines recompute their turn.

## 7. Merge notes and follow-ups

- **Merge overlap:** the reader also regenerated the C5 goldens and `api/openapi.yaml`, and its `codex` settings block is left out of `engine.inputsHash`. This branch touches no golden of an existing scenario, no openapi file and not `hash.go`. After merging, re-run `go test ./internal/engine -run TestGenerateFixtures -gen-fixtures` and then `-update`, so that the three Codex scenarios' `settings` snapshots and `inputs_hash` pick up the reader's `codex` settings block; then run `task check`.
- **Follow-up:** decide whether a non-user root turn (automatic continuation) after the user turn ended should extend that turn or count as its own unattended turn. Today it is dropped.
- **Follow-up (`wp/codex-surface`):** badges from `ActivityBlock.agent` and `LiveSession.agent`. For a Codex session, `LiveSession.last_hook_event` holds a Codex kind (`turn_started`, `activity`, …).

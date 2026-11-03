# Day fixtures (contract C5)

Each directory is one **day scenario**: the inputs of one local day and, once WP C has run it, the
golden `DayModel` the engine must produce. The scenarios are used by:

- **WP C** (engine): `go test ./internal/engine` runs `engine.Propose(date, tz, inputs, settings)` on
  `inputs.json` and compares the result with `expected.json`. `go test ./internal/engine -update` writes
  `expected.json` and flips `scenario.json` `expected` to `"golden"`.
- **WP B** (ingest, turns projection): ingesting `spool/*.json` should yield the turns and interactions in
  `inputs.json` (derivation rules below).
- **Phase 3 E2E smoke** (PLAN.md §15.3 Phase 3 step 6): `spool/*.json` dropped into a daemon's
  `spool/incoming/` → DB → `GET /api/days/{date}`.
- **WP E** (UI): `daymodel.sample.json` as MSW mock data until real goldens exist.

`internal/model/testdata_test.go` checks the format of every scenario (strict decoding into the model
types, valid settings, valid spool records).

## Files in a scenario directory

| File | Contents |
|---|---|
| `scenario.json` | `{"name", "description", "date", "timezone", "settings", "expected"}` (below) |
| `spool/NNN.json` | C1 spool records (`internal/spool`), one per hook event, in time order (`001.json`, `002.json`, …). Each passes `spool.Parse`. |
| `extra.json` | Non-hook inputs: `{"meetings": CalendarOccurrence[], "commits": Commit[], "entries": Entry[], "gap_marks": GapMark[], "rules": Rule[], "catalog": Catalog, "suspended": Interval[]}` (types in `internal/model`) |
| `inputs.json` | The `model.Inputs` the engine receives: turns, interactions and repos derived from `spool/`, plus every field of `extra.json` copied verbatim, plus `status`. |
| `daymodel.sample.json` | An **illustrative** `model.DayModel` (not a golden) for UI mocks. See below. |
| `expected.json` | The golden `model.DayModel`. Written only by WP C's `-update`; absent while `expected` is `"pending"`. |

### `scenario.json`

| Field | Meaning |
|---|---|
| `name` | Equals the directory name. |
| `description` | What the scenario exercises. |
| `date` | The local day, `YYYY-MM-DD`. |
| `timezone` | The IANA zone passed to `engine.Propose` as `tz`. |
| `settings` | An RFC 7386 JSON merge patch applied to the JSON of `model.DefaultSettings("off")`. `{}` means defaults. The effective settings must pass `Settings.Validate()`, and their `timezone` is either `"system"` or equal to `timezone`. The current scenarios set `timezone` and `identity.emails`. |
| `expected` | `"pending"` (no `expected.json` yet) or `"golden"` (`expected.json` is authoritative). |

## How `inputs.json` is derived from `spool/`

These are the rules the fixtures were built with. The turns projection (WP B) should produce the same
result from the same records; differences are a bug in one or the other and go to the orchestrator.

All times are the records' `received_at` (the hook stamps it; Claude Code sends no timestamp). Records are
processed in `(received_at, id)` order.

The projection records **facts only**. It never closes a turn by inference: `ended_at` comes only from a
matching `Stop`/`StopFailure`. The engine owns the single turn-close rule (PLAN.md §6.1 step 1, `model.Turn`
godoc): matching Stop/StopFailure → the session's next `prompt` interaction → its next `session_end` →
its next `idle_prompt` − 60 s → `last_heartbeat_at` + 1 min, always capped at `max_unattended_turn`. That is
why `interactions` must include every `session_end` and `idle_prompt`.

- **Turn:** one per `UserPromptSubmit`, keyed by `(session_id, prompt_id)`.
  - `prompt_at` = the prompt's `received_at`.
  - `ended_at` / `end_kind` = the first later `Stop` (`"stop"`) or `StopFailure` (`"stop_failure"`) in the
    same session with the same `prompt_id`. Absent for an interrupted turn (Esc emits nothing, C0).
  - `last_heartbeat_at` = the latest `PostToolUse`, `PostToolUseFailure`, `SubagentStart` or `SubagentStop`
    with the same `prompt_id` before the turn ended; `prompt_at` if there is none. A `SubagentStop` with
    `agent_type: ""` (internal agent: compaction, title generator) is **not** a heartbeat and is ignored.
  - `attended` = the record's `env.CLAUDE_CODE_SESSION_ATTENDED == "1"`.
  - `segments`: the first segment is the prompt's `payload.cwd` and `git` at `prompt_at`. Each later
    heartbeat whose `payload.cwd` differs from the current segment's `cwd` starts a new segment at its time.
    `repo_id = model.RepoIDForRoot(git.repo_root)`; `repo_id`, `repo_root` and `branch` are omitted outside git.
  - `file_paths` = sorted, de-duplicated `tool_input.file_path`, `tool_input.path` and
    `tool_input.notebook_path` of the turn's tool events.
  - `tool_count` = number of `PostToolUse` + `PostToolUseFailure`; `subagent_count` = number of `SubagentStart`.
  - `source` = `"hook"`.
- **Interactions**, in time order: `prompt` for every `UserPromptSubmit`; `session_start` (`detail` =
  `source`) for `SessionStart`; `session_end` (`detail` = `reason`) for `SessionEnd`; `idle_prompt` and
  `permission_prompt` for the matching `Notification`. Each carries `session_id`, `at`, `cwd`, `repo_id`
  (when in git) and `prompt_id` (when the hook payload has one).
- `dismissed_proposal_ids` and `ignored_conflict_ids` are `[]` (no `proposal.dismissed` / `conflict.ignored`
  events in these scenarios).
- **Repos:** one per distinct `git.repo_root`: `id = RepoIDForRoot(root)`, `name` = last path element,
  `remote_url` = `https://example.com/acme/<name>.git`, `user_email` = `me@example.com` (what
  `repo.discovered` would carry), `first_seen`/`last_seen` = first/last record in that repo, `ignored: false`.
- `status` is `"open"`; no day is approved in these scenarios.

## How the spool records were built

From the real C0 payloads in `testdata/fixtures/hooks/` (Claude Code 2.1.317): each record starts from a
fixture payload, with `session_id`, `transcript_path`, `scratchpad_dir`, `prompt_id`, `tool_use_id`,
`tool_input` paths, `prompt`, `last_assistant_message` and `cwd` overridden for the scenario, and is then
redacted exactly as PLAN.md §4.3 step 3 describes (free text into `text`, `tool_response` replaced by
`{"_present": true, "_bytes": n}` where `n` is the byte length of the compact JSON value,
non-allowlisted `tool_input` keys listed in `_dropped`, `session_crons` and `background_tasks` reduced to
`{"_count": n}`, `permission_suggestions` dropped). `env` is the allowlisted part of the C0 env
fixture for that mode (`interactive` or print). `git` is what the hook's HEAD walk would report: acme-api
is on `feature/ABC-123`, acme-web on `main`. IDs are ULIDs whose time part equals `received_at`.

## `daymodel.sample.json` is illustrative only

It was produced by a rough approximation of PLAN.md §6.1 (minute resolution, 15-minute cells, no partial
cells, simplified descriptions) so that the UI has realistic shapes to render: lanes, proposals with
evidence, gaps, conflicts and totals. Proposal ids are `p-N` and conflict ids `c-N` placeholders rather
than the deterministic hashes, and `inputs_hash` is a placeholder. **Do not test the engine against it.**
WP C's `expected.json` is the only authority; once it exists, WP E should switch its mocks to it.

## Scenarios

All three are Monday 2026-11-02 in `America/Chicago` (CST, UTC−6, the day after the fall-back
transition). Catalog ids are readable (`cli-acme`, `prj-acme-api`, `prj-acme-web`, `prj-internal`,
`tsk-acme-api-dev`, `tsk-internal-standup`); entries, gap marks and rules use ULIDs.

| Scenario | Exercises |
|---|---|
| `single-repo` | One interactive acme-api session: a turn bridged to the next (5 m 40 s < `idle_threshold`), a `cd` inside a turn (second segment), an internal `SubagentStop` after a `Stop`, an `idle_prompt` notification, a 43-minute idle gap (not bridged), an **interrupted turn with no `Stop`** whose next prompt comes 43 minutes later (hits `max_unattended_turn`), a `PostToolUseFailure`, and an afternoon session. Two commits; a `repo` rule → `prj-acme-api` / `tsk-acme-api-dev`. |
| `two-parallel-repos` | Two interactive sessions at the same time in acme-api and acme-web with interleaved prompts (`parallel_attribution = last_prompt` decides the overlap), then a 1.5-minute headless `-p` session in acme-web (`attended: false`). One commit per repo; one `repo` rule per repo. |
| `meeting-overlap` | Two acme-api sessions plus meetings: an accepted 09:30–10:00 standup with a prompt at 09:40 (`multitasking`), a declined 11:00–12:00 meeting and a transparent all-day event (both excluded), a tentative 15:00–15:30 1:1 with no matching rule (counted, low confidence, `meeting_unmapped`), a user entry 13:00–14:00 that a 13:15 turn overlaps (the entry wins), and a 12:00–12:45 `break` gap mark. A `calendar_title_regex` rule `(?i)standup` → `prj-internal` at a higher priority than the repo rule. |

Rule `match.value` for `kind: "repo"` is the repo id (`RepoIDForRoot(root)`), not the path.

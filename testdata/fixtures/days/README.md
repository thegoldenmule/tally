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
- **WP E** (UI): `expected.json` (the goldens) as MSW mock data. `daymodel.sample.json` of the three C5
  scenarios is the Phase 1 illustration; for every other scenario it is a copy of `expected.json`.

`internal/model/testdata_test.go` checks the format of every scenario (strict decoding into the model
types, valid settings, valid spool records).

## Files in a scenario directory

| File | Contents |
|---|---|
| `scenario.json` | `{"name", "description", "date", "timezone", "settings", "expected"}` (below) |
| `spool/NNN.json` | C1 spool records (`internal/spool`), one per hook event, in time order (`001.json`, `002.json`, …). Each passes `spool.Parse`. |
| `codex/NNN.json` | Optional (the Codex scenarios). One `codex.rollout_seen` event each, as the Codex session-file reader appends it: `{"id", "occurred_at", "source": "rollout", "data": CodexRolloutSeenV1}`, in time order. A Codex-only scenario has no `spool/`. See "How inputs.json is derived from codex/". |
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
godoc): the matching Stop/StopFailure if there is one, otherwise the **earliest** of the session's next
`prompt` interaction, its next `session_end`, its next `idle_prompt` − 60 s and `last_heartbeat_at` + 1 min
(over those that exist after the prompt). Fallback ends remain subject to `max_unattended_turn`. That is why
`interactions` must include every `session_end` and `idle_prompt`.

- **Turn:** one per `UserPromptSubmit`, keyed by `(session_id, prompt_id)`.
  - `prompt_at` = the prompt's `received_at`.
  - `ended_at` / `end_kind` = the first later `Stop` (`"stop"`) or `StopFailure` (`"stop_failure"`) in the
    same session with the same `prompt_id`. Absent for an interrupted turn (Esc emits nothing, C0).
  - `heartbeats` lists activity instants after the prompt through the recorded end of an attended turn longer than `max_unattended_turn`. The engine checks the gaps between them.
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

## How inputs.json is derived from `codex/`

The Codex rules of the turns projection (`internal/projections/turns/codex.go`, docs/CODEX-PLAN.md §3.4), for
well-formed files read in order. `internal/engine/fixturecodex_test.go` (`deriveCodex`) implements them, and
`TestDeriveMatchesFixtures` checks them; `internal/app/daymodel` and `internal/app/compose` check that the real
projectors give the same inputs from the same events. Times are each line's `at`, in `(at, id)` order. A helper line
has `parent_thread_id` (thread source `subagent`).

- **Turn:** one per root-thread `turn_started` with `trigger` `user` or none, keyed by `(root_thread_id, turn_id)`,
  with `agent: "codex"` and `source: "rollout"`. Helper threads never make turns.
  - `prompt_at` = the turn's first `prompt` line, else its `turn_started`.
  - `ended_at` / `end_kind` = its `turn_completed` (`"stop"`) or `turn_aborted` (`"interrupted"`).
  - `heartbeats` lists activity instants after the prompt through the recorded end of an attended turn longer than `max_unattended_turn`. The engine checks the gaps between them.
  - `last_heartbeat_at` = the latest `activity` or helper line of the turn before it ended; `prompt_at` if none. A
    helper line joins the root turn named by its `parent_turn_id` (a helper's `turn_started`), else the root turn
    open at its time.
  - `tool_count` = the turn's `activity` lines with a `cwd` (commands), root and helper; `subagent_count` = the
    helper `session` lines (one per helper thread).
  - `segments`: the first one, at `prompt_at`, is the turn's own `cwd` line when it comes before the turn's first
    root `activity`, else the latest root `session` or `cwd` line before the turn. Each later root command whose
    `cwd` differs starts a new segment at its time. Helper lines never change segments.
  - `attended` = false when the session's `originator` names exec (`codex_exec`); `file_paths` = `[]`.
- **Interactions:** `session_start` (`detail` `"startup"`) at each root `session` line, and one `prompt` per turn at
  `prompt_at` with the first segment's `cwd` and `repo_id`, all with `agent: "codex"`. No `session_end` or
  `idle_prompt`: Codex writes neither.
- **Repos:** every line with a `repo_root` widens that repo's `first_seen`/`last_seen` like a spool record.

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

The scenarios added by WP C (every directory except the three C5 ones) are **generated**, not hand-made:
`go test ./internal/engine -run TestGenerateFixtures -gen-fixtures` rebuilds them from the specs in
`internal/engine/fixturespecs_test.go`. The generator starts each record from a C5 or
`testdata/fixtures/hooks/spool/` record of the same hook event, overrides the same fields as above (plus
the `env` session keys, `pid`/`ppid` and `git`), validates it with `spool.Parse`, derives `inputs.json` with
the rules of the previous section (`internal/engine/derive_test.go`; `TestDeriveMatchesFixtures` checks it
against **every** scenario, the C5 ones included) and writes `scenario.json` with `expected: "pending"`.
`go test ./internal/engine -update` then writes `expected.json` and `daymodel.sample.json`. The generated
scenarios also use acme-docs (`/Users/me/src/acme-docs`, branch `docs/DOC-42`) and a directory outside any
repository, `/Users/me/notes`; their catalog adds `prj-acme-docs` and `tsk-internal-notes`.
`dismissed-ignored-suspended` is the only scenario with non-empty `dismissed_proposal_ids` /
`ignored_conflict_ids`; the generator takes them from a first engine run.

## `daymodel.sample.json` of the C5 scenarios is illustrative only

It was produced by a rough approximation of PLAN.md §6.1 (minute resolution, 15-minute cells, no partial
cells, simplified descriptions) so that the UI has realistic shapes to render: lanes, proposals with
evidence, gaps, conflicts and totals. Proposal ids are `p-N` and conflict ids `c-N` placeholders rather
than the deterministic hashes, and `inputs_hash` is a placeholder. **Do not test the engine against it.**
WP C's `expected.json` is the only authority; once it exists, WP E should switch its mocks to it.

## Scenarios

The three C5 scenarios are Monday 2026-11-02 in `America/Chicago` (CST, UTC−6, the day after the fall-back
transition). Catalog ids are readable (`cli-acme`, `prj-acme-api`, `prj-acme-web`, `prj-internal`,
`tsk-acme-api-dev`, `tsk-internal-standup`); entries, gap marks and rules use ULIDs.

| Scenario | Exercises |
|---|---|
| `single-repo` | One interactive acme-api session: a turn bridged to the next (5 m 40 s < `idle_threshold`), a `cd` inside a turn (second segment), an internal `SubagentStop` after a `Stop`, an `idle_prompt` notification, a 43-minute idle gap (not bridged), an **interrupted turn with no `Stop`** whose next prompt comes 43 minutes later (hits `max_unattended_turn`), a `PostToolUseFailure`, and an afternoon session. Two commits; a `repo` rule → `prj-acme-api` / `tsk-acme-api-dev`. |
| `two-parallel-repos` | Two interactive sessions at the same time in acme-api and acme-web with interleaved prompts (`parallel_attribution = last_prompt` decides the overlap), then a 1.5-minute headless `-p` session in acme-web (`attended: false`). One commit per repo; one `repo` rule per repo. |
| `meeting-overlap` | Two acme-api sessions plus meetings: an accepted 09:30–10:00 standup with a prompt at 09:40 (the meeting wins, no card), a declined 11:00–12:00 meeting and a transparent all-day event (both excluded), a tentative 15:00–15:30 1:1 with no matching rule (counted, low confidence, `meeting_unmapped`), a user entry 13:00–14:00 that a 13:15 turn overlaps (the entry wins), and a 12:00–12:45 `break` gap mark. A `calendar_title_regex` rule `(?i)standup` → `prj-internal` at a higher priority than the repo rule. |

WP C scenarios (`America/Chicago`; settings beyond `timezone` and `identity.emails` in brackets):

| Scenario | Exercises |
|---|---|
| `dst-spring-forward` | Sunday 2026-03-08, a 23-hour day [`grid_minutes` 30, Sunday work hours 00:00–04:00]: a session works across 02:00 CST → 03:00 CDT; the 01:30 CST–03:00 CDT cell is 30 real minutes. |
| `dst-fall-back` | Sunday 2026-11-01, a 25-hour day [Sunday work hours 00:00–04:00]: work across the repeated 01:00–02:00 hour; the 01:45 CDT line is followed by 01:00 CST. |
| `midnight-spanning` | Tuesday 2026-11-03: work from 23:42 the evening before runs past midnight, work from 23:20 runs past the end of the day (its proposal ends exactly at midnight), and an entry of the previous day is in the inputs but not in the model. |
| `missing-stop-fallbacks` | Four interrupted turns, one per turn-close fallback, each the earliest candidate: next prompt, SessionEnd, `idle_prompt` − 60 s, last heartbeat + 1 min. |
| `unattended-cap` | Two turns capped by `max_unattended_turn` (one with a `Stop` 55 minutes after its prompt and a subagent, one interrupted with 35 minutes of heartbeats) and a `StopFailure` turn after a `PostToolUseFailure`. Capped blocks carry the timer marker only. |
| `tentative-not-counted` | [`count_tentative` false] a `STATUS:TENTATIVE` meeting and a tentatively answered one are not counted, so Claude keeps the time; an accepted meeting the user organizes is counted and mapped by a `calendar_organizer` rule, with a prompt during it (the meeting wins, no card). |
| `declined-and-free` | Declined, transparent, cancelled, unanswered (`needs_action`) and all-day meetings during Claude work: none counts, no multitasking. |
| `fragmented-cell` | [`grid_minutes` 30] three sessions in three repos inside one cell; the unmapped acme-docs session wins with 13 of 30 minutes: `fragmented` and `needs_project`, low confidence. |
| `partial-cells` | Off-grid entries (09:07–09:52, 12:05–12:10) and a break 11:20–11:35: proposal edges on entry edges, a too-small partial cell left as a gap, one cell split into two proposal pieces. |
| `parallel-split-even` | The `two-parallel-repos` spool [`parallel_attribution` split_even]: overlaps are shared with weight 0.5. |
| `parallel-longest` | The `two-parallel-repos` spool [`parallel_attribution` longest]: the session with the longer engaged interval wins every overlap. |
| `meeting-claude-over-meeting` | The `meeting-overlap` spool and extras [`meeting_precedence` claude_over_meeting]: Claude wins the overlap and the rest of the standup is kept; the prompt during it raises `multitasking`. |
| `meeting-conflict` | The `meeting-overlap` spool and extras [`meeting_precedence` conflict]: the overlapping cells get no proposal; `multitasking`. |
| `rules-config` | A `dir` rule outside any repository with a `description_template`, a higher-priority `path_glob` rule (billable overridden) over a `repo` rule, a disabled rule, and a `repo` + `branch_regex` tie at the same priority: a configuration error, so `needs_project` whose detail starts with `rule_tie:` and whose candidates are the tied rules. |
| `dismissed-ignored-suspended` | A `system.suspended` interval inside a turn, a dismissed proposal (its time is a gap), and two overlapping entry pairs (`overlap`), one of them ignored. |
| `codex-alone` | Codex only (`codex/`, no `spool/`): a turn with a helper thread (one subagent, its commands as tools and heartbeats) and a command in a subdirectory; a turn moved to acme-web by its own `cwd` line and interrupted (`turn_aborted`, ends like a Stop); a turn after an idle gap that inherits acme-web and has no end; a `codex_exec` session in `/Users/me/notes` (unattended, `needs_project`). |
| `claude-codex-overlap` | A Claude session in acme-api and a Codex session in acme-web at the same time: the attention sweep splits them like two Claude sessions; blocks carry their agent. |
| `client-precedence` | Two minutes of client coding during School drop-off and internal coding during Mastercard DSU, with the default client preference on. The meeting-overlap, meeting-claude-over-meeting, meeting-conflict and codex-meeting scenarios turn that preference off to exercise ordinary meeting precedence. |
| `codex-meeting` | Codex prompts around an accepted standup, one during it: the meeting wins without a card; a `calendar_title_regex` rule maps the standup. |

The Codex scenarios (wp/codex-projections) are generated the same way, from `builder.codex*` calls in the specs.

Rule `match.value` for `kind: "repo"` is the repo id (`RepoIDForRoot(root)`), not the path.

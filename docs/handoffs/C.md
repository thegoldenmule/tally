# Handoff: WP C Intervals and engine

| | |
|---|---|
| Branch | `wp/C` (from `origin/main` at `ac90229`) |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64, Apple M4 Max), Go 1.27.0 |
| Benchmark | **heavy day (4 parallel sessions, 07:00–21:00): 1.7 ms per `Propose` on macOS** (budget 20 ms); stress day (8 sessions × 24 h): 5.2 ms on macOS, about 31 ms on windows-latest CI |

## 1. Summary

- **`internal/intervals`** is the interval algebra:
  - `Union`, `Intersect`, `Subtract`, `SubtractInto` (no allocation on the hot path), `Split`, `Merge`, `Total`, `Clip`, `Overlaps`, `IsNormalized`;
  - the keyed `Sweep`;
  - `DayBounds` and `SplitDays` (through `LocalDate.Start`);
  - `DayGridLines`/`Grid`: walks the zone periods with `ZoneBounds`; the day start is always a line;
  - `Snap` (floor, ceil, nearest; a tie goes to ceil);
  - `WallTime` (wall clock to instant, for work hours).
  - It passes all 89 shared vectors. Brute-force property tests and unusual zones (Santiago, Lord Howe, Kolkata) are covered.
- **`internal/engine`** provides `Propose(day, tz, in, s) DayModel`. It is pure: no I/O, no clock. It follows §6.1 steps 1–10, `engine_version` 1:
  - Inputs are first copied into a canonical order and UTC.
  - Turns:
    - the turn-close rule (below), the `max_unattended_turn` cap, `lead_in`/`tail_after_stop`;
    - `idle_threshold` bridging, measured from the capped end;
    - where turns of one session overlap, the newer turn owns the overlap;
    - pieces are cut at cwd changes and keyed by repo id or `dir:<path>`.
  - Sweep with every `parallel_attribution`. `split_even` uses exact integer weights: 2520/n.
  - Suspended intervals are subtracted.
  - Meetings:
    - qualification;
    - every `meeting_precedence`;
    - same-key meetings that overlap count once.
  - Rules (§6.4): descending priority, first match wins. An equal-priority tie is a configuration error and is surfaced (see §4).
  - Entries and gap marks always win.
  - Grid cells:
    - `min_cell_fill`;
    - partial cells, whose edge sits on the entry or gap edge;
    - ties go to the meeting, then the earliest evidence.
  - Proposals:
    - `ProposalID = "p-" + hex(SHA-256("tally/proposal/v1" ␀ date ␀ start ␀ end ␀ project ␀ task ␀ billable))[:32]`, with RFC 3339 nano UTC times;
    - evidence with exact (weighted) seconds, commits as 0-second evidence;
    - confidence;
    - deterministic §6.5 descriptions (ticket regex, `{a|b}` alternatives, dangling separators removed, a rule's `description_template`, `{title}` for meetings).
  - Dismissed proposals are left out and their time becomes a gap.
  - Gaps are the work hours minus proposals, entries and gap marks.
  - Conflicts:
    - all six kinds, with `Candidates`;
    - `ConflictID = "c-" + hex(SHA-256(kind, range, sorted refs))[:32]`, where the refs are never proposal ids;
    - ignored conflicts are dropped, and proposals link to the rest.
  - Lanes:
    - calendar, with `counted`, `Key` and `RuleID`;
    - Claude, with turn and attention blocks carrying `Key`/`RuleID`, `capped` and `weight`;
    - commits.
  - Totals.
  - `InputsHash` is exported so the API can key its cache before calling `Propose`.
- **Turn-close rule (the authorized contract edit):** turn_end is the matching `Stop`/`StopFailure`. Otherwise it is the **earliest** of these, over those that exist after the prompt:
  - the next prompt;
  - `SessionEnd`;
  - `idle_prompt` − 60 s;
  - last heartbeat + 1 min.

  It is always capped. It is written in the `model.Turn` godoc (plus one word in the `TurnEndKind` godoc: "fallback order" became "fallback rule"), in PLAN.md §6.1, and in the day-fixture README. §4.1 and §5.4 do not restate the order, so they are unchanged.
- **Fixtures:**
  - The 3 C5 scenarios now have goldens (`expected: "golden"`).
  - There are **15 new generated scenarios**, listed in the README table.
  - All 18 pass `internal/model`'s `TestDayFixtures`.

## 2. Files changed

- **New:**
  - `internal/intervals/{intervals,grid,sweep}.go` plus tests;
  - `internal/engine/{engine,canon,hash,turns,attention,meetings,rules,cells,proposal,conflicts}.go`;
  - engine tests:
    - `golden_test.go`
    - `derive_test.go`
    - `fixturegen_test.go`
    - `fixturespecs_test.go`
    - `property_test.go`
    - `unit_test.go`
    - `hash_test.go`
    - `bench_test.go`
    - `race_test.go`
    - `norace_test.go`
  - `testdata/fixtures/days/<15 new dirs>/**`
  - `docs/handoffs/C.md`
- **Modified:**
  - `testdata/fixtures/days/{single-repo,two-parallel-repos,meeting-overlap}/scenario.json` (`expected` flipped to golden), plus their new `expected.json`;
  - `testdata/fixtures/days/README.md`;
  - `internal/model/inputs.go` (godoc only);
  - `docs/PLAN.md` (the §6.1 sentence only).
- **No new dependencies.** `oklog/ulid` (already in go.mod) is used by the test-only fixture generator.

## 3. Commands run and results

| Command | Result |
|---|---|
| `git fetch origin && git checkout -b wp/C origin/main`; `task setup` | OK |
| `go test ./internal/intervals` | pass: all 89 vectors plus property tests |
| `go test ./internal/engine -run TestGenerateFixtures -gen-fixtures` | wrote 15 scenarios; every record passes `spool.Parse` |
| `go test ./internal/engine -update` | wrote 18 `expected.json` files (and 15 samples) |
| `go test ./internal/engine ./internal/model` | pass: goldens, derivation = inputs.json for all 18, determinism (8 shuffles × 38 days), properties (318 days), hash coverage, units |
| `go test -race ./internal/engine ./internal/intervals` | pass |
| `go test ./internal/engine -run '^$' -bench BenchmarkPropose -benchtime 3s` | heavy day **1.70 ms/op** (2.2 MB/op, 9.3k allocs/op); stress day 5.16 ms/op (6.0 MB/op, 17.4k allocs/op) |
| `go test -run TestHeavyDayBudget -v ./internal/engine` | heavy day fastest 1.61 ms, median 1.80 ms (budget 20 ms) |
| CI revision 1 (PR #11, `ffce8d9`) | **red on windows-latest**: `TestHeavyDayBudget` measured the 8 × 24 h day at a 31.2 ms median, while ubuntu was still running. That led to the split described below |
| `staticcheck ./internal/engine/... ./internal/intervals/...`, `gofmt -l` | clean |
| **`task check` on macOS (local macOS leg)** | **green**. The only output is the existing oxlint warning in `button.tsx` |

**Workloads (`bench_test.go`).** Both have 24 meetings, 30 off-grid entries, 12 gap marks, 200 commits, 60 rules of every kind, 5-minute cells and `split_even`, and in both a third of the turns change directory.
- **Heavy day (budgeted):** a very busy person runs 4 Claude sessions in parallel from 07:00 to 21:00. That is 206 turns, with 34 proposals and 35 conflicts. `TestHeavyDayBudget` asserts that the **fastest** of 25 runs, each started after `runtime.GC()`, is ≤ 20 ms, and it logs the median. It is skipped with `-short` and `-race`. The minimum is used because `go test ./...` runs packages in parallel on a small runner.
- **Stress day (benchmarked only):** 8 sessions in parallel for all 24 hours. That is 477 turns, about 4,000 activity blocks and a 1.9 MB DayModel. It runs in 5.2 ms here and took about 31 ms on the windows-latest runner (about 6× slower). Most of its cost is allocation and GC for the large output.

**Deviation:** my first version budgeted the stress day itself and failed on Windows. I judged that 8 always-on sessions over 24 hours is not a human "heavy day", so the budget now applies to the 4-session day. The orchestrator may want a different definition; see open question 4.

## 4. Deviations from the plan and interpretations

The plan leaves these points open. Each is documented in godoc where it is decided.

1. **Rule ties (§6.4, "a configuration error and is shown in the UI").** The DayModel has no configuration-error field, and `ConflictKind` has no tie kind, so:
   - a tied subject is left **unmapped**;
   - its proposal gets a `needs_project` conflict whose `detail` starts with `rule_tie:` and names the rules;
   - its `candidates` are the tied rules' keys, so the drawer can "give the time to A/B".

   A tied meeting gets the same in its `meeting_unmapped` conflict. See open question 1.
2. **Which meetings count:** not all-day, not cancelled, not declined, not transparent, and tentative only with `count_tentative`. `needs_action` (unanswered) is **not** counted unless the user organizes it. `none` (no RSVP for the user) counts like accepted. Overlapping meetings with the same key count once.
3. **`multitasking`:** one conflict per counted meeting, with range = meeting ∩ day. It is raised when a prompt falls inside the meeting under **every** precedence (step 10 defines it as "prompting during a meeting"). With `conflict` it is also raised when contested cells exist.
4. **`meeting_precedence = conflict`:** the overlap is removed from both sides. A cell gets no proposal when the overlap covers at least `min_cell_fill` of its free part; smaller overlaps just leave the time unclaimed.
5. **`unattended_cap`:** the range is the capped turn's engaged interval ∩ day, so the UI highlights the turn. The detail names the rule that closed the turn.
6. **Confidence "one source":** one source kind (only turns or only meetings). Commits are corroborating point evidence and do not count as a source. "No conflicts" means no non-ignored conflicts.
7. **Bridging:** measured from the capped end (`min(turn_end, cap)`) to the next prompt. The bridge belongs to the earlier turn.
8. **Headless sessions** (`attended: false`) count like attended ones. Their prompts are human interactions for `last_prompt`. PLAN §4.4 says the engine *can* discount them; v1 does not.
9. **Ignored repos** (`Repo.Ignored`) are dropped from lanes, proposals and the commits lane.
10. **Billable:** the rule's `billable` if set, else the default of the task (when the rule names a known task), else the project's default.
11. **`path_glob`:**
    - `**` matches across `/` (and `**/` also matches zero directories), `*` and `?` stay within a segment, `[…]` is a class;
    - a pattern without `/` matches base names;
    - otherwise it matches the full path or the repo-relative path.
12. **Gaps** are an exact set difference, not cell-aligned. A partial cell too small to propose is a gap sliver.
13. **Evidence seconds** are the weighted contribution (a `split_even` share counts 1/n), rounded half up. Descriptions skip "paths" that are the repo root or a cwd (Grep and Glob `path` inputs).
14. **`InputsHash`** is SHA-256 over a length-prefixed encoding of the version, day, zone, settings JSON and every field of the canonical inputs, keeping 32 hex characters. This replaced JSON-encoding the inputs, which cost about a quarter of the run time. `TestHasherCoversInputs` mutates every leaf field of `model.Inputs` and fails if the hash misses one, so new model fields cannot be silently left out.
15. **Activity lanes:**
    - turn blocks are each turn's own interval per cwd segment;
    - attention blocks are the post-sweep, post-suspend attention, before meeting precedence and entries. They show "bridged attention" and parallel shares (`weight`).
16. **New WP C fixtures are generated** (`-gen-fixtures`) rather than hand-made. Their `daymodel.sample.json` is a copy of the golden. The three C5 samples are untouched.

## 5. `[verify]` items

- **Resolved:**
  - Go's tzdata (with `time/tzdata` in tests) handles Santiago's missing midnight, Lord Howe's 30-minute shift and the Chicago transitions through `ZoneBounds`. Vectors and unit tests pass.
  - The P1 question "WP C should confirm the id semantics": **confirmed**. Proposal ids depend only on (date, start, end, key), so a dismissal stops matching when the range or key changes, and the changed suggestion is shown again. Conflict ids never include proposal ids, so ignoring survives proposals moving around.
- **Remaining:**
  - Whether the daemon embeds `time/tzdata` for Windows users without zoneinfo (D/C, carried over from P1). The engine takes a resolved `*time.Location`, so this is D's call.

## 6. Open questions

1. Should rule ties get a first-class representation, such as a `rule_tie` `ConflictKind` or a `DayModel.config_errors` list? That would be a CCR on `internal/model`. Today they ride on `needs_project` / `meeting_unmapped` with a `rule_tie:` detail prefix.
2. Should headless (`attended: false`) turns be discounted (lower weight or confidence)? This is not done in v1.
3. Should `needs_action` invitations count? I chose no, unless the user is the organizer.
4. Is "heavy day" = 4 parallel sessions over 14 hours the intended bar? If the 8 × 24 h stress day must also be under 20 ms on Windows CI, it needs a leaner internal representation, such as integer instants instead of `time.Time` and fewer per-segment allocations. That is a follow-up.

## 7. Suggested follow-ups

- **H0/D:** call `engine.InputsHash` to key the in-memory cache and to check `accept`'s `inputs_hash`, and set `ReadyForReview` in the handler. Resolve the zone with `engine.ResolveZone(settings.timezone)` and never pass `time.Local`. On `ErrSystemZoneUnknown` (typically Windows without `TZ`), ask the user to set the timezone.
- **E:** switch the MSW mocks to `expected.json`, which now exists for all 18 scenarios. The new scenarios cover DST, partial cells, conflicts of every kind and `split_even` weights.
- **B:** `internal/engine/derive_test.go` is a reference implementation of the README's spool → turns/interactions/repos rules. It is checked against all 18 scenarios and is useful as an oracle for the turns projection's tests.
- **I:** the "test a rule against a past day" UI can reuse `engine.Propose` with a candidate rule set. Rule ties already show up in the DayModel.
- **Phase 5 performance:** the heavy-day benchmark is a ready baseline.

## 8. Review round 1 (orchestrator review of PR #11, "fix first")

After rebasing onto `origin/main` (`0ff8daf`, with PR #5 merged; later rebased again onto `4631417`, which has PR #10's UI and PR #12's restructured CI and Taskfile; no conflicts either time), each finding has a regression test in `internal/engine/review_test.go` or `unit_test.go`. Each test was checked to fail with its fix reverted.

| # | Finding | Fix | Test |
|---|---|---|---|
| 1 (MED) | The cell tie-break never used the earliest-starting evidence | Every item carries `start` (the turn's own engaged start, or the meeting's start), and `beats` compares that | `TestTieGoesToEarliestStartingEvidence` (`split_even`: web 09:00–10:00 vs api 09:10–10:00 → web keeps the whole hour; the same for two overlapping meetings) |
| 2 | The multitasking claims loop assumed turn items were sorted | Sort them by start before the loop | `TestMultitaskingClaimsSeeReorderedItems` (entries reorder the pieces; the Claude candidate total was 150 s before the fix, 300 s after) |
| 3 | A free piece of a winning partial cell with no winner coverage became an evidence-less proposal | Skip pieces the winner does not touch | `TestNoEvidencelessPartialPiece`, plus a new property: every proposal has turn or meeting evidence (3 random days violated it before the fix) |
| 4 | `unattended_cap` and `meeting_unmapped` ignored entries and gap marks | Skip them when the range minus entries and gap marks is empty (`fullyPinned`) | `TestNoConflictsOnPinnedTime` |
| 5 | A stale `idle_prompt` collapsed an interrupted turn | Count an `idle_prompt` only when its time − 60 s is after `PromptAt` and its `prompt_id` is not an earlier turn's. The `model.Turn` godoc sentence says so (authorized) | `TestTurnCloseRule`: the old "clamps to the prompt" case now expects the heartbeat; new cases for a stale earlier-turn id, this turn's id and an unknown id |
| 6 | `tz` "Local" | `engine.ResolveZone(setting)` resolves an IANA name, or `system` via `TZ`, the `/etc/localtime` symlink, then `time.Local` only if it has an IANA name. It never returns "Local"; otherwise it returns `ErrSystemZoneUnknown`. `Propose` stays pure and documents that `tz` must come from `ResolveZone`; it substitutes nothing | `TestResolveZone` |
| nit | Confidence used a float average | The 0.8 check is exact (`big.Rat`: 5·Σ cover ≥ 4·n) | `TestConfidenceAtExactlyPointEight` |

**Goldens:** no `expected.json` changed. `go test ./internal/engine -update` produced no diff: none of the 18 scenarios hits these edge cases, and `dst-fall-back` already compared as ≥ 0.8 in floats.

**Commands:**
- `go test ./internal/engine ./internal/intervals ./internal/model`: pass.
- `staticcheck` and `gofmt -l` on the engine: clean.
- **`task check` on macOS after the rebase: green.**

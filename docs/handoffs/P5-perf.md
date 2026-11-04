# Handoff: WP P5-perf, Phase 5 performance

| | |
|---|---|
| Branch | `wp/P5-perf`, from `origin/main` at `1714855`, `origin/main` merged in (K1's `00007_f_allow_private`, then P5-life, P5-fuzz, CI2 and WP L); no migration conflicts, 00008 is the highest |
| Date | 2026-11-03 |
| Machine | Apple M4 Max (16 cores), 64 GB, macOS 26.3 (Darwin 25.3.0 arm64), internal SSD, Go 1.27.0 |
| Status | Done: every target met |

## 1. Summary

**Generator** (`internal/app/perf`, hidden `tally dev gen-year`). A deterministic synthetic year (same options → same events, ids, blob ids and recorded_at), written through the real store APIs (`store.Commander`; never raw SQL). Hook events are built as spool records and stored like the ingester stores them: `claude.Normalize`, each text field and the redacted payload as blobs, event id = spool id. Defaults (seed 1, 2026-01-01, 365 days, America/New_York) give **607,807 events, 1.6 GB**:

- Claude: Mon–Fri about 8 h of work across 4 repos (1–3 sessions in parallel, sessions of 1–4 h with SessionStart/SessionEnd), turns of 4–40 tool calls 4–21 s apart, subagents, permission and idle notifications, compactions, interrupted turns, cwd changes, ticket branches; 10 holidays, two weeks off in August, a light weekend session on ~10 % of weekends, one crunch day (2026-10-14: 4 sessions 07:00–21:30, 9,466 hook events).
- One ICS calendar: daily standup, weekly team sync and 1:1, 1–3 ad-hoc meetings (tentative, declined, transparent, all-day), synced a week ahead, some moved the day before or removed.
- Git commits at turn ends, entries accepted at the end of 88 % of workdays (resizes, deletes, lunch gap marks, dismissals, ignored conflicts), approval the next morning (3 % reopened and fixed), nightly and lunch suspends, settings/catalog/rule edits during the year.
- `tally dev gen-year --data-dir <new dir> [--seed --days --from --zone --spool N]` refuses an existing database and never defaults to the real data dir; `--spool N` leaves N further hook records in `spool/incoming` for the ingester. It writes the report as `gen-year.json` (`perf.ReportFile`), the one marker both it and `task perf` use.
- Short ranges work: the mid-year day falls back to the nearest other active day, then the busiest, then the middle day (`--days 7` tested).

**Performance run** (`task perf` = `TALLY_PERF=1 go test ./internal/app/perf -run '^TestYear$'`; skipped in `go test ./...`). Generates the year (or reuses `TALLY_PERF_DIR` when it holds `tally.db` with a matching `gen-year.json`; a `tally.db` without a matching marker is never deleted: the run stops and asks for it to be removed by hand), then measures over real HTTP (`api.New` with the daemon's `days`/`catalog` wiring and a `daymodel.Builder` on the read pool): GET day cold (fresh store + builder per request) and warm (engine runs / engine cached) on the mid-year and busiest day, GET week cold and warm, the full rebuild of all 11 projections, 20k spool records through the real ingester (`IngestOnce`) on a copy of the year, and RSS. It prints the table below and fails on a missed target. `TALLY_PERF_PROFILE=<dir>` writes CPU/heap pprof files; `TALLY_PERF_ONLY=daemon,day,week,memory,rebuild,ingest` runs only some parts; `TALLY_PERF_DAYS` shortens the year. `TestGenerateDeterministic` (two workdays, generated twice, ~1 s) runs in normal `go test`; there is no CI perf smoke (a meaningful one would add well over 10 s).

**Hotspots found and fixed** (measured with pprof and per-projector / per-statement timers; macOS CPU profiles misattribute much of the time to `pthread_cond_signal`, so the timers decided):

1. **Every sqlc call prepared its statement again.** With the pure-Go SQLite, preparing costs ~25 µs of a 30 µs upsert-and-get (5× the execution). `internal/store/stmtcache.go`: one prepared statement per SQL text on the writer pool, bound into each transaction with `Tx.StmtContext` (the single writer connection is held by a transaction, so a text first seen inside one is prepared on the transaction and its pool statement right after it ends). `Tx.DB()` and the store's own queries use it; projectors get it with the new `projections.Queries(ctx, tx)` (the store passes it in ctx with `projections.WithQueries`; without it, `db.New(tx)` as before). Rebuild 88 → 43 s.
2. **The turns projector was quadratic in a turn's length**: every fact re-read all facts of its turn. A Stop or heartbeat that sorts after every fact of its turn (by `(at, event id)`, checked with `LastTurnFact`) now updates the row with the same rules (`appended`); anything else (prompts, transcripts, out-of-order facts, backfilled turns) recomputes as before. `TestIncrementalEqualsRecompute` compares both paths (the full recompute through an unexported `Projector.recomputeOnly` option, no package global) on 40 random seeds (shuffled neighbours, equal times, cwd changes, events after Stop); the existing 720-permutation order test still passes.
3. **Each claude.hook event was decoded by four projectors**; `pjutil.Decode` now remembers the last decoded claude.hook envelope (same envelope = same data buffer).
4. **Claude integration projector** (WP A's, outside my paths, a measured hotspot): its own `events.Decode` and an unprepared upsert per hook event were 15.8 s of a 42 s rebuild; two lines switch it to `pjutil.Decode` and `projections.Queries` (2.3 s).
5. Migration **`00008_p5perf_prompt_fact_indexes`**: `turn_facts_kind_at` and `turn_facts_prompt` (only prompt lookups use them) become partial indexes over prompt facts (`UserPromptSubmit`, `transcript.prompt`), so heartbeat inserts maintain two B-trees less; the turns projector uses the new `ListPromptFactsNear` / `ListPromptSessions` (same results: a session without a prompt fact for an id has no turn of it). The incremental turn update writes only the changed columns (`UpdateTurnProgress`), and a hook event updates its repo in one upsert (`TouchRepo`, the same min/max/fill rules in SQL).

Day and week loads were already far inside their budgets (the engine and the read queries take a few ms); nothing in daymodel or the engine needed changing, so engine vectors and goldens are untouched.

## 2. Results

Same data set for both columns: seed 1, 607,807 events (603,445 claude.hook in 23,543 turns and 1,876 sessions), 1.6 GB, generated identically by the base and the branch code. **Before** = `origin/main` store, projections and integration projector (`d260ed4`) built with this branch's `internal/app/perf`; **after** = this branch. One run each on the machine above, nothing else heavy running. `task perf` prints this table.

| Measurement | Target | Before | After | Met |
|---|---|---|---|---|
| GET /api/days mid-year (2026-07-08, 2,695 hook events), cold | p95 ≤ 150 ms | p95 4.3 ms | **p95 4.0 ms** | yes |
| GET /api/days mid-year, warm (engine runs) | p95 ≤ 150 ms | p95 3.7 ms | **p95 3.3 ms** | yes |
| GET /api/days mid-year, warm (engine cached) | p95 ≤ 150 ms | p95 2.2 ms | **p95 2.2 ms** | yes |
| GET /api/days busiest (2026-10-14, 9,466 hook events), cold | p95 ≤ 150 ms | p95 8.9 ms | **p95 8.3 ms** | yes |
| GET /api/days busiest, warm (engine runs) | p95 ≤ 150 ms | p95 8.5 ms | **p95 8.3 ms** | yes |
| GET /api/days busiest, warm (engine cached) | p95 ≤ 150 ms | p95 4.4 ms | **p95 4.7 ms** | yes |
| GET /api/weeks mid-year (2026-W28), cold | ≤ 500 ms | p95 16.0 ms | **p95 16.1 ms** | yes |
| GET /api/weeks mid-year, warm | ≤ 500 ms | p95 15.9 ms | **p95 15.2 ms** | yes |
| GET /api/weeks busiest (2026-W42), cold | ≤ 500 ms | p95 20.3 ms | **p95 19.8 ms** | yes |
| GET /api/weeks busiest, warm | ≤ 500 ms | p95 20.4 ms | **p95 19.7 ms** | yes |
| Full rebuild, 11 projections | ≤ 60 s | **98.5 s (missed)** | **27.0 s** (22.5k events/s) | yes |
| Ingest, 20k spool records → store (real ingester, batch 64) | ≥ 2,000 events/s | 3,162 events/s | **6,069 events/s** | yes |
| Generation, 607,807 events through store.Command (batch 500) | (none) | 2 m 29 s, 4,071 events/s | 1 m 04 s, 9,468 events/s | |
| Daemon RSS: the composed daemon (all services) on a copy of the year | note | | 46 MB once started, **66 MB** after serving 14 days (process before start: 37 MB) | |
| RSS of the perf test process after all day/week loads | note | 74 MB | 72 MB | |

Day loads were never the problem: about 3–8 ms, of which the engine is ~1–4 ms and JSON/HTTP the rest. The rebuild was. Rebuilding one projector at a time on the base code (an earlier 525k-event calibration of the year): turns 43 s, sessions 15.9 s, repos 13.8 s, every other projector ~0.8 s (reading the log); the Claude integration projector still took 15.8 s of a 42 s full rebuild after fix 1. In the final full rebuild: turns 12.7 s, sessions 6.8 s, repos ~3 s, integration 2.3 s, reading the log 0.9 s.

## 3. Files changed

- **New:** `internal/app/perf/{gen,day,calendar,sim}.go` + `gen_test.go`, `perf_test.go`, `host_test.go`, `daemon_test.go`; `cmd/dev.go`, `cmd/devGenYear.go` (cobra-cli); `internal/store/stmtcache.go` + `stmtcache_test.go`; `internal/store/queries/p5perf.sql` + generated `internal/store/db/p5perf.sql.go`; `internal/store/migrations/00008_p5perf_prompt_fact_indexes.sql` (goose create + fix); `internal/projections/turns/incremental_test.go`; this file.
- **Modified:** `internal/store/sqlite.go` (statement cache wiring); `internal/projections/framework.go` (`Queries`, `WithQueries`); `internal/projections/pjutil/pjutil.go` (decode memo); `internal/projections/{catalog,days,entries,repos,rules,sessions,settings,turns}` (`projections.Queries`; turns incremental path and prompt queries; repos `TouchRepo`); `internal/claudeplugin/integrationproj/integrationproj.go` (2 lines, see §5); `Taskfile.yml` (`task perf` only); `internal/store/queries/k.sql` (the two queries the turns projector no longer uses removed, `sqlc generate`).
- No new dependencies. No contract, API, UI, engine or daymodel changes.

## 4. Commands run (local macOS leg)

| Command | Result |
|---|---|
| `go test ./internal/app/perf -run TestGenerateDeterministic` | pass (~1 s; runs in `go test ./...`) |
| `go test ./internal/projections/... ./internal/store/... ./internal/app/... ./internal/sources/... ./internal/claudeplugin/... ./internal/engine/...` | pass (incl. engine vectors and goldens, the 18-scenario byte-for-byte `TestDaemonServesScenarioDays`, `TestScenariosFromProjections`, B's replay == incremental property test, the 720-permutation turn order test, new `TestIncrementalEqualsRecompute` and `TestStatementCache`) |
| `task perf` (with `TALLY_PERF_DIR`, year reused) | **pass**, table above |
| base code `perf.test` (same year, regenerated by the base code) | rebuild 98.5 s: **fails** the 60 s target; everything else passes |
| `goose -dir internal/store/migrations create p5perf_prompt_fact_indexes sql`, `goose fix`, `sqlc generate` | 00008 created; generated code committed |
| `task check` (after merging `origin/main` with CI2) | **green** (gen:check no diff, lint clean apart from the existing oxlint warnings, Go tests, 306 Vitest tests) |
| `task vet:cross` | clean (linux, windows, darwin) |
| composed daemon on the year (in `TestYear`, part `daemon`) | ready, 66 MB RSS after 14 day loads, stopped |
| `tally dev gen-year --days 7` into a new dir, then again into the same dir | 16,372 events, mid day 2026-01-04; the second run refuses the existing database |
| `TALLY_PERF_DAYS=7 TALLY_PERF_ONLY=day,week` on that dir | reused it (shared marker), pass |
| `TestYear` with `TALLY_PERF_DIR` holding an unmarked `tally.db` | stops with the remove-it-by-hand message; the file is untouched |

## 5. Deviations and decisions

- The real `tally daemon` binary was not run on the year: the sandbox refuses a scratch `HOME`, which the safety rules require. The RSS comes from the composed daemon run in process (`app.RunDaemon` with `compose.Options.Wire`, every service, the plugin faked, Claude isolated) on a copy of the year.
- **Edited outside my paths:** `internal/claudeplugin/integrationproj/integrationproj.go` (WP A), two lines, because it was the largest single rebuild hotspot (15.8 s of 42 s). Behaviour is identical (`pjutil.Decode` wraps errors as skips exactly as before).
- Calendar and commits projectors still prepare per call (calendar is K1's; both see few events: 30 ms and 56 ms of a rebuild).
- "Cold" day load = a freshly opened store (empty SQLite page cache) and an empty DayModel cache, i.e. the first request after a daemon start; the OS file cache stays warm (purging it needs root). "Warm, engine runs" uses a new Builder per request, so every request reads the projections and runs the engine.
- The decode memo is a single global entry behind a mutex, keyed by the envelope's id, seq, type version and data buffer; callers must not modify slices inside a decoded claude.hook (none of the four do).
- The K queries `ListTurnFactsOfKindNear` / `ListSessionsWithPromptID` were removed from `k.sql` (unused after the switch to the partial-index queries).

## 6. [verify] items

- Resolved: all §15.3 Phase 5 item 5 targets on macOS (table above).
- Remaining: the same run on Windows and Linux hardware (CI runs only the 1 s generator test); a cold-OS-cache day load.

## 7. Open questions

1. Should the read pool also use prepared statements (day loads would drop a few ms; not needed for the budget)?
2. Should calendar (K1) and commits (K) projectors switch to `projections.Queries` for consistency?

## 8. Suggested follow-ups

- Run `task perf` on a Windows laptop before v0.1.0; the pure-Go SQLite is slower there.
- `sessions` (6.8 s) is now the second-largest projector cost: a single SQL upsert like `TouchRepo` would save ~2 s.

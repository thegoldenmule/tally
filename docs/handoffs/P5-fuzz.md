# Handoff: WP P5-fuzz, parser fuzzing (Phase 5)

Branch `wp/P5-fuzz` from `origin/main`. Local OS macOS (Darwin 25.3.0 arm64).

## 1. Summary

Go native fuzz targets for the five parsers. In a normal `go test` each runs only its seeds (fixtures plus hand-written adversarial inputs added with `f.Add`, plus any committed crasher under the package's `testdata/fuzz/<FuzzName>/`; Go only reads corpora from the package directory, not the repo-root `testdata/`). CI is unchanged. `task fuzz` (FUZZTIME, default 60s) runs all five locally.

| Target | Fuzzer | Run time | Result |
|---|---|---|---|
| Spool record parse | `spool.FuzzParse` | 3m, 13.3M execs | clean |
| ICS + RRULE expansion | `calendar.FuzzExpand` | 10m (first run crashed at 6m43s; 10m rerun after the fix, 2.7M execs) | 1 crasher, fixed |
| Transcript parser | `claude.FuzzTranscriptParse` | 3m, 969k execs | clean |
| git log parser | `git_test.FuzzParseLog` | 3m, 2.3M execs | clean |
| Hook payload to spool record | `hook.FuzzHookRun` | 3m, 137k execs | clean |

Properties checked:
- FuzzParse: no panic; an accepted record passes Validate and Header; marshal, Parse, marshal is byte-stable.
- FuzzExpand: no panic; 8 s hang watchdog; every returned occurrence starts inside the window. Seeds cover Google/Outlook ICS, SECONDLY with huge INTERVAL, COUNT=MaxInt64, impossible BYMONTHDAY, BYWEEKNO/BYYEARDAY/BYSETPOS combos, UNTIL in year 1, garbage EXDATE, VTIMEZONE garbage, unknown TZID, RECURRENCE-ID overrides, deep line folding.
- FuzzTranscriptParse: no panic; consumed bytes within input and ending on a newline; a secret planted in `message.content` never appears in any event; seeds include a 100k-deep nested skipped line, partial last line, api-request lines.
- FuzzParseLog: no panic; every commit has a 40/64-hex sha and non-nil FilesChanged; malformed counted.
- FuzzHookRun: Run (which recovers panics into errors, so the test fails on any "panic" error) over every hook fixture; payload is valid JSON; planted free text never stays under a free-text payload key; a written record that fails spool.Parse must have been reported as an error.

## 2. Files changed

- `internal/spool/record_fuzz_test.go`, `internal/sources/calendar/expand_fuzz_test.go`, `internal/sources/claude/transcript_fuzz_test.go`, `internal/sources/git/parselog_fuzz_test.go`, `internal/hook/hook_fuzz_test.go`
- `internal/sources/calendar/recur.go` (fix below)
- `internal/sources/calendar/testdata/fuzz/FuzzExpand/72dcad394990e8b9` (regression seed)
- `Taskfile.yml` (`fuzz` task only), `docs/handoffs/P5-fuzz.md`

## 3. Commands run

- Each fuzzer as in the table (`go test <pkg> -run '^$' -fuzz '^<Name>$' -fuzztime <t> -parallel 2`).
- `task fuzz FUZZTIME=2s`: all five pass.
- `task check` on macOS: see PR testing section (green).

## 4. Findings and fixes

- **Crash (calendar):** `RRULE:FREQ=MONTHLY;BYDAY=8FR` (invalid ordinal that rrule-go v1.8.2 accepts) panics in `iterInfo.rebuild` (index out of range) while iterating. Any feed event with such a rule would have crashed the poller goroutine and so the daemon. Fix: the iteration moved into `iterateRule` in `recur.go`, which recovers the panic and reports failure; the rule then counts as broken, so the event still yields its base instance (same behaviour as a rule that fails to parse). Crasher committed as a regression seed.
- No hangs or unbounded memory found: RRULE expansion was already capped (`maxExpand`, `maxIterations`). Fuzz throughput showed periodic 0/sec stalls in the ICS and transcript runs; these are the fuzz engine's coordinator pauses (no hang reports, watchdog never tripped).
- Hook: Run never writes stdout (no stdout reference in package hook), so there is no stdout assertion in the fuzzer.

## 5. [verify] items

Resolved: parser robustness items of PLAN §15.3 Phase 5 item 6. Remaining: none.

## 6. Open questions

None.

## 7. Suggested follow-ups

- Consider reporting the BYDAY ordinal panic upstream to rrule-go, or validating BYDAY ordinals before `NewRRule`.
- Run `task fuzz FUZZTIME=10m` periodically (not in CI).
- Deviation: the brief says seed corpora in `testdata/fuzz/`; Go requires them in the package directory, and seeds come from `f.Add` over the repo fixtures instead of copies.

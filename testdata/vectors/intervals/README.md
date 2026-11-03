# Shared interval vectors (contract C5)

These files are the test vectors for the interval algebra. `internal/intervals` (Go, WP C) and
`ui/src/lib/intervals.ts` (TypeScript, WP E) must both pass every case (PLAN.md §6, §8.2). They are a
contract: change them only through the orchestrator (PLAN.md §15.4).

## File format

Each `*.json` file is one JSON object:

```json
{
  "format": 1,
  "description": "what the file covers",
  "cases": [
    { "name": "unique within the file", "op": "union", "args": { "a": [] }, "want": [] }
  ]
}
```

- `format` is always `1`. A runner must fail on any other value.
- `name` is unique within its file. Use `<file>/<name>` as the test name.
- `op` is one of the operations below. A runner must fail on an unknown `op` (no silent skips).
- `args` holds the named arguments of the operation; `want` is the exact expected result.
- Compare results by value after decoding. For interval lists and instant lists the order is significant.

| File | Ops |
|---|---|
| `union.json` | `union` |
| `intersect.json` | `intersect` |
| `subtract.json` | `subtract` |
| `split.json` | `split` |
| `merge.json` | `merge` |
| `snap.json` | `snap` |
| `grid.json` | `grid` |
| `days.json` | `day_bounds`, `split_days` |
| `sweep.json` | `sweep` |
| `dst.json` | mixed ops on DST days and unusual offsets |

## Value types

- **Instant:** an RFC 3339 UTC string with a `Z` suffix and whole seconds, for example
  `"2026-11-02T15:00:00Z"`. Go: `time.Parse(time.RFC3339, s)`; TS: `new Date(s)` / `Date.parse(s)`.
  Results are always written in this exact form (UTC, `Z`, no fractional seconds).
- **Interval:** a two-element array `[start, end]` of instants, half-open `[start, end)`. An interval
  with `start >= end` is empty.
- **Interval list:** an array of intervals. In `want` an interval list is always **normalized**: sorted
  by start, non-overlapping, non-touching (no `a.end == b.start`), with empty intervals dropped. The only
  exception is `split`/`split_days`, whose pieces touch by design.
- **Duration:** a Go-style duration string made of one or more `<integer><unit>` parts with units `h`,
  `m`, `s`, for example `"10m"`, `"1h30m"`, `"0s"`. Go: `time.ParseDuration`.
- **Time zone (`tz`):** an IANA name (`America/Chicago`, `America/Santiago`, `Asia/Kolkata`, `Australia/Lord_Howe`, `UTC`).
  TS runners use `@date-fns/tz` (`TZDate`); Go runners use `time.LoadLocation`.
- **Date:** `"YYYY-MM-DD"`, a local calendar day (`model.LocalDate`).

## Operations

Inputs that are interval lists are **not** assumed normalized: every operation normalizes its list
inputs first (except `split`, which takes a single interval).

| Op | Args | Want | Definition |
|---|---|---|---|
| `union` | `a: Interval[]` | `Interval[]` | Normalize `a`: drop empty intervals, sort, merge intervals that overlap **or touch**. |
| `intersect` | `a, b: Interval[]` | `Interval[]` | The instants in both `a` and `b`, normalized. Touching intervals do not intersect. |
| `subtract` | `a, b: Interval[]` | `Interval[]` | The instants in `a` and not in `b`, normalized. |
| `split` | `interval: Interval`, `at: Instant[]` | `Interval[]` | Cut `interval` at every distinct instant strictly inside it (`start < t < end`). Instants on the edges, outside, or repeated are ignored. Pieces are in order and are **not** coalesced. |
| `merge` | `a: Interval[]`, `max_gap: Duration` | `Interval[]` | `union(a)`, then join neighbours whose gap (`next.start − prev.end`) is `<= max_gap`, left to right (the gap is measured from the already merged end). This is `idle_threshold` bridging. `"0s"` joins only touching intervals, which union already does. |
| `snap` | `t: Instant`, `tz`, `grid_minutes: int`, `mode: "floor" \| "ceil" \| "nearest"` | `Instant` | `floor`: the latest grid line `<= t`. `ceil`: the earliest grid line `>= t`. `nearest`: whichever of floor/ceil is closer to `t` in absolute (UTC) time; **a tie goes to the later line** (ceil). If `t` is on a line, every mode returns `t`. |
| `grid` | `tz`, `grid_minutes: int`, `window: Interval` | `Instant[]` | Every grid line `g` with `window.start <= g < window.end`, ascending. |
| `day_bounds` | `date`, `tz` | `Interval` | `[start of date, start of the next date)` as UTC instants. 23 or 25 hours long on DST days (23.5/24.5 in Lord Howe). |
| `split_days` | `interval: Interval`, `tz` | `Interval[]` | `split(interval, every local day start strictly inside it)`. An interval ending or starting exactly at midnight is not split. |
| `sweep` | `sets: [{key: string, intervals: Interval[]}]` | `[{start, end, keys: string[]}]` | Sets with the same `key` are unioned. Cut the timeline at every interval edge; for each piece compute the set of keys active over the whole piece; drop pieces with no active key; merge consecutive pieces that touch and have an identical key set. `keys` is sorted ascending (byte order). Output is ascending by `start`. |

### Grid lines

A **grid line** is a local wall-clock time whose minutes since local midnight are a multiple of
`grid_minutes` (`0, g, 2g, …, < 1440`), on each local calendar day, mapped to UTC instants:

- A wall time that does not exist (inside a spring-forward gap) yields **no** line.
- A wall time that occurs twice (inside a fall-back overlap) yields **two** lines, one per occurrence.
- The **start of each local day** (the first instant whose local date is that day; in `America/Santiago` on
  2026-09-06 that is 01:00, because the DST jump skips midnight) is always a line,
  even in a zone where 00:00 itself is skipped. None of the current vectors exercise that last rule.

So on America/Chicago 2026-03-08 the hourly lines are 00:00 CST, 01:00 CST, 03:00 CDT, …; on
2026-11-01 they are 00:00 CDT, 01:00 CDT, 01:00 CST, 02:00 CST, …. In `Asia/Kolkata` (UTC+05:30) the
hourly lines fall on `HH:30:00Z`.

## Provenance

The `want` values were computed by a throwaway Python reference implementation (zoneinfo, tzdata
2025-era) and the DST cases were also checked by hand; many cases additionally assert a hand-written
expected value in the generator. The generator is not committed: edit the JSON directly and keep it
normalized by these rules.

# WP CI2 handoff: PR CI back to about two minutes

## 1. Summary
The slowest PR job went from 4 m 31 s (ui) to about 2 m 0 s - 2 m 20 s (Windows Go tests, e2e shard 2). No test was dropped, skipped or weakened, and `retries` is unchanged.

- `ui` job split: `ui` (unit tests only) plus `e2e (1/2)` and `e2e (2/2)` (Playwright `--shard`, passed through `task e2e -- --shard=N/M`).
- Playwright Chromium cached in `~/.cache/ms-playwright`, keyed on the resolved `@playwright/test` version; install runs only on a miss (was 84 s every run).
- Playwright `workers: 3` on CI (was 1). The `daemon` project keeps its own `workers: 1` cap, so settings-mutating specs still never overlap; `app`/`csp` now parallelise. Locally 53 tests with 4 workers: 16 s.
- `vet:cross` is its own job (`vet cross`), running beside lint instead of after it.
- Hook benchmark + lifecycle moved out of `check (<os>)` into `gates (<os>)`, parallel with the Go tests.
- Windows Go tests sharded over two jobs (`check (windows-latest)` and `check (windows-latest, shard 2)`): `go list ./...`, odd/even by position. Windows runners have 2 cores. The existing check name is preserved. Ubuntu is still one job.
- `.github/ghx.json` `ci.expected` lists the new jobs; `keySteps` unchanged (all step names still exist).

## 2. Files changed
`.github/workflows/ci.yml`, `.github/ghx.json`, `Taskfile.yml` (`e2e` forwards CLI_ARGS), `ui/playwright.config.ts`, `docs/handoffs/CI2.md`.

## 3. Timings (job wall time)
| job | before (run 41753148329) | cold (new caches) | warm run 1 | warm run 2 |
|---|---|---|---|---|
| ui (unit + e2e) | 4m31 | n/a | n/a | n/a |
| ui (unit only) | - | - | 61 s | 76 s |
| e2e (1/2) / (2/2) | - | - | 111 s / 143 s | 96 s / 122 s |
| lint | 2m17 | 101 s | 102 s | 82 s |
| vet cross | (in lint) | 311 s (cold cache) | 41 s | 38 s |
| check (ubuntu) | 2m04 | 183 s | 79 s | 85 s |
| gates (ubuntu) | (in check) | 132 s | 47 s | 47 s |
| check (windows) | 4m09 | 252 s | 128 s | 125 s |
| check (windows, shard 2) | - | 173 s | 108 s | 138 s |
| gates (windows) | (in check) | 209 s | 114 s | 117 s |

Slowest job per run: 4m31 before, 2m08 and 2m18 warm (warm run 1 measured on commit 7050fde, run 2 on 28748b1). Remaining time is dominated by the composite setup (30-50 s on Windows: cache restore) and runner variance.

## 4. Deviations
- Did not give each daemon spec its own daemon; sharding plus `workers: 3` was enough and avoids touching spec files WP L is editing.
- Did not reduce hook benchmark iterations (budget assertion unchanged); it now runs in parallel instead.
- No Go test changes: slowest packages (compose 40 s, update 18 s on Windows) are compile/link dominated and now spread over two shards.

## 5. [verify]
- Resolved: Chromium cache hit works without `--with-deps` on ubuntu-latest (e2e passed on hit).
- Remaining: Windows shard split is by position (odd/even), not balanced by time (65 s vs 74 s Go tests); rebalance if packages grow.
- The branch protection rule (if any) names only `check (...)`; the new jobs are in `ci.expected` for ghx.

## 6. Open questions
None.

## 7. Follow-ups
Cache the Windows composite-setup (about 40 s) or trim the Go cache size. Per-spec daemons (worker-scoped fixture) would let e2e shard finer.

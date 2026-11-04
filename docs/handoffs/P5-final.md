# Handoff: P5-final (module rename and docs catch-up)

## 1. Summary
- Go module renamed from `tally` to `github.com/thegoldenmule/tally`: `go.mod`, every Go import, every `-X .../internal/update.*` and `-X .../store/migrations.*` ldflag (`.goreleaser.yaml`, lifecycle and compose e2e tests), the hook exec test's `go build` target, and release tests.
- `REPO_OWNER: thegoldenmule` set in `Taskfile.yml`. Default update source verified still `off`.
- `.github/ghx.json`: `ci.ignore` set to `[]` (orchestrator change; #27 merged).
- Docs catch-up: README, USER-GUIDE, OPERATIONS (release placeholder now links RELEASING.md), PLAN (implemented-as notes, section 12.5 rewritten, Phase 5 rows), RELEASING (stale "WP P5-docs" reference removed).

## 2. Files changed
All `*.go` files that imported `tally/...`; `go.mod`; `.goreleaser.yaml`; `Taskfile.yml`; `.github/ghx.json`; `README.md`; `docs/{USER-GUIDE,OPERATIONS,PLAN,RELEASING}.md`; this file.
Left alone on purpose: hash domain strings (`tally/proposal/v1`, ...), `tally/<version>` User-Agent, the fake stack trace in `internal/runtime/doctor/crashlog_test.go`, historical `docs/handoffs/*`.

## 3. Commands run (macOS, local)
- `go build ./...`, `gofmt -l .` clean (gofmt -w re-sorted import blocks).
- `task check` green (includes gen:check, so no generated drift), `task vet:cross` green, `task lifecycle` green.
- `task build` then `./bin/tally update --help`: "default: the build's default (off)". `TestDefaultSourceLdflag` and `TestGoreleaserLdflagsMatchModule` pass.

## 4. Deviations
- None from the brief. The docs claims come from the brief's list; I spot-checked 7-day cookie TTL, 7-day `RollbackWindow`, `resolved_timezone`, `last_purge`, `background_panics` in code.

## 5. [verify] items
Unverified against code (taken from the brief): sliding behaviour of the cookie, `failed-*` backup pruning, `GIT_NO_LAZY_FETCH` and the Claude env variable set, transcript-root rules, OneDrive and symlink limitations, calendar DST behaviours, snap/merge 422 wording. The System page does not show `last_purge` (API only), so the docs say API only.

## 6. Open questions
None.

## 7. Follow-ups
- `docs/handoffs/*` still mention the old `tally/internal/...` paths (historical).
- PLAN.md P0.1 text still says "leave REPO_OWNER empty" (historical task text).

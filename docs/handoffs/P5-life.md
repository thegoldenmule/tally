# Handoff: WP P5-life (lifecycle run-throughs)

| | |
|---|---|
| Branch | `wp/P5-life` from `origin/main` at `b92ec3b` |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64) |

## 1. Summary

An automated end-to-end lifecycle test runs the real, separately built tally binaries through install, daemon start, a hook event, `tally update` to a signed "next version" with a takeover, health, `tally update rollback` and `tally uninstall`, inside a fully isolated sandbox. `docs/VM-CHECKLIST.md` lists what CI cannot do.

- **Test**: `internal/e2e/lifecycle` (tests only, skipped unless `TALLY_LIFECYCLE=1`; `task lifecycle` sets it and is part of `task check`).
  - Builds v1.0.0 and v1.1.0 with `-tags tally_e2e` (1 s HealthyAfter, the probe migration only v1.1.0 carries) and a freshly generated test minisign key as the only extra trusted key (`TrustedKeys` ldflag). The release key is never read.
  - Sandbox: temp HOME/USERPROFILE, `XDG_*`, `LOCALAPPDATA`/`APPDATA`, `TMP*`, `CLAUDE_CONFIG_DIR`, `TALLY_PORT=0`, a minimal PATH (fake `claude` first, `<home>/.local/bin`, OS dirs). The env is built from scratch, not inherited. `assertIsolated` runs before every child process and fails the test if HOME is the real home or any home-like variable or PATH entry is outside the sandbox.
  - Fake `claude`: the test binary copied to `<fakebin>/claude(.exe)` (same trick as `internal/runtime/install`), logging every call with whether `<data>/bin/tally` existed.
  - Flow and assertions:
    1. `install --claude --no-open` from a "downloaded" copy: binary copied to `<data>/bin`; `~/.local/bin/tally` symlink (macOS/Linux) or user `Path` value (Windows, dry-run registry); rendered autostart artifact contains the installed exe, data dir, `daemon` and the per-OS supervision keys; plugin rendered before `marketplace add`, then installed through the fake CLI; hooks.json points at the installed binary; daemon healthy; `tally status`.
    2. Hook: the `SessionStart` fixture goes through `<data>/bin/tally hook`; `claude.hook` shows up in `GET /api/events`.
    3. Update: `update.source` set through `PUT /api/settings` to a `file://` dir holding a signed v1.1.0; `tally update check` then `apply` (through the daemon); the unsupervised takeover starts v1.1.0 (new pid, same data); `update-state.json` has `update_ok`, pre-migrate backup; `bin/tally` = v2, `bin/tally.prev` = v1; schema = probe migration; plugin re-rendered at 1.1.0; hook event kept; `system.updated`; `/api/system` current_version and `can_rollback`.
    4. `tally update rollback` (through the daemon, in-place rollback in the takeover): v1.0.0 serving again, `RolledBack` and `SkipVersions`, `bin/tally` = v1, probe migration gone, `system.updated{rolled_back}`, no event lost, plugin back at 1.0.0.
    5. `tally uninstall --yes` from the installed binary: output order (plugin, autostart, daemon, files), fake claude saw `plugin uninstall` and `marketplace remove` while the binary still existed, daemon stopped and lock free, `<data>/bin` gone (polled: Windows deletes it after exit), Windows Path value cleaned, **no file left in the sandbox outside `<data>` (minus `bin/`) and the test scaffolding**, `tally.db` and `auth.token` kept. Then `uninstall --purge-data --yes` from the download copy deletes `<data>` (also covers uninstall idempotence).
- **Dry-run hooks** (new, small): `TALLY_INSTALL_DRYRUN=<abs dir>` makes `tally install|uninstall` render the autostart registration into `<dir>/autostart/` with the real renderers (never supervised, so install spawns the daemon detached and the update takes the takeover path on every OS) and, on Windows, keep the user Path in `<dir>/registry.json` (`winreg.File`, a JSON-file registry). Nothing real (launchctl, systemctl, Run key, HKCU Path) is touched. Without the variable behaviour is unchanged.
- **CI**: one extra step in the `check (<os>)` job after the hook benchmark (see §3 for the measured cost), plus the step name in `ghx.json` `ci.keySteps`.

## 2. Files changed

- New: `internal/e2e/lifecycle/{doc,sandbox_test,lifecycle_test}.go`, `internal/runtime/install/dryrun.go` (+ `dryrun_test.go`), `internal/runtime/winreg/file.go` (+ `file_test.go`), `docs/VM-CHECKLIST.md`, `docs/handoffs/P5-life.md`.
- Modified: `cmd/install.go` (dry-run branch in `newInstaller`; `all` autostart managers now come from the same place), `Taskfile.yml` (`lifecycle` task, added to `check`), `.github/workflows/ci.yml`, `.github/ghx.json` (keySteps).
- Not touched: `ui/**`, `internal/commands/**`, `internal/api/days/**`, calendar, contracts, `go.mod`.

## 3. Commands run and results

| Command | Result |
|---|---|
| `task lifecycle` (macOS) | pass, about 8 s of test (about 2 s per phase), build cached |
| `go test ./internal/runtime/winreg ./internal/runtime/install` | pass |
| **`task check` (local macOS leg)** | **green** (gen:check, lint, test, lifecycle, test:ui) |
| CI | see the PR report: step timings on ubuntu and windows are listed in the final message |

## 4. Deviations from the plan, and why

1. **`file://` update source, not an httptest server.** `ParseSource` accepts only `github`, `https` and `file`, and the egress client rejects the self-signed certificate of an `httptest` TLS server, so a loopback HTTP source cannot be used without weakening egress. The file source runs the same signature, checksum and version-binding code; only the HTTP transport leg is not covered (it is covered in `internal/update` unit tests).
2. **Data directory is pinned with `XDG_DATA_HOME`**, not `LOCALAPPDATA`: see finding F1.
3. **A dry-run switch in the production binary** (`TALLY_INSTALL_DRYRUN`) instead of a test-only build tag: the lifecycle test must drive the same binaries the other tests build, and a release binary honouring it only ever does less.
4. The restart path exercised on all three OSes is the **unsupervised takeover** (the dry-run autostart is not supervised). The supervised exit-75 path needs real launchd/systemd and is items 1.2 and 2.1 of the checklist.

## 5. Findings (defects and observations)

- **F1 (observation, Windows, not changed):** `runtime.ResolveDataDir` takes `%LOCALAPPDATA%` from the known-folder API, so the `LOCALAPPDATA` environment variable does not relocate the data directory. Only an absolute `XDG_DATA_HOME` (or `--data-dir` / `TALLY_DATA_DIR`) does. Harmless for users; it means a Windows sandbox must set `XDG_DATA_HOME`, as this test does. It also means the default-data-dir path on Windows cannot be exercised in a sandbox (checklist 3.1).
- **F2 (observation):** `claudeplugin.lookCLI` falls back to well-known install dirs (`/opt/homebrew/bin`, `~/.claude/local`, ...) after PATH. The sandbox puts the fake `claude` first on PATH so the real one is never reached, but a test that wants "no claude" must set `claudeplugin.CLIFallback = false` in-process, which a binary-level test cannot do. The "no claude on PATH" branch is therefore left to the checklist (section 4).
- No defect needed a fix in `cmd/**`, `internal/runtime/**` or `internal/update/**` beyond the dry-run hook above.

## 6. `[verify]` items

- Resolved by the test: unsupervised takeover update and in-place rollback work end to end on the real binaries; uninstall order and residue.
- Remaining, in `docs/VM-CHECKLIST.md`: Gatekeeper/quarantine, keychain trusted-app prompt, SmartScreen/Defender, real launchd/systemd/Run-key behaviour, real shells and PATH, real `claude`, upgrade from a previous release.

## 7. Open questions

None.

## 8. Suggested follow-ups

- Run `docs/VM-CHECKLIST.md` once per OS before the first public release and record the results in its table.
- If an HTTP update source is ever needed in tests, add a `SourceOptions` TLS root override (test-only) rather than loosening egress.
- Add a non-takeover (supervised) leg when a Linux CI image with a usable `systemd --user` is available.

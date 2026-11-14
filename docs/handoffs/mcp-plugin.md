# WP mcp-plugin handoff: the MCP server in the Claude plugin, and its switch

| | |
|---|---|
| Branch | `wp/mcp-plugin`, from `origin/wp/mcp-read` at `050ba3a`, rebased onto `main` at `f763c37` (#42); review round 1 in §8 |
| Date | 2026-11-13 |
| Local OS | macOS (Darwin 27.2.0 arm64), Go 1.27, Claude Code at `~/.local/bin/claude` |
| Plan | docs/MCP-PLAN.md §12.5 (with §3, §6, §7 item 5, §10) |

## 1. Summary

- **Rendering** (`internal/claudeplugin`): a fifth file, `plugins/tally/.mcp.json`, from `template/mcp.json.tmpl`. It declares one server, `tally`, which runs the absolute `<data>/bin/tally[.exe]` (or the invoked exe before install) with `["mcp", "--data-dir", "<data>"]`. Claude Code registers it as `plugin:tally:tally`, with tools named `mcp__plugin_tally_tally__<tool>`.
  - `RenderConfig.MCP` is the tri-state `MCPMode`: `MCPOn` renders the file; `MCPOff` leaves it out, so `removeStale` deletes an old one in the same render; `MCPUnknown` (the zero value) keeps the file on disk byte for byte (`KeepMCP`), present or absent.
  - `MCPCommand(dataDir, exe)` sits beside `HookCommand`. It never returns `tally-hook`, and `RenderFiles` refuses a relative or hook-only MCP command.
  - `.mcp.json` is in `swapOrder` before `plugin.json`, so the version that announces it is swapped last.
  - `Config.MCPEnabled` (manager): nil, or an error, means `MCPUnknown`.
- **Daemon** (`internal/app/compose`): the manager's `MCPEnabled` reads `mcp.enabled` from the settings projection. `mcprender.go` watches the store's OnAppend path for a `settings.changed` whose key is `mcp.enabled` (or `mcp`/`mcp.*`) and re-renders on its own goroutine, under `claude-plugin.lock` (§8). Requests that arrive during a render collapse into one more render. Shutdown waits for that goroutine.
- **CLI**:
  - `tally install --no-mcp` sends `PUT /api/settings {"mcp":{"enabled":false}}` once the daemon is up and **before** the plugin is rendered or installed. It then gives the daemon's re-render up to 10 s to remove `.mcp.json`; a slow re-render is a warning, and the install's own render (which reads `off`) removes the file. Only a failed PUT stops the install.
  - After the plugin step, `tally install` prints the §3 notice while `.mcp.json` is rendered. While MCP is off (an explicit `false` is kept on reinstall), it prints "…is off; turn it on with `tally claude mcp on`." When no daemon could give the setting and nothing is rendered, it says MCP takes effect once the daemon renders the plugin. It prints nothing about MCP when the plugin was not installed. In every case it adds a warning with `tally restart` advice when the setting and the file disagree. `tally claude install` prints the same lines.
  - `tally claude mcp on|off|status` (`cmd/claudeMcp.go`, from `cobra-cli add`): `on` and `off` start the daemon lazily (`startDaemon`), PUT the setting, wait up to 10 s for the re-render and say whether it happened. They also say that the change takes effect in new sessions or after `/reload-plugins`. `status` prints `mcp: on|off|unknown, rendered: yes|no`, the file, and advice when the two disagree.
  - CLI renders (`tally claude install|repair`, the install's own render) read the setting from a **running** daemon and never start one. With no daemon the render is `MCPUnknown` and leaves `.mcp.json` alone.
- **Reporting:**
  - `tally claude status` adds the line `mcp: on, rendered: yes`.
  - Doctor's `claude_plugin` detail adds `; mcp: on, rendered: yes`. It warns, with "run `tally restart`", when the setting and the file disagree on a rendered plugin. The daemon renders on start, so a restart fixes it.
- **UI** (`ui/src/routes/integrations`): a "Claude MCP access" card under the plugin card. It has the switch "Claude can read and edit your timesheet (MCP)" (the label text toggles it), one privacy line that describes the switch (`aria-describedby`) and an on/off status line. It sends the same partial `PUT /api/settings` and stays busy until the settings refetch settles.
- **Engine** (§8): the inputs hash leaves `mcp` out, so flipping the switch no longer makes every day's `inputs_hash` stale.

## 2. Files

| File | What |
|---|---|
| `internal/claudeplugin/template/mcp.json.tmpl` | The `.mcp.json` template |
| `internal/claudeplugin/template/README.md.tmpl` | One paragraph on `.mcp.json` and the switch (static, the same in every mode) |
| `internal/claudeplugin/render.go` | `MCPFile`, `MCPServerName`, `MCPMode` (+`String`, `MCPModeOf`), `RenderConfig.MCP`/`MCPCommand`, `MCPArgs`, the `.mcp.json` render with its checks, the `swapOrder` entry, `KeepMCP`, `MCPRendered`, `MCPSummary`, `MCPAdvice`, `MCPCommand`, `isHookBinary` |
| `internal/claudeplugin/manager.go` | `Config.MCPEnabled`; `CLIManager.MCPMode`, `MCPRendered`, `MCPFile`; `render` picks the mode and keeps the file when unknown |
| `internal/claudeplugin/render_test.go` | `TestRenderFiles` subtests `mcp` and `mcp modes on disk`; `TestMCPCommand`; `TestClaudeValidateStrict` now validates with MCP on and off |
| `internal/claudeplugin/manager_test.go` | `TestManagerRenderMCP` |
| `internal/app/compose/mcprender.go` | `mcpRerender` (Observe on OnAppend, Run on a goroutine) |
| `internal/app/compose/compose.go` | `MCPEnabled` from the settings projection; the re-render wiring; shutdown waits for it; package doc step 4 |
| `internal/app/compose/mcprender_test.go` | `TestMCPSettingRendersPlugin` (the real manager), `TestOnlyMCPSettingRerenders` (the fake) |
| `internal/app/doctorchecks/doctorchecks.go`, `_test.go` | MCP state in the `claude_plugin` check; `TestClaudePluginMCP` |
| `internal/runtime/install/install.go`, `_test.go` | `Installer.MCPOff` and `Installer.MCPNotice` hooks; `TestInstallMCP` |
| `cmd/claudeMcp.go` | `tally claude mcp on\|off\|status`; `mcpNotice`; `setMCPEnabled`, `daemonMCPEnabled`, `cliMCPEnabled`, `mcpModeOf`, `printMCPState`, `waitMCPRendered` |
| `cmd/claudeMcp_test.go` | `TestClaudeMCPCommands` (against `startTestDaemon`), `TestClaudeMCPWithoutDaemon` |
| `cmd/install.go` | `--no-mcp`, `installMCPOff`, `installMCPNotice`, the long help; the CLI manager gets `MCPEnabled` |
| `cmd/claude.go`, `cmd/claudeStatus.go`, `cmd/claudeInstall.go` | `MCPEnabled` for the `claude` commands' manager; the `mcp:` line in `claude status`; the notice after `claude install` |
| `internal/e2e/lifecycle/mcp_test.go`, `lifecycle_test.go` | The `mcp`, `mcp after update` and `mcp off` subtests, plus the `.mcp.json` and notice checks in `install` |
| `ui/src/routes/integrations/McpAccess.tsx` | The switch card (presentational) |
| `ui/src/routes/integrations/IntegrationsView.tsx` | Reads `/api/settings`, PUTs `{mcp:{enabled}}`, toasts, refetches |
| `ui/src/routes/integrations/McpAccess.browser.test.tsx` | Vitest: the card alone, and the view against MSW (the PUT body; a 422 keeps the stored value) |
| `ui/tests/daemon/system.spec.ts` | Playwright: toggling the switch on the real daemon removes and restores `.mcp.json` |
| `docs/handoffs/mcp-plugin.md` | This file |

No change to `internal/mcpserver/`, the API, the OpenAPI spec, `go.mod` or `Taskfile.yml`.

## 3. Tests and commands (local macOS)

| What | Result |
|---|---|
| Render (`TestRenderFiles/mcp`): no file when off or unknown; one server `tally`; command absolute, never `tally-hook`; args exactly `mcp --data-dir <data>`; on and off differ only in `.mcp.json`; relative, empty and hook-only commands refused; a Windows-style path with spaces, backslashes and a quote is escaped (`\\`, `\"`) and round-trips. Off Windows the same characters sit in an absolute Unix path, so this runs on every OS | pass |
| Modes on disk (`TestRenderFiles/mcp_modes_on_disk`): unknown on a fresh dir renders nothing; on renders; unknown keeps it byte for byte (also bytes another render wrote) and reports no change; off removes it in one render; unknown after off does not bring it back; the other four files stay | pass |
| `TestMCPCommand`: `<data>/bin/tally` wins; otherwise the exe, made absolute; a `tally-hook` beside it or in `<data>/bin` is never chosen; invoked as `tally-hook` gives "" | pass |
| `TestManagerRenderMCP`: the manager follows the setting; the installed binary replaces the exe once it exists; no reader and a failing reader leave the file alone; off removes it; a later unknown render does not restore it | pass |
| `TestClaudeValidateStrict`, real `claude` 2.1.325 with an empty temp `CLAUDE_CONFIG_DIR`: four versions, alternating MCP on and off, marketplace and plugin dirs with `--strict` | pass. I also checked by hand, on a scratch plugin dir, that `claude plugin validate` reports a malformed `.mcp.json` ("Validating mcp: … expected string, received number"), so the test does cover the MCP entry |
| Compose (`TestMCPSettingRendersPlugin`, the real manager, CLI isolated): a fresh DB renders `.mcp.json` naming the exe and data dir; `mcp.enabled` false removes it; a `backups` change leaves it alone; `{"mcp":{"enabled":null}}` restores it. `-race -count=3` | pass |
| Compose (`TestOnlyMCPSettingRerenders`, the fake): exactly one extra render, for the MCP change and not the backups change | pass |
| Doctor (`TestClaudePluginMCP`): unknown without a DB, `on, rendered: yes` on the default, a Warn with `tally restart` when off but rendered, OK when off and not rendered | pass |
| Installer (`TestInstallMCP`): `MCPOff` after the daemon starts and before render and install; the notice after the plugin install and before the UI; `installed=false` with `--no-claude`; a failing `MCPOff` stops before the plugin is touched | pass |
| CLI (`TestClaudeMCPCommands`, `TestClaudeMCPWithoutDaemon`): status/off/on/status through the test daemon's settings API; "has not rendered … yet" when the render does not come; the file and `/reload-plugins` lines; `claude status` carries the line; with no daemon: `unknown`, and `cliMCPEnabled` errors (so the render keeps the file) | pass |
| **Lifecycle** (`task lifecycle`, real binaries, sandboxed HOME, fake claude). `install`: the notice follows the plugin step, and `.mcp.json` names `s.paths.Bin` and `s.data`. `mcp`: spawns `<bin> mcp --data-dir <data>`, sends initialize, notifications/initialized, tools/list and tools/call `status` over real stdio, reading each response before closing stdin; every stdout line is JSON-RPC 2.0; `tally_version` = `server_version` = v1, `mcp_enabled` true; clean exit 0 on EOF. `mcp after update`: `.mcp.json` is byte-identical to v1's and `status` reports v2. `mcp off` (after rollback): `install --no-mcp` removes `.mcp.json` and prints the off line, not the notice; `claude mcp status` = `off, rendered: no`; a reinstall without the flag keeps it off; `claude mcp on` renders it again (`status` and `claude status` say `on, rendered: yes`); `off` and `on` again. `uninstall`: the fake claude state has no plugin | **PASS** (13 s) |
| Vitest `src/routes/integrations` | 13 passed |
| `task e2e` (all projects; the daemon project includes the new MCP switch spec) | **70 passed** |
| `task check` (gen:check, lint, Go tests, lifecycle, vitest) | **exit 0**: 65 Go packages ok, `TestLifecycle` pass, vitest 558 passed |
| `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |

Manual testing used only temp dirs. Every real `claude` call ran against a rendered temp dir with an empty temp `CLAUDE_CONFIG_DIR` (`plugin validate` only). Nothing touched the real install, `~/.claude`, `~/Library/LaunchAgents` or the real data dir.

## 4. Deviations from the plan, and why

- **CLI renders read the setting from a running daemon.** The plan has CLI renders always `unknown`. Here `tally claude install|repair` and `tally install`'s own render ask a running daemon (`GET /api/settings`), and are `unknown` only without one. Both renderers then read the same value, so nothing flaps, and `repair` can fix a missing `.mcp.json`. The acceptance case (a CLI render with no DB leaves the state alone) holds: without a daemon nothing reads the setting, so the file is kept. `TestManagerRenderMCP` and `TestClaudeMCPWithoutDaemon` cover it.
- **`--no-mcp` runs before the plugin step, not after.** The plan prints the notice after the plugin step, and it still does. The setting, though, is turned off as soon as the daemon is up, and the CLI gives the re-render a moment before rendering or installing the plugin; its own render reads `off` either way. A Claude session that starts during the install can then never load the server.
- **`install.Installer` gained two hooks** (`MCPOff`, `MCPNotice`) in `internal/runtime/install`, which is outside the listed files. The install steps and their printing live there. The change is additive, and `TestInstallMCP` covers it.
- **No contract change for status.** `Status` / `ClaudeIntegration` (`tally claude status --json`, `GET /api/integrations/claude`) has no MCP field. The text outputs and doctor compute the state from the setting and the file. Adding `mcp: {enabled, rendered}` to the integration model is a C2 change (spec plus TS types); it is a follow-up if the UI should show "rendered".
- **No user-guide link on the Integrations page.** The repo is private, and the UI links nowhere else. The privacy line names the user-guide section ("Claude (MCP)", written in `wp/mcp-docs`) instead.
- **Off advice says `tally restart`**, not `tally claude repair`. Repair cannot read the setting without a daemon, and the daemon re-renders on start.
- **`tally claude install` prints the notice too.** The plan only names `tally install`.
- **Key match:** the re-render matches `mcp`, `mcp.enabled` and any `mcp.*` key. Today's API writes only `mcp.enabled`.

## 5. [verify]

- `claude plugin validate --strict` checks `.mcp.json`: **resolved**. 2.1.325 prints "Validating mcp" and rejects bad entries.
- stdin EOF: handled. The lifecycle session reads every response before closing stdin.
- The coordinator's note on `wp/mcp-read` `6d5a8f3` (single-flight daemon start, failed start remembered for 5 s) does not affect these tests. Nothing here expects an immediate retry after a failed start: the lifecycle sessions always run with a daemon up.

## 6. Open questions

- The real-Claude manual run (`/mcp` shows `plugin:tally:tally`, `/reload-plugins` after `tally claude mcp off`) belongs to `wp/mcp-docs` (§12.6). It was not done here, because it needs a real plugin install.
- With MCP off, a running Claude session keeps its `tally mcp` process until it restarts or runs `/reload-plugins`. That server refuses every tool but `status` within 30 s, through the gate in `wp/mcp-read`. The CLI and UI texts say so.

## 7. Suggested follow-ups

- Add `mcp: {enabled, rendered}` to `ClaudeIntegration` (a CCR), so the Integrations page and `tally claude status --json` can show "rendered" and the mismatch advice.
- `startDaemon` ignores `--data-dir` when a launchd registration exists (known, from `wp/mcp-read`). `tally claude mcp on|off --data-dir <other>` inherits it.
- `wp/mcp-docs`: document `tally install --no-mcp`, `tally claude mcp on|off|status`, the Integrations card, `tally restart` as the fix for a mismatch, and the `/reload-plugins` note.
- `docs/handoffs/mcp-contracts.md` still says toggling `mcp.enabled` changes every day's hash. That stopped being true with §8 item 7.

## 8. Review round 1 (after the rebase onto `main` at `f763c37`)

| # | Finding | Fix | Test |
|---|---|---|---|
| 1 | `--no-mcp` aborted the install when the daemon did not remove `.mcp.json` within 10 s. The setting was already off, so a re-run re-PUT the same value and nothing re-rendered | `installMCPOff` now prints a warning and returns nil on a slow re-render; only a failed PUT is an error. Step 4's render reads `off` from the daemon and removes the file. The line after the plugin step (`installMCPNotice`) re-checks and warns with `tally restart` advice if the file is still there | `TestInstallNoMCPSlowRerender` (cmd). Against a test daemon that never re-renders, with a stale `.mcp.json`: the warning, the setting off, the notice's mismatch warning, then the CLI manager's render removes the file and the notice is clean. A refused PUT (no daemon) is still an error |
| 2 | The switch was enabled on the old value while the settings refetched | `setMcpBusy(false)` runs after `await invalidateQueries` | Vitest: with the settings GET delayed 400 ms, the switch is disabled after the PUT answers, then enabled and unchecked. Mutation check: the old order fails it |
| 3 | The label text was not clickable, and the privacy line did not describe the switch | The label is the Switch's child, absolutely positioned beside the 32px track. It is `w-[calc(100vw-9rem)] max-w-md`, so it wraps to two lines on a phone, with a `min-h-10 sm:min-h-5` wrapper. `aria-describedby="mcp-privacy"`. Checked in screenshots at 375 px and 1024 px | Vitest clicks the label text and checks `aria-describedby`. The Playwright spec clicks the label text (no more `force`) |
| 4 | `tally claude install` with no daemon claimed MCP access when nothing was rendered | The on-notice prints only while `.mcp.json` is rendered. With the setting unknown and nothing rendered, the line says MCP takes effect once the daemon renders the plugin | `TestClaudeMCPWithoutDaemon` |
| 5 | The daemon's MCP re-render did not take `claude-plugin.lock`, so a concurrent `tally claude repair` could write back a stale `.mcp.json` | The re-render takes the lock (`lockPlugin` in `mcprender.go`: `TryLockContext`, polling every 100 ms, for up to 2 min), then renders with a 30 s timeout. While it waits it holds no other lock: the UI handler holds the flock and then the manager mutex, and the CLI holds the flock and only GETs `/api/settings` from the daemon. So there is no cycle. On a lock timeout it renders anyway (a lost change is worse than the race); at shutdown it gives up quietly | `TestMCPSettingRendersPlugin`: with the lock held, the file stays for 500 ms after the PUT, then goes once the lock is released. Mutation check: without the lock the test fails |
| 6 | `tally claude status --json` MCP fields | Left as a follow-up (§7) | — |
| 7 | `engine.inputsHash` hashed `mcp.enabled`, so flipping the switch sent in-flight accepts and approves to a 409 | `hashedSettings` embeds `model.Settings` and shadows `mcp` with a nil `*struct{}` tagged `omitempty`, with a comment explaining why. The hashed JSON is the settings document without `mcp`, in field order. Fixtures regenerated with `go test ./internal/engine -update`: every `inputs_hash` in `testdata/fixtures/days` is back to its value before `mcp.enabled` existed (`git diff 5f48f59^ -- testdata/fixtures/days` shows only the `mcp` blocks in the settings snapshots). The three hand-made samples needed nothing, because their hashes were never changed. Separate commit, scope `engine` | `TestInputsHashIgnoresMCP`: toggling `MCP.Enabled` keeps the hash, changing `grid_minutes` still changes it, and the hashed JSON has no `mcp`. The Playwright spec now checks that a day's `inputs_hash` survives the toggle; its comment no longer relies on the old behaviour |

Commands after the fixes:
- `go test` for `cmd`, `compose` (also `-race`), `install`, `doctorchecks` and `engine`: all pass.
- Vitest `src/routes/integrations`: 13 passed.
- `task e2e -- tests/daemon/system.spec.ts`: 6 passed.
- `task check`: exit 0 (65 Go packages, `TestLifecycle`, vitest 558).
- `task lifecycle`: pass, with every subtest passing.
- `GOOS=windows` and `GOOS=linux` `go vet ./...`: clean.

## 9. Review round 2

- **Flaky lock test** (`267fc9c`): `TestMCPSettingRendersPlugin` tried `claude-plugin.lock` once, right after `.mcp.json` appeared. The re-render that wrote the file could still hold the lock. It now waits up to 5 s. The Vitest busy-state case holds the settings refetch on a gate instead of a delay.
- **Plugin actions wait briefly for the lock.** `system.PluginLockWait` (2 s) applies to `claudeLocked` (the `tally claude install|repair|uninstall` commands, through the new `lockPluginFile`) and to the UI handlers' `lockPlugin`. An action started right after an MCP toggle therefore no longer fails with "another plugin action is running". A second click in the same daemon is still refused at once (`pluginMu.TryLock`).
  - Tests: `TestClaudeCommandWaitsOutAShortHold` (CLI) and an extra case in `TestPluginLockAndProfileAdvice` (UI). Each holds the lock for 300 ms, and the action goes through. A lock that stays held is still refused, now after 2 s.
- **`tally install` takes the lock for steps 4 and 5** (`Installer.LockPlugin`): the plugin render and install. It takes the lock after `--no-mcp`, which waits for the daemon's re-render, and after the install question, so the lock is never held while the user answers.
  - If the lock does not come, both steps are skipped with a warning, and the install finishes with "run `tally claude repair`".
  - No deadlock is possible. While holding the lock, the install only GETs `/api/settings` from the daemon, and no handler for that takes the lock. The daemon's re-render waits for the lock without holding anything else.
  - Test: `TestInstallPluginLock`. The lifecycle test passes with the lock in place.
- Commands:
  - `go test -race -count=10 -run 'TestMCPSettingRendersPlugin|TestOnlyMCPSettingRerenders' ./internal/app/compose`: pass.
  - `task lifecycle`: pass.
  - `task check`: exit 0 (65 Go packages, vitest 558).
  - `GOOS=windows` and `GOOS=linux` vet: clean.

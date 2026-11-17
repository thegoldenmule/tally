# WP codex-surface handoff: the Codex integration API, doctor checks and UI

| | |
|---|---|
| Branch | `codex/surface` (`wp/codex-surface`), from `b33e6f9` on `wp/codex-plan` |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64) |
| Plan | docs/CODEX-PLAN.md §2 (doctor, API and UI rows), §3.5 (settings labels), §3.6 (status and doctor), §3.7, §7 item 4 |

## 1. Summary

- **API** (`internal/api/system`):
  - `GET /api/integrations/codex` (`getCodexIntegration`) returns `CodexIntegration{reader, mcp}`.
    - `reader`: `enabled` (the `codex.enabled` setting), `running`, `home`, `home_found`, `passes`, `files`, `threads`, `events`, `errors`, `last_error`, `last_pass`, `last_activity`, `newest_cli_version`, `tested_cli_version` and `version_untested`.
    - `mcp`: `state` is one of `registered`, `not_registered`, `other`, `codex_not_found` or `unknown`. It also has `ours`, `server_enabled`, `current` (the command line of Codex's entry), `command` and `args` (what tally registers), `cli`, `summary` and `error`.
    - A missing codex is a state, not an error. A codex that cannot be asked is `unknown` with `error`, and the request still answers 200.
  - `POST /api/integrations/codex/mcp` (`setCodexMCP`) takes `{action: "register"|"unregister", replace?: bool}` and follows the rules of `tally codex mcp on|off [--replace]`:
    - An entry that is already right is left alone, and an older tally command of this install is replaced without asking.
    - A foreign server named tally is a **409** `codex_mcp_foreign` unless `replace` is set.
    - No codex is a **424** `codex_cli_missing`, and a failing CLI is a **424** `codex_action_failed`.
    - A second action while one runs is a 409.
    - It returns the fresh status.
  - The reader is turned on and off through the existing `PUT /api/settings {"codex":{"enabled":…}}`. There is no new endpoint for it.
- **Adapter** (`internal/api/system/codexsvc`): the API slice cannot import `internal/sources/codex`, because codex imports app, which imports api. `codexsvc.Service` therefore adapts the reader's `Totals()` and the `codexcli` client to the `system.Codex` interface, the same way `calsvc` does. The status call to codex is bounded at 10 s. `codexsvc.Untested(v)` compares a version with `codexcli.TestedVersion` through `codex.CompareVersions`.
- **Tested version:** `codexcli.TestedVersion = "0.169.0"` (`internal/codexcli/codexcli.go`). The API, the UI and the doctor share it.
- **Compose:** `codexSvc` is wired into `system.Deps.Codex`. The Codex home function is shared with the reader. Under `IsolateClaude`, the codex CLI is a path that does not exist, so compose tests never find a real codex.
- **Doctor** (`internal/app/doctorchecks/codex.go`):
  - `codex_sessions`:
    - Skip while `codex.enabled` is off (read from the database), and skip without a daemon.
    - OK with "first pass not finished yet" before the first pass.
    - OK with "no Codex sessions at <home>" when the home is missing.
    - Warn on file errors, on a panic skip, on a last full scan older than `CodexStuckAfter` (5 × 2 min), and on a `cli_version` past 0.169.0. The warning names the version.
    - OK with the counts otherwise.
  - `codex_mcp`:
    - OK (information) when registered (noting a Codex-disabled entry or `mcp.enabled` off), when not registered, and when there is no codex.
    - Warn on another tally binary, with the fix `tally codex mcp on`.
    - Warn on a foreign entry, with the fix `tally codex mcp on --replace`.
    - Warn when codex cannot be asked.

  `cmd/doctor.go` points `doctorchecks.CodexClient` at `newCodexClient`, so command tests (which name a missing codex) never run a real one. Both checks show in `tally doctor` and on the System page.
- **UI:**
  - **Timeline** (`ui/src/timeline/model.ts`, `Timeline.tsx`):
    - `TLBlock.agents` and `TLLane.agents` replace the lane's `badge: 'claude'`.
    - A span shows an aria-hidden text badge ("CLAUDE", "CODEX" or "CLAUDE + CODEX", `data-agent-badge`).
    - Turn and span accessible names and role descriptions say "Codex turn" / "Codex activity", or "Claude and Codex activity" for a lane or span holding both.
    - The lane header shows one glyph per agent (`data-badge`: a terminal for Claude, a code square for Codex). The glyph's title names the agent, and the lane's accessible name does too.
    - Claude-only days keep their exact old wording and hover text.
  - **Selection panel:** suggestion evidence says "Codex turn: …" when the turn's session (the `<session>/<prompt>` ref) is a Codex one in the day's lanes.
  - **Conflicts drawer:** the multitasking title is "<agents> during a meeting", taken from the conflict's sessions (`conflictAgentsText`).
  - **Live** (`LiveSessions.tsx`):
    - An agent badge (text, with "Agent:" for screen readers) and `data-agent` per session.
    - A Codex session shows "Last event" (its line kind) and "Recorded from: Codex session files" instead of a plugin version, and is never flagged as on an old plugin.
    - The empty state names both agents.
  - **Integrations** (`CodexPanel.tsx`, wired in `IntegrationsView.tsx`): a Codex card below the Claude cards. It follows the `McpAccess` patterns:
    - The reader switch, labelled by its text and described by its privacy line, sends a partial PUT and stays busy until the refetch.
    - Status rows: Codex home, threads and files, last activity, and the newest version with a red text warning plus an "Untested Codex version" badge.
    - The MCP state, with Register and Unregister. A foreign entry gets "Replace with tally's" and "Remove it", each behind a confirmation (`replace: true`).
    - A "codex CLI not found" line, and an alert for a failed action.
  - **Settings:** `meeting_precedence` keeps its stored values. The options read "Meeting over agent" and "Agent over meeting" (`FieldDef.optionLabels`), and the help texts name both agents. The `codex.*` keys stay off the Settings form, as the reader WP decided.
  - **System page:** the doctor blurb names Codex.
  - **Mocks:** `ui/src/mocks/codex.ts` holds `CodexMock`, an in-memory state with the daemon's rules, and `codexStatus()`. It is wired into `MockDb.codex` and `makeHandlers`.
  - **Playwright daemon:** runs with `CODEX_HOME=<e2e data>/codex-home`, so e2e never reads the developer's `~/.codex`.

## 2. Files

| File | What |
|---|---|
| `internal/api/system/integrations.go` | `Codex` interface, `ErrCodexCLIMissing`, `ErrCodexForeign`, codes, `CodexIntegration`/`CodexReader`/`CodexMCP`, `CodexMCPBody`, the two handlers |
| `internal/api/system/system.go` | `Deps.Codex`, the two operations, `codexMu` |
| `internal/api/system/codex_test.go` | `TestCodexIntegration` (status, register, unregister, enum, 424/409 codes, busy 409), `TestCodexStubWithoutDeps` |
| `internal/api/system/codexsvc/codexsvc.go`, `_test.go` | The adapter; tests with a fake codex runner: reader fields, states, foreign without and with replace, ours-but-stale, CLI failure, no codex, unreadable registration, `Untested` |
| `internal/api/api_test.go` | The two operations in the plan list |
| `internal/codexcli/codexcli.go` | `TestedVersion` |
| `internal/app/compose/compose.go`, `compose_test.go` | Wiring, shared `codexHome`, isolation; the daemon test reads `/api/integrations/codex` |
| `internal/app/doctorchecks/codex.go`, `codex_test.go`, `doctorchecks.go` | The checks, `CodexSessionsResult`, `CodexMCPResult`, `CodexClient`, `CodexStuckAfter` |
| `cmd/doctor.go` | Wires `doctorchecks.CodexClient`; the long help names Codex |
| `api/openapi.yaml`, `ui/src/api/schema.d.ts` | Regenerated (`task gen`) |
| `ui/src/lib/agents.ts` | `Agent`, `agentName`, `agentsOf`, `agentsText` |
| `ui/src/timeline/model.ts`, `Timeline.tsx`, `SelectionPanel.tsx`, `geometry.ts` | Agent-aware labels and badges; `proposalEvidence(p, day)` exported |
| `ui/src/timeline/model.test.ts`, `Timeline.browser.test.tsx` | Codex-only, mixed and Claude-only lanes; evidence naming; the badges on the `claude-codex-overlap` golden day |
| `ui/src/routes/day/dayItems.ts`, `ConflictsDrawer.tsx`, `dayItems.test.ts` | `conflictAgentsText`; `conflictKindText(kind, agents)`; tested on `codex-meeting` |
| `ui/src/routes/live/LiveSessions.tsx`, `.browser.test.tsx` | The agent per session |
| `ui/src/routes/integrations/CodexPanel.tsx`, `.browser.test.tsx`, `IntegrationsView.tsx`, `McpAccess.browser.test.tsx` | The Codex card and its tests |
| `ui/src/routes/settings/settingsSchema.ts`, `SettingsForm.tsx`, `.browser.test.tsx` | `optionLabels`; the precedence labels |
| `ui/src/routes/system/DoctorPanel.tsx` | The blurb |
| `ui/src/mocks/codex.ts`, `db.ts`, `handlers.ts` | The Codex mock |
| `ui/playwright.config.ts` | Scratch `CODEX_HOME` for the e2e daemon |

## 3. Tests and commands (local macOS)

- `task check`: **exit 0**. That covers gen:check (clean), lint (vet, staticcheck, tsc, oxlint), `go test ./...` (68 packages ok), lifecycle PASS, and vitest (32 files, 733 tests).
- `go test -race -run Codex ./internal/api/system/`: ok.
- `GOOS=windows` and `GOOS=linux` `go vet` on the touched Go packages: clean.
- The Codex card, the timeline badges and the live card were checked by eye in Chromium screenshots (a throwaway vitest browser test, removed).
- No real `codex` was run and `~/.codex` was never read. Every test uses a fake runner, or a codex path that does not exist.
- `task e2e` was not run. It is not part of `task check`, and nothing in the Playwright specs changed apart from the daemon's `CODEX_HOME`.

## 4. Deviations, and why

- **`TestedVersion` lives in `internal/codexcli`**, not in the reader package. `internal/sources/**` was out of scope. The wrapper is also where the 0.169.0 `codex mcp` syntax is pinned, and the API adapter, the doctor and anything else can import it without a cycle. The comparison helper is `codexsvc.Untested`.
- **The adapter lives in `internal/api/system/codexsvc`**, beside `calsvc`'s pattern. It is not in compose, so the doctor can reuse `Untested`.
- **`reader.enabled` comes from the setting, not from `Stats.Enabled`.** The stat is false before the first pass, and would read as "off" at startup. Before the first pass, `home` is the home the reader *would* read, with `home_found` from a stat of `sessions/` and `archived_sessions/`.
- **No "info" doctor status exists.** The informational states are `ok`; "reader off" and "no daemon" are `skip`.
- **"Stuck"** means the last full scan finished more than 5 rescan intervals (10 min) ago. Before the first pass nothing is judged, since a first import of a large history can take a while.
- **Span badges show all agents of the span's turns.** A span can merge a Claude turn and a Codex turn in one project. The hover text is unchanged, because the existing tests pin its lines; the agent is in the visible badge and the accessible name.
- **The multitasking conflict title** now names the agents. The engine's `detail` already did ("Prompted Codex during a meeting").
- **The precedence option labels are capitalised** ("Meeting over agent") as the task asks, while the other enum options show their raw values.
- **`codex.home` has no UI.** It stays an API/settings-only key, as the reader WP left it.

## 5. [verify]

- The Codex card was not exercised against a real daemon with a real codex. The `codex mcp get|add|remove` calls go through the same `codexcli` code that `tally codex mcp on|off` and the lifecycle test cover.
- In the launchd daemon, PATH is minimal, so `GET /api/integrations/codex` finds codex through `codexcli`'s fallback locations. This was not tried on a real install.

## 6. Notes for the next packages

- **wp/codex-docs:**
  - USER-GUIDE:
    - The Integrations Codex card: the reader switch, the status rows, the untested-version warning, and Register/Unregister with the replace confirmation.
    - The live view's agent badge and the timeline's agent badges and lane glyphs.
    - The precedence labels "Meeting over agent" / "Agent over meeting".
  - OPERATIONS: the `codex_sessions` and `codex_mcp` doctor checks and their fixes, and `GET/POST /api/integrations/codex*`.
  - `TestedVersion` moves with each new set of fixtures.
- **Merge note:** `api/openapi.yaml` and `ui/src/api/schema.d.ts` will conflict with any branch that touches them. Regenerate both with `task gen`.

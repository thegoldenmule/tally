# WP codex-docs handoff: user and operations documentation for the Codex source

| | |
|---|---|
| Branch | `codex/docs`, from `ee11bc0` (tip of `wp/codex-plan`: contracts, install, reader, projections, e2e, surface) |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64) |
| Plan | docs/CODEX-PLAN.md §7 item 6 |

## Summary

Docs only; no code changed.

- **CODEX-PLAN.md:** status Implemented, and an "As built" block that points to each handoff and lists the deviations a reader is most likely to trip over: `codex_offsets` keyed by the file name's id; `codex.*` left out of `inputsHash`; non-user root turns; `backfill` vs `rollout` and which one sends `live.changed` and nudges git; real 0.169 shapes; the MCP output renames; the install rules and `tally codex …`; `codexcli.TestedVersion`; what was not built. Wrong statements in the body (the `--codex-home` setting, the offsets key, `SubagentCount`, attended, the replace-after-confirming rule, what `tally status` shows, Live with no session end) are struck or marked **As built**, as in MCP-PLAN.md.
- **USER-GUIDE.md:** a new **Codex** section after Claude (MCP): what tally reads and keeps, turning it off, `codex.home` (with a `PUT /api/settings` example, since it has no UI), the timeline and Live badges, Codex and MCP (install rules, `--no-codex`, `tally codex status|mcp on|off [--replace]`, the shared `mcp.enabled`, what is sent, approve and reopen in Codex), and known limits. Elsewhere: the lanes (glyphs and text badges), the conflict kind, Remember this, the rules table (`path_glob` is Claude only), Sources, the Integrations Codex card, Live, Settings (precedence labels, `codex.*`), How inference works, the command reference (install, uninstall, status, doctor, a Codex table), and two troubleshooting entries.
- **OPERATIONS.md:** the Codex blobs under retention; `codex_offsets` kept by rebuild; the `codex_sessions` and `codex_mcp` doctor checks; the `/control/diagnostics` `codex` block and `GET/POST /api/integrations/codex*`; a Codex bullet in the security model (what is read, the `codex mcp` calls tally makes, no OpenAI traffic of its own); five known limitations.
- **PLAN.md:** header, goals, the MCP non-goal and local-only notes, the §2 diagram, §5.1 stream comment, the `codex.rollout_seen` row in §5.3, `00009_codex_contracts`, turns schema version 3 and the `codex_offsets` row in §5.4, §5.5, a new §7.6, §8.1 and §8.2 badges, the §9 API row, §13 packages, the Codex table in §15.3 (and mcp-docs marked merged, #46), a §16 row, a §17 risk, and Appendix B (`codex.enabled`, `codex.home`, the precedence labels).
- **README.md:** the intro, Capture, a Codex row in the install table, quick start, Privacy and Uninstall.
- **VM-CHECKLIST.md:** a new §4.2 for a real `codex`.
- `docs/EVENTS.md` is generated and was already current (`task gen:check`).

## Checked against the code

Every command, flag, setting, endpoint and quoted UI string was checked in `cmd/codex.go`, `cmd/install.go`, `cmd/uninstall.go`, `cmd/status.go`, `cmd/doctor.go`, `internal/model/settings.go`, `internal/codexcli`, `internal/app/doctorchecks/codex.go`, `internal/api/system/integrations.go`, `internal/sources/codex/reader.go` (`Stats` JSON names), `internal/app/daymodel/live.go` (`LiveHorizon`), `api/openapi.yaml`, and the UI (`CodexPanel.tsx`, `LiveSessions.tsx`, `Timeline.tsx`, `lib/agents.ts`, `settingsSchema.ts`, `dayItems.ts`).

## Found in the code, not in the handoffs

- **The daemon's codex calls use the daemon's environment.** `codexsvc` gets the reader's Codex home for display, but `codexcli` inherits the daemon's environment, and `codex.home` is not passed to `codex` as `CODEX_HOME`. With a Codex home that only a shell profile sets, the Integrations card's Register writes the entry into `~/.codex`'s config. **Fixed after this handoff:** `codexcli.Config.Home` now sets `CODEX_HOME` on every codex call, and compose passes the reader's home, so Register writes into the Codex home tally reads. OPERATIONS.md and USER-GUIDE.md were updated.
- **`tally codex mcp off --replace`** removes a foreign `tally` entry (the flag is on both `on` and `off`); the install handoff only described it for `on`. Documented.

Nothing contradicted the handoffs otherwise.

## Commands run

- `task gen:check`: clean.
- `task lint`: clean (it covers Go and TypeScript; there is no markdown lint).

## [verify] remaining

- **A real Codex run** (the install handoff's last item): `codex mcp add tally -- …` from a real install, then a Codex session that lists and uses the tally tools, and whether Codex asks before `set_day_status`. Not done (no real `codex` runs here, and `~/.codex` was not read). It is in VM-CHECKLIST.md §4.2 with the other real-Codex checks.

## Suggested follow-ups

- ~~Pass `codex.home` to the daemon's `codex` calls as `CODEX_HOME`.~~ Done (`codexcli.Config.Home`).
- A UI field (or `tally codex home`) for `codex.home`.
- The open items from the WP handoffs: Codex `FilePaths`, Codex worktree folding, watching the folders of recently modified files, and non-user root turns.

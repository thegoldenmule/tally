# WP mcp-docs handoff: user and operations documentation for the MCP server

| | |
|---|---|
| Branch | `wp/mcp-docs`, drafted on `origin/main` at `f763c37` (#42), rebased onto `8eedbb4` (#43 catalog, #44 edit, #45 plugin) and reconciled with the merged code |
| Date | 2026-11-13 |
| Local OS | macOS (Darwin 27.2.0 arm64) |
| Plan | docs/MCP-PLAN.md §11, §12.6 |

## Summary

- **User guide** (`docs/USER-GUIDE.md`): a new "Claude (MCP)" section after Integrations. It covers:
  - on with the plugin, and the three off switches (`tally install --no-mcp`, the Integrations switch, `tally claude mcp off`), applied in new sessions or after `/reload-plugins`;
  - the 25 tools by tier in plain words, plus the `review_day` prompt, and what has no tool;
  - approve and reopen always prompt (`requiresUserInteraction`; denied in `dontAsk` and headless `-p` runs), approval at call time, and the optional `ask` rule;
  - writes and undo: a write that may have been applied is never repeated (the accept retry resends only after a refusal), a result never fails once its write was applied, id checks on dismiss and ignore, and `export` as the one write with no `correlation_id`;
  - "Remember this" in chat, including the broad `dir` rule guard;
  - the accept retry on today, and activity attribution with the `dir` rule tip;
  - what is sent to the model provider and what never is;
  - a read-only setup (allow the 7 read tools, deny the 18 write tools by name);
  - other MCP clients, "works, unsupported".
  - Elsewhere: the MCP card under Integrations; `tally mcp`, `tally claude mcp on|off|status` and `--no-mcp` in the command reference; the `mcp.enabled` note under Settings; troubleshooting for a missing server, the "daemon not running" error, version skew after an update, and the plugin lock.
- **OPERATIONS.md**, "Security model":
  - "No Anthropic traffic" rewritten: tally causes none of its own, but MCP results are sent by Claude Code to the model provider.
  - A new "MCP server" bullet.
  - Four known limitations: the old binary kept per session, the Windows file lock, the hook latency, and `startDaemon` with `--data-dir`.
  - The `claude-plugin.lock` row in the data directory listing.
- **README.md**: the intro, the install table's plugin row, and a Privacy bullet. "No Anthropic traffic of its own" stays and is qualified for MCP.
- **PLAN.md** catch-up (MCP-PLAN.md §11). The §3 go-sdk row, the §5.1 actor comment and Appendix B were already on main. Added:
  - §1 non-goal and local-only notes, and the `tally mcp` role in §2;
  - the §5.2 actor bullet, the §9 MCP paragraph and the §10.5 header bullet;
  - `.mcp.json`, `MCPCommand` and the plugin lock in §11.1;
  - `cmd/mcp.go`, `cmd/claudeMcp.go` and `internal/mcpserver/` in §13;
  - the MCP status table in §15.3 (#39–#45 merged), an MCP row in §16, and the `inputsHash` note in §9.
- **MCP-PLAN.md**: status Implemented, an "As built" note pointing to the handoffs with the main deviations, and the §1 "Archive is one-way" row updated.
- **VM checklist**: a new §4.1 for the MCP server with a real `claude`. It includes the two §10 Windows items and the broad-`dir` checks from `mcp-catalog.md` §5.
- **Handoff fixes on main:**
  - `mcp-contracts.md` no longer says toggling `mcp.enabled` changes every day's `inputs_hash`.
  - `mcp-edit.md` describes what dismiss and restore really do on an approved day, and no longer says `set_day_status` is still to come.

## Reconciliation against the merged code

- **Tool list:** `internal/mcpserver/testdata/tools.golden.json` at `8eedbb4` has 25 tools: 7 with `readOnlyHint: true` and 18 writes. A script (run in the session scratchpad, not committed) compared it with the user guide:
  - the tier tables name every tool;
  - the read-only snippet's `allow` list equals the 7 read tools, and its `deny` list equals the 18 write tools;
  - `requiresUserInteraction` is on `set_day_status` only.
- **Claims changed after review:**
  - Broad `dir` rules: the draft-time advice was replaced with the real guard (`suggest_rule` drafts disabled with `test_on` and a `warning`; `create_rule` refuses enabled; `update_rule` match rule; `~` expansion; relative values refused).
  - `set_day_status` approves at call time, and Claude is told to re-read and confirm.
  - `update_project` refuses archived items.
  - A write that may have been applied is never repeated (the accept retry resends only after a 409 `inputs_hash`), and a result never fails once its write was applied.
  - Dismiss, restore, ignore and unignore validate ids; repeats are no-ops with a note.
  - The accept retry compares description and confidence.
  - `create_entry` and `fill_gap` resolve `HH:MM` in the day's zone, and crossing midnight needs an RFC 3339 `end`.
  - `--no-mcp` warns on a slow re-render instead of aborting.
  - The install notice prints only once `.mcp.json` is rendered.
  - The plugin lock and its 2 s wait.
  - Toggling MCP no longer changes `inputs_hash`.
  - Hook latency is 2–3.5 ms at p95 (`mcp-read.md` §3).
- **Strings quoted in the docs** were checked against the code:
  - the off text (`gate.go`);
  - the daemon-down text and the transport-error text (`conn.go`);
  - the "do not repeat" note (`tools_day.go`);
  - the notice and the `mcp:` summary line (`cmd/claudeMcp.go`, `render.go`);
  - the Integrations labels (`McpAccess.tsx`);
  - "another plugin action is running" (`cmd/viaDaemon.go`).

## Deviations from the plan, and why

- **Read-only snippet.** MCP-PLAN.md §6 suggests denying `mcp__plugin_tally_tally__*` and allowing the read tools. In Claude Code deny rules beat allow rules, so that would deny everything. The guide denies each write tool by name instead, and "As built" records it.
- **No user-guide link on the Integrations card** (`mcp-plugin.md` §4): the card names the section, "Claude (MCP)", which exists under that title.
- **The `review_day` slash command's exact name is not given.** The guide says Claude Code offers MCP prompts as slash commands; the name it shows for a plugin server was not observed (see below).

## Commands run

- `task check` on the rebased branch (on `8eedbb4`): **exit 0**. gen:check clean, lint, 65 Go packages ok, `TestLifecycle` pass, vitest 27 files and 558 tests passed. Only files under `docs/` and `README.md` changed.
- The golden reconciliation script above.

## [verify] remaining: not yet done

**The §12.6 manual real-Claude run on macOS has not been done.** It needs the user's real install (a real `claude` with the plugin installed at user scope), and agents worked only in temp data dirs with scratch `HOME`s. To do, on the owner's machine or a VM:

- `/mcp` lists `plugin:tally:tally`, connected.
- `review_day` runs; record the slash command's name and update the user guide if it helps.
- `set_day_status` prompts on every call, also under `--permission-mode acceptEdits` and `bypassPermissions`.
- The UI updates live while Claude edits the day.
- `tally claude mcp off`, then `/reload-plugins`: the server is gone; `on` brings it back.

The same items, plus the Windows ones (install path with a space; `--purge-data` while a session holds `tally mcp` open; broad `dir` rules with drive letters and `~\`), are in `docs/VM-CHECKLIST.md` §4.1. Record the results in its Record section.

## Open questions

- None.

## Suggested follow-ups

- After the manual run, name the `review_day` slash command in the user guide.
- A hook-only `tally-hook` binary (already filed; `mcp-read.md` §3).
- MCP fields (`mcp: {enabled, rendered}`) in `tally claude status --json` and the Integrations model (`mcp-plugin.md` §7); the user guide lists their absence as a known gap.

## Review round 1 (PR #46)

1. **Never-sent overclaim.** The user guide said a test plants markers in every never-sent item. The canaries (`privacy_test.go`, `TestExportPrivacy`) cover prompt, command and last-message text, the meeting link and organizer, repo `user_email` and `remote_url`, and `identity.emails`. The list is now split: those are "checked by a test"; the rest (other stored text, calendar secrets and attendees, the event log, the settings snapshot) are "never read by the MCP server at all", with the reason for each. OPERATIONS.md's canary sentence names the planted items too. README makes no test claim.
2. **`export`** is named as the timesheet write with no `correlation_id` and nothing to undo; no-op calls return none either.
3. **"Never retried"** is now "never repeats a write that may have been applied", with the accept retry (a second POST only after a 409 `inputs_hash`) named, in the user guide, MCP-PLAN.md "As built", PLAN.md §15.3 and this handoff.
4. **Settings:** "your identity emails and the settings snapshot", since `status` returns the time zone, grid and `mcp_enabled`.
5. `tally claude mcp status` prints the `.mcp.json` path only when the file is rendered.
6. `tally claude status` prints the MCP line in text output only; the missing `--json` fields are noted as a known gap.
7. README's "sent" list now matches the user guide's: repo root paths, directory paths (which can contain the user name) and rule values such as a typed organizer address.

`task gen:check` and `task lint`: clean.

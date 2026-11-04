# Handoff: WP P5-docs, user and operator documentation and the PLAN.md catch-up

| | |
|---|---|
| Branch | `wp/P5-docs`, from `origin/main` at `fb84c4e` |
| Date | 2026-11-03 |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |
| Scope | `docs/briefs/P5-docs`: README, USER-GUIDE, OPERATIONS, PLAN.md catch-up. No code changed |

## 1. Summary

- **README.md** (new): what tally is, the privacy promise, install from a release archive (what `tally install` changes, step by step), quick start, privacy summary, uninstall, build from source, links.
- **docs/USER-GUIDE.md** (new): every screen (Day with lanes, gestures, the keyboard table taken from the in-app help dialog, gap popover, conflicts drawer, review mode, approve/reopen/export, Remember this; Week; Projects; Rules; Sources; Integrations; Live; System; Settings with every Appendix B key, default and range), how inference works in plain words, time zones and DST, the command reference, troubleshooting.
- **docs/OPERATIONS.md** (new): data directory layout and permissions, backups and the restore procedure, retention and purge, rebuild, logs and the doctor bundle contents, self-update (source, channel, verification, takeover, rollback window, offline), the security model with the two known limitations, the repo setup checklist, a release-procedure placeholder, the VM checklist link.
- **docs/PLAN.md** (edited, "implemented as" notes where behaviour differs): header status; §5.4 tables (turns incl. schema v2 and `turn_facts`, commits, backfill_offsets) and the migrations 00005 to 00008; §7.2 (transcript roots, 30 s heartbeat thinning); §7.4 (stash/notes/prefetch excluded, NUL-delimited, 30-day lookback including email-set growth); §8.3 (L3 deferred to Phase 6, `daymodel.Unresolved` as the one definition); §9 (resolve endpoint, `days.changed`, `GET /api/system/doctor`, settings PUT partial and null reset, purge `before` as RFC 3339, `If-Match`/`expected_version` on catalog and rules, `CommandResult.days[]` with `entries_hash`, a Phase 4 I/J/K/L paragraph); §10.6 (per-source `allow_private` on the source's own host only, Referer/Authorization stripping); §14 CI (jobs after CI2); §15.3 status tables for Phase 4 and Phase 5.

## 2. Files changed

`README.md`, `docs/USER-GUIDE.md`, `docs/OPERATIONS.md`, `docs/PLAN.md`, `docs/handoffs/P5-docs.md`. Nothing else.

## 3. Commands run and results

| Command | Result |
|---|---|
| `go build -o <scratch>/p5docs-tally .` on the branch | ok |
| `tally --help` and `--help` of every command and subcommand (install, uninstall, start, stop, restart, status, open, doctor, rebuild, purge, openapi, export-events, claude and its four subcommands, update and its three, events and its two, daemon, dev) | read; the command reference is written from this output |
| `tally status`, `tally doctor` against a nonexistent `--data-dir`, `tally --version` | output matches the doctor check names and wording used in the guide |
| Code reading (not run): `internal/model/settings.go`, the UI `settingsSchema.ts`, `HelpDialog.tsx`, `DayHeader.tsx`, `GapPopover`, `ConflictsDrawer`, `dayItems.ts`, rules/sources/system/integrations views, `internal/runtime` paths and files, `internal/store/services.go` (backups, retention), `internal/update`, `internal/api/server`, `internal/engine` (qualifies, confidenceOf), migrations 00005 to 00008, `.goreleaser.yaml`, `release.yml`, `ci.yml` | each documented default, range, path and screen was checked against these |
| `task check` (macOS) | docs-only change; see section 6 for what was run before the PR |

## 4. Deviations from the plan and why

- **No cobra doc generator**: `github.com/spf13/cobra/doc` is not a dependency (and would need extra deps), so the command reference is hand-written from `--help`.
- **No screenshots**: the binary in this worktree embeds the placeholder UI (no `pnpm` build was run), so none could be produced cleanly.
- **Screens were verified from source and the existing handoffs, not by driving a running UI.** Labels, keyboard shortcuts, settings, ranges and defaults come from the code (`HelpDialog.tsx` for the shortcut table, `settingsSchema.ts` for settings).
- **Repo setup checklist differs from PLAN §12.5**: the repository exists and `release.yml` already derives `REPO_OWNER` from `github.repository_owner`; the module path is still `tally` and renaming it also needs the two `-X tally/internal/update…` flags in `.goreleaser.yaml`. OPERATIONS describes that.
- **Release procedure** is a placeholder (`docs/RELEASING.md` does not exist on main; P5-release is in flight), listing what exists today.

## 5. `[verify]` items

- Resolved by reading: retention `0` really stores no text (`StoreText` in compose), the hourly daily-backup check, pre-migrate keep of 3, manual backups and rollback exports are never pruned, the hook log cap (1 MB, one rotation), the daemon log (5 files of 5 MB), the 90 s takeover timeout, 3 start attempts, 30 s health.
- Not verified: anything P5-secfix, P5-release and P5-time change (they were in flight). In particular the time-zone and DST wording, the one-time-code note and the Windows ACL note should be re-read after those merge.
- Not verified: the Linux fallback `~/.config/autostart` and `loginctl enable-linger` behaviour on a real machine (taken from code and PLAN); macOS Gatekeeper and Windows SmartScreen wording (VM checklist items).
- Not verified: DB file mode. SQLite creates `tally.db` with its default mode; the docs say it is protected by the 0700 directory.

## 6. Open questions

1. The Settings screen says changes apply at once; the doc says the daemon reloads settings as they change. Is any setting (for example `update.source`) read only at startup? Only `server.preferred_port` is documented as next-start.
2. Should the user guide document the hidden `tally dev gen-year` and `task perf`? It mentions the former in one line.
3. PLAN §12.5 still says the repo owner "is not chosen yet". Left as is (not in the brief's edit list).

## 7. Suggested follow-ups

- When P5-release merges, replace the OPERATIONS "Release procedure" placeholder with a link to `docs/RELEASING.md`.
- After P5-secfix and P5-time merge, re-read OPERATIONS "Known limitations" and the guide's "Time zones and DST".
- Add screenshots once the UI build is part of a docs workflow.
- Unarchive for clients, projects and tasks (the guide says it is not in the UI).

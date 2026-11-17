# VM checklist: what CI cannot do

`task lifecycle` (CI on ubuntu and windows, locally on macOS) runs the real
binaries through install, daemon, hook, update with takeover, rollback and
uninstall in an isolated sandbox. It renders the autostart registration and
the Windows Path edit into a directory instead of registering them
(`TALLY_INSTALL_DRYRUN`, see `internal/runtime/install/dryrun.go`) and talks to
a fake `claude`. This checklist covers the rest: everything that needs a real
OS service manager, a real shell, a real `claude`, or an OS security prompt.

Run it on a fresh VM or a fresh user profile before each release, once per OS:
macOS (Apple Silicon, and Intel if one is at hand), Ubuntu (a systemd desktop
or server image), Windows 11. Record the date, OS build and the tally version
tested at the bottom. Items marked `[verify]` are things the plan could not
confirm without the real OS; write down what you saw.

Never run this on a machine whose tally you care about. Use a clean user.

## 0. Before you start

- [ ] Fresh user profile or VM snapshot; no `tally`, no `~/.local/bin/tally`, no tally autostart entry.
- [ ] The release archive for this OS, downloaded **the way a user would** (browser for the Gatekeeper/SmartScreen items, `curl`/PowerShell for the rest), plus `checksums.txt` and `checksums.txt.minisig`.
- [ ] `minisign -V -p release/minisign.pub -m checksums.txt` verifies; the trusted comment reads `tally <version>`.
- [ ] A previous release archive, for the upgrade section.

## 1. macOS

### 1.1 Gatekeeper and quarantine `[verify]`
- [ ] Download the archive in a browser (it gets `com.apple.quarantine`), extract, run `./tally --version`. Record whether Gatekeeper blocks the ad-hoc-signed binary and what the dialog says.
- [ ] `xattr -d com.apple.quarantine ./tally`, then `./tally --version` works (the documented workaround).
- [ ] Download with `curl -LO`: no quarantine attribute (`xattr ./tally` is empty) and the binary runs with no prompt.
- [ ] `./tally install`: the installed `~/Library/Application Support/tally/bin/tally` has **no** quarantine attribute (`xattr` on it) and runs.
- [ ] After `tally update apply`, the new `bin/tally` (renamed into place) starts without being killed (`Killed: 9` would mean the rename-into-place assumption in PLAN.md §12.3 is wrong).

### 1.2 launchd autostart
- [ ] `tally install` writes `~/Library/LaunchAgents/tally.plist` (check the label), `plutil -lint` is OK, `launchctl print gui/$(id -u)/<label>` shows it loaded, with `TALLY_SUPERVISOR=launchd` in the environment.
- [ ] The daemon is running right after install (`tally status`).
- [ ] `tally stop`: the daemon stays stopped (clean exit 0 is not restarted: `KeepAlive.SuccessfulExit = false`). `tally start` brings it back.
- [ ] `kill -9 <pid>` from `daemon.json`: launchd restarts it within a few seconds (crash is restarted).
- [ ] `tally restart` works, and a second `tally daemon` exits 0 at once ("another daemon owns the lock") without launchd restarting it.
- [ ] Log out and in (or reboot): the daemon is running without any terminal.
- [ ] Supervised update: `tally update apply` makes the daemon exit 75 and launchd relaunch it as the new version; `update-state.json` gets `update_ok` within about 30 s.
- [ ] `tally uninstall`: `launchctl print` no longer lists it, the plist is gone, the daemon is stopped.

### 1.3 PATH
- [ ] With `~/.local/bin` on PATH (zsh login shell): `tally install` links `~/.local/bin/tally`; a **new** terminal resolves `which tally` to it; `tally --version` works.
- [ ] Without `~/.local/bin` on PATH: install prints the one `export PATH=...` line and edits **no** shell profile (`git diff` of `~/.zshrc`, `~/.zprofile`, `~/.bash_profile`: unchanged).
- [ ] bash (macOS ships 3.2) and fish: the printed line works when pasted (`fish_add_path` is not printed; check fish handles the POSIX line, otherwise note the fish syntax in the docs).
- [ ] `tally uninstall` removes the link; no other file under `~/.local/bin` is touched.

### 1.4 Keychain trusted-app prompt `[verify]`
- [ ] Add an iCloud (or any CalDAV) source in the UI so tally stores a secret in the login keychain. Record whether macOS prompts "tally wants to use your confidential information stored in ..." and whether "Always Allow" sticks.
- [ ] After `tally update apply` (a new binary), does the prompt return? Record it: an ad-hoc-signed binary has a new code identity per build, so it probably does.
- [ ] After `tally uninstall --purge-data`, the keychain item is gone (Keychain Access, search "tally").

## 2. Linux (systemd)

### 2.1 systemd --user autostart
- [ ] `tally install` writes `~/.config/systemd/user/tally.service`; `systemd-analyze --user verify` is clean; `systemctl --user status tally` is active, with `TALLY_SUPERVISOR=systemd`.
- [ ] `loginctl show-user $USER -p Linger`: with `Linger=no`, install printed the lingering warning. Log out: the daemon stops. Log in: it starts. Then `loginctl enable-linger $USER`: it survives logout.
- [ ] `tally stop` stays stopped; `kill -9` restarts within `RestartSec=2`; exit 75 after an update restarts it (`SuccessExitStatus` covers 0 only, 75 comes back through `Restart=on-failure`).
- [ ] `journalctl --user -u tally` shows no secrets, tokens or prompt text.
- [ ] `tally uninstall`: the unit is disabled and gone, `systemctl --user daemon-reload` was run, `systemctl --user status tally` says not found.

### 2.2 No systemd (container, WSL1, minimal VM)
- [ ] Install falls back to `~/.config/autostart/tally.desktop` and prints that crashes are not restarted. Log in to a desktop session: the daemon starts. Uninstall removes the file.

### 2.3 PATH
- [ ] bash (login and non-login) and zsh: with `~/.local/bin` on PATH, `which tally` resolves after a new shell; fish: the same, and fish picks up `~/.local/bin` only if it is in `fish_user_paths` (note what happens).
- [ ] No shell profile is edited by install or uninstall.

## 3. Windows 11

### 3.1 Run-key autostart (no admin)
- [ ] Install from a **non-elevated** PowerShell. `Get-ItemProperty HKCU:\Software\Microsoft\Windows\CurrentVersion\Run` has a `tally` value naming `%LOCALAPPDATA%\tally\bin\tally.exe daemon --data-dir ...`.
- [ ] The daemon runs with no console window (`Get-Process tally`); `tally stop` stops it; `tally start` starts it; `tally restart` works.
- [ ] Sign out and in: the daemon starts (Task Manager, Startup apps lists tally; it can be disabled there and install should not fight that).
- [ ] Kill the process (`Stop-Process -Force`): it is **not** restarted by the OS, and the next Claude Code `SessionStart` hook starts it again (that is the documented behaviour).
- [ ] Unsupervised update: `tally update apply` swaps `bin\tally.exe` while the daemon runs (Windows allows renaming a running exe), the takeover starts the new daemon, and the old one exits. Repeat `tally update rollback`.
- [ ] `tally uninstall`: the Run value is gone; `bin\` is deleted a few seconds after the command exits (detached `cmd /c`); data stays unless `--purge-data`.

### 3.2 PATH
- [ ] After install, `[Environment]::GetEnvironmentVariable('Path','User')` ends with `...\tally\bin`, and the value type is still REG_EXPAND_SZ if it was (`reg query HKCU\Environment /v Path`).
- [ ] A **new** PowerShell, a new cmd.exe and Windows Terminal resolve `tally`. An already open terminal does not until restarted (expected; `WM_SETTINGCHANGE` reaches Explorer, not every console).
- [ ] An existing Path with `%USERPROFILE%` style entries and a trailing `;` is preserved byte for byte apart from the added entry.
- [ ] `tally uninstall` removes only the tally entry.

### 3.3 SmartScreen and Defender `[verify]`
- [ ] Download the zip in Edge (Mark of the Web), extract, run `tally.exe`. Record whether SmartScreen blocks the unsigned binary, the dialog text, and that "More info, Run anyway" works.
- [ ] `Unblock-File` or a PowerShell `Invoke-WebRequest` download: no prompt.
- [ ] Defender real-time protection on: install, daemon start, hook execution (about 60 ms budget) and update (rename of a new exe) all complete with no detection or quarantine. Record any false positive and Defender's signature version.
- [ ] Controlled folder access on (if enabled by default on the image): the daemon can still write `%LOCALAPPDATA%\tally`.

## 4. Claude Code integration (all OSes, real `claude`)

- [ ] Start from a clean profile: no `~/.claude`, `claude --version` records the version.
- [ ] `tally install --claude` runs `claude plugin marketplace add` and `claude plugin install tally@tally-local`; `claude plugin list --json` shows the plugin enabled with no `errors`.
- [ ] Start a real `claude` session in a scratch git repo, send a prompt: the hook event arrives (`tally events tail`), the day view shows the session.
- [ ] `tally claude status --json` is `ok`; the UI's Settings → Integrations agrees.
- [ ] Install with no `claude` on PATH: install prints the two manual commands and succeeds. Put `claude` on PATH, click Re-check in the UI: it recovers.
- [ ] Policy blockers: with a managed-settings file setting `allowManagedHooksOnly`, status reports the blocker and install does not claim success.
- [ ] `tally uninstall`: the plugin is uninstalled **before** the binary goes (run a Claude session right after: no hook error about a missing binary). Settings keep empty `{}` keys and the cache directory `~/.claude/plugins/cache/tally-local` stays; the output says so.
- [ ] `tally claude repair` after hand-deleting the marketplace folder re-renders and reinstalls.

### 4.1 MCP server (real `claude`)
- [ ] After `tally install --claude`, a **new** session's `/mcp` lists `plugin:tally:tally`, connected; `<data>/claude-marketplace/plugins/tally/.mcp.json` names `<data>/bin/tally` and `--data-dir <data>`.
- [ ] Ask Claude for today's timesheet: `get_day` runs (after the permission prompt) and the answer matches the Day screen. A Claude edit (create an entry) shows up live in an open Day screen; `undo` takes it back.
- [ ] Ask Claude to approve the day: Claude Code asks every time, also under `--permission-mode acceptEdits` and `bypassPermissions`, with no "don't ask again". Record the dialog.
- [ ] `review_day` is offered as a slash command; record its name.
- [ ] `tally claude mcp off`: `tally claude mcp status` says `off, rendered: no`; the open session's tools refuse (except `status`) within 30 s; after `/reload-plugins` (or a new session) `/mcp` no longer lists the server. `tally claude mcp on` brings it back.
- [ ] `tally stop`, then ask Claude about the day: the server starts the daemon by itself and answers.
- [ ] Windows: install under a profile whose path has a space (`C:\Users\First Last\…`). `.mcp.json` escapes it correctly and `/mcp` shows the server connected.
- [ ] Broad directory rules: ask Claude to "remember" an entry from a session run in your home directory (outside git). The draft comes back disabled with a test day and a warning naming the repos under it; asking Claude to create it enabled is refused. On Windows, also: with a repo at `C:\Users\First Last\src\x`, a `dir` rule for `c:\Users\First Last` (lower-case drive) is refused as broad, and a `~\notes` value is refused as not absolute with a readable message (only `~/` is expanded).
- [ ] Windows: with a Claude session holding `tally mcp` open, run `tally uninstall --purge-data`. Record what is left of `%LOCALAPPDATA%\tally` after the deferred delete (expected: the running `bin\tally.exe` cannot be deleted until the session closes; OPERATIONS.md, known limitations) and whether the output says so. Close the session and check that deleting the rest by hand works.

### 4.2 Codex (real `codex`)

Record `codex --version`. tally was tested with 0.169.0 (`codexcli.TestedVersion`); note any newer version.

- [ ] With an existing `~/.codex` history, start the daemon: past Codex turns appear on their days in the right repo lanes with a **CODEX** badge, and the Integrations Codex card shows the home "(found)", thread and file counts and the newest version. `tally doctor` `codex_sessions` is ok.
- [ ] Type a prompt in an interactive `codex` session in a scratch git repo: Live shows the session (Codex badge, `turn_started`) within a few seconds, and the day shows the turn once it completes. A `codex exec "…"` run shows as unattended.
- [ ] Resume a thread from a previous day in Codex and type a prompt: its new turn appears within 2 minutes (rescan), on today.
- [ ] With the daemon running, run `codex exec "…"` in a scratch git repo with a new commit: Live shows the session within a few seconds, and the commit appears on the day shortly after the run ends (the turn end nudges the git rescan).
- [ ] `/fork` a thread that has a few turns, then type a prompt in the fork. Record whether the fork's file (`forked_from_id` in its `session_meta`, no `subagent_history_start_ordinal`) copies the parent's lines, whether those keep the parent's timestamps and turn ids, and whether its `session_id` is the parent's. Check that the parent's turns on the day are not doubled (tool counts, a second session) (`codex-reader.md` §5, Forks).
- [ ] `tally install` with `codex` on PATH: it runs `codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>` and prints the notice; `codex mcp list` shows `tally`; `tally status` says `codex: mcp registered`. A new Codex session lists the tally tools; ask for today's timesheet and compare with the Day screen. Record whether Codex asks before calling `set_day_status`, and under which approval settings.
- [ ] `tally claude mcp off`: Codex's tally tools refuse (except `status`) within 30 s. `tally codex mcp off` removes the entry; `on` brings it back. The Integrations card's Register and Unregister do the same (macOS: the launchd daemon finds `codex` outside PATH).
- [ ] Turn **Read Codex sessions as activity** off: no new Codex turns appear; turn it on: the turns typed meanwhile appear.
- [ ] `tally uninstall`: the output says "Removed tally's MCP server from Codex", and `codex mcp list` no longer shows it.
- [ ] Windows: `codex` installed through npm only (`codex.cmd`), with a data directory whose path has a space: `tally codex mcp on` registers a working entry.

## 5. Upgrade from the previous release

- [ ] Install the previous release, use it for a day (or import real data), note `tally status` and the event count.
- [ ] `tally update check` offers the new version (from the real GitHub source, or `--source` pointing at a local copy of the release); `tally update apply` finishes with `update_ok`.
- [ ] Event count only grew; the pre-migrate backup exists in `backups/`; `auth.token` is unchanged and a browser session cookie still works (no new `tally open` needed).
- [ ] The plugin version in `claude plugin list` follows after the next session start (PLAN.md §11.1), and `plugin_version` on new events changes.
- [ ] `tally update rollback` returns to the previous version without losing the events created since the update (`backups/rollback-*.jsonl` exists).
- [ ] A forged update (valid archive, wrong signature) and an old signed release offered as "latest" are both refused with a verification error and change nothing.
- [ ] Offline: `tally update --from-file <archive>` with the `.minisig` next to it works with the network off.

## 6. Uninstall leaves nothing

Run on every OS after the sections above, with and without `--purge-data`.

- [ ] Without `--purge-data`: only `<data>` remains, with no `bin/`; autostart entry, PATH link or Path entry, plugin and marketplace registration are gone; no `tally` process; port closed.
- [ ] With `--purge-data`: `<data>` is gone (Windows: after the few-second delay); keychain items and `~/.claude/plugins/cache/tally-local` are the only residue and the output said so.
- [ ] Search the whole profile for leftovers: `find ~ -iname '*tally*' -not -path '*/.claude/plugins/cache/*'` (macOS/Linux), `Get-ChildItem -Recurse -Filter *tally* $env:USERPROFILE` (Windows), plus `launchctl list | grep -i tally` / `systemctl --user list-unit-files | grep tally` / the Run key.
- [ ] Install again after a purge: works from scratch (new token, new database).

## Record

| Date | OS and build | tally version | Tester | Failures or `[verify]` answers |
|---|---|---|---|---|
| | | | | |

# tally

![The tally day view: evidence lanes from the calendar and coding sessions above an approved timesheet, with a summary of hours per project](docs/images/day-view.png)

A local time tracker for people who work with Claude Code or Codex. It watches what you do (Claude Code and Codex CLI activity, calendar meetings, git commits, sleep), drafts a timesheet for each day, and lets you fix it in a web UI before you approve and export it.

tally keeps your data on your machine. It is one Go binary: a small daemon on `127.0.0.1`, an embedded web UI, and a Claude Code plugin that records hook events. tally itself sends nothing off the machine except calendar fetches from the providers you add, and update checks if you turn them on (they are off by default). Both go through an allowlist in code. There is no telemetry, the UI loads nothing from a CDN, and the `claude` CLI calls the daemon makes run with Claude Code's non-essential traffic disabled, so tally never causes Anthropic traffic of its own. The one way your timesheet can leave the machine is through Claude itself: the plugin also lets Claude read and edit your timesheet through MCP (on by default), and what Claude reads there while you ask it about your timesheet (project names, entry descriptions, meeting titles, commit subjects, never your prompts or commands) is sent by Claude Code to your Claude model provider. `tally claude mcp off` turns it off. When the `codex` CLI is installed, `tally install` registers the same server with Codex, under the same switch, and what Codex reads there goes to your Codex model provider.

- **Capture.** A user-level Claude Code plugin records every session in every repo. The hook never blocks or changes Claude. Codex CLI sessions are read from the session files Codex keeps under `~/.codex` (or `$CODEX_HOME`), with no hooks and nothing to set up.
- **Infer.** Turns, calendar meetings, commits and sleep become suggested time blocks, with evidence and a confidence level. Rules map repos, branches, paths and meetings to projects.
- **Review.** Lanes of evidence sit above an editable timesheet lane. Drag, resize, split, merge and fill gaps on a grid (15 minutes by default), with full keyboard support.
- **Approve and export.** Approve a day to lock it, then export approved days as CSV or JSON.

## Install

tally installs for the current user. It needs no admin rights.

1. Download the archive for your system from the GitHub Releases page of the project's repository (`thegoldenmule/tally`). The repository is private, so only people with access to it can download releases. The archive is named `tally_<version>_<os>_<arch>.tar.gz` (macOS and Linux) or `.zip` (Windows), for `darwin`, `linux` or `windows` on `amd64` or `arm64`. Download `checksums.txt` and `checksums.txt.minisig` too if you want to check the release signature (see [docs/OPERATIONS.md](docs/OPERATIONS.md#self-update)).
2. Unpack it and run `tally install` (`tally.exe install` on Windows).

On macOS, a binary downloaded with a browser carries the quarantine attribute. Clear it before the first run: `xattr -d com.apple.quarantine ./tally`. Binaries are unsigned.

**Updates are off by default in v0.1.0.** tally never contacts GitHub on its own. To update, download the new archive (with `checksums.txt` and `checksums.txt.minisig` next to it) and run `tally update --from-file <archive>`, which verifies the minisign signature before it installs. How to turn automatic updates on later is in [docs/RELEASING.md](docs/RELEASING.md#turning-updates-on).

`tally install` does the following, and `tally uninstall` reverses each step:

| Step | What changes |
|---|---|
| Binary | Copies itself to `<data>/bin/tally`. This copy is the one that self-updates, so run it from there. |
| PATH | Windows: adds `<data>\bin` to your user `Path`. macOS and Linux: links `~/.local/bin/tally` to the installed copy if that directory is on your PATH, otherwise prints the line to add. It never edits shell profiles. |
| Autostart | macOS: a launchd agent in `~/Library/LaunchAgents`. Linux: a `systemd --user` unit, or `~/.config/autostart/tally.desktop` without systemd. Windows: a value under `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`. Then it starts the daemon. |
| Claude plugin | Renders a local plugin marketplace in `<data>/claude-marketplace`, and (after asking, or with `--claude`) installs `tally@tally-local` at user scope through the `claude` CLI. Use `--no-claude` to skip. The plugin also declares tally's MCP server (see [Privacy](#privacy)); `--no-mcp` turns that off. |
| Codex | When the `codex` CLI is found, registers tally's MCP server with Codex through `codex mcp add tally -- …` (asking first if another server is named `tally`). Use `--no-codex` to skip. Reading Codex activity needs no install step. |
| UI | Opens the web UI, unless you pass `--no-open`. |

`<data>` is `~/Library/Application Support/tally` on macOS, `~/.local/share/tally` on Linux and `%LOCALAPPDATA%\tally` on Windows. Override it with `--data-dir` or `TALLY_DATA_DIR`.

## Quick start

1. Run `tally open`. It starts the daemon if needed and opens your browser with a one-time sign-in link. The browser then keeps a session that lasts 7 days from your last visit; run `tally open` again after that.
2. Use Claude Code as usual. New sessions are captured from the moment the plugin is installed, and tally also reads the transcripts Claude Code keeps on disk (30 days by default) to fill in earlier activity. Codex sessions, past and new, are read from Codex's session files.
3. Open the **Day** screen (the home page). Suggested blocks appear as ghost blocks in the Suggested lane. Click the check mark on a block to accept it, or press **Accept all suggestions**.
4. Add projects on **Projects** and rules on **Rules** so that suggestions map to the right project. In the day view, **Remember this** turns a project assignment into a rule.
5. Fill or mark the hatched gaps, resolve conflicts, then press **Approve day**. **Review** shows only what is still unresolved.
6. Press **Export** on the day, or export a whole week from the **Week** screen. Files land in `<data>/exports/`; on the Week screen, **Copy** exports and puts the file's text on the clipboard as well.

The screens and their shortcuts are described in the [user guide](docs/USER-GUIDE.md).

## Privacy

- **Stored:** events (what happened and when), derived tables, and, as separate deletable blobs, the free text of prompts, commands and Claude's or Codex's last messages. The hook records only an allowlist of fields, and the Codex reader decodes only turn times, folders, git details and those three texts; tool output and file contents are never stored.
- **Retention:** prompt and command text is purged after 90 days by default (setting `prompt_retention_days`; `0` stores none, `-1` keeps everything). Events stay, so the timesheet is unaffected.
- **Purge now:** `tally purge --kind text --before 2026-10-01` deletes stored text older than a date.
- **Backups** are full copies of the database, so they keep purged text until they are pruned (7 daily backups by default). Rollback backups and failed-update backups are pruned along with text retention and removed by `tally purge`, and `hook_payload` blobs are purged with text retention. After a purge the database is checkpointed and its freed pages are zeroed (`secure_delete`). Database files are mode `0600`.
- **Claude (MCP):** while the Claude plugin is installed, Claude can read and edit your timesheet through tally's MCP server. When you ask it to, the timesheet data it reads (projects, entries and their descriptions, meeting titles, repo and branch names and root paths, directory paths, which can contain your user name, commit subjects, and rule values such as an organizer address you typed into a rule) goes into the conversation and so to your Claude model provider; prompt and command text, meeting links and calendar secrets never do. Turn it off with `tally claude mcp off`, `tally install --no-mcp` or the switch in Settings → Integrations. Details are in the [user guide](docs/USER-GUIDE.md#claude-mcp).
- **Codex:** tally only reads Codex's session files and changes nothing in Codex except the optional MCP entry (`tally codex mcp off` removes it; `tally install --no-codex` never adds it). The **Read Codex sessions as activity** switch in Settings → Integrations turns the reader off. Details are in the [user guide](docs/USER-GUIDE.md#codex).
- **Calendar secrets** (ICS URLs, CalDAV passwords) live in the OS keychain. Headless Linux without a Secret Service falls back to a `0600` file, and `tally doctor` warns about it.
- Details, including the security model, are in [docs/OPERATIONS.md](docs/OPERATIONS.md).

## Uninstall

```
tally uninstall                 # keeps your data
tally uninstall --purge-data    # also deletes the data directory (asks first; -y skips the question)
```

The Claude plugin is removed first, so hooks never point at a missing binary, then tally's MCP entry in Codex (only when it is this install's). Claude Code keeps its own plugin cache under `~/.claude/plugins/cache/tally-local`; that folder stays.

## Build from source

You need Go 1.27, Node 22 or later, pnpm 10 or later, git and [go-task](https://taskfile.dev) (`go install github.com/go-task/task/v3/cmd/task@v3.54.0`).

```
task setup     # the pinned Go tools and the UI dependencies
task build     # UI, then bin/tally
task check     # generated-file drift, lint, Go tests, lifecycle test, UI unit tests
task e2e       # Playwright against the mocks and a real daemon
task dev       # daemon in dev mode plus the Vite dev server
```

`task check` is what every change must pass. CI runs it on Linux and Windows, and macOS is verified locally. The architecture and the original plan are in [docs/PLAN.md](docs/PLAN.md).

## Documentation

- [User guide](docs/USER-GUIDE.md): every screen, Claude (MCP), Codex, how inference works, time zones, the command reference, troubleshooting.
- [Operations](docs/OPERATIONS.md): data directory, backups, retention, rebuild, logs, self-update, security model, release and repo setup.
- [Releasing](docs/RELEASING.md): how a signed release is built, published and verified, and how to turn updates on.
- [VM checklist](docs/VM-CHECKLIST.md): the manual checks CI cannot do.
- [Event catalog](docs/EVENTS.md): every event type, generated from the code.

tally is released under the [MIT License](LICENSE).

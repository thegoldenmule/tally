# Claude Code hook payload fixtures (C0)

Real hook stdin payloads captured on 2026-11-03 from **Claude Code 2.1.317** (native install,
macOS 26 / Darwin 25.3.0 arm64, `--model haiku`, which reports as `claude-haiku-5-5`). Findings and
answers to the plan's `[verify]` items are in [`docs/handoffs/C0.md`](../../../docs/handoffs/C0.md).

Each `*.json` file at the top level is **one hook's stdin, verbatim apart from anonymization**. Field
names, field order, JSON types and id formats are unchanged.

Anonymization (done by `_capture/make_fixtures.py`):
- home → `/Users/me`, user name → `me`; temp repos → `/Users/me/src/acme-api` and `/Users/me/src/acme-web`
  (remote `https://example.com/acme/acme-api.git`, branch `feature/ABC-123`); the encoded transcript dir
  becomes `-Users-me-src-acme-api`.
- the capture binary → `/Users/me/Library/Application Support/tally-capture/bin/capture-hook`
  (the space is deliberate: exec form ran it without quoting problems).
- `CLAUDE_CODE_MESSAGING_TOKEN` → zeros; transcript `accountUuid` / `organizationUuid` → fixed fake UUIDs.
- Prompts are the innocuous strings the driver sent. `compact_summary` and `last_assistant_message`
  longer than 600 chars, and long text blocks in the `Agent` tool response, end in
  ` …[shortened for fixture]`.
- `session_id`, `prompt_id`, `tool_use_id`, `agent_id` and timestamps are the real (random) values.
  Files from the same run share ids, so they can be joined.

"print" = headless `claude -p`; "interactive" = TUI driven by `expect` in a pty.
All sessions ran with the throwaway plugin via `--plugin-dir`, except where noted.

## Lifecycle

| File | Event | How it was produced |
|---|---|---|
| `SessionStart.startup.print.json` | SessionStart `source=startup` | `claude -p` (no `model`, no `scratchpad_dir`, no `prompt_id`) |
| `SessionStart.startup.interactive.json` | SessionStart `startup` | interactive `claude` (adds `model`, `scratchpad_dir`) |
| `SessionStart.resume.json` | SessionStart `resume` | `claude -p --continue` (adds `seconds_since_last_response`, `context_tokens`, `prompt_cache_likely_expired`, `estimated_cache_write_usd`) |
| `SessionStart.resume.interactive.json` | SessionStart `resume` | interactive `claude --continue` |
| `SessionStart.fork.json` | SessionStart `fork` | `claude -p --resume <id> --fork-session` (new `session_id`, no link to the parent) |
| `SessionStart.compact.json` | SessionStart `compact` | interactive `/compact` (carries the `/compact` `prompt_id` and `model`) |
| `SessionStart.compact.print.json` | SessionStart `compact` | `claude -p "/compact" --resume <id>` |
| `SessionStart.clear.json` | SessionStart `clear` | interactive `/clear` (**new `session_id`**, no `prompt_id`) |
| `SessionEnd.other.print.json` | SessionEnd `reason=other` | end of every `claude -p` run |
| `SessionEnd.clear.json` | SessionEnd `clear` | interactive `/clear` (old `session_id`) |
| `SessionEnd.prompt_input_exit.slash-exit.json` | SessionEnd `prompt_input_exit` | interactive `/exit` |
| `SessionEnd.prompt_input_exit.ctrl-d.json` | SessionEnd `prompt_input_exit` | interactive double Ctrl-D |
| `SessionEnd.other.ctrl-c.json` | SessionEnd `other` | interactive double Ctrl-C |
| `SessionEnd.other.terminal-closed.json` | SessionEnd `other` | pty closed under a running interactive session (SIGHUP) |

## Turns

| File | Event | How it was produced |
|---|---|---|
| `UserPromptSubmit.print.json` | UserPromptSubmit | `claude -p "…"` (`prompt` field; no `source` field yet) |
| `UserPromptSubmit.interactive.json` | UserPromptSubmit | typed prompt, `permission_mode=auto` (the user's default mode) |
| `Stop.json` | Stop | end of a `-p` turn (`last_assistant_message`, `stop_hook_active`, `background_tasks`, `session_crons`) |
| `Stop.interactive.json` | Stop | end of an interactive turn |
| `StopFailure.model_not_found.json` | StopFailure `error=model_not_found` | `--model claude-nonexistent-model-9` |
| `StopFailure.authentication_failed.json` | StopFailure `error=authentication_failed` | session with an empty `CLAUDE_CONFIG_DIR` (not logged in); hooks still fire |
| `PreToolUse.Bash.interrupted.json` | PreToolUse | Escape pressed while `ping` ran: **nothing else fired for that turn** (no PostToolUse/PostToolUseFailure/Stop) |

## Tools (PreToolUse / PostToolBatch / PermissionRequest were registered for discovery only)

| File | Event | How it was produced |
|---|---|---|
| `PreToolUse.Read.json` | PreToolUse Read | `-p` tools run |
| `PostToolUse.Read.json` | PostToolUse Read | `tool_response` = `{type, file{filePath, content, numLines, startLine, totalLines}}` |
| `PostToolUse.Glob.json` / `PostToolUse.Grep.json` | PostToolUse | `tool_input.pattern`; response lists `filenames` |
| `PostToolUse.Edit.json` | PostToolUse Edit | response includes `originalFile` and `structuredPatch` (full file text!) |
| `PostToolUse.Bash.json` | PostToolUse Bash | `tool_input.command` + `description`; response `{stdout, stderr, interrupted, isImage, noOutputExpected}` |
| `PostToolUse.Bash.cd.json` | PostToolUse Bash `cd sub` | top-level `cwd` already shows the **new** directory |
| `PostToolUse.Bash.cwd-reset.json` | PostToolUse Bash | `cd` outside the allowed dirs: Claude resets the shell; `stderr` says "Shell cwd was reset to …" |
| `PostToolUse.Agent.json` | PostToolUse Agent | subagent result (`agentId`, `agentType`, `content`, `usage`, `totalDurationMs`, …) |
| `PostToolUse.Glob.in-subagent.json` | PostToolUse inside a subagent | adds `agent_id`, `agent_type` |
| `PostToolUseFailure.Bash.json` | PostToolUseFailure Bash | `cat does-not-exist.txt` (`error` text, `is_interrupt`, `duration_ms`; no `tool_response`) |
| `PostToolUseFailure.Read.json` | PostToolUseFailure Read | Read of a missing file |
| `PostToolBatch.json` | PostToolBatch | after each tool batch (`tool_calls[]` with `tool_response` as text) |
| `PermissionRequest.Bash.json` / `PermissionRequest.Bash.addRules.json` | PermissionRequest | `--permission-mode default`, Bash `touch` / `ping` (`permission_suggestions`) |

## Subagents, compaction, notifications, cwd

| File | Event | How it was produced |
|---|---|---|
| `SubagentStart.Explore.json` / `SubagentStop.Explore.json` | SubagentStart/Stop | `Agent` tool with `subagent_type: "Explore"` (`agent_transcript_path`) |
| `SubagentStop.internal-compact.json` | SubagentStop, `agent_type: ""` | internal agent during `/compact`; **no matching SubagentStart** |
| `SubagentStop.internal-after-turn.json` | SubagentStop, `agent_type: ""` | internal agent ~1 s after most interactive turns' Stop (probably the session-title generator: transcripts gain `ai-title` lines); no SubagentStart |
| `PreCompact.manual.json` / `PostCompact.manual.json` | Pre/PostCompact `trigger=manual` | interactive `/compact` (`custom_instructions`, `compact_summary`) |
| `Notification.permission_prompt.json` | Notification `notification_type=permission_prompt` | ~6 s after a permission dialog opened (`message: "Claude needs your permission"`) |
| `Notification.idle_prompt.json` | Notification `idle_prompt` | 60 s after a turn ended with no keystrokes (`message: "Claude is waiting for your input"`) |
| `CwdChanged.json` / `CwdChanged.other-repo.json` | CwdChanged (`old_cwd`, `new_cwd`) | Bash `cd` — **only fires when a settings-level CwdChanged hook also exists** (here via `--settings`); a plugin-only registration never fires |

## Other files

- `spool/*.json` (added in Phase 1, C1): one **reference spool record** per top-level payload above, with
  the same file name, redacted per PLAN.md §4.3 step 3 and valid under `spool.Parse`. `id`,
  `received_at`, `pid`, `ppid` and `tool_response._bytes` (compact-JSON length here; the hook measures
  stdin bytes) are synthetic: normalize them when using these as hook goldens.
- `env/*.json`: argv, process cwd and the `CLAUDE*`/`AI_AGENT` environment the hook process saw, for
  print mode, interactive mode, an installed (marketplace) plugin, and a tool event inside a subagent.
- `cli/*.json`, `cli/commands.jsonl`: output shapes of `claude plugin list --json`,
  `claude plugin marketplace list --json`, install/update/uninstall `--json`, and the config files the
  CLI writes (captured in an isolated `CLAUDE_CONFIG_DIR`).
- `transcript/*.jsonl`: one line per distinct transcript line shape (`type`/`subtype`), with message
  text, tool input/results, API request bodies and attachments replaced by `<…>` placeholders.
  `print-subagent-cwd*.jsonl` is the `-p` session with the Explore subagent and the `cd` steps (plus the
  subagent's own transcript); `interactive-compact-clear.jsonl` is interactive session 1.
- `_capture/`: the capture hook (`capture-hook/main.go`), the plugin renderer, an example rendered
  `hooks.json`, the expect scripts and the driver. Regenerate everything with
  `testdata/fixtures/hooks/_capture/run-capture.sh` (needs a logged-in `claude`, `go`, `python3`, `expect`).

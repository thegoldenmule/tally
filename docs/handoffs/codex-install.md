# WP codex-install handoff: tally's MCP server in Codex, and agent-neutral MCP

| | |
|---|---|
| Branch | `codex/install`, from `0e42e66` (codex-contracts) |
| Date | 2026-11-17 |
| Local OS | macOS (Darwin 27.2.0 arm64) |
| Plan | docs/CODEX-PLAN.md §3.6 (install, uninstall, status, MCP), §6 "Lifecycle", §7 item 5 |

## Summary

- **Wrapper** (`internal/codexcli`): drives the `codex` CLI the way `internal/claudeplugin/manager.go` drives `claude`. It looks codex up on PATH, then in the usual install locations. Each call has a timeout (30 s by default) and a hidden window on Windows, and errors carry stderr. Every call runs from the user's home directory, because Codex layers a project's `.codex/config.toml` over the global one from its cwd. tally never edits `~/.codex/config.toml` itself.
- **`tally install`**: when codex is found, step 4b registers tally's server with Codex. It runs right after the plugin step and its MCP notice, before the UI:
  `codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>`.
  The command and args are the ones `.mcp.json` names (`claudeplugin.MCPCommand` and `MCPArgs`). The step never fails the install.
  - **`--no-codex`** skips the step. Codex is never run.
  - **Already registered** with the same command: the step does nothing and prints "already registered".
  - **Ours but stale**: `tally mcp --data-dir <this data dir>` from another tally binary (for example the downloaded copy). It is replaced without asking.
  - **Another server named `tally`**: the step asks before replacing it. With stdin not a character device, it prints a warning and leaves the entry. A "no" leaves it too. Both messages name `tally codex mcp on --replace`.
  - **`mcp.enabled` off** (`--no-mcp`, or an earlier off): nothing is registered, and the step says so. An existing entry of ours is kept, with a note that it refuses every tool but `status`. Removing it is `tally codex mcp off`.
  - **No codex**: one informational line.
- **`tally uninstall`**: runs `codex mcp remove tally` when the entry is this install's. It runs right after the Claude plugin, while the binary still exists. A foreign entry is left alone with a line saying so. With no codex, or no entry, nothing is printed. Failures are warnings that give the manual command.
- **`tally status`**: a `codex:` line (`mcp registered`, `mcp not registered`, `codex not found`, `mcp registered with …`). `--json` has `codex_mcp`. `tally claude status` is unchanged.
- **`tally codex status|mcp on|off`** (`cmd/codex.go`): `status` shows the CLI path, the registration, tally's command and the shared `mcp.enabled` setting, with advice; `--json` is available. `mcp on` and `mcp off` register and remove the entry; `--replace` acts on a foreign entry. Neither touches `mcp.enabled`.
- **MCP server** (`internal/mcpserver`):
  - The instructions now say "built from coding-agent activity (Claude Code, Codex), calendar meetings and commits".
  - `get_day` with `detail: full`: the key `claude` is now `agents`. There is one item per lane, branch and agent, and each item has `agent` (`claude` | `codex`).
  - `suggest_rule` `based_on.kind` is `agent` (it was `claude`).
  - The descriptions and the version-skew advice name both agents. The tools golden is updated, and the privacy canary passes.

## Files

| File | What |
|---|---|
| `internal/codexcli/codexcli.go` | `Client`, `Config`, `Runner`, `ErrCLINotFound`, `Path`, `Available`, `ListMCP`, `GetMCP`, `AddMCP`, `RemoveMCP`, `Server`, `Transport`, lookup (`CLIFallback`, `wellKnownCLIPaths`) |
| `internal/codexcli/registration.go` | `ServerName`, `State`, `Registration`, `Want`, `Client.Registration`, `Register`, `Unregister`, `Registration.Summary` |
| `internal/codexcli/hidewindow_{windows,other}.go` | `CREATE_NO_WINDOW` on Windows |
| `internal/codexcli/codexcli_test.go` | argv, JSON shapes (nulls, env), get → list fallback, no CLI, every state, lookup |
| `internal/runtime/install/install.go`, `_test.go` | `Installer.Codex` and `Installer.CodexUninstall` hooks; `TestInstallCodex` (order) |
| `cmd/codex.go`, `cmd/codex_test.go` | the `codex` command group, `installCodex`, `uninstallCodex`, `codexStatusLine`; tests use a fake runner, and the default test client names a missing codex |
| `cmd/install.go`, `cmd/uninstall.go`, `cmd/status.go` | `--no-codex`, the hooks, the `codex:` line and `codex_mcp` |
| `internal/mcpserver/server.go`, `tools_read.go`, `tools_catalog.go`, `remember.go` (+ tests, `testdata/tools.golden.json`) | Agent-neutral text, `agents[]` with `agent`, `based_on.kind: agent` |
| `internal/e2e/lifecycle/codex_test.go`, `sandbox_test.go`, `lifecycle_test.go`, `mcp_test.go` | The fake codex, the `codex` subtest, checks in install, mcp off and uninstall |
| `docs/MCP-PLAN.md` | The `get_day` row names `agents[]` |

## Codex CLI syntax (verified against the 0.169.0 source, `codex-rs/cli/src/mcp_cmd.rs`)

| Call | Source fact |
|---|---|
| `codex mcp add tally -- <cmd> <args…>` | `AddArgs { name, transport_args }`. The stdio `command: Vec<String>` is `trailing_var_arg`. The first element becomes `command` and the rest `args`. `--env KEY=VALUE` exists but is not used. `servers.insert(name, …)` replaces an entry of the same name. The global config is written through `ConfigEditsBuilder::replace_mcp_servers`. Output: "Added global MCP server 'tally'." |
| `codex mcp remove tally` | Global servers only (`find_codex_home` + `load_global_mcp_servers`). Exit 0 with "No MCP server named 'tally' found." when the entry is absent |
| `codex mcp get tally --json` | `{name, enabled, disabled_reason, transport, enabled_tools, disabled_tools, startup_timeout_sec, tool_timeout_sec}`. When absent it fails through `bail!("No MCP server named '{name}' found.")` (exit 1, stderr) |
| `codex mcp list --json` | A pretty-printed array sorted by name: `{name, enabled, disabled_reason, transport, startup_timeout_sec, tool_timeout_sec, auth_status}`. `[]` when empty. `list` also computes OAuth status, so `get` is used for lookups |
| transport | `{"type":"stdio","command","args","env","env_vars","cwd"}` or `{"type":"streamable_http","url","bearer_token_env_var",…}` |
| names | `validate_server_name`: ASCII letters, digits and `- _ : @ / .` (mirrored in `validName`) |

Install locations come from `scripts/install/install.sh` (`$CODEX_INSTALL_DIR`, else `~/.local/bin`) and `install.ps1` (`%LOCALAPPDATA%\Programs\OpenAI\Codex\bin`). npm, bun and Homebrew locations are added as for claude. The real `codex` binary was never run, and `~/.codex` was never touched. All tests use a fake codex.

## Wrapper API for wp/codex-surface (Integrations page, doctor `codex_mcp`)

```go
c := codexcli.New(codexcli.Config{})                // Env, Dir, Run, Timeout, CLI optional
path, err := c.Path()                               // codexcli.ErrCLINotFound without codex
r, err := c.Registration(ctx, dataDir, exe)         // exe: compose.InvokedExe(), as the plugin manager uses
// r.State: codexcli.StateRegistered | StateAbsent | StateOther | StateNoCLI (no error when codex is missing)
// r.Ours: the entry runs `tally mcp --data-dir <dataDir>` (maybe another binary); r.Server: Codex's entry
// r.Command, r.Args: what tally registers; r.Summary(): "mcp registered", …
err = c.Register(ctx, r)                            // codex mcp add tally -- r.Command r.Args...
err = c.Unregister(ctx)                             // codex mcp remove tally
```

- Doctor `codex_mcp`:
  - OK on `StateRegistered`.
  - Warn on `StateOther` with `r.Ours`: "run `tally codex mcp on`".
  - Info or warn on `StateOther` without `r.Ours`: another server uses the name.
  - Info on `StateAbsent` and `StateNoCLI`.
  - Use a short timeout: `cmd` uses 10 s.
- A UI "register" button can call `Register(ctx, r)` when `r.State` is `StateAbsent`, or when `r.Ours`. It must confirm before a foreign entry.
- In the daemon, PATH is minimal (launchd), so the fallback locations matter. `CLIFallback = false` turns them off in tests that must not find a real codex.

## Tests and commands (local macOS)

| What | Result |
|---|---|
| `go test ./internal/codexcli ./cmd ./internal/runtime/install ./internal/mcpserver` | pass |
| `task lifecycle` (`TestLifecycle`; real binaries, sandboxed HOME, fake claude and fake codex, `CODEX_HOME` in the sandbox) | **PASS**, every subtest including the new `codex` subtest |
| `task check` | exit 0 (§Acceptance) |
| `GOOS=windows` and `GOOS=linux` `go vet` (changed packages) | clean |

What the lifecycle covers:
- `install` runs `mcp add tally -- <bin> mcp --data-dir <data>` while the binary exists, after the plugin step; `tally status` shows `codex: mcp registered`.
- A reinstall makes no add or remove call.
- `--no-codex` makes no codex call and prints nothing about Codex.
- A foreign entry survives an install. `codex mcp on` without `--replace` exits 1; with it, the entry is replaced. `codex status`, `codex mcp off` and `on` work.
- `install --no-mcp` keeps the entry and says so.
- `uninstall` prints "Removed tally's MCP server from Codex" between the plugin and autostart lines, and calls `mcp remove tally` with `bin=true`. The `--purge-data` re-run prints nothing about Codex.

## Acceptance

`task check` on `codex/install` exits 0:
- gen:check is clean.
- Lint passes: vet, staticcheck, tsc and oxlint.
- `go test ./...` passes, with 66 packages ok plus `TestLifecycle`. All of its subtests pass, including `codex`.
- Vitest: 31 files and 715 tests pass.

## Deviations from the plan, and why

- **A stale entry of ours is replaced without asking.** The plan asks before replacing "a `tally` entry with a different command". This WP asks only when the entry is not this install's. That means a different data dir, a non-tally binary or an HTTP server. An entry that runs `tally mcp --data-dir <this data dir>` from another binary path is tally's own, for example from `tally codex mcp on` run with the downloaded copy, so it is updated silently.
- **"Non-interactive" uses the existing `isTerminal`**, which is true for any character device. With stdin at `/dev/null` (the lifecycle), install asks and reads EOF as "no". The result is the same as the warning: the entry is left, with the `--replace` hint. A pipe or a file skips the question. `golang.org/x/term` is not a dependency, so `isTerminal` is unchanged.
- **`mcp.enabled` off keeps an existing registration.** The Claude path removes `.mcp.json` when MCP is off. For Codex, install only skips adding the entry. The server's gate already refuses every tool but `status` while the setting is off, and removing someone's Codex config on a reinstall felt too strong. `tally codex mcp off` removes it.
- **`tally codex mcp on|off` do not change `mcp.enabled`.** That setting is shared by every agent (`tally claude mcp on|off`, the Integrations switch). The Codex commands only add or remove the Codex entry.
- **`GetMCP` instead of `list` for lookups.** `codex mcp list` computes OAuth status for every server, which is slower and can reach the network for HTTP servers. `ListMCP` exists as asked, and `GetMCP` falls back to it when `get`'s reply cannot be classified.
- **MCP output renames beyond `get_day`.** `suggest_rule` `based_on.kind` is now `agent` instead of `claude`, for the same reason as the lanes key. Clients that compared it with `"claude"` need the new value.
- **No quiet environment for codex calls.** Unlike claude, the Codex source shows no telemetry switch for `mcp` subcommands. Calls inherit the caller's environment, which also carries `CODEX_HOME`.
- **`tally status` spawns `codex mcp get`** once, bounded at 10 s. When codex is missing, it is only a PATH lookup.

## [verify]

- `codex mcp add` on Windows through an npm `codex.cmd` shim: arguments go through cmd.exe. The lookup prefers `codex.exe`, which is on PATH or in `%LOCALAPPDATA%\Programs\OpenAI\Codex\bin`. A data dir with spaces or `%` under a shim-only install has not been tried.
- A real `codex mcp add tally -- …` followed by a Codex session that lists the `tally` tools belongs to the manual run (`wp/codex-docs`). It is not done here, by instruction.

## Notes for the next packages

- **wp/codex-surface:**
  - `codexcli.Client.Registration` gives the Integrations panel's "MCP registered" state, and the API above covers the register button and the doctor check.
  - `cmd/codex.go` `codexAdvice` has the advice texts.
  - The MCP `get_day` output now uses `agents`. The API and DayModel keys were already renamed in codex-contracts.
- **wp/codex-docs:**
  - Document `tally install --no-codex` and `tally codex status|mcp on|off [--replace]`.
  - Add the `codex:` status line, and the uninstall step that removes the Codex entry.
  - Explain that `mcp.enabled` is shared, and that while it is off install does not register with Codex.
  - Note the privacy line: what you ask Codex about is sent to your Codex model provider.
  - The USER-GUIDE text "start a new Claude session" for version skew can now say "Claude Code or Codex session".
- **Merge note:** `internal/mcpserver/testdata/tools.golden.json` changed. Regenerate with `go test ./internal/mcpserver -run TestToolsGolden -update` if another branch touches tool descriptions.

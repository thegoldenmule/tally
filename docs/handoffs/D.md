# Handoff: WP D, runtime and server

| | |
|---|---|
| Branch | `wp/D`, rebased onto `origin/main` at `0ff8daf` (PR #5 merged); PR #9 |
| Date | 2026-11-03 (revision 2: security review fixes, see §8) |
| Local OS | macOS (Darwin 25.3.0 arm64), Go 1.27.0 |

## 1. Summary

**`internal/runtime`** (the C6 stubs are now implemented; the package still depends only on the standard library and `golang.org/x/sys`, enforced by `TestImportsStayLight` through `go list -deps` for darwin, linux and windows):
- `ResolveDataDir`: flag, then `TALLY_DATA_DIR`, then `xdg.DataHome/tally`. The xdg rules are reimplemented here, not imported, because adrg/xdg's init reads files and the hook imports this package. A test compares the result with adrg/xdg.
- `ReadDaemonInfo`: checks that the pid is alive (`kill(pid, 0)` on Unix, `OpenProcess` plus `GetExitCodeProcess` on Windows). A missing file, a garbage file, a dead pid or a reused pid (recorded `proc_start` identity differs, §8 H1) gives `ErrNoDaemon`.
- `WriteDaemonInfo` writes temp-then-rename with mode 0600. `RemoveDaemonInfo` only removes the file if it still names our pid.
- `LoadOrCreateToken` and `ReadToken`: a 256-bit hex token in 0600 `auth.token`. It is stable and never replaced. Creation is atomic against concurrent creators (temp file plus `os.Link`). `TokenEqual` compares in constant time.
- `EnsureDaemon`: does nothing if a daemon is alive. If a plist or unit exists it runs `launchctl kickstart gui/<uid>/<label>` or `systemctl --user start --no-block tally.service`, with a 1 s timeout. If that fails or nothing is installed, it calls `SpawnDetached(<exe> daemon --data-dir <data>)` with `ChildEnv`, cwd set to the data dir and std streams on the null device. Inside `go test` it returns `ErrEnsureInTest`, so a hook test can never spawn a test binary or touch the real service manager.
- `SpawnDetached` uses `Setsid` on Unix and `DETACHED_PROCESS|CREATE_NEW_PROCESS_GROUP|CREATE_NO_WINDOW` on Windows. It returns the pid and does not wait.
- Other exports: `ServiceName`, `LaunchdLabel` (`io.github.thegoldenmule.tally`), `LaunchAgentPath`, `SystemdUserUnitPath`, `DaemonArgs`, `EnsureDirs`, `WriteFileAtomic`.

**Subpackages of `internal/runtime`:**
- `lock`: single instance through gofrs/flock (`TryAcquire`, `ErrHeld`, `Held`).
- `logging`: slog JSON, a `RotatingWriter` (5 files of 5 MB), and redaction.
  - Redaction runs as `ReplaceAttr` and works two ways:
    - by key: words such as token, secret, cookie, prompt, command, url, ics, caldav;
    - by value: bearer and basic credentials, 32+ hex secrets, the `tally_session` cookie, and URL paths, queries and userinfo.
  - Tests cover both, plus nested groups, errors and Stringers.
- `sleep`: `Detector`, an `app.Service`. It ticks every 30 s and compares `Round(0)` wall-clock times. A gap of more than tick + 2 min appends `system.suspended{start, end}` to `SystemStream`. Tested with a scripted clock against `storetest`.
- `autostart`: the `Manager` interface (`Install`, `Uninstall`, `Installed`, `Start`, `Supervised`, `Location`). `For(env)` and `All(env)` pick the implementation:
  - **macOS:** a launchd user agent through kardianos `LaunchdConfig`. `RunAtLoad`, `KeepAlive = {SuccessfulExit = false}`, `ThrottleInterval 10`, `TALLY_SUPERVISOR=launchd`, stdout and stderr to `/dev/null` (the daemon logs to `logs/daemon.log` and crash output to `logs/crash.log`).
  - **Linux:** a systemd user unit through kardianos `SystemdScript`. `Restart=on-failure`, `RestartSec=2`, `SuccessExitStatus=0`, `WantedBy=default.target`, `TALLY_SUPERVISOR=systemd`. Install warns unless `loginctl` reports `Linger=yes`. Without a reachable user manager it falls back to `~/.config/autostart/tally.desktop`.
  - **Windows:** an HKCU Run value. kardianos is not linked on Windows at all (build tags).
  - The files are rendered by this package (`RenderLaunchdPlist`, `RenderSystemdUnit`, `RenderDesktopEntry`, `RunKeyValue`) and handed to kardianos as templates with no template actions, so the validated bytes are exactly the bytes written.
  - Three guards keep tests away from real autostart:
    - `DefaultEnv` refuses inside `go test`;
    - the kardianos-backed `Install`/`Uninstall`/`Start` refuse inside `go test`;
    - the launchd manager refuses when the home it was given is not the account home. kardianos writes under `user.Current().HomeDir` and ignores `$HOME`.
- `winreg`: a `Key` interface plus `Memory` fake. The real HKCU implementation and `BroadcastEnvironmentChange` (WM_SETTINGCHANGE) are Windows-only.
- `pathenv`:
  - `Symlink` (macOS/Linux): links `~/.local/bin/tally` only if `~/.local/bin` is on PATH. Otherwise it prints the one `export PATH=…` line. It never edits shell profiles, never clobbers a regular file, and only removes its own link.
  - `Registry` (Windows): adds `<data>\bin` to the HKCU user `Path`, keeping `REG_EXPAND_SZ`. Comparisons are case-insensitive and %VAR%-aware. It broadcasts the change.
- `install`: `Installer.Install` and `Installer.Uninstall` implement §10.3, with every side effect injected.
  - Install: stop a running daemon, copy the binary (temp then rename), set up PATH, register autostart, start the daemon (through the service manager if supervised, else detached), render the plugin, ask about or install the plugin (`ErrCLINotFound` prints the manual commands), then open the UI.
  - Uninstall: the plugin goes **first**. If that fails with anything except "CLI missing", uninstall stops and removes nothing. Then autostart (every mechanism), the daemon, PATH, and `<data>/bin`. `--purge-data` removes the whole data dir. On Windows a running exe inside the target is removed after exit by a detached `cmd /c ping … & rmdir`.
  - Also here: `UnavailablePlugin`, a stand-in `claudeplugin.Manager` until Phase 3 wires WP A's; `IsRunning`, `StopDaemon` (HTTP stop, wait for exit; kills only a proven tally process, §8 H1), `SpawnDaemon` and `WaitReady`.
- `client`: the CLI side. It reads `daemon.json` and `auth.token`, sends `Authorization: Bearer`, uses no proxy and never follows redirects. `Health` checks that the pid matches. Also `Stop`, `AuthCode`, `WaitReady`, `WaitExit` and `OpenBrowser`.
- `doctor`:
  - `Check`, `Result`, `Report`, `Run` (a panicking check fails instead of crashing), `Print`, and `WriteBundle` (a local zip with only `report.json` and the logs).
  - Built-in checks: `data_dir`, `auth_token`, `daemon`, `lock`, `autostart`, `binary`, `path`, `spool` (backlog and quarantine), `logs`, `clock` (zone and tzdata).
  - **Extension point:** `doctor.Register(Check{Name, Run})` for B (DB integrity), A (Claude status), F (calendars), G (update source and egress).

**`internal/runtime/egress`**, hardened without API changes. Additive only: `ReasonAddressNotAllowed` and `AddressAllowed`.
- Its own transport ignores `HTTP(S)_PROXY` and requires TLS 1.2 or later.
- The dialer re-checks the rules and resolves the name itself. It refuses link-local addresses (cloud metadata), unspecified and multicast addresses, and loopback for a non-loopback name (DNS rebinding onto the daemon). It then dials the vetted IP. Private (RFC 1918, ULA) addresses are allowed only for IP-literal or `.local`/`.lan` rule hosts, or with `AllowRule.AllowPrivate` (§8 L7).

**`internal/api/server`**, the server construction:
- `New(Config)` mounts `api.New` and wraps it in these layers, outermost first:
  1. security headers: CSP `default-src 'self'; img-src 'self' data:; base-uri 'none'; object-src 'none'; frame-ancestors 'none'; form-action 'self'`, `X-Frame-Options: DENY`, nosniff, no-referrer, same-origin COOP and CORP, `no-store` off the UI, and never any `Access-Control-*`;
  2. a Host allowlist: anything else gets **421**;
  3. a `localhost:<port>` → `127.0.0.1:<port>` **307** redirect;
  4. `http.NewCrossOriginProtection()`, which in dev mode trusts `http://localhost:<VITE_PORT>` (dev mode also allows that Host);
  5. authentication.
- Authentication:
  - `/api/*` takes a bearer token or the cookie; otherwise a 401 problem JSON.
  - `/auth/code` and `/control/*` take the **bearer only**, so a page holding the cookie cannot mint codes or stop the daemon.
  - The UI takes a cookie or bearer; otherwise the static 401 "Run `tally open`" page (no scripts, no inline style, loads nothing).
- Endpoints outside the OpenAPI spec:
  - `GET /auth?code=` (one-time, 60 s, 128-bit) sets `tally_session = v1.<exp>.<HMAC-SHA256(session.key, exp)>`, HttpOnly, SameSite=Strict, 30 days, then 303 to `/`;
  - `POST /auth/code`;
  - `GET /control/health`;
  - `POST /control/stop`.
- `Listen(port)` binds `127.0.0.1` with tcp4 and falls back to `:0` **only** on `EADDRINUSE` (`WSAEADDRINUSE` on Windows). This fixes the P0 review finding.
- `HTTPServer()` sets no read or write timeout, so SSE survives. `CloseStreams()` cancels the request base context so shutdown does not hang on open streams.

**`internal/api/live`:**
- `Hub`: `Publish(seq, data)` validates the type against `StreamEvents`; ephemeral messages use seq 0. `Subscribe(lastSeq)` replays from a 256-message ring. A slow subscriber is dropped and reconnects with `Last-Event-ID`. `Serve` sends a heartbeat comment every 25 s.
- `live.Deps` gains `Hub *Hub`. With no hub the Phase 1 stub behaviour is unchanged. SSE ids are seqs (`IDString`).

**`internal/web`:** immutable caching for `/assets/*`, `no-cache` for `index.html`, GET/HEAD only, and `Built()`.

**`internal/app`:** `RunDaemon(ctx, DaemonOptions)` is the composition-root skeleton:
1. create the data dirs and open the log;
2. take the lock (`ErrAlreadyRunning`);
3. load or create the token;
4. Phase 3 slots;
5. start `Services`;
6. bind and serve;
7. write `daemon.json`.

It shuts down in reverse within 10 s, on ctx cancellation or `/control/stop`.

**Commands:**
- `tally daemon [--port --dev --vite-port --data-dir]`: honours `TALLY_PORT` and `VITE_PORT`, exits **0** when the lock is held, and embeds `time/tzdata`.
- `tally start`, `stop`, `restart`, `status [--json]`, `open [--print --dev --vite-port]`, `doctor [--json --bundle]`.
- `tally install [--claude|--no-claude --no-open]`: the plugin question is skipped when stdin is not a terminal.
- `tally uninstall [--purge-data -y]`.
- Every command takes `--data-dir`. Every lifecycle command warns when it is not running from `<data>/bin`.

## 2. Files changed

- **New:**
  - `internal/runtime/{datahome,ensure,files,proc_unix,proc_windows}.go` (+ tests)
  - `internal/runtime/{lock,logging,sleep,autostart,winreg,pathenv,install,client,doctor}/**`
  - `internal/runtime/egress/dial.go` (+ test)
  - `internal/api/server/**`
  - `internal/api/live/hub.go` (+ test)
  - `internal/app/daemon.go` (+ test)
  - `docs/handoffs/D.md`
- **Modified:**
  - `internal/runtime/runtime.go` (the stub bodies) and `runtime_test.go`
  - `internal/runtime/egress/egress.go` (doc, the transport, one new reason)
  - `internal/api/live/live.go` (`Deps.Hub` and the stream handler only)
  - `internal/web/embed.go` and `embed_test.go`
  - `cmd/{daemon,daemon_test,install,uninstall,start,stop,restart,status,open,doctor}.go`
  - `go.mod` and `go.sum`
- **New dependencies, all from §3:**
  - `github.com/kardianos/service v1.3.0`
  - `github.com/gofrs/flock v0.13.1`
  - `github.com/adrg/xdg v0.5.3` (test only)
  - `golang.org/x/sys` (direct now)

## 3. Commands run and results

| Command | Result |
|---|---|
| `task setup` | OK |
| `go test ./...` | pass |
| `GOOS=windows go test -exec /usr/bin/true ./cmd/... ./internal/...` and the same for `GOOS=linux` | all test binaries compile |
| `GOOS=windows staticcheck ./...`, `GOOS=linux staticcheck ./...`, `GOOS=windows go vet ./...`, `GOOS=linux go vet ./...` | clean |
| **`task check` on macOS (local macOS leg)** | **green**. The only output is the existing oxlint warning in `button.tsx` |
| **macOS-specific: `TestLaunchdPlistLint`** (`plutil -lint` on the rendered plist in a temp file, then `plutil -extract` of `ProgramArguments.0` and `KeepAlive.SuccessfulExit`) | pass |
| `TestSystemdUnitVerify` (`systemd-analyze --user verify`) | skipped on macOS (not available); runs on ubuntu CI if the tool exists |
| `TALLY_DATA_DIR=<scratch> task e2e` | 1 passed. The smoke test now gets the 401 sign-in page, which still has `<title>tally</title>` and an `h1` "tally" |
| Manual smoke with a built binary and `--data-dir <scratch>` | `start`, `status`, `open --print`, cookie exchange (303 + cookie, UI 200, reused code 401), cross-origin POST 403, `Host: evil.com` 421, localhost 307, CSP and XFO present, second `daemon` exits 0, `doctor` exits 0, `stop` exits 0 and the pid is gone |
| Real data dir, `~/Library/LaunchAgents`, `~/.local/bin` | checked afterwards: untouched |

## 4. Deviations from the plan, and why

- **Host mismatch status is always 421.** The plan says "421/403"; 421 Misdirected Request fits a wrong Host best.
- **Endpoints outside the spec:** `/auth/code`, `/control/health` and `/control/stop` are plain mux handlers, not huma operations. They are CLI-only and bearer-only, and keeping them out of the spec leaves C4 and `api_test` untouched. `tally stop` uses `/control/stop`, because Windows has no SIGTERM for another process. The daemon exits 0, so launchd and systemd leave it stopped.
- **The Windows Run value is `"<exe>" start --data-dir "<data>"`, not `daemon`.** A console binary run from the Run key opens a console window. `start` spawns the daemon without a window and exits, so the window only flashes briefly.
- **`ResolveDataDir` does not import adrg/xdg.** It mirrors xdg's rules instead, to keep the package contract "stdlib + x/sys only". A test checks it against xdg.
- **`EnsureDaemon` refuses inside `go test`** (`ErrEnsureInTest`). That brings in the stdlib `testing` import, which is in line with the light-import rule.
- **The launchd label is `io.github.thegoldenmule.tally`.** The plan only says `<label>`.
- **`TALLY_SUPERVISOR=launchd|systemd`** is set by the supervised registrations, so G's restart strategy can tell whether it is supervised.
- **The egress transport ignores environment proxies.** "Local only" means no proxy host. An allowlisted proxy setting could be added later if users need one.
- **The doctor's "egress config" check is not built.** No rules exist yet, so it is left to G or F through `doctor.Register`.

## 5. `[verify]` items

- **Resolved:**
  - kardianos v1.3.0 `LaunchdConfig` and `SystemdScript` options exist. They are parsed with kardianos's own small template engine, not `text/template`. A template with no `{{` renders verbatim, which is why we pre-render.
  - The darwin user plist path comes from `user.Current().HomeDir` (not `$HOME`), hence the home guard. The systemd user unit goes to `$HOME/.config/systemd/user/<name>.service`.
  - kardianos systemd `Install` runs `systemctl enable --user` and `daemon-reload --user`.
  - The rendered plist passes `plutil -lint`.
- **Remaining:**
  - `systemd-analyze --user verify` on the ubuntu runner. The test skips if verify cannot load at all.
  - A real launchd, systemd or Run-key start, stop and restart, and the linger behaviour. These are the Phase 5 VM checklist.
  - The `WM_SETTINGCHANGE` broadcast on a desktop session.

## 6. Open questions

1. ~~Hyper-V excluded port ranges on Windows~~ **Resolved (orchestrator, M1):** `WSAEACCES` falls back to `:0` on Windows only; every other bind error stays fatal.
2. **kardianos/service's package init on Linux** probes for systemd: `LookPath`, `stat /run/systemd/system` and a read of `/proc/1/comm`. Because the hook is the same binary, this runs in every `tally hook` on Linux. A4 should include it in the cold-start measurement. If it matters, autostart moves behind a build split or `tally-hook`. Windows does not link kardianos.
3. **The e2e smoke test** (`ui/`, WP E) runs `go run .. daemon --port …` without `--data-dir`, so a local `task e2e` writes to the real data dir. WP E should pass `--data-dir` (a temp dir) and sign in with `tally open --print --data-dir …` before asserting on the app.
4. **The SSE hub has no "resync" event.** A client whose `Last-Event-ID` is older than the 256-message ring gets only what the ring still holds. The UI should invalidate everything on reconnect (E). Alternatively the orchestrator could add a resync event to `StreamEvents`, which is a contract change.

## 7. Suggested follow-ups

- **Phase 3:**
  - register `sleep.Detector{Appender: store}` in `DaemonOptions.Services`;
  - bridge store appends to `Hub.Publish(seq, …)`;
  - replace `install.UnavailablePlugin` (`cmd/install.go` `newPluginManager`) with WP A's manager;
  - fill the step-4 slots in `app.RunDaemon` (backup and migrate, update-state, projectors, plugin render);
  - read `settings.server.preferred_port` as the default port.
- **G:**
  - `TALLY_SUPERVISOR` tells you whether to exit 75 or take over;
  - `--takeover <pid>` belongs on `tally daemon` (`cmd/daemon.go`, D's file; a CCR, or coordinate);
  - add update and egress doctor checks.
- **E:** the e2e changes in open question 3; one `EventSource` against `/api/stream` (cookie auth works); invalidate on reconnect.
- **Phase 5:** a VM checklist for the launchd, systemd and Run-key lifecycle, the linger warning, and the Windows `--purge-data` delayed delete.
- **F/K:** `egress.AllowRule.AllowPrivate` exists now (see §8 L7). Set it when the user adds a self-hosted CalDAV server under a normal DNS name that resolves into the LAN. Without it, such a name is refused with `ReasonAddressNotAllowed`.

## 8. Revision 2: fixes from the security review

The branch was rebased onto `origin/main` at `0ff8daf` (PR #5). `go.mod` and `go.sum` took main's side, then `go get` and `go mod tidy`.

| Finding | Fix | Tests |
|---|---|---|
| **H1** Stale `daemon.json` plus pid reuse meant stop/restart/install/uninstall could kill an unrelated process, and start/EnsureDaemon never spawned | (1) `daemon.json` gains `proc_start`, the process identity. `runtime.ProcessIdentity` reads it from sysctl `kinfo_proc.p_starttime` on macOS, `/proc/<pid>/stat` field 22 plus `boot_id` on Linux, and `GetProcessTimes` creation time on Windows. `ReadDaemonInfo` treats a live pid with a different identity as `ErrNoDaemon` and returns the stale info. `IdentityMatches` and `IdentityProven` are exported. (2) `EnsureDaemon` also spawns when the port refuses a 300 ms connect; a second daemon finds the lock held and exits 0, so this is harmless. (3) `install.IsRunning` needs a `/control/health` answer with the matching pid. (4) `install.StopDaemon` never signals an unproven process. A missing or stale file is removed and nothing is signalled. A process that answered health is asked to stop, and is killed only if it is still the same process (identity re-checked) after 20 s. A process that does not answer is killed only if its recorded identity matches **and** `daemon.lock` is held. If the lock is free, it is stale and the file is removed. Anything else returns `ErrUnverified`. | `runtime.TestStaleDaemonJSONWithForeignPid` (a live child process, reused-pid identity, no identity with a refused port, matching identity with a refused port: all spawn, and the child stays alive). `install.TestStopNeverKillsAForeignProcess` (four foreign-pid cases plus a dead pid: never killed, `IsRunning` false, the stale file removed or kept as expected). `cmd.TestStartWithStaleDaemonJSON` (`tally stop` leaves the child alone; `tally start` spawns and comes up). |
| **M1** Windows `WSAEACCES` (excluded port ranges) did not fall back | On Windows only, `isAddrInUse` also matches `WSAEACCES` | `TestFallbackErrorsWindows`, `TestFallbackErrorsUnix` (`EACCES` stays fatal) |
| **M2** Shutdown was not bounded by one deadline, and stop could SIGKILL mid-shutdown | One `ShutdownTimeout` (10 s) context from shutdown start. Order: remove `daemon.json`, `CloseStreams`, `http.Server.Shutdown` (then `Close`), stop services, release the lock last. `StopTimeout` is 20 s, and the kill path is gated by H1 | `app.TestShutdownOrderAndDefaults`: the stopping service sees no `daemon.json`, sees the lock still held, and gets the shared deadline |
| **L1** The cookie HMAC used `auth.token` and cookies are not port-scoped | A new rotatable `session.key` (0600, 256-bit; `Paths.SessionKey`, `LoadOrCreateSessionKey`, `RotateSessionKey`) keys the cookie HMAC. `POST /auth/sign-out-all` (bearer only) rotates it in the daemon and on disk and drops outstanding codes. `tally open --sign-out-all` calls it, or rotates the file when no daemon runs | `server.TestSessionKeyIsSeparateAndRotatable`; the cmd lifecycle test checks that the key changes |
| **L2** Redaction missed `KindAny` maps, structs and slices | Composite values are marshaled to JSON and the tree is redacted (sensitive keys removed, every string scrubbed). Values that cannot be marshaled are dropped as `[REDACTED]` | `logging.TestRedactsComposites` (an `http.Header` with Authorization and Cookie, a struct with `token`, nested `prompt`, a slice holding a Bearer value) |
| **L3** No slog default, and an unbounded `launchd.log` | `RunDaemon` sets its logger as the slog default and restores the previous one on exit. Go crash output goes to `logs/crash.log` through `debug.SetCrashOutput`, truncated at start if larger than 5 MB. The plist sends stdout and stderr to `/dev/null`. The systemd unit has no files: stdout goes to the journal, which rotates itself | `TestShutdownOrderAndDefaults` (slog default, `crash.log` exists); `TestLaunchdPlistLint` extracts `StandardOutPath` and `StandardErrorPath` = `/dev/null` |
| **L4** A failed rotation left logging dead | On a rename error the live file is reopened for append and logging continues; rotation is retried on later writes. `RotatingWriter.RotateErrors` counts failures | `logging.TestRotationFailureKeepsLogging` (`path.1` is a non-empty directory; writes keep landing; rotation resumes once it is gone) |
| **L5** The one-time code is passed in argv | Accepted for v1 and documented in `tally open --help`: the link is on the browser's command line, visible to the same user's processes for at most 60 s, single use | n/a |
| **L6** doctor's lock probe could make a starting daemon exit 0 | `checkLock` no longer probes. With a daemon registered it reports "held"; without one it reports Skip ("not probed") | `TestDoctorSnapshot` (`lock` = skip) |
| **L7** Egress allowed private ranges for any name | `egress.AllowRule.AllowPrivate bool` (additive, approved). RFC 1918 and ULA (`net.IP.IsPrivate`) addresses are dialed only when a matching rule's host is an IP literal or ends in `.local` or `.lan`, or when that rule sets `AllowPrivate`. `AddressAllowed` now takes the rule: `AddressAllowed(rule, host, ip)`. Loopback and link-local rules are unchanged (link-local is refused even with `AllowPrivate`). Existing callers (F's `calendar.Rules`) keep the default, so private addresses are blocked for public names | `TestAddressAllowed` (table), `TestPrivateAddressNeedsOptIn` |

**Multi-user limitation (L1).** Browsers do not scope cookies by port, so `tally_session` is also sent to any other server on `127.0.0.1`, including one run by another local user. That user could replay it against this daemon until it expires or is rotated. They still cannot get `auth.token` (0600, and the cookie is an HMAC keyed by `session.key`, so it reveals nothing about the token), and the cookie cannot mint codes, rotate keys or stop the daemon (those endpoints are bearer only). On a shared machine, run `tally open --sign-out-all` if in doubt. A real fix needs per-user isolation that loopback TCP cannot give; a Unix socket or named pipe for the UI is a Phase 6 idea.

**Event-driven waits.** `live.Hub.WaitSubscribers(ctx, n)` blocks on subscriber-set changes, and the hub and server tests use it. The spawn test waits for the detached child to exit, and the real-ticker test waits for a tick. The only sleeps left in my tests are in the foreign-process helper children.

**CCR D-1 is applied** (`docs/ccr/D-1.md`; approved by the orchestrator). E's `ui/tests/daemon/smoke.spec.ts` (merged in #10) expected the app at `/` with no sign-in. It now signs in as `tally open` does: a bearer `POST /auth/code` using `$E2E_DATA_DIR/auth.token`, then `GET /auth?code=…`. It then asserts what it did before.

**Commands (revision 2):**
- `task check` on macOS: green.
- `GOOS=windows|linux go vet ./...` and `staticcheck ./...`: clean.
- `GOOS=windows|linux go test -exec /usr/bin/true ./cmd/... ./internal/...`: every test binary compiles.
- `go test ./internal/sources/...` (F's code against the stricter egress): passes.

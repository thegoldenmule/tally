// Package codexcli drives OpenAI's Codex CLI for the one thing tally needs
// from it: registering tally's MCP server in Codex's global config
// (docs/CODEX-PLAN.md §3.6). tally never edits ~/.codex/config.toml
// itself; every change goes through `codex mcp add` and `codex mcp remove`.
//
// The syntax was read from the Codex 0.169.0 source
// (codex-rs/cli/src/mcp_cmd.rs):
//
//	codex mcp add <name> -- <command> [args...]   (stdio; replaces an entry of the same name)
//	codex mcp remove <name>                        (exit 0 also when absent)
//	codex mcp get <name> --json                    (exit 1 "No MCP server named '<name>' found.")
//	codex mcp list --json                          (a JSON array, [] when empty)
//
// Each entry's transport is {"type":"stdio","command","args","env",
// "env_vars","cwd"} or {"type":"streamable_http","url",…}.
package codexcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// ErrCLINotFound means no codex executable was found on PATH or in the
// usual install locations.
var ErrCLINotFound = errors.New("codexcli: codex CLI not found on PATH")

// TestedVersion is the newest Codex CLI version tally was checked against:
// the session-file fixtures (testdata/fixtures/codex) and the `codex mcp`
// syntax above. Session files from a newer cli_version are read
// best-effort, and the doctor and Settings → Integrations say so (compare
// with codex.CompareVersions).
const TestedVersion = "0.169.0"

// Runner runs the codex executable with args, env and working directory and
// returns stdout. A non-zero exit is an error that carries stderr.
type Runner func(ctx context.Context, env []string, dir, exe string, args ...string) ([]byte, error)

// Config configures a [Client]. The zero value works.
type Config struct {
	// CLI is the codex executable; empty means look it up on PATH, then in
	// the usual install locations (see [CLIFallback]). A CLI that does not
	// exist is [ErrCLINotFound].
	CLI string
	// Env is the environment for codex calls (default os.Environ()); it
	// decides CODEX_HOME.
	Env []string
	// Home, when set and returning a non-empty path, is passed to every
	// codex call as CODEX_HOME, overriding Env. The daemon sets it to the
	// home the session reader reads (the codex.home setting, else the
	// daemon's CODEX_HOME, else ~/.codex), so the MCP entry lands in the same
	// Codex config whose sessions tally reads.
	Home func(ctx context.Context) string
	// Dir is the working directory of codex calls (default the user's
	// home). Codex layers a project's .codex/config.toml from its cwd over
	// the global one, so calls never run in the caller's project.
	Dir string
	// Run executes codex (default: os/exec, hidden window on Windows).
	Run Runner
	// Timeout bounds each codex call (default 30 s).
	Timeout time.Duration
	// LockFile, when set, is locked around `codex mcp add` and `codex mcp
	// remove` (waiting at most [LockWait]), so the daemon and tally
	// commands never change Codex's config at the same time: [LockPath].
	LockFile string
}

// LockPath is the lock file of the MCP changes for a tally data directory,
// the Codex counterpart of the Claude plugin's claude-plugin.lock.
func LockPath(dataDir string) string { return filepath.Join(dataDir, "codex-mcp.lock") }

// LockWait bounds how long an MCP change waits for [Config.LockFile].
const LockWait = 10 * time.Second

// ErrBusy means another process kept [Config.LockFile] for [LockWait].
var ErrBusy = errors.New("codexcli: another tally process is changing Codex's MCP servers; try again when it finishes")

// Client drives the codex CLI. It is safe for concurrent use.
type Client struct {
	cfg Config
}

// New returns a client for cfg.
func New(cfg Config) *Client {
	if cfg.Env == nil {
		cfg.Env = os.Environ()
	}
	if cfg.Dir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.Dir = home
		}
	}
	if cfg.Run == nil {
		cfg.Run = execRunner
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Client{cfg: cfg}
}

// Path returns the codex executable or [ErrCLINotFound].
func (c *Client) Path() (string, error) {
	if c.cfg.CLI != "" {
		if _, err := os.Stat(c.cfg.CLI); err != nil {
			return "", ErrCLINotFound
		}
		return c.cfg.CLI, nil
	}
	if p := lookCLI(c.cfg.Env); p != "" {
		return p, nil
	}
	return "", ErrCLINotFound
}

// Available reports whether a codex executable was found. It runs nothing.
func (c *Client) Available() bool {
	_, err := c.Path()
	return err == nil
}

// Server is one entry of `codex mcp list --json` or `codex mcp get --json`.
type Server struct {
	Name           string    `json:"name"`
	Enabled        bool      `json:"enabled"`
	DisabledReason string    `json:"disabled_reason,omitempty"`
	Transport      Transport `json:"transport"`
}

// Transport is a server's launcher: Type is "stdio" (Command, Args) or
// "streamable_http" (URL). Env values are left out on purpose.
type Transport struct {
	Type    string   `json:"type"`
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Cwd     string   `json:"cwd,omitempty"`
	URL     string   `json:"url,omitempty"`
}

// CommandLine is the stdio command and its arguments, space-joined, for
// messages ("" for an HTTP server: its URL).
func (s Server) CommandLine() string {
	if s.Transport.Type != "" && s.Transport.Type != "stdio" {
		return s.Transport.URL
	}
	return strings.TrimSpace(s.Transport.Command + " " + strings.Join(s.Transport.Args, " "))
}

// ListMCP runs `codex mcp list --json`: every configured MCP server,
// sorted by name. It can be slower than [Client.GetMCP], since Codex
// computes each server's auth status.
func (c *Client) ListMCP(ctx context.Context) ([]Server, error) {
	out, err := c.run(ctx, "mcp", "list", "--json")
	if err != nil {
		return nil, err
	}
	var list []Server
	if err := decodeJSON(out, &list); err != nil {
		return nil, fmt.Errorf("codexcli: codex mcp list --json: %w", err)
	}
	return list, nil
}

// GetMCP runs `codex mcp get <name> --json`. ok is false when Codex has no
// server of that name. When the reply cannot be told apart from another
// failure, it falls back to [Client.ListMCP].
func (c *Client) GetMCP(ctx context.Context, name string) (srv Server, ok bool, err error) {
	if err := validName(name); err != nil {
		return Server{}, false, err
	}
	out, err := c.run(ctx, "mcp", "get", name, "--json")
	if err == nil {
		if derr := decodeJSON(out, &srv); derr == nil {
			return srv, true, nil
		}
	} else if errors.Is(err, ErrCLINotFound) {
		return Server{}, false, err
	} else if strings.Contains(err.Error(), "No MCP server named") {
		return Server{}, false, nil
	}
	list, lerr := c.ListMCP(ctx)
	if lerr != nil {
		return Server{}, false, lerr
	}
	for _, s := range list {
		if s.Name == name {
			return s, true, nil
		}
	}
	return Server{}, false, nil
}

// AddMCP runs `codex mcp add <name> -- <command> <args...>`: a global
// stdio server. Codex replaces an entry of the same name.
func (c *Client) AddMCP(ctx context.Context, name, command string, args []string) error {
	if err := validName(name); err != nil {
		return err
	}
	if command == "" || !filepath.IsAbs(command) {
		return fmt.Errorf("codexcli: MCP command %q is not absolute", command)
	}
	unlock, err := c.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = c.run(ctx, append([]string{"mcp", "add", name, "--", command}, args...)...)
	return err
}

// RemoveMCP runs `codex mcp remove <name>`. Removing an absent server is
// not an error.
func (c *Client) RemoveMCP(ctx context.Context, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	unlock, err := c.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = c.run(ctx, "mcp", "remove", name)
	return err
}

// lock takes [Config.LockFile], waiting at most [LockWait]; without one it
// does nothing.
func (c *Client) lock(ctx context.Context) (unlock func(), err error) {
	if c.cfg.LockFile == "" {
		return func() {}, nil
	}
	if err := os.MkdirAll(filepath.Dir(c.cfg.LockFile), 0o700); err != nil {
		return nil, err
	}
	fl := flock.New(c.cfg.LockFile)
	lctx, cancel := context.WithTimeout(ctx, LockWait)
	defer cancel()
	ok, err := fl.TryLockContext(lctx, 20*time.Millisecond)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		ok, err = false, nil
	}
	if err != nil {
		return nil, fmt.Errorf("codexcli: lock %s: %w", fl.Path(), err)
	}
	if !ok {
		return nil, ErrBusy
	}
	return func() { _ = fl.Unlock() }, nil
}

// validName mirrors Codex's validate_server_name: letters, digits and
// - _ : @ / . only.
func validName(name string) error {
	if name == "" || strings.IndexFunc(name, func(r rune) bool {
		return !(r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_:@/.", r)))
	}) >= 0 {
		return fmt.Errorf("codexcli: invalid MCP server name %q", name)
	}
	return nil
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	cli, err := c.Path()
	if err != nil {
		return nil, err
	}
	if goruntime.GOOS == "windows" {
		if err := checkShimArgs(cli, args); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	env := c.cfg.Env
	if c.cfg.Home != nil {
		if home := c.cfg.Home(ctx); home != "" {
			env = withEnv(env, "CODEX_HOME", home)
		}
	}
	out, err := c.cfg.Run(ctx, env, c.cfg.Dir, cli, args...)
	if err != nil {
		return out, fmt.Errorf("codexcli: codex %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// withEnv returns a copy of env with key set to value, dropping any earlier
// entries for key (compared case-insensitively on Windows, where the
// environment is case-insensitive).
func withEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if k == key || (goruntime.GOOS == "windows" && strings.EqualFold(k, key)) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, key+"="+value)
}

// waitDelay is how long execRunner waits, once its context ends and codex
// is killed, for codex's children to close the output pipes before it
// closes them itself and returns.
const waitDelay = 3 * time.Second

// execRunner is the default [Runner]. When ctx ends it kills codex and,
// on Unix, every process codex started (an npm node wrapper and the native
// binary), and it returns within [waitDelay] even if some process still
// holds the pipes.
func execRunner(ctx context.Context, env []string, dir, exe string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	cmd.Dir = dir
	cmd.WaitDelay = waitDelay
	hideWindow(cmd)
	ownGroup(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Start()
	if err == nil {
		stop := forwardSignals(cmd.Process.Pid)
		err = cmd.Wait()
		stop()
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 500 {
			msg = msg[:500]
		}
		return stdout.Bytes(), fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}

// decodeJSON decodes the first JSON value in out, skipping any banner text
// printed before it.
func decodeJSON(out []byte, v any) error {
	i := bytes.IndexAny(out, "[{")
	if i < 0 {
		return errors.New("no JSON in output")
	}
	return json.NewDecoder(bytes.NewReader(out[i:])).Decode(v)
}

// CLIFallback enables the search of the usual install locations after
// PATH, for a daemon whose PATH is minimal. Tests that must never find
// (or run) the developer's real codex turn it off.
var CLIFallback = true

// lookCLI finds codex on PATH, then in the usual install locations; "" when
// there is none. On Windows a real codex.exe wins over an npm codex.cmd
// shim, which runs through cmd.exe and parses the arguments again.
func lookCLI(env []string) string {
	home, _ := os.UserHomeDir()
	getenv := func(k string) string {
		for _, kv := range slices.Backward(env) {
			if kk, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(kk, k) {
				return v
			}
		}
		return ""
	}
	return lookCLIWith(goruntime.GOOS, exec.LookPath, home, getenv, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.Mode().IsRegular() && (goruntime.GOOS == "windows" || fi.Mode()&0o111 != 0)
	})
}

func lookCLIWith(goos string, lookPath func(string) (string, error), home string, getenv func(string) string, usable func(string) bool) string {
	if goos == "windows" {
		if p, err := lookPath("codex.exe"); err == nil {
			return p
		}
	}
	p, err := lookPath("codex")
	shim := err == nil && goos == "windows" && isShim(p)
	if err == nil && !shim {
		return p
	}
	if CLIFallback {
		for _, c := range wellKnownCLIPaths(goos, home, getenv) {
			if usable(c) {
				return c
			}
		}
	}
	if shim {
		return p
	}
	return ""
}

// wellKnownCLIPaths lists where Codex is usually installed: the standalone
// installer ($CODEX_INSTALL_DIR, else ~/.local/bin; on Windows
// %LOCALAPPDATA%\Programs\OpenAI\Codex\bin), npm and bun globals, and
// Homebrew. The list is fixed: a client never supplies an executable path.
func wellKnownCLIPaths(goos, home string, getenv func(string) string) []string {
	var dirs []string
	add := func(d ...string) { dirs = append(dirs, d...) }
	exe := "codex"
	if v := getenv("CODEX_INSTALL_DIR"); v != "" && filepath.IsAbs(v) {
		add(v)
	}
	switch goos {
	case "windows":
		exe = "codex.exe"
		if v := getenv("LOCALAPPDATA"); v != "" {
			add(filepath.Join(v, "Programs", "OpenAI", "Codex", "bin"))
		}
	default:
		if home != "" {
			add(filepath.Join(home, ".local", "bin"), filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"))
		}
		add("/opt/homebrew/bin", "/usr/local/bin", "/usr/bin")
	}
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, filepath.Join(d, exe))
	}
	return out
}

func isShim(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".cmd", ".bat":
		return true
	}
	return false
}

// cmdMeta are the characters cmd.exe interprets in a .cmd or .bat
// script's arguments even where Go quoted them (Go quotes only spaces and
// tabs; %, ! and ^ act inside quotes too). Parentheses are literal outside
// a parenthesised block, so a path like C:\Users\Jo (Work) is allowed.
const cmdMeta = "&|^%<>\"!\r\n"

// checkShimArgs refuses to run a codex.cmd or codex.bat shim with an
// argument cmd.exe would interpret (for example a data directory with & or
// % in its path): cmd.exe parses a shim's arguments again, so such an
// argument could run another command or reach codex changed. Any other
// executable is not checked.
func checkShimArgs(exe string, args []string) error {
	if !isShim(exe) {
		return nil
	}
	for _, a := range args {
		if strings.ContainsAny(a, cmdMeta) {
			return fmt.Errorf("codexcli: %s runs through cmd.exe, which would interpret %q; install the standalone codex.exe (or use a data directory without %s in its path)",
				filepath.Base(exe), a, cmdMeta[:len(cmdMeta)-2])
		}
	}
	return nil
}

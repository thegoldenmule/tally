// Package runtime holds the daemon runtime contract (C6, PLAN.md §10): the
// data-directory layout, daemon discovery, the auth token, and starting the
// daemon from the hook.
//
// `tally hook` calls [EnsureDaemon] on SessionStart, so this package must stay
// cheap to import: standard library plus golang.org/x/sys only (a test
// enforces this with `go list -deps`). Autostart (kardianos/service, the
// registry), the lock (gofrs/flock), logging, the sleep detector and the
// installer live in subpackages.
package runtime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// EnvDataDir overrides the data directory (PLAN.md §10.1).
const EnvDataDir = "TALLY_DATA_DIR"

// EnvChild is the recursion guard: `tally hook` exits immediately when it is "1".
const EnvChild = "TALLY_CHILD"

// DefaultPort is the preferred daemon port (PLAN.md §10.2).
const DefaultPort = 47615

// Paths is the data directory layout (PLAN.md §10.1). Build it with [NewPaths].
type Paths struct {
	DataDir           string
	Bin               string // bin/tally[.exe]
	BinPrev           string // bin/tally.prev[.exe]
	AuthToken         string // auth.token (0600)
	UpdateState       string // update-state.json
	DB                string // tally.db
	Backups           string // backups/
	Spool             string // spool/
	SpoolTmp          string // spool/tmp/
	SpoolIncoming     string // spool/incoming/
	SpoolQuarantine   string // spool/quarantine/
	ClaudeMarketplace string // claude-marketplace/
	Exports           string // exports/
	Logs              string // logs/
	DaemonLog         string // logs/daemon.log
	HookErrorsLog     string // logs/hook-errors.log
	DaemonLock        string // daemon.lock (held by the daemon)
	DaemonJSON        string // daemon.json (pid, port, version, started_at)
	// SessionKey (session.key, 0600) keys the browser session cookie's HMAC.
	// It is separate from auth.token so it can be rotated (signing every
	// browser out) without touching CLI access.
	SessionKey string
}

// NewPaths returns the layout rooted at dataDir. exeSuffix is ".exe" on
// Windows and "" elsewhere. It does not touch the file system.
func NewPaths(dataDir, exeSuffix string) Paths {
	j := func(p ...string) string { return filepath.Join(append([]string{dataDir}, p...)...) }
	return Paths{
		DataDir:           dataDir,
		Bin:               j("bin", "tally"+exeSuffix),
		BinPrev:           j("bin", "tally.prev"+exeSuffix),
		AuthToken:         j("auth.token"),
		UpdateState:       j("update-state.json"),
		DB:                j("tally.db"),
		Backups:           j("backups"),
		Spool:             j("spool"),
		SpoolTmp:          j("spool", "tmp"),
		SpoolIncoming:     j("spool", "incoming"),
		SpoolQuarantine:   j("spool", "quarantine"),
		ClaudeMarketplace: j("claude-marketplace"),
		Exports:           j("exports"),
		Logs:              j("logs"),
		DaemonLog:         j("logs", "daemon.log"),
		HookErrorsLog:     j("logs", "hook-errors.log"),
		DaemonLock:        j("daemon.lock"),
		DaemonJSON:        j("daemon.json"),
		SessionKey:        j("session.key"),
	}
}

// ResolveDataDir returns the data directory: flag if non-empty, else
// $TALLY_DATA_DIR, else xdg.DataHome/tally. The result is absolute and
// cleaned. It does not create the directory (see [EnsureDirs]).
//
// xdg.DataHome is computed here with the rules of github.com/adrg/xdg (a
// test checks that they agree) rather than by importing it, because its
// package init reads files and this package is on the hook's path.
func ResolveDataDir(flag string) (string, error) {
	dir := flag
	if dir == "" {
		dir = os.Getenv(EnvDataDir)
	}
	if dir == "" {
		home, err := dataHome()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "tally")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("runtime: data dir %q: %w", dir, err)
	}
	return abs, nil
}

// DaemonInfo is the content of daemon.json, written temp-then-rename with
// mode 0600 by the daemon after it binds its port. It holds no secrets.
type DaemonInfo struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	// ProcStart is [ProcessIdentity] of PID when the daemon wrote the file.
	// A live pid whose identity differs is a reused pid, not the daemon.
	ProcStart string `json:"proc_start,omitempty"`
}

// ErrNoDaemon means daemon.json is missing, or its pid is not alive, or the
// pid now belongs to another process.
var ErrNoDaemon = errors.New("runtime: daemon is not running")

// ReadDaemonInfo reads daemon.json and checks that its pid is alive and is
// still the process that wrote it (same [ProcessIdentity]); it returns
// [ErrNoDaemon] otherwise. A daemon.json that exists but cannot be parsed is
// a wrapped ErrNoDaemon with zero info. When the file is valid but proven
// stale (dead pid, or a reused pid), the stale info is returned together
// with ErrNoDaemon, so callers can remove the file with [RemoveDaemonInfo].
//
// A nil error is not proof that the daemon answers: CLI callers also check
// its health endpoint (internal/runtime/client).
func ReadDaemonInfo(p Paths) (DaemonInfo, error) {
	b, err := os.ReadFile(p.DaemonJSON)
	if errors.Is(err, fs.ErrNotExist) {
		return DaemonInfo{}, ErrNoDaemon
	}
	if err != nil {
		return DaemonInfo{}, fmt.Errorf("runtime: read daemon.json: %w", err)
	}
	var info DaemonInfo
	if err := json.Unmarshal(b, &info); err != nil || info.PID <= 0 || info.Port <= 0 {
		return DaemonInfo{}, fmt.Errorf("%w (daemon.json is invalid)", ErrNoDaemon)
	}
	if !ProcessAlive(info.PID) {
		return info, ErrNoDaemon
	}
	if !IdentityMatches(info) {
		return info, fmt.Errorf("%w (pid %d was reused by another process)", ErrNoDaemon, info.PID)
	}
	return info, nil
}

// IdentityMatches reports whether info's pid is still the process that wrote
// it. It is true when no identity was recorded or it cannot be read now
// (nothing disproves it), and false only on a proven mismatch.
func IdentityMatches(info DaemonInfo) bool {
	if info.ProcStart == "" {
		return true
	}
	id, err := ProcessIdentity(info.PID)
	return err != nil || id == info.ProcStart
}

// IdentityProven reports whether info's pid is provably the process that
// wrote it: an identity was recorded and the live process has the same one.
func IdentityProven(info DaemonInfo) bool {
	if info.ProcStart == "" {
		return false
	}
	id, err := ProcessIdentity(info.PID)
	return err == nil && id == info.ProcStart
}

// EnsureDaemon starts the daemon if it is not running and returns without
// waiting for it (PLAN.md §4.3 step 6). If an autostart service is installed
// it asks the service manager (launchctl kickstart / systemctl --user start);
// otherwise it calls [SpawnDetached] with `tally daemon --data-dir <data>`.
// It must finish well under the hook budget and never write to stdout or
// stderr.
//
// A service-manager request that fails (for example a plist that exists but
// is not loaded) falls back to spawning. A second daemon started by a race
// between two hooks finds the lock held and exits 0 (PLAN.md §10.2).
//
// Inside `go test` it returns [ErrEnsureInTest] without doing anything: the
// running executable is then a test binary, and asking the real service
// manager or spawning it would be wrong. Hook tests should assert the call,
// not its effect.
func EnsureDaemon(p Paths) error {
	if testing.Testing() {
		return ErrEnsureInTest
	}
	return defaultEnsurer().ensure(p)
}

// ErrEnsureInTest is returned by [EnsureDaemon] inside `go test`.
var ErrEnsureInTest = errors.New("runtime: EnsureDaemon does nothing inside tests")

// SpawnOptions describes a detached child process.
type SpawnOptions struct {
	// Exe is the absolute path of the executable.
	Exe  string
	Args []string
	// Dir is the working directory; use the data directory, never a repo
	// (Windows locks a process's working directory).
	Dir string
	// Env is the full environment. Callers pass [ChildEnv](os.Environ()).
	Env []string
}

// SpawnDetached starts a process that outlives the caller and returns its
// pid: Setsid on Unix; DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP |
// CREATE_NO_WINDOW on Windows; stdin, stdout and stderr on the null device.
// The child is not waited for. A nil Env gives the child an empty
// environment (never an implicit copy of the caller's).
func SpawnDetached(o SpawnOptions) (int, error) {
	if !filepath.IsAbs(o.Exe) {
		return 0, fmt.Errorf("runtime: spawn: executable %q is not absolute", o.Exe)
	}
	cmd := exec.Command(o.Exe, o.Args...)
	cmd.Dir = o.Dir
	cmd.Env = o.Env
	if cmd.Env == nil {
		cmd.Env = []string{}
	}
	// Nil Stdin/Stdout/Stderr are connected to the null device by os/exec.
	cmd.SysProcAttr = detachedAttr()
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("runtime: spawn %s: %w", filepath.Base(o.Exe), err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// ChildEnv returns environ without CLAUDECODE, every CLAUDE_* variable and
// TALLY_CHILD, for processes spawned from a hook (PLAN.md §4.3 step 6).
// Use [DaemonEnv] for a daemon.
func ChildEnv(environ []string) []string { return filterEnv(environ, false) }

// DaemonEnv is [ChildEnv] for a daemon that is spawned lazily or by a
// takeover: it keeps CLAUDE_CONFIG_DIR, which relocates Claude's config
// and transcripts and which the daemon's plugin status needs (only a
// hook's children need that variable stripped). It also drops
// TALLY_SUPERVISOR, which only launchd and systemd set (a spawned daemon is
// never supervised), and sanitises PATH with [SanitizePath]: the daemon
// runs git and claude found on PATH, and a hook's PATH comes from whatever
// shell or project Claude Code was started in.
func DaemonEnv(environ []string) []string { return filterEnv(environ, true) }

// envSupervisor is update.EnvSupervisor (this package must not import
// internal/update).
const envSupervisor = "TALLY_SUPERVISOR"

func filterEnv(environ []string, daemon bool) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, v := kv, ""
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				k, v = kv[:i], kv[i+1:]
				break
			}
		}
		if daemon && k == "CLAUDE_CONFIG_DIR" {
			out = append(out, kv)
			continue
		}
		if k == "CLAUDECODE" || k == EnvChild || (len(k) >= 7 && k[:7] == "CLAUDE_") {
			continue
		}
		if daemon && k == envSupervisor {
			continue
		}
		if daemon && strings.EqualFold(k, "PATH") {
			kv = k + "=" + SanitizePath(v)
		}
		out = append(out, kv)
	}
	return out
}

// SanitizePath returns a PATH list without relative entries ("", ".",
// "bin", "..\\x"), which resolve against whatever directory the process
// is in, and without project-local tool directories (any entry with a
// node_modules element, such as node_modules/.bin, which `npm run` puts
// first), which a repository controls. Order is kept.
func SanitizePath(list string) string {
	var keep []string
	for _, d := range filepath.SplitList(list) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		local := false
		for _, part := range strings.FieldsFunc(filepath.ToSlash(d), func(r rune) bool { return r == '/' }) {
			if strings.EqualFold(part, "node_modules") {
				local = true
				break
			}
		}
		if !local {
			keep = append(keep, d)
		}
	}
	return strings.Join(keep, string(os.PathListSeparator))
}

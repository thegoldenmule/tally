// Package runtime holds the daemon runtime contract (C6, PLAN.md §10): the
// data-directory layout, daemon discovery, and starting the daemon from the
// hook. WP D implements the bodies.
//
// `tally hook` calls [EnsureDaemon] on SessionStart, so this package must stay
// cheap to import: standard library plus golang.org/x/sys only. Put autostart
// (kardianos/service, registry) and lock code in subpackages.
package runtime

import (
	"errors"
	"path/filepath"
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
	}
}

// ResolveDataDir returns the data directory: flag if non-empty, else
// $TALLY_DATA_DIR, else xdg.DataHome/tally. (WP D.)
func ResolveDataDir(flag string) (string, error) {
	panic("not implemented")
}

// DaemonInfo is the content of daemon.json, written temp-then-rename with
// mode 0600 by the daemon after it binds its port. It holds no secrets.
type DaemonInfo struct {
	PID       int       `json:"pid"`
	Port      int       `json:"port"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

// ErrNoDaemon means daemon.json is missing or its pid is not alive.
var ErrNoDaemon = errors.New("runtime: daemon is not running")

// ReadDaemonInfo reads daemon.json and checks that its pid is alive; it
// returns [ErrNoDaemon] otherwise. (WP D.)
func ReadDaemonInfo(p Paths) (DaemonInfo, error) {
	panic("not implemented")
}

// EnsureDaemon starts the daemon if it is not running and returns without
// waiting for it (PLAN.md §4.3 step 6). If an autostart service is installed
// it asks the service manager (launchctl kickstart / systemctl --user start);
// otherwise it calls [SpawnDetached] with `tally daemon --data-dir <data>`.
// It must finish well under the hook budget and never write to stdout or
// stderr. (WP D.)
func EnsureDaemon(p Paths) error {
	panic("not implemented")
}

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
// (WP D.)
func SpawnDetached(o SpawnOptions) (int, error) {
	panic("not implemented")
}

// ChildEnv returns environ without CLAUDECODE, every CLAUDE_* variable and
// TALLY_CHILD, for processes spawned from a hook (PLAN.md §4.3 step 6).
func ChildEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k := kv
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				k = kv[:i]
				break
			}
		}
		if k == "CLAUDECODE" || k == EnvChild || (len(k) >= 7 && k[:7] == "CLAUDE_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

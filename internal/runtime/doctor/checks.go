package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tally/internal/runtime"
	"tally/internal/runtime/autostart"
	"tally/internal/runtime/client"
	"tally/internal/runtime/install"
	"tally/internal/runtime/lock"
)

// Env is what the checks inspect. The CLI fills it from the real system;
// tests point it at temp directories.
type Env struct {
	Paths   runtime.Paths
	Version string
	// Exe is the running binary.
	Exe string
	// GOOS is the target OS (runtime.GOOS).
	GOOS string
	// LookPath resolves a command on PATH (exec.LookPath).
	LookPath func(string) (string, error)
	// Autostart are the mechanisms that may hold a registration.
	Autostart []autostart.Manager
	// Now is the wall clock (time.Now).
	Now func() time.Time
}

// Thresholds for the spool checks.
const (
	SpoolBacklogWarn = 500
)

// Builtin returns WP D's checks, in display order.
func Builtin() []Check {
	return []Check{
		{"data_dir", checkDataDir},
		{"auth_token", checkToken},
		{"daemon", checkDaemon},
		{"lock", checkLock},
		{"autostart", checkAutostart},
		{"binary", checkBinary},
		{"path", checkPath},
		{"spool", checkSpool},
		{"logs", checkLogs},
		{"clock", checkClock},
	}
}

func checkDataDir(_ context.Context, env Env) Result {
	fi, err := os.Stat(env.Paths.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		return Result{Status: Fail, Detail: env.Paths.DataDir + " does not exist", Fix: "run `tally install`"}
	}
	if err != nil {
		return Result{Status: Fail, Detail: err.Error()}
	}
	if !fi.IsDir() {
		return Result{Status: Fail, Detail: env.Paths.DataDir + " is not a directory"}
	}
	if env.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return Result{Status: Warn, Detail: fmt.Sprintf("%s is accessible to other users (%v)", env.Paths.DataDir, fi.Mode().Perm()),
			Fix: "chmod 700 " + env.Paths.DataDir}
	}
	return Result{Status: OK, Detail: env.Paths.DataDir}
}

func checkToken(_ context.Context, env Env) Result {
	_, err := runtime.ReadToken(env.Paths)
	if errors.Is(err, runtime.ErrNoToken) {
		return Result{Status: Warn, Detail: "auth.token does not exist yet", Fix: "run `tally install` or `tally start` (the daemon creates it)"}
	}
	if err != nil {
		return Result{Status: Fail, Detail: err.Error(), Fix: "delete auth.token and run `tally restart`, then `tally open`"}
	}
	if env.GOOS != "windows" {
		if fi, err := os.Stat(env.Paths.AuthToken); err == nil && fi.Mode().Perm() != 0o600 {
			return Result{Status: Warn, Detail: fmt.Sprintf("auth.token has mode %v", fi.Mode().Perm()), Fix: "chmod 600 " + env.Paths.AuthToken}
		}
	}
	return Result{Status: OK, Detail: "present, 256-bit"}
}

func checkDaemon(ctx context.Context, env Env) Result {
	info, err := runtime.ReadDaemonInfo(env.Paths)
	if err != nil {
		if info.PID != 0 {
			return Result{Status: Warn, Detail: fmt.Sprintf("not running (stale daemon.json names dead pid %d)", info.PID), Fix: "run `tally start`"}
		}
		return Result{Status: Warn, Detail: "not running", Fix: "run `tally start`"}
	}
	c, err := client.Connect(env.Paths)
	if err != nil {
		return Result{Status: Fail, Detail: fmt.Sprintf("pid %d is running but cannot be reached: %v", info.PID, err)}
	}
	hctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	h, err := c.Health(hctx)
	if err != nil {
		return Result{Status: Fail, Detail: fmt.Sprintf("pid %d does not answer on port %d: %v", info.PID, info.Port, err), Fix: "run `tally restart`"}
	}
	detail := fmt.Sprintf("pid %d, %s, version %s, up since %s", h.PID, c.BaseURL(), h.Version, info.StartedAt.Local().Format(time.RFC3339))
	if env.Version != "" && h.Version != env.Version {
		return Result{Status: Warn, Detail: detail + "; this CLI is " + env.Version, Fix: "run `tally restart` to run the same version"}
	}
	if info.Port != runtime.DefaultPort {
		// --port/TALLY_PORT, or the preferred port was busy. Cookies and
		// bookmarks are per port, so say so.
		detail += fmt.Sprintf(" (not the default port %d; browser sessions are per port)", runtime.DefaultPort)
	}
	return Result{Status: OK, Detail: detail}
}

func checkLock(_ context.Context, env Env) Result {
	_, infoErr := runtime.ReadDaemonInfo(env.Paths)
	running := infoErr == nil
	if running {
		// Taking the lock to test it would race the live daemon on Windows
		// (mandatory locks); daemon.json plus a live pid is enough.
		return Result{Status: OK, Detail: "held by the running daemon"}
	}
	held, err := lock.Held(env.Paths.DaemonLock)
	if err != nil {
		return Result{Status: Warn, Detail: err.Error()}
	}
	if held {
		return Result{Status: Fail, Detail: "daemon.lock is held but no daemon is registered in daemon.json", Fix: "a daemon may be starting or hung; check the processes named tally"}
	}
	return Result{Status: OK, Detail: "free"}
}

func checkAutostart(_ context.Context, env Env) Result {
	if len(env.Autostart) == 0 {
		return Result{Status: Skip, Detail: "no autostart mechanism for this OS"}
	}
	for _, m := range env.Autostart {
		ok, err := m.Installed()
		if err != nil {
			return Result{Status: Warn, Detail: fmt.Sprintf("%s: %v", m.Kind(), err)}
		}
		if ok {
			sup := "not supervised: Claude Code sessions start it on demand"
			if m.Supervised() {
				sup = "restarted by the service manager if it fails"
			}
			return Result{Status: OK, Detail: fmt.Sprintf("%s at %s (%s)", m.Kind(), m.Location(), sup)}
		}
	}
	return Result{Status: Warn, Detail: "not registered; tally starts only when a Claude Code session does", Fix: "run `tally install`"}
}

func checkBinary(_ context.Context, env Env) Result {
	if _, err := os.Stat(env.Paths.Bin); err != nil {
		return Result{Status: Warn, Detail: env.Paths.Bin + " does not exist", Fix: "run `tally install`"}
	}
	if !install.RunningFromInstall(env.Paths, env.Exe) {
		return Result{Status: Warn, Detail: "this command runs from " + env.Exe + ", not the installed " + env.Paths.Bin + " (which self-updates)",
			Fix: "use the installed tally (see the path check)"}
	}
	return Result{Status: OK, Detail: env.Paths.Bin}
}

func checkPath(_ context.Context, env Env) Result {
	if env.LookPath == nil {
		return Result{Status: Skip, Detail: "no PATH lookup"}
	}
	found, err := env.LookPath("tally")
	if err != nil {
		return Result{Status: Warn, Detail: "tally is not on PATH", Fix: "run `tally install`, then follow its PATH advice"}
	}
	if !install.RunningFromInstall(env.Paths, found) {
		if r, err := filepath.EvalSymlinks(found); err != nil || !install.RunningFromInstall(env.Paths, r) {
			return Result{Status: Warn, Detail: "`tally` on PATH is " + found + ", not the installed copy", Fix: "remove that copy or put " + filepath.Dir(env.Paths.Bin) + " first on PATH"}
		}
	}
	return Result{Status: OK, Detail: "`tally` resolves to the installed copy (" + found + ")"}
}

func countFiles(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	return n, err
}

func checkSpool(_ context.Context, env Env) Result {
	incoming, err := countFiles(env.Paths.SpoolIncoming)
	if err != nil {
		return Result{Status: Fail, Detail: err.Error()}
	}
	quarantined, err := countFiles(env.Paths.SpoolQuarantine)
	if err != nil {
		return Result{Status: Fail, Detail: err.Error()}
	}
	detail := fmt.Sprintf("%s waiting, %s quarantined", plural(incoming, "record"), plural(quarantined, "record"))
	switch {
	case quarantined > 0:
		return Result{Status: Warn, Detail: detail, Fix: "inspect " + env.Paths.SpoolQuarantine + " (records the daemon could not read)"}
	case incoming > SpoolBacklogWarn:
		return Result{Status: Warn, Detail: detail, Fix: "the daemon is not ingesting; run `tally restart`"}
	}
	return Result{Status: OK, Detail: detail}
}

func checkLogs(_ context.Context, env Env) Result {
	if err := os.MkdirAll(env.Paths.Logs, 0o700); err != nil {
		return Result{Status: Fail, Detail: err.Error()}
	}
	f, err := os.CreateTemp(env.Paths.Logs, ".doctor-*")
	if err != nil {
		return Result{Status: Fail, Detail: "logs directory is not writable: " + err.Error()}
	}
	f.Close()
	os.Remove(f.Name())
	size := int64(0)
	if fi, err := os.Stat(env.Paths.DaemonLog); err == nil {
		size = fi.Size()
	}
	return Result{Status: OK, Detail: fmt.Sprintf("%s (%d KB)", env.Paths.DaemonLog, size/1024)}
}

func checkClock(_ context.Context, env Env) Result {
	now := time.Now
	if env.Now != nil {
		now = env.Now
	}
	t := now()
	name, off := t.Zone()
	detail := fmt.Sprintf("%s, time zone %s (UTC%+03d:%02d)", t.Format(time.RFC3339), name, off/3600, abs(off%3600)/60)
	if _, err := time.LoadLocation("America/Santiago"); err != nil {
		return Result{Status: Fail, Detail: detail + "; time zone data is missing: " + err.Error()}
	}
	if off == 0 && (name == "UTC" || name == "") {
		return Result{Status: Warn, Detail: detail, Fix: "the system time zone looks unset; days are split at local midnight, so set it (or set `timezone` in Settings)"}
	}
	return Result{Status: OK, Detail: detail}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

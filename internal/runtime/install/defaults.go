package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
)

// ErrPluginUnavailable is returned by [UnavailablePlugin]: this build has no
// Claude plugin manager yet (WP A implements it; Phase 3 wires it in).
var ErrPluginUnavailable = errors.New("the Claude plugin manager is not part of this build yet")

// UnavailablePlugin is a claudeplugin.Manager whose every method fails with
// [ErrPluginUnavailable]. `tally install` uses it until the real manager is
// wired in, so install and uninstall still run and say so.
type UnavailablePlugin struct{}

var _ claudeplugin.Manager = UnavailablePlugin{}

// Render implements claudeplugin.Manager.
func (UnavailablePlugin) Render(context.Context) (claudeplugin.RenderResult, error) {
	return claudeplugin.RenderResult{}, ErrPluginUnavailable
}

// Install implements claudeplugin.Manager.
func (UnavailablePlugin) Install(context.Context) error { return ErrPluginUnavailable }

// Uninstall implements claudeplugin.Manager. It reports the CLI as missing
// so uninstall prints the manual commands and continues.
func (UnavailablePlugin) Uninstall(context.Context) error { return claudeplugin.ErrCLINotFound }

// Repair implements claudeplugin.Manager.
func (UnavailablePlugin) Repair(context.Context) error { return ErrPluginUnavailable }

// Status implements claudeplugin.Manager.
func (UnavailablePlugin) Status(context.Context) (claudeplugin.Status, error) {
	return claudeplugin.Status{}, ErrPluginUnavailable
}

// SetTranscriptRetention implements claudeplugin.Manager.
func (UnavailablePlugin) SetTranscriptRetention(context.Context, int) error {
	return ErrPluginUnavailable
}

// Daemon control used by the CLI (start, stop, install). StopTimeout is
// comfortably above the daemon's own shutdown deadline (app.ShutdownTimeout,
// 10 s), so a daemon that is shutting down cleanly is never killed.
const (
	ReadyTimeout = 20 * time.Second
	StopTimeout  = 20 * time.Second
	healthWait   = 3 * time.Second
)

// ErrUnverified means daemon.json names a live process that does not answer
// as tally and whose identity cannot be proven, so it is left alone.
var ErrUnverified = errors.New("cannot verify that the process in daemon.json is tally")

// healthy returns a client when daemon.json names a live process that
// answers /control/health with its own pid.
func healthy(ctx context.Context, p runtime.Paths) (*client.Client, runtime.DaemonInfo, error) {
	info, err := runtime.ReadDaemonInfo(p)
	if err != nil {
		return nil, info, err
	}
	c, err := client.Connect(p)
	if err != nil {
		return nil, info, err
	}
	hctx, cancel := context.WithTimeout(ctx, healthWait)
	defer cancel()
	if _, err := c.Health(hctx); err != nil {
		return nil, info, err
	}
	return c, info, nil
}

// IsRunning reports whether a daemon for p is running and answering. A
// stale daemon.json (dead or reused pid, or a pid that does not answer as
// tally) counts as not running, so callers start a new daemon; if a real but
// hung daemon still holds the lock, the new one exits 0 and nothing breaks.
func IsRunning(p runtime.Paths) bool {
	_, _, err := healthy(context.Background(), p)
	return err == nil
}

// StopDaemon stops the daemon of p and waits for its process to exit. It
// never signals a process whose identity is not proven:
//   - daemon.json missing or proven stale (dead pid, reused pid): the stale
//     file is removed, nothing is signalled;
//   - the process answers /control/health with its pid: it is asked to stop,
//     and killed only if it is still the same process (identity re-checked)
//     after StopTimeout;
//   - it does not answer: it is killed only if its recorded process identity
//     matches and the daemon lock is held; if the lock is free it is not a
//     daemon at all (stale file removed); otherwise [ErrUnverified].
func StopDaemon(ctx context.Context, p runtime.Paths) error {
	c, info, err := healthy(ctx, p)
	if errors.Is(err, runtime.ErrNoDaemon) {
		if info.PID != 0 {
			_ = runtime.RemoveDaemonInfo(p, info.PID)
		}
		return nil
	}
	if info.PID == os.Getpid() {
		// The daemon runs inside this process (tests): wait for its lock.
		if err != nil {
			return err
		}
		if err := c.Stop(ctx); err != nil {
			return err
		}
		return waitUnlocked(ctx, p, StopTimeout)
	}
	if err == nil {
		if serr := c.Stop(ctx); serr == nil && client.WaitExit(ctx, info.PID, StopTimeout) == nil {
			return nil
		}
		// It answered as tally, so the pid was ours; make sure it still is.
		if !runtime.ProcessAlive(info.PID) {
			return nil
		}
		if !runtime.IdentityMatches(info) {
			_ = runtime.RemoveDaemonInfo(p, info.PID)
			return nil
		}
		return kill(ctx, p, info)
	}
	if info.PID == 0 {
		return err // daemon.json unreadable for another reason
	}
	held, lerr := lock.Held(p.DaemonLock)
	if lerr == nil && !held {
		// No daemon holds the lock: whatever runs under this pid is not one.
		_ = runtime.RemoveDaemonInfo(p, info.PID)
		return nil
	}
	if held && runtime.IdentityProven(info) {
		return kill(ctx, p, info)
	}
	return fmt.Errorf("%w: pid %d does not answer on port %d (%v); not killing it. If it is a hung tally, end it yourself", ErrUnverified, info.PID, info.Port, err)
}

func kill(ctx context.Context, p runtime.Paths, info runtime.DaemonInfo) error {
	proc, err := os.FindProcess(info.PID)
	if err != nil {
		return err
	}
	if err := proc.Kill(); err != nil && runtime.ProcessAlive(info.PID) {
		return err
	}
	if err := client.WaitExit(ctx, info.PID, 5*time.Second); err != nil {
		return err
	}
	return runtime.RemoveDaemonInfo(p, info.PID)
}
func waitUnlocked(ctx context.Context, p runtime.Paths, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		if held, err := lock.Held(p.DaemonLock); err == nil && !held {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("daemon did not release its lock in time")
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// SpawnDaemon starts exe as `daemon --data-dir <data>`, detached.
func SpawnDaemon(p runtime.Paths, exe string) error {
	_, err := runtime.SpawnDetached(runtime.SpawnOptions{
		Exe: exe, Args: runtime.DaemonArgs(p.DataDir), Dir: p.DataDir, Env: runtime.DaemonEnv(os.Environ()),
	})
	return err
}

// WaitReady waits for the daemon of p and returns its URL.
func WaitReady(ctx context.Context, p runtime.Paths) (string, error) {
	c, err := client.WaitReady(ctx, p, ReadyTimeout)
	if err != nil {
		return "", err
	}
	return c.BaseURL(), nil
}

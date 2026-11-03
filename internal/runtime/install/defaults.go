package install

import (
	"context"
	"errors"
	"os"
	"time"

	"tally/internal/claudeplugin"
	"tally/internal/runtime"
	"tally/internal/runtime/client"
	"tally/internal/runtime/lock"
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

// Daemon control used by the CLI (start, stop, install). Timeouts are generous
// because a cold first start may run migrations (Phase 3).
const (
	ReadyTimeout = 20 * time.Second
	StopTimeout  = 15 * time.Second
)

// IsRunning reports whether a daemon for p is running.
func IsRunning(p runtime.Paths) bool {
	_, err := runtime.ReadDaemonInfo(p)
	return err == nil
}

// StopDaemon asks the daemon of p to stop and waits for its process to
// exit; if it does not exit in time it is killed. A daemon that is not
// running is not an error.
func StopDaemon(ctx context.Context, p runtime.Paths) error {
	info, err := runtime.ReadDaemonInfo(p)
	if errors.Is(err, runtime.ErrNoDaemon) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.PID == os.Getpid() {
		// The daemon runs inside this process (tests): wait for its lock.
		c, err := client.Connect(p)
		if err != nil {
			return err
		}
		if err := c.Stop(ctx); err != nil {
			return err
		}
		return waitUnlocked(ctx, p, StopTimeout)
	}
	if c, cerr := client.Connect(p); cerr == nil {
		if serr := c.Stop(ctx); serr == nil {
			if client.WaitExit(ctx, info.PID, StopTimeout) == nil {
				return nil
			}
		}
	}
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
		Exe: exe, Args: runtime.DaemonArgs(p.DataDir), Dir: p.DataDir, Env: runtime.ChildEnv(os.Environ()),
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

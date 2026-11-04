package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
)

// probeSvc records the world as it stops.
type probeSvc struct {
	p             runtime.Paths
	jsonAtStop    bool
	lockHeldAtStp bool
	deadline      time.Time
}

func (s *probeSvc) Name() string                { return "probe" }
func (s *probeSvc) Start(context.Context) error { return nil }
func (s *probeSvc) Stop(ctx context.Context) error {
	_, err := os.Stat(s.p.DaemonJSON)
	s.jsonAtStop = err == nil
	// In-process: a second flock on the same file conflicts while held.
	l, lerr := lock.TryAcquire(s.p.DaemonLock)
	s.lockHeldAtStp = lerr != nil
	if l != nil {
		_ = l.Release()
	}
	s.deadline, _ = ctx.Deadline()
	return nil
}

// TestShutdownOrderAndDefaults: daemon.json goes first, the services stop
// under the single shutdown deadline while the lock is still held, and the
// daemon's logger is the slog default while it runs.
func TestShutdownOrderAndDefaults(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	probe := &probeSvc{p: p}
	reg := NewRegistry()
	_ = reg.Add(probe)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	var defaultDuring *slog.Logger
	done := make(chan error, 1)
	go func() {
		done <- RunDaemon(ctx, DaemonOptions{Paths: p, Services: reg, Logger: log,
			Ready: func(runtime.DaemonInfo) { defaultDuring = slog.Default(); cancel() }})
	}()
	start := time.Now()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if defaultDuring != log {
		t.Fatal("the daemon logger is not the slog default while running")
	}
	if slog.Default() == log {
		t.Fatal("slog default not restored")
	}
	if probe.jsonAtStop {
		t.Fatal("daemon.json still present when services stopped (must be removed first)")
	}
	if !probe.lockHeldAtStp {
		t.Fatal("lock released before services stopped (must be last)")
	}
	if probe.deadline.IsZero() || probe.deadline.Sub(start) > ShutdownTimeout+2*time.Second {
		t.Fatalf("services did not get the single shutdown deadline: %v", probe.deadline)
	}
	if _, err := os.Stat(filepath.Join(p.Logs, "crash.log")); err != nil {
		t.Fatal("crash output not set up:", err)
	}
	if _, err := os.Stat(p.SessionKey); err != nil {
		t.Fatal("session.key not created:", err)
	}
}

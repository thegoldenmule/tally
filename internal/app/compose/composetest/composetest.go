// Package composetest runs the composed daemon in process for tests: the
// real store, projections, services and API on a temp data dir, listening
// on 127.0.0.1 port 0, with a fake Claude plugin manager and the Claude
// config isolated from the developer's real one (compose.Options
// IsolateClaude). Tests then talk to it through internal/runtime/client,
// exactly as the CLI and `tally mcp` do.
//
// It is test support shared by the compose tests and internal/mcpserver;
// the daemon itself never imports it.
package composetest

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// Version is the version the in-process daemon reports (GET /control/health).
const Version = "0.0.0-test"

// Daemon is a composed daemon running in this test process.
type Daemon struct {
	// Paths is the data directory the daemon runs on.
	Paths runtime.Paths
	// Client is a bearer-token client of the daemon (no actor header).
	Client *client.Client
	// Token is the daemon's bearer token.
	Token string
	// Wired holds the wired components (store, ingester, hub, …).
	Wired *compose.Daemon
	// Plugin is the fake Claude plugin manager the daemon was given.
	Plugin *plugintest.Fake

	t      testing.TB
	done   chan error
	cancel context.CancelFunc
}

// Start runs the composed daemon in process on p (a temp data dir the
// caller may have staged) with the clock now (nil: time.Now). It waits
// until the daemon is ready (20 s at most) and stops it at the end of the
// test.
func Start(t testing.TB, p runtime.Paths, now func() time.Time) *Daemon {
	t.Helper()
	if now == nil {
		now = time.Now
	}
	d := &Daemon{t: t, Paths: p, Plugin: plugintest.NewFake(), done: make(chan error, 1)}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	ready := make(chan struct{})
	// IsolateClaude: the transcript backfill's fallback root is a scratch
	// dir, never the developer's ~/.claude/projects.
	opts := compose.Options{Plugin: d.Plugin, Now: now, IsolateClaude: true, OnWired: func(w *compose.Daemon) { d.Wired = w }}
	go func() {
		d.done <- app.RunDaemon(ctx, app.DaemonOptions{Paths: p, Version: Version, Port: 0,
			Logger: slog.New(slog.DiscardHandler), Compose: opts.Wire,
			Ready: func(runtime.DaemonInfo) { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-d.done:
		cancel()
		t.Fatalf("daemon exited: %v", err)
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("daemon not ready")
	}
	t.Cleanup(d.Stop)
	c, err := client.Connect(p)
	if err != nil {
		t.Fatal(err)
	}
	d.Client = c
	d.Token, _ = runtime.ReadToken(p)
	return d
}

// Stop shuts the daemon down and waits for it (at most the shutdown
// timeout plus 5 s). It is idempotent; Start registers it as a cleanup.
func (d *Daemon) Stop() {
	if d.cancel == nil {
		return
	}
	d.cancel()
	d.cancel = nil
	select {
	case err := <-d.done:
		if err != nil {
			d.t.Errorf("daemon: %v", err)
		}
	case <-time.After(app.ShutdownTimeout + 5*time.Second):
		d.t.Error("daemon did not stop")
	}
}

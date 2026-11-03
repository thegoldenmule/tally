package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"tally/internal/api"
	"tally/internal/api/live"
	"tally/internal/api/server"
	"tally/internal/runtime"
	"tally/internal/runtime/lock"
	"tally/internal/runtime/logging"
)

// ShutdownTimeout bounds the whole shutdown (PLAN.md §15.3 Phase 3 step 3).
const ShutdownTimeout = 10 * time.Second

// ErrAlreadyRunning means another daemon holds the lock. `tally daemon`
// exits 0 on it: to launchd and systemd that means "do not restart".
var ErrAlreadyRunning = lock.ErrHeld

// DaemonOptions configure [RunDaemon].
type DaemonOptions struct {
	Paths   runtime.Paths
	Version string
	// Port is the preferred port; 0 binds a random one (tests).
	Port int
	// Dev enables the Vite dev-server allowances (PLAN.md §10.5).
	Dev      bool
	VitePort int
	// Out receives the one human-readable startup line (default io.Discard).
	Out io.Writer
	// Logger overrides the rotating logs/daemon.log logger (tests).
	Logger *slog.Logger
	// Services are started after the lock and before the HTTP server, and
	// stopped after it, in reverse order. Phase 3 registers the ingester,
	// pollers, sleep detector and the rest here.
	Services *Registry
	// Deps are the API slices' dependencies (Phase 3 wiring).
	Deps api.Deps
	// UI overrides the embedded UI handler (tests).
	UI http.Handler
	// Ready is called after daemon.json is written (tests, Phase 3 health).
	Ready func(runtime.DaemonInfo)
}

// RunDaemon is the daemon's lifecycle skeleton (PLAN.md §10.2, §15.3 Phase 3
// step 3). It runs until ctx is cancelled or POST /control/stop:
//
//  1. create the data directories and open the log;
//  2. take daemon.lock, or return [ErrAlreadyRunning];
//  3. load or create auth.token;
//  4. (Phase 3: back up and migrate, check update-state.json, register
//     projectors, re-render the Claude plugin);
//  5. start o.Services;
//  6. bind 127.0.0.1 (preferred port, falling back to a random port only
//     when it is in use) and serve the API and UI;
//  7. write daemon.json;
//
// then shuts down in reverse within [ShutdownTimeout]: HTTP server,
// services, daemon.json, lock.
func RunDaemon(ctx context.Context, o DaemonOptions) (err error) {
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.Services == nil {
		o.Services = NewRegistry()
	}
	if err := runtime.EnsureDirs(o.Paths); err != nil {
		return err
	}
	log := o.Logger
	if log == nil {
		l, closer, err := logging.New(o.Paths.DaemonLog, logging.Options{})
		if err != nil {
			return err
		}
		defer closer.Close()
		log = l
	}

	lk, err := lock.TryAcquire(o.Paths.DaemonLock)
	if err != nil {
		if errors.Is(err, lock.ErrHeld) {
			if info, rerr := runtime.ReadDaemonInfo(o.Paths); rerr == nil {
				fmt.Fprintf(o.Out, "tally: a daemon is already running (pid %d) on http://127.0.0.1:%d\n", info.PID, info.Port)
			} else {
				fmt.Fprintln(o.Out, "tally: another daemon holds", o.Paths.DaemonLock)
			}
		}
		return err
	}
	defer lk.Release()

	token, err := runtime.LoadOrCreateToken(o.Paths)
	if err != nil {
		return err
	}

	if err := o.Services.StartAll(ctx); err != nil {
		return err
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
		defer cancel()
		if serr := o.Services.StopAll(sctx); serr != nil {
			log.Warn("stop services", "err", serr)
			err = errors.Join(err, serr)
		}
	}()

	ln, err := server.Listen(o.Port)
	if err != nil {
		return fmt.Errorf("listen on 127.0.0.1:%d: %w", o.Port, err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if o.Port != 0 && port != o.Port {
		log.Warn("preferred port in use; using a random port", "preferred", o.Port, "port", port)
	}
	if o.Deps.Live.Hub == nil {
		o.Deps.Live.Hub = live.NewHub(0)
	}
	stop := make(chan struct{}, 1)
	srv, err := server.New(server.Config{
		Port: port, Token: token, Version: o.Version, Dev: o.Dev, VitePort: o.VitePort,
		Deps: o.Deps, UI: o.UI, Logger: log,
		OnStop: func() { stop <- struct{}{} },
	})
	if err != nil {
		ln.Close()
		return err
	}
	hs := srv.HTTPServer()
	serveErr := make(chan error, 1)
	go func() { serveErr <- hs.Serve(ln) }()

	info := runtime.DaemonInfo{PID: os.Getpid(), Port: port, Version: o.Version, StartedAt: time.Now().UTC().Truncate(time.Second)}
	if err := runtime.WriteDaemonInfo(o.Paths, info); err != nil {
		_ = server.Shutdown(hs, ShutdownTimeout)
		return err
	}
	defer func() { _ = runtime.RemoveDaemonInfo(o.Paths, info.PID) }()
	log.Info("daemon started", "pid", info.PID, "port", port, "version", o.Version, "dev", o.Dev)
	fmt.Fprintf(o.Out, "tally listening on http://127.0.0.1:%d\n", port)
	if o.Ready != nil {
		o.Ready(info)
	}

	select {
	case <-ctx.Done():
		log.Info("daemon stopping", "reason", "signal")
	case <-stop:
		log.Info("daemon stopping", "reason", "stop request")
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "err", err)
			return err
		}
	}
	srv.CloseStreams()
	if err := server.Shutdown(hs, ShutdownTimeout); err != nil {
		log.Warn("http shutdown", "err", err)
	}
	return nil
}

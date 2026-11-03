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
	"path/filepath"
	"runtime/debug"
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
//  1. create the data directories, open the log (also made the slog
//     default) and send Go crash output to logs/crash.log;
//  2. take daemon.lock, or return [ErrAlreadyRunning];
//  3. load or create auth.token and session.key;
//  4. (Phase 3: back up and migrate, check update-state.json, register
//     projectors, re-render the Claude plugin);
//  5. start o.Services;
//  6. bind 127.0.0.1 (preferred port, falling back to a random port only
//     when it is unavailable) and serve the API and UI;
//  7. write daemon.json (with this process's identity).
//
// Shutdown has one deadline, [ShutdownTimeout], from the moment it starts:
// remove daemon.json (so nobody discovers a stopping daemon), end SSE
// streams and shut the HTTP server down, stop the services in reverse, and
// release the lock last.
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
	prevDefault := slog.Default()
	slog.SetDefault(log)
	defer slog.SetDefault(prevDefault)
	if stopCrash := crashOutput(o.Paths, log); stopCrash != nil {
		defer stopCrash()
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
	defer lk.Release() // last: after everything below has shut down

	token, err := runtime.LoadOrCreateToken(o.Paths)
	if err != nil {
		return err
	}
	sessionKey, err := runtime.LoadOrCreateSessionKey(o.Paths)
	if err != nil {
		return err
	}

	if err := o.Services.StartAll(ctx); err != nil {
		return err
	}
	stopServices := func(sctx context.Context) {
		if serr := o.Services.StopAll(sctx); serr != nil {
			log.Warn("stop services", "err", serr)
			err = errors.Join(err, serr)
		}
	}

	ln, lerr := server.Listen(o.Port)
	if lerr != nil {
		withDeadline(stopServices)
		return errors.Join(fmt.Errorf("listen on 127.0.0.1:%d: %w", o.Port, lerr), err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if o.Port != 0 && port != o.Port {
		log.Warn("preferred port unavailable; using a random port", "preferred", o.Port, "port", port)
	}
	if o.Deps.Live.Hub == nil {
		o.Deps.Live.Hub = live.NewHub(0)
	}
	stop := make(chan struct{}, 1)
	srv, serr := server.New(server.Config{
		Port: port, Token: token, SessionKey: sessionKey, Version: o.Version, Dev: o.Dev, VitePort: o.VitePort,
		Deps: o.Deps, UI: o.UI, Logger: log,
		OnStop:           func() { stop <- struct{}{} },
		RotateSessionKey: func() (string, error) { return runtime.RotateSessionKey(o.Paths) },
	})
	if serr != nil {
		ln.Close()
		withDeadline(stopServices)
		return errors.Join(serr, err)
	}
	hs := srv.HTTPServer()
	serveErr := make(chan error, 1)
	go func() { serveErr <- hs.Serve(ln) }()

	info := runtime.DaemonInfo{PID: os.Getpid(), Port: port, Version: o.Version, StartedAt: time.Now().UTC().Truncate(time.Second)}
	info.ProcStart, _ = runtime.ProcessIdentity(info.PID)
	shutdown := func(reason string) {
		sctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
		defer cancel()
		log.Info("daemon stopping", "reason", reason)
		_ = runtime.RemoveDaemonInfo(o.Paths, info.PID)
		srv.CloseStreams()
		if herr := hs.Shutdown(sctx); herr != nil && !errors.Is(herr, http.ErrServerClosed) {
			_ = hs.Close()
			log.Warn("http shutdown", "err", herr)
		}
		stopServices(sctx)
	}
	if werr := runtime.WriteDaemonInfo(o.Paths, info); werr != nil {
		shutdown("cannot write daemon.json")
		return errors.Join(werr, err)
	}
	log.Info("daemon started", "pid", info.PID, "port", port, "version", o.Version, "dev", o.Dev)
	fmt.Fprintf(o.Out, "tally listening on http://127.0.0.1:%d\n", port)
	if o.Ready != nil {
		o.Ready(info)
	}

	select {
	case <-ctx.Done():
		shutdown("signal")
	case <-stop:
		shutdown("stop request")
	case herr := <-serveErr:
		shutdown("http server failed")
		if !errors.Is(herr, http.ErrServerClosed) {
			log.Error("http server failed", "err", herr)
			return errors.Join(herr, err)
		}
	}
	return err
}

// withDeadline runs fn with a fresh shutdown deadline (early-failure paths).
func withDeadline(fn func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), ShutdownTimeout)
	defer cancel()
	fn(ctx)
}

// crashLogMax caps logs/crash.log: it is truncated when larger at start.
const crashLogMax = 5 << 20

// crashOutput sends fatal Go errors (panics, runtime crashes) to
// logs/crash.log, because the service registrations send stdout and stderr
// to the null device. It returns the undo function, or nil.
func crashOutput(p runtime.Paths, log *slog.Logger) func() {
	path := filepath.Join(p.Logs, "crash.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(path); err == nil && fi.Size() > crashLogMax {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		log.Warn("crash log", "err", err)
		return nil
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		f.Close()
		log.Warn("crash log", "err", err)
		return nil
	}
	return func() {
		_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
		f.Close()
	}
}

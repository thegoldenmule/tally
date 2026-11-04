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

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/api/server"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
	"github.com/thegoldenmule/tally/internal/runtime/logging"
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
	// Compose, when set, is the composition root (internal/app/compose): it
	// runs after the lock and the token are in place and returns the store,
	// services and API dependencies the daemon runs with. Its error is
	// returned unchanged (the lock is released first), so the caller can
	// match store.ErrSchemaNewer.
	Compose func(ctx context.Context, env ComposeEnv) (*Wiring, error)
	// PortFromSettings makes Wiring.PreferredPort (settings
	// server.preferred_port) the preferred port instead of Port; the CLI sets
	// it when neither --port nor TALLY_PORT is given.
	PortFromSettings bool
	// LockWait retries daemon.lock for this long when another process holds
	// it, instead of returning ErrAlreadyRunning at once (`tally daemon
	// --takeover`: the parent releases the lock while the child starts).
	LockWait time.Duration
}

// ComposeEnv is what [DaemonOptions.Compose] gets from the daemon.
type ComposeEnv struct {
	Paths   runtime.Paths
	Version string
	Logger  *slog.Logger
	// Restart asks the daemon to shut down and run Wiring.OnRestart (the
	// update service's restart callback). It returns at once.
	Restart func()
}

// Wiring is the composition root's result (PLAN.md §15.3 Phase 3 step 3).
type Wiring struct {
	// Services replace DaemonOptions.Services (setting both is an error).
	Services *Registry
	// Deps replace DaemonOptions.Deps.
	Deps api.Deps
	// PreferredPort is settings server.preferred_port (see PortFromSettings).
	PreferredPort int
	// Ready runs after daemon.json is written, after DaemonOptions.Ready;
	// ctx ends when the daemon starts shutting down (update health watch).
	Ready func(ctx context.Context, info runtime.DaemonInfo)
	// OnRestart runs after a ComposeEnv.Restart request has shut the
	// daemon down, with daemon.lock still held. It returns rerun = true to
	// compose and serve again in this process; otherwise RunDaemon returns
	// its error (for example an exit-code error the CLI maps to exit 75).
	OnRestart func(ctx context.Context, lc LockControl) (rerun bool, err error)
	// Close runs during shutdown after the services stopped and before the
	// lock is released (it closes the store); it shares the shutdown deadline.
	Close func(ctx context.Context) error
	// Diagnostics is served by GET /control/diagnostics for `tally doctor`.
	Diagnostics func(ctx context.Context) any
}

// RunDaemon is the daemon's lifecycle skeleton (PLAN.md §10.2, §15.3 Phase 3
// step 3). It runs until ctx is cancelled or POST /control/stop:
//
//  1. create the data directories, open the log (also made the slog
//     default) and send Go crash output to logs/crash.log;
//  2. take daemon.lock, or return [ErrAlreadyRunning];
//  3. load or create auth.token and session.key;
//  4. run o.Compose, the composition root (back up and migrate, check
//     update-state.json, register projectors, re-render the Claude plugin,
//     build the services and API dependencies);
//  5. start the services;
//  6. bind 127.0.0.1 (preferred port, falling back to a random port only
//     when it is unavailable) and serve the API and UI;
//  7. write daemon.json (with this process's identity).
//
// Shutdown has one deadline, [ShutdownTimeout], from the moment it starts:
// remove daemon.json (so nobody discovers a stopping daemon), end SSE
// streams and shut the HTTP server down, stop the services in reverse, run
// Wiring.Close (the store), and release the lock last.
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

	lk, err := acquire(ctx, o.Paths.DaemonLock, o.LockWait)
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
	defer func() { // last: after everything below has shut down
		if lk != nil {
			_ = lk.Release()
		}
	}()

	token, err := runtime.LoadOrCreateToken(o.Paths)
	if err != nil {
		return err
	}
	sessionKey, err := runtime.LoadOrCreateSessionKey(o.Paths)
	if err != nil {
		return err
	}

	restartCh := make(chan struct{}, 1)
	requestRestart := func() {
		select {
		case restartCh <- struct{}{}:
		default: // one is already pending
		}
	}
	lc := LockControl{
		Release: func() error {
			if lk == nil {
				return nil
			}
			e := lk.Release()
			lk = nil
			return e
		},
		Reacquire: func() (bool, error) {
			if lk != nil {
				return true, nil
			}
			l, e := lock.TryAcquire(o.Paths.DaemonLock)
			if errors.Is(e, lock.ErrHeld) {
				return false, nil
			}
			if e != nil {
				return false, e
			}
			lk = l
			return true, nil
		},
	}
	for {
		rerun, rerr := runOnce(ctx, o, log, token, sessionKey, requestRestart, restartCh, lc)
		if !rerun || rerr != nil {
			return rerr
		}
		log.Info("daemon restarting in place")
	}
}

// LockControl lets [Wiring.OnRestart] give daemon.lock away and take it
// back (the unsupervised update takeover, PLAN.md §12.3).
type LockControl struct {
	// Release releases daemon.lock (idempotent).
	Release func() error
	// Reacquire tries once to take daemon.lock again; false means another
	// process holds it.
	Reacquire func() (bool, error)
}

// runOnce composes, serves until a stop, a signal or a restart request,
// and shuts down. rerun is true when Wiring.OnRestart asked to compose and
// serve again in this process (with the lock held).
func runOnce(ctx context.Context, o DaemonOptions, log *slog.Logger, token, sessionKey string,
	requestRestart func(), restartCh chan struct{}, lc LockControl) (rerun bool, err error) {
	var w Wiring
	if o.Compose != nil {
		wp, cerr := o.Compose(ctx, ComposeEnv{Paths: o.Paths, Version: o.Version, Logger: log, Restart: requestRestart})
		if cerr != nil {
			return false, cerr
		}
		w = *wp
		if w.Services != nil {
			if len(o.Services.Services()) > 0 {
				if w.Close != nil {
					withDeadline(func(c context.Context) { _ = w.Close(c) })
				}
				return false, errors.New("app: both DaemonOptions.Services and Wiring.Services are set")
			}
			o.Services = w.Services
		}
		o.Deps = w.Deps
		if o.PortFromSettings && w.PreferredPort > 0 {
			o.Port = w.PreferredPort
		}
	}
	closeWiring := func(sctx context.Context) {
		if w.Close == nil {
			return
		}
		if cerr := w.Close(sctx); cerr != nil {
			log.Warn("close", "err", cerr)
			err = errors.Join(err, cerr)
		}
	}

	if serr := o.Services.StartAll(ctx); serr != nil {
		withDeadline(closeWiring)
		return false, errors.Join(serr, err)
	}
	stopServices := func(sctx context.Context) {
		if serr := o.Services.StopAll(sctx); serr != nil {
			log.Warn("stop services", "err", serr)
			err = errors.Join(err, serr)
		}
		closeWiring(sctx)
	}

	ln, lerr := server.Listen(o.Port)
	if lerr != nil {
		withDeadline(stopServices)
		return false, errors.Join(fmt.Errorf("listen on 127.0.0.1:%d: %w", o.Port, lerr), err)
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
		Deps: o.Deps, UI: o.UI, Logger: log, Diagnostics: w.Diagnostics,
		OnStop:           func() { stop <- struct{}{} },
		RotateSessionKey: func() (string, error) { return runtime.RotateSessionKey(o.Paths) },
	})
	if serr != nil {
		ln.Close()
		withDeadline(stopServices)
		return false, errors.Join(serr, err)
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
		return false, errors.Join(werr, err)
	}
	log.Info("daemon started", "pid", info.PID, "port", port, "version", o.Version, "dev", o.Dev)
	fmt.Fprintf(o.Out, "tally listening on http://127.0.0.1:%d\n", port)
	if o.Ready != nil {
		o.Ready(info)
	}
	readyCtx, cancelReady := context.WithCancel(ctx)
	defer cancelReady()
	if w.Ready != nil {
		w.Ready(readyCtx, info)
	}

	select {
	case <-ctx.Done():
		cancelReady()
		shutdown("signal")
	case <-stop:
		cancelReady()
		shutdown("stop request")
	case herr := <-serveErr:
		cancelReady()
		shutdown("http server failed")
		if !errors.Is(herr, http.ErrServerClosed) {
			log.Error("http server failed", "err", herr)
			return false, errors.Join(herr, err)
		}
	case <-restartCh:
		cancelReady()
		shutdown("restart request")
		if w.OnRestart == nil {
			return false, err
		}
		again, rerr := w.OnRestart(ctx, lc)
		return again, errors.Join(err, rerr)
	}
	return false, err
}

// acquire takes the lock, retrying for up to wait while another process
// holds it (a takeover child waits for its parent to let go).
func acquire(ctx context.Context, path string, wait time.Duration) (*lock.Lock, error) {
	deadline := time.Now().Add(wait)
	for {
		lk, err := lock.TryAcquire(path)
		if !errors.Is(err, lock.ErrHeld) || !time.Now().Before(deadline) {
			return lk, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(100 * time.Millisecond):
		}
	}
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

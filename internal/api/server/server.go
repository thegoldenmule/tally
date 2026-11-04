// Package server is the daemon's HTTP server (WP D, PLAN.md §10.5): it binds
// 127.0.0.1, mounts the huma API (internal/api), the auth endpoints, the CLI
// control endpoints and the embedded UI, and wraps them all in the
// localhost security layers:
//
//  1. Security headers on every response: a strict CSP (default-src 'self'),
//     X-Frame-Options DENY, nosniff, no-referrer, same-origin COOP/CORP. No
//     CORS headers are ever sent.
//  2. Host allowlist: only 127.0.0.1:<port> and localhost:<port> (plus
//     localhost:<VITE_PORT> in dev mode); anything else gets 421 Misdirected
//     Request. This blocks DNS rebinding.
//  3. localhost:<port> is redirected (307) to 127.0.0.1:<port>, the one
//     canonical origin, because cookies are per host.
//  4. http.CrossOriginProtection on every handler; in dev mode it trusts
//     http://localhost:<VITE_PORT>.
//  5. Authentication: `Authorization: Bearer <auth.token>` (CLI) or the
//     session cookie (browser). The browser gets the cookie from a one-time
//     code: `tally open` asks POST /auth/code (bearer) for a code valid 60 s
//     and opens GET /auth?code=…, which sets an HttpOnly, SameSite=Strict
//     cookie holding an HMAC keyed by session.key (valid 7 days after the last use, so it survives
//     restarts and updates) and redirects to /. Unauthenticated UI requests
//     get a small static page saying "Run `tally open`"; unauthenticated
//     API requests get a 401 problem document.
//
// Endpoints outside the OpenAPI spec (they are not part of the UI API):
//
//	GET  /auth?code=…      exchange a one-time code for the session cookie
//	POST /auth/code        bearer only: issue a one-time code
//	POST /auth/sign-out-all  bearer only: rotate session.key (all browsers signed out)
//	GET  /control/health   bearer only: pid, version, port
//	POST /control/stop     bearer only: shut the daemon down (exit 0)
//	GET  /control/diagnostics  bearer only: in-process counters for `tally doctor`
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/web"
)

// Paths of the non-API endpoints.
const (
	PathAuth     = "/auth"
	PathAuthCode = "/auth/code"
	// PathSignOutAll rotates the session key: every browser is signed out.
	PathSignOutAll = "/auth/sign-out-all"
	PathHealth     = "/control/health"
	PathStop       = "/control/stop"
	// PathDiagnostics serves Config.Diagnostics for `tally doctor`.
	PathDiagnostics = "/control/diagnostics"
)

// DefaultVitePort is the Vite dev server port when VITE_PORT is unset.
const DefaultVitePort = 5173

// Config configures [New].
type Config struct {
	// Port is the port the listener is bound to (it defines the allowed Hosts).
	Port int
	// Token is the auth.token secret (hex): the CLI's bearer token.
	Token string
	// SessionKey (session.key, hex) keys the session cookie's HMAC. It is
	// separate from Token so it can be rotated; empty uses Token (tests).
	SessionKey string
	// RotateSessionKey replaces session.key and returns the new key, for
	// POST /auth/sign-out-all. Nil disables that endpoint.
	RotateSessionKey func() (string, error)
	// Version is reported by /control/health.
	Version string
	// Dev enables the Vite dev-server allowances for VitePort.
	Dev      bool
	VitePort int
	// Deps are the API slices' dependencies. If Deps.Live.Hub is nil, New
	// creates a hub (see [Server.Hub]).
	Deps api.Deps
	// UI serves everything outside /api, /auth and /control (default
	// web.Handler()).
	UI http.Handler
	// OnStop is called (once, in its own goroutine) by POST /control/stop.
	OnStop func()
	// Diagnostics, when set, is served as JSON by GET /control/diagnostics
	// (bearer only): counters only the daemon process has, for `tally doctor`.
	Diagnostics func(ctx context.Context) any
	// Logger receives request errors (default slog.Default()).
	Logger *slog.Logger
	// Now is the clock for codes and cookies (default time.Now).
	Now func() time.Time
}

// Server is the configured HTTP handler and its state.
type Server struct {
	cfg     Config
	api     huma.API
	hub     *live.Hub
	codes   *codeStore
	handler http.Handler
	stopped chan struct{}

	keyMu      sync.RWMutex
	sessionKey string
	// base is every request's parent context; CloseStreams cancels it so
	// long-lived SSE handlers return and Shutdown can finish.
	base       context.Context
	cancelBase context.CancelFunc
}

// New builds the server. It does not listen; see [Listen] and [Server.Serve].
func New(cfg Config) (*Server, error) {
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("server: invalid port %d", cfg.Port)
	}
	if len(cfg.Token) < 32 {
		return nil, errors.New("server: missing auth token")
	}
	if cfg.Dev && cfg.VitePort == 0 {
		cfg.VitePort = DefaultVitePort
	}
	if cfg.UI == nil {
		cfg.UI = web.Handler()
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Deps.Live.Hub == nil {
		cfg.Deps.Live.Hub = live.NewHub(0)
	}
	if cfg.SessionKey == "" {
		cfg.SessionKey = cfg.Token
	}
	s := &Server{cfg: cfg, hub: cfg.Deps.Live.Hub, codes: newCodeStore(cfg.Now), stopped: make(chan struct{}), sessionKey: cfg.SessionKey}
	s.base, s.cancelBase = context.WithCancel(context.Background())

	mux := http.NewServeMux()
	s.api = api.New(mux, cfg.Deps)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		problem(w, http.StatusNotFound, "no such API endpoint")
	})
	mux.HandleFunc("GET "+PathAuth, s.handleAuth)
	mux.HandleFunc("POST "+PathAuthCode, s.handleAuthCode)
	mux.HandleFunc("POST "+PathSignOutAll, s.handleSignOutAll)
	mux.HandleFunc("GET "+PathHealth, s.handleHealth)
	mux.HandleFunc("POST "+PathStop, s.handleStop)
	mux.HandleFunc("GET "+PathDiagnostics, s.handleDiagnostics)
	mux.Handle("/", cfg.UI)

	cop := http.NewCrossOriginProtection()
	if cfg.Dev {
		if err := cop.AddTrustedOrigin("http://localhost:" + strconv.Itoa(cfg.VitePort)); err != nil {
			return nil, err
		}
	}
	var h http.Handler = mux
	h = s.authenticate(h)
	h = cop.Handler(h)
	h = s.canonicalHost(h)
	h = securityHeaders(h)
	s.handler = h
	return s, nil
}

// Handler is the full, secured handler.
func (s *Server) Handler() http.Handler { return s.handler }

// API is the huma API (for tests and spec generation).
func (s *Server) API() huma.API { return s.api }

// Hub is the SSE hub serving /api/stream.
func (s *Server) Hub() *live.Hub { return s.hub }

// Stopped is closed when POST /control/stop is received.
func (s *Server) Stopped() <-chan struct{} { return s.stopped }

// HTTPServer returns an *http.Server for the handler. ReadTimeout and
// WriteTimeout stay 0 because /api/stream is long-lived (a read deadline
// would cancel the stream's context); huma limits body sizes and its SSE
// writer sets per-write deadlines itself.
func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(s.cfg.Logger.Handler(), slog.LevelWarn),
		BaseContext:       func(net.Listener) context.Context { return s.base },
	}
}

// CloseStreams cancels every in-flight request's context (ending SSE
// streams). Call it right before http.Server.Shutdown, which otherwise waits
// for streams that never end.
func (s *Server) CloseStreams() { s.cancelBase() }

// Listen binds 127.0.0.1:port (never another interface). If, and only if,
// the port is already in use, it falls back to 127.0.0.1:0; every other
// error (invalid port, no loopback, permission) is returned, so a
// misconfiguration is not hidden behind a random port.
func Listen(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err == nil || port == 0 || !isAddrInUse(err) {
		return ln, err
	}
	return net.Listen("tcp4", "127.0.0.1:0")
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"pid": os.Getpid(), "version": s.cfg.Version, "port": s.cfg.Port})
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Diagnostics == nil {
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	writeJSON(w, http.StatusOK, s.cfg.Diagnostics(r.Context()))
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusAccepted, map[string]any{"stopping": true})
	select {
	case <-s.stopped:
		return
	default:
		close(s.stopped)
	}
	if s.cfg.OnStop != nil {
		go s.cfg.OnStop()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// problem writes an RFC 9457 problem document like huma's errors.
func problem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"title": http.StatusText(status), "status": status, "detail": detail})
}

// Shutdown is a convenience for graceful shutdown with a deadline.
func Shutdown(srv *http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := srv.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		_ = srv.Close()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func hostIs(host string, allowed ...string) bool {
	host = strings.ToLower(host)
	for _, a := range allowed {
		if host == a {
			return true
		}
	}
	return false
}

package mcpserver

import (
	"context"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// Connection and cache timings (docs/MCP-PLAN.md §2 "Before each call").
const (
	// clientTTL is how long a connected client is reused before daemon.json
	// is read and the daemon health-checked again.
	clientTTL = 30 * time.Second
	// cacheTTL bounds the settings and catalog caches (so the mcp.enabled
	// switch takes effect within 30 s).
	cacheTTL = 30 * time.Second
	// ensureBudget bounds one lazy daemon start.
	ensureBudget = 10 * time.Second
	// healthTimeout bounds the health check of a fresh connection.
	healthTimeout = 2 * time.Second
)

// daemonDown is the error of a tool call when the daemon is not running
// and EnsureDaemon could not start it (§2).
type daemonDown struct{ err error }

func (e *daemonDown) Error() string {
	return "tally's daemon is not running and could not be started: " + e.err.Error() + ". Run `tally start` or `tally doctor`."
}

func (e *daemonDown) Unwrap() error { return e.err }

// conn is the connection manager: it connects lazily, starts the daemon
// when it is down (once per attempt, through ensure), reuses a healthy
// client for [clientTTL] and drops it on any transport error, so the next
// call re-reads daemon.json (the port can change after a restart or an
// update). It is safe for concurrent use: Claude Code runs read-only tools
// in parallel.
type conn struct {
	paths  runtime.Paths
	ensure func(context.Context) error
	clock  func() time.Time

	mu sync.Mutex
	c  *client.Client
	at time.Time
}

// client returns a connected, recently health-checked client. When the
// daemon cannot be reached it runs ensure (with [ensureBudget]) and
// connects again; if that fails too the error is a *daemonDown.
func (m *conn) client(ctx context.Context) (*client.Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.c != nil && m.clock().Sub(m.at) < clientTTL {
		return m.c, nil
	}
	m.c = nil
	c, err := m.dial(ctx)
	if err != nil && ctx.Err() == nil {
		if m.ensure == nil {
			return nil, &daemonDown{err}
		}
		ectx, cancel := context.WithTimeout(ctx, ensureBudget)
		eerr := m.ensure(ectx)
		cancel()
		if eerr != nil {
			return nil, &daemonDown{eerr}
		}
		c, err = m.dial(ctx)
	}
	if err != nil {
		return nil, &daemonDown{err}
	}
	m.c, m.at = c, m.clock()
	return c, nil
}

// dial reads daemon.json and auth.token and health-checks the daemon.
func (m *conn) dial(ctx context.Context) (*client.Client, error) {
	c, err := client.Connect(m.paths)
	if err != nil {
		return nil, err
	}
	c.SetHeader(client.HeaderActor, string(events.ActorMCP))
	hctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	if _, err := c.Health(hctx); err != nil {
		return nil, err
	}
	return c, nil
}

// drop forgets c after a transport error (unless another call already
// replaced it).
func (m *conn) drop(c *client.Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.c == c {
		m.c = nil
	}
}

// do sends one request (see client.DoJSONHeader). A transport error drops
// the cached client; a GET is then retried once on a fresh connection,
// which starts the daemon again if needed. Writes are not retried: the
// daemon may have applied them.
func (m *conn) do(ctx context.Context, method, path string, hdr http.Header, in, out any) (http.Header, error) {
	for attempt := 0; ; attempt++ {
		c, err := m.client(ctx)
		if err != nil {
			return nil, err
		}
		h, err := c.DoJSONHeader(ctx, method, path, hdr, in, out)
		if err == nil || statusOf(err) != 0 || ctx.Err() != nil {
			return h, err
		}
		m.drop(c)
		if method != http.MethodGet || attempt > 0 {
			return h, err
		}
	}
}

// get is do for a GET without headers.
func (m *conn) get(ctx context.Context, path string, out any) error {
	_, err := m.do(ctx, http.MethodGet, path, nil, nil, out)
	return err
}

// health is GET /control/health, retried like a GET.
func (m *conn) health(ctx context.Context) (client.Health, error) {
	for attempt := 0; ; attempt++ {
		c, err := m.client(ctx)
		if err != nil {
			return client.Health{}, err
		}
		h, err := c.Health(ctx)
		if err == nil || statusOf(err) != 0 || ctx.Err() != nil || attempt > 0 {
			return h, err
		}
		m.drop(c)
	}
}

// cached is a value loaded at most every [cacheTTL].
type cached[T any] struct {
	mu sync.Mutex
	v  T
	at time.Time
	ok bool
}

// get returns the cached value, loading it when it is missing or older
// than cacheTTL. Errors are not cached.
func (c *cached[T]) get(ctx context.Context, clock func() time.Time, load func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && clock().Sub(c.at) < cacheTTL {
		return c.v, nil
	}
	v, err := load(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	c.v, c.at, c.ok = v, clock(), true
	return v, nil
}

// reset drops the cached value (after a write that changes it).
func (c *cached[T]) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ok = false
}

// settingsDoc is GET /api/settings: the settings plus the zone the daemon
// computes days in (empty when the system zone has no IANA name).
type settingsDoc struct {
	model.Settings
	ResolvedTimezone string `json:"resolved_timezone"`
}

// settings returns the daemon's settings (cached for cacheTTL).
func (s *Server) settings(ctx context.Context) (settingsDoc, error) {
	return s.settingsCache.get(ctx, s.clock, func(ctx context.Context) (settingsDoc, error) {
		var d settingsDoc
		err := s.conn.get(ctx, "/api/settings", &d)
		return d, err
	})
}

// zone returns the daemon's zone for formatting times outside a DayModel
// (which names its own). An unresolved system zone falls back to this
// process's local zone: the daemon runs on the same machine.
func (s *Server) zone(ctx context.Context) (*time.Location, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	if st.ResolvedTimezone == "" {
		return time.Local, nil
	}
	return loadZone(st.ResolvedTimezone)
}

// pathEscape escapes one path segment of an API path.
func pathEscape(s string) string { return url.PathEscape(s) }

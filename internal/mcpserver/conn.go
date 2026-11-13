package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
// when it is down (through ensure), reuses a healthy client for
// [clientTTL] and drops it on any transport error, so the next call
// re-reads daemon.json (the port can change after a restart or an update).
//
// It is safe for concurrent use (Claude Code runs read-only tools in
// parallel). Connecting is single-flight: one call dials and, if needed,
// runs ensure while the others wait (each for as long as its own context
// allows) and then share the outcome. A failure is remembered for
// [downTTL], so a burst of calls against a dead daemon costs one start
// attempt, not one each.
type conn struct {
	paths  runtime.Paths
	ensure func(context.Context) error
	clock  func() time.Time

	// dialing serialises dial and ensure (a one-slot semaphore, so waiters
	// can give up when their context ends).
	dialing chan struct{}

	mu     sync.Mutex // guards the fields below
	c      *client.Client
	at     time.Time
	down   error // the last *daemonDown, remembered until downAt+downTTL
	downAt time.Time
}

// downTTL is how long a failed connect (daemon down and not startable) is
// remembered before the next call tries again.
const downTTL = 5 * time.Second

func newConn(paths runtime.Paths, ensure func(context.Context) error, clock func() time.Time) *conn {
	return &conn{paths: paths, ensure: ensure, clock: clock, dialing: make(chan struct{}, 1)}
}

// cachedClient returns the reused client or the remembered failure, if any.
func (m *conn) cachedClient() (*client.Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.clock()
	if m.c != nil && now.Sub(m.at) < clientTTL {
		return m.c, nil
	}
	if m.down != nil && now.Sub(m.downAt) < downTTL {
		return nil, m.down
	}
	return nil, nil
}

// client returns a connected, recently health-checked client. When the
// daemon cannot be reached it runs ensure (with [ensureBudget]) and
// connects again; if that fails too the error is a *daemonDown, which is
// remembered for [downTTL].
func (m *conn) client(ctx context.Context) (*client.Client, error) {
	if c, err := m.cachedClient(); c != nil || err != nil {
		return c, err
	}
	select {
	case m.dialing <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-m.dialing }()
	// Another call may have connected (or failed) while this one waited.
	if c, err := m.cachedClient(); c != nil || err != nil {
		return c, err
	}
	c, err := m.dial(ctx)
	if err != nil && ctx.Err() == nil && m.ensure != nil {
		ectx, cancel := context.WithTimeout(ctx, ensureBudget)
		eerr := m.ensure(ectx)
		cancel()
		if eerr == nil {
			c, err = m.dial(ctx)
		} else {
			err = eerr
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err() // this caller gave up; nothing to remember
		}
		down := &daemonDown{err}
		m.mu.Lock()
		m.c, m.down, m.downAt = nil, down, m.clock()
		m.mu.Unlock()
		return nil, down
	}
	m.mu.Lock()
	m.c, m.at, m.down = c, m.clock(), nil
	m.mu.Unlock()
	return c, nil
}

// dial reads daemon.json and auth.token and health-checks the daemon.
// Every request of the client carries X-Tally-Actor: mcp.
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

// isTransport reports whether err is a transport failure (no usable HTTP
// answer: refused, reset, timeout), as opposed to a daemon problem or a
// 2xx answer that could not be decoded.
func isTransport(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue)
}

// isDecode reports whether err is the decoding of a 2xx answer failing
// (client.DoJSONHeader decodes only 2xx bodies). A request body that
// could not be marshalled is not one, even when its MarshalJSON produced
// invalid JSON. A transport error is never one, even when it wraps
// io.ErrUnexpectedEOF (a connection dropped before the answer arrived).
func isDecode(err error) bool {
	if isTransport(err) {
		return false
	}
	var me *json.MarshalerError
	if errors.As(err, &me) {
		return false
	}
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	return errors.As(err, &se) || errors.As(err, &te) || errors.Is(err, io.ErrUnexpectedEOF)
}

// do sends one request (see client.DoJSONHeader):
//   - a daemon problem (*client.StatusError) is returned as is;
//   - a transport error drops the cached client; a GET is then retried
//     once on a fresh connection (which starts the daemon again if
//     needed); a write is not retried and becomes a tool error saying it
//     may or may not have been applied;
//   - a 2xx answer that cannot be decoded keeps the client and is never
//     retried; for a write the error says it was applied;
//   - anything else (a request body that cannot be marshalled) was never
//     sent, and says so.
func (m *conn) do(ctx context.Context, method, path string, hdr http.Header, in, out any) (http.Header, error) {
	for attempt := 0; ; attempt++ {
		c, err := m.client(ctx)
		if err != nil {
			return nil, err
		}
		h, err := c.DoJSONHeader(ctx, method, path, hdr, in, out)
		switch {
		case err == nil || statusOf(err) != 0 || ctx.Err() != nil:
			return h, err
		case isDecode(err):
			if method == http.MethodGet {
				return h, errorf(fmt.Sprintf("could not read tally's answer to GET %s: %v", path, err))
			}
			return h, errorf(fmt.Sprintf("tally applied %s %s, but its answer could not be read (%v). "+
				"Do not repeat the call: call get_day to see the result.", method, path, err))
		case !isTransport(err):
			return h, errorf(fmt.Sprintf("could not send %s %s to tally's daemon (%v); nothing was sent or changed", method, path, err))
		}
		m.drop(c)
		if method != http.MethodGet {
			return h, errorf(fmt.Sprintf("lost the connection to tally's daemon during %s %s (%v); the change may or may not "+
				"have been applied. Call get_day to check before repeating it.", method, path, err))
		}
		if attempt > 0 {
			return h, err
		}
	}
}

// get is do for a GET without headers.
func (m *conn) get(ctx context.Context, path string, out any) error {
	_, err := m.do(ctx, http.MethodGet, path, nil, nil, out)
	return err
}

// health is GET /control/health. Any failure but a daemon problem drops
// the client and redials once: besides transport errors, a health answer
// from another pid than daemon.json names (after `tally restart` or a
// self-update on the same port) means the cached client is stale.
func (m *conn) health(ctx context.Context) (client.Health, error) {
	for attempt := 0; ; attempt++ {
		c, err := m.client(ctx)
		if err != nil {
			return client.Health{}, err
		}
		h, err := c.Health(ctx)
		if err == nil || statusOf(err) != 0 || ctx.Err() != nil {
			return h, err
		}
		m.drop(c)
		if attempt > 0 {
			return h, err
		}
	}
}

// cached is a value loaded at most every [cacheTTL]. One caller loads
// while the others wait, each only as long as its own context allows (a
// load can take the 10 s of a daemon start). The zero value is ready.
type cached[T any] struct {
	once    sync.Once
	loading chan struct{} // one-slot semaphore held during a load

	mu sync.Mutex // guards v, at, ok
	v  T
	at time.Time
	ok bool
}

// fresh returns the value when it is cached and younger than cacheTTL.
func (c *cached[T]) fresh(clock func() time.Time) (T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ok && clock().Sub(c.at) < cacheTTL {
		return c.v, true
	}
	var zero T
	return zero, false
}

// get returns the cached value, loading it when it is missing or older
// than cacheTTL. Errors are not cached.
func (c *cached[T]) get(ctx context.Context, clock func() time.Time, load func(context.Context) (T, error)) (T, error) {
	if v, ok := c.fresh(clock); ok {
		return v, nil
	}
	c.once.Do(func() { c.loading = make(chan struct{}, 1) })
	select {
	case c.loading <- struct{}{}:
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
	defer func() { <-c.loading }()
	if v, ok := c.fresh(clock); ok { // loaded while this call waited
		return v, nil
	}
	v, err := load(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	c.mu.Lock()
	c.v, c.at, c.ok = v, clock(), true
	c.mu.Unlock()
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

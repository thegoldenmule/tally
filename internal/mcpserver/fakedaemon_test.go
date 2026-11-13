package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// fakeDaemon is an HTTP server posing as the daemon of a temp data dir
// (daemon.json names this process and the server's port; auth.token is
// fakeToken). It answers /control/health itself, passes everything else to
// the handler, and records every request's method, path and headers.
type fakeDaemon struct {
	p   runtime.Paths
	srv *httptest.Server

	// pid is what /control/health answers (default: this process).
	pid atomic.Int64

	mu   sync.Mutex
	reqs []recordedRequest
}

type recordedRequest struct {
	method, path string
	header       http.Header
}

var fakeToken = strings.Repeat("ab", runtime.TokenBytes)

func newFakeDaemon(t *testing.T, h http.HandlerFunc) *fakeDaemon {
	t.Helper()
	f := &fakeDaemon{p: runtime.NewPaths(t.TempDir(), "")}
	f.pid.Store(int64(os.Getpid()))
	if err := runtime.EnsureDirs(f.p); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.p.AuthToken, []byte(fakeToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.reqs = append(f.reqs, recordedRequest{r.Method, r.URL.Path, r.Header.Clone()})
		f.mu.Unlock()
		if r.URL.Path == "/control/health" {
			_ = json.NewEncoder(w).Encode(client.Health{PID: int(f.pid.Load()), Version: "fake", Port: f.port()})
			return
		}
		h(w, r)
	}))
	t.Cleanup(f.srv.Close)
	if err := runtime.WriteDaemonInfo(f.p, runtime.DaemonInfo{PID: os.Getpid(), Port: f.port(), Version: "fake", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeDaemon) port() int { return f.srv.Listener.Addr().(*net.TCPAddr).Port }

func (f *fakeDaemon) requests() []recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedRequest(nil), f.reqs...)
}

func (f *fakeDaemon) count(method, path string) int {
	n := 0
	for _, r := range f.requests() {
		if r.method == method && r.path == path {
			n++
		}
	}
	return n
}

// apiHandler serves an empty but valid tally: settings (MCP on, UTC) and
// empty lists, plus extra routes.
func apiHandler(extra map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h, ok := extra[r.Method+" "+r.URL.Path]; ok {
			h(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/settings":
			_, _ = w.Write([]byte(`{"grid_minutes":15,"timezone":"UTC","resolved_timezone":"UTC","mcp":{"enabled":true}}`))
		case "/api/clients", "/api/projects", "/api/tasks", "/api/rules", "/api/repos":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}
}

// TestRequestHeaders: every request the server sends, the health check
// included, carries the bearer token and X-Tally-Actor: mcp.
func TestRequestHeaders(t *testing.T) {
	t.Parallel()
	f := newFakeDaemon(t, apiHandler(nil))
	cs := session(t, New(Options{Paths: f.p}))
	ok[rulesOut](t, cs, "list_rules", nil)
	ok[projectsOut](t, cs, "list_projects", nil)
	reqs := f.requests()
	paths := map[string]bool{}
	for _, r := range reqs {
		paths[r.path] = true
		if got := r.header.Get("Authorization"); got != "Bearer "+fakeToken {
			t.Errorf("%s %s: Authorization %q", r.method, r.path, got)
		}
		if got := r.header.Values(client.HeaderActor); len(got) != 1 || got[0] != "mcp" {
			t.Errorf("%s %s: %s %q, want mcp", r.method, r.path, client.HeaderActor, got)
		}
	}
	for _, p := range []string{"/control/health", "/api/settings", "/api/rules", "/api/repos", "/api/projects"} {
		if !paths[p] {
			t.Errorf("no request to %s (saw %v)", p, paths)
		}
	}
}

// TestUndecodableAnswer: a 2xx whose body does not decode is not a
// transport error: the client is kept and nothing is retried; a write says
// it was applied. A real transport error on a write says it may or may not
// have been, and drops the client.
func TestUndecodableAnswer(t *testing.T) {
	t.Parallel()
	garbage := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"not": json`)) }
	f := newFakeDaemon(t, apiHandler(map[string]http.HandlerFunc{
		"POST /api/write": garbage,
		"GET /api/read":   garbage,
	}))
	m := newConn(f.p, nil, time.Now)
	ctx := context.Background()

	_, err := m.do(ctx, http.MethodPost, "/api/write", nil, map[string]any{"x": 1}, &struct{ X int }{})
	var te *toolErr
	if !errors.As(err, &te) || !contains(err.Error(), "tally applied POST /api/write", "Do not repeat the call", "get_day") {
		t.Fatalf("write: %v", err)
	}
	if n := f.count(http.MethodPost, "/api/write"); n != 1 {
		t.Fatalf("write sent %d times", n)
	}
	// A body that cannot be marshalled is never sent.
	_, err = m.do(ctx, http.MethodPost, "/api/write", nil, map[string]any{"f": func() {}}, nil)
	if err == nil || !contains(err.Error(), "could not send POST /api/write", "nothing was sent") || strings.Contains(err.Error(), "applied") {
		t.Fatalf("unmarshallable body: %v", err)
	}
	if n := f.count(http.MethodPost, "/api/write"); n != 1 {
		t.Fatalf("write sent %d times", n)
	}
	_, err = m.do(ctx, http.MethodGet, "/api/read", nil, nil, &struct{ X int }{})
	if err == nil || !strings.Contains(err.Error(), "could not read tally's answer to GET /api/read") {
		t.Fatalf("read: %v", err)
	}
	if n := f.count(http.MethodGet, "/api/read"); n != 1 {
		t.Fatalf("read sent %d times", n)
	}
	if c, _ := m.cachedClient(); c == nil {
		t.Fatal("a decode error dropped the client")
	}
	if n := f.count(http.MethodGet, "/control/health"); n != 1 {
		t.Fatalf("%d health checks, want 1 (the client is reused)", n)
	}

	// Transport error on a write: no retry, dropped client, honest text.
	f.srv.CloseClientConnections()
	f.srv.Close()
	_, err = m.do(ctx, http.MethodPost, "/api/write", nil, map[string]any{"x": 1}, nil)
	if err == nil || !strings.Contains(err.Error(), "may or may not have been applied") {
		t.Fatalf("write after close: %v", err)
	}
	if c, _ := m.cachedClient(); c != nil {
		t.Fatal("a transport error kept the client")
	}
}

// TestConnectSingleFlight: parallel calls against a dead daemon run one
// start attempt and share its failure, which is remembered for downTTL; a
// caller whose context ends while waiting gives up at once.
func TestConnectSingleFlight(t *testing.T) {
	t.Parallel()
	var now atomic.Int64
	now.Store(time.Now().UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()) }
	var calls atomic.Int32
	release := make(chan struct{})
	m := newConn(runtime.NewPaths(t.TempDir(), ""), func(ctx context.Context) error {
		calls.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return errors.New("spawn failed")
	}, clock)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := m.client(context.Background())
			errs <- err
		}()
	}
	// While the start attempt is stuck, a caller with a short deadline
	// gives up instead of waiting its turn.
	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	t0 := time.Now()
	_, err := m.client(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(t0) > 2*time.Second {
		t.Fatalf("waiting caller: %v after %s", err, time.Since(t0))
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		var d *daemonDown
		if !errors.As(err, &d) || !strings.Contains(err.Error(), "spawn failed") {
			t.Fatalf("parallel call: %v", err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("EnsureDaemon ran %d times for 8 parallel calls, want 1", n)
	}
	// Remembered for downTTL, then tried again.
	if _, err := m.client(context.Background()); err == nil || calls.Load() != 1 {
		t.Fatalf("within downTTL: %v, %d starts", err, calls.Load())
	}
	now.Add(int64(downTTL))
	if _, err := m.client(context.Background()); err == nil || calls.Load() != 2 {
		t.Fatalf("after downTTL: %v, %d starts", err, calls.Load())
	}
}

// TestHealthPIDChange: after a restart or update on the same port, the
// cached client's health check sees another pid than the one it was built
// for; status drops it, re-reads daemon.json and succeeds.
func TestHealthPIDChange(t *testing.T) {
	t.Parallel()
	f := newFakeDaemon(t, apiHandler(nil))
	cs := session(t, New(Options{Paths: f.p}))
	ok[statusOut](t, cs, "status", nil)
	other := os.Getppid() // alive, and not this process
	f.pid.Store(int64(other))
	if err := runtime.WriteDaemonInfo(f.p, runtime.DaemonInfo{PID: other, Port: f.port(), Version: "fake", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	before := f.count(http.MethodGet, "/control/health")
	if st := ok[statusOut](t, cs, "status", nil); st.TallyVersion != "fake" {
		t.Fatalf("status %+v", st)
	}
	// The stale check, the redial's check and the status call's check.
	if n := f.count(http.MethodGet, "/control/health") - before; n != 3 {
		t.Fatalf("%d health checks after the pid change, want 3", n)
	}
}

// TestCachedLoadWaitHonoursContext: a caller waiting for another caller's
// slow load gives up when its context ends.
func TestCachedLoadWaitHonoursContext(t *testing.T) {
	t.Parallel()
	var c cached[int]
	release := make(chan struct{})
	started := make(chan struct{})
	go func() {
		_, _ = c.get(context.Background(), time.Now, func(context.Context) (int, error) {
			close(started)
			<-release
			return 1, nil
		})
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	if _, err := c.get(ctx, time.Now, func(context.Context) (int, error) { return 2, nil }); !errors.Is(err, context.DeadlineExceeded) || time.Since(t0) > 2*time.Second {
		t.Fatalf("waiting caller: %v after %s", err, time.Since(t0))
	}
	close(release)
	if v, err := c.get(context.Background(), time.Now, func(context.Context) (int, error) { return 3, nil }); err != nil || v != 1 {
		t.Fatalf("after the load: %d %v", v, err)
	}
}

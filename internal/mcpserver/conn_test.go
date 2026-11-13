package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// TestNoDaemonNeededToList: initialize and tools/list work with no daemon,
// and do not try to start one.
func TestNoDaemonNeededToList(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	s := New(Options{Paths: runtime.NewPaths(t.TempDir(), ""), Version: "v-test",
		EnsureDaemon: func(context.Context) error { calls.Add(1); return errors.New("must not be called") }})
	cs := session(t, s)
	init := cs.InitializeResult()
	if init.ServerInfo.Name != "tally" || init.ServerInfo.Version != "v-test" || !strings.Contains(init.Instructions, "set_day_status") {
		t.Fatalf("initialize: %+v", init)
	}
	if caps, _ := json.Marshal(init.Capabilities); strings.Contains(string(caps), "logging") || init.Capabilities.Tools == nil {
		t.Fatalf("capabilities %+v", init.Capabilities)
	}
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	for _, n := range []string{"status", "get_day", "get_week", "list_projects", "list_rules", "test_rule"} {
		if !names[n] {
			t.Fatalf("tools/list has no %s", n)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("EnsureDaemon called %d times", calls.Load())
	}
}

// TestDaemonDown: a tool call with no daemon runs EnsureDaemon once, then
// reconnects; a daemon that cannot be started is an isError result.
func TestDaemonDown(t *testing.T) {
	t.Parallel()
	t.Run("started", func(t *testing.T) {
		t.Parallel()
		p := runtime.NewPaths(t.TempDir(), "")
		// EnsureDaemon runs on an SDK goroutine, so it only asks the test
		// goroutine to start the daemon (where t.Fatal is allowed) and
		// waits for it.
		var calls atomic.Int32
		startReq, started := make(chan struct{}), make(chan struct{})
		s := New(Options{Paths: p, Version: composetest.Version, EnsureDaemon: func(ctx context.Context) error {
			if calls.Add(1) > 1 {
				return errors.New("EnsureDaemon called again")
			}
			if _, ok := ctx.Deadline(); !ok {
				return errors.New("no deadline")
			}
			select {
			case startReq <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-started:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}})
		cs := session(t, s)
		type result struct {
			res *mcp.CallToolResult
			err error
		}
		done := make(chan result, 1)
		go func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "status", Arguments: map[string]any{}})
			done <- result{res, err}
		}()
		select {
		case <-startReq:
		case r := <-done:
			t.Fatalf("status returned without starting the daemon: %+v %v", r.res, r.err)
		case <-time.After(20 * time.Second):
			t.Fatal("EnsureDaemon not called")
		}
		composetest.Start(t, p, nil)
		close(started)
		r := <-done
		if r.err != nil || r.res.IsError {
			t.Fatalf("status after the start: %+v %v", r.res, r.err)
		}
		var st statusOut
		if err := json.Unmarshal([]byte(text(t, r.res)), &st); err != nil || st.TallyVersion != composetest.Version || !st.MCPEnabled {
			t.Fatalf("status %+v %v", st, err)
		}
		ok[projectsOut](t, cs, "list_projects", nil)
		ok[rulesOut](t, cs, "list_rules", nil)
		if n := calls.Load(); n != 1 {
			t.Fatalf("EnsureDaemon called %d times, want 1", n)
		}
	})
	t.Run("cannot start", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		s := New(Options{Paths: runtime.NewPaths(t.TempDir(), ""), EnsureDaemon: func(context.Context) error {
			calls.Add(1)
			return errors.New("spawn failed: permission denied")
		}})
		now := time.Now()
		s.clock = func() time.Time { return now }
		cs := session(t, s)
		want := "tally's daemon is not running and could not be started: spawn failed: permission denied. Run `tally start` or `tally doctor`."
		for _, tool := range []string{"status", "get_day", "list_rules"} {
			if got := fails(t, cs, tool, nil); got != want {
				t.Fatalf("%s: %q, want %q", tool, got, want)
			}
		}
		if n := calls.Load(); n != 1 {
			t.Fatalf("EnsureDaemon called %d times within downTTL, want 1", n)
		}
		now = now.Add(downTTL)
		if got := fails(t, cs, "status", nil); got != want || calls.Load() != 2 {
			t.Fatalf("after downTTL: %q, %d calls", got, calls.Load())
		}
	})
	t.Run("no ensure", func(t *testing.T) {
		t.Parallel()
		s := New(Options{Paths: runtime.NewPaths(t.TempDir(), "")})
		cs := session(t, s)
		if got := fails(t, cs, "get_week", nil); !strings.HasPrefix(got, "tally's daemon is not running and could not be started: ") {
			t.Fatalf("%q", got)
		}
	})
}

// TestReconnect: after the daemon restarts on another port, the next call
// drops the cached client, re-reads daemon.json and succeeds without
// starting anything.
func TestReconnect(t *testing.T) {
	t.Parallel()
	p := runtime.NewPaths(t.TempDir(), "")
	d1 := composetest.Start(t, p, nil)
	var calls atomic.Int32
	s := New(Options{Paths: p, EnsureDaemon: func(context.Context) error { calls.Add(1); return errors.New("unexpected") }})
	cs := session(t, s)
	ok[projectsOut](t, cs, "list_projects", nil)
	port := d1.Client.Info.Port
	d1.Stop()
	d2 := composetest.Start(t, p, nil)
	if d2.Client.Info.Port == port {
		t.Log("the new daemon reused the port; the reconnect is still exercised by the stale client")
	}
	ok[projectsOut](t, cs, "list_projects", nil)
	if calls.Load() != 0 {
		t.Fatalf("EnsureDaemon called %d times", calls.Load())
	}
}

// TestClientTTL: a connected client is reused for 30 s, then re-checked.
func TestClientTTL(t *testing.T) {
	t.Parallel()
	p := runtime.NewPaths(t.TempDir(), "")
	composetest.Start(t, p, nil)
	now := time.Now()
	m := newConn(p, nil, func() time.Time { return now })
	ctx := context.Background()
	c1, err := m.client(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if c2, _ := m.client(ctx); c2 != c1 {
		t.Fatal("client not reused within the TTL")
	}
	now = now.Add(clientTTL)
	if c3, _ := m.client(ctx); c3 == c1 {
		t.Fatal("client reused after the TTL")
	}
}

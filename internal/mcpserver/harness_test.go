package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/app/scenario"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// session connects an MCP client to s over in-memory transports.
func session(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.connect(ctx, st)
	if err != nil {
		t.Fatal(err)
	}
	cl := mcp.NewClient(&mcp.Implementation{Name: "mcpserver-test", Version: "1"}, nil)
	cs, err := cl.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })
	return cs
}

// call runs one tool and returns its result (isError or not).
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

// text is the result's single text block.
func text(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("content blocks: %d", len(res.Content))
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content %T, want text", res.Content[0])
	}
	return tc.Text
}

// ok calls a tool that must succeed and decodes its JSON text into out
// (and checks that structuredContent says the same).
func ok[T any](t *testing.T, cs *mcp.ClientSession, name string, args any) T {
	t.Helper()
	res := call(t, cs, name, args)
	txt := text(t, res)
	if res.IsError {
		t.Fatalf("%s(%v): isError: %s", name, args, txt)
	}
	var out T
	if err := json.Unmarshal([]byte(txt), &out); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, txt)
	}
	sc, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	_ = json.Unmarshal(sc, &a)
	_ = json.Unmarshal([]byte(txt), &b)
	if ja, _ := json.Marshal(a); string(ja) != mustJSON(t, b) {
		t.Fatalf("%s: structuredContent differs from the text block", name)
	}
	return out
}

// fails calls a tool that must return isError and returns its text.
func fails(t *testing.T, cs *mcp.ClientSession, name string, args any) string {
	t.Helper()
	res := call(t, cs, name, args)
	txt := text(t, res)
	if !res.IsError {
		t.Fatalf("%s(%v): want isError, got %s", name, args, txt)
	}
	return txt
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fixture is a staged C5 scenario served by an in-process daemon.
type fixture struct {
	sc  scenario.Scenario
	d   *composetest.Daemon
	now time.Time
}

// loadScenario loads one C5 day scenario by name.
func loadScenario(t *testing.T, name string) scenario.Scenario {
	t.Helper()
	root, err := scenario.Root()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := scenario.Load(root + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

// serveScenario stages sc (after edit, when set, may change it and the
// spool dir) into a temp data dir, runs a daemon on it with the clock at
// noon UTC of the next day, and waits until the day is ingested (its
// inputs hash is the engine's on sc.Inputs).
func serveScenario(t *testing.T, sc scenario.Scenario, stageSpool func(runtime.Paths) error) fixture {
	t.Helper()
	p := runtime.NewPaths(t.TempDir(), "")
	if err := scenario.StageEvents(context.Background(), sc, p); err != nil {
		t.Fatal(err)
	}
	if stageSpool == nil {
		stageSpool = func(p runtime.Paths) error { return scenario.StageSpool(sc, p) }
	}
	if err := stageSpool(p); err != nil {
		t.Fatal(err)
	}
	now := sc.Date.AddDays(1).Start(time.UTC).Add(12 * time.Hour)
	d := composetest.Start(t, p, func() time.Time { return now })
	want, err := sc.Want(now)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		var dm model.DayModel
		if err := d.Client.Do(context.Background(), "GET", "/api/days/"+sc.Date.String(), &dm); err != nil {
			t.Fatal(err)
		}
		if dm.InputsHash == want.InputsHash {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("day %s not ingested: hash %s, want %s", sc.Date, dm.InputsHash, want.InputsHash)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fixture{sc: sc, d: d, now: now}
}

// server returns a Server for the fixture's daemon (no EnsureDaemon: the
// daemon runs) with the fixture's clock.
func (f fixture) server(version string) *Server {
	return New(Options{Paths: f.d.Paths, Version: version, Now: func() time.Time { return f.now }})
}

func contains(s string, subs ...string) bool {
	for _, x := range subs {
		if !strings.Contains(s, x) {
			return false
		}
	}
	return true
}

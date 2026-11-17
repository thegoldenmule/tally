package codexsvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/sources/codex"
)

var ctx = context.Background()

// fakeCodex answers `codex mcp get|add|remove` from a table, like Codex
// 0.169.0. Nothing real ever runs.
type fakeCodex struct {
	servers map[string][]string // name -> command, args...
	calls   [][]string
	addErr  error
}

func (f *fakeCodex) run(_ context.Context, _ []string, _, _ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch {
	case len(args) == 4 && args[1] == "get":
		cl, ok := f.servers[args[2]]
		if !ok {
			return nil, fmt.Errorf("exit status 1: Error: No MCP server named '%s' found.", args[2])
		}
		return json.Marshal(map[string]any{"name": args[2], "enabled": true,
			"transport": map[string]any{"type": "stdio", "command": cl[0], "args": cl[1:]}})
	case len(args) >= 5 && args[1] == "add" && args[3] == "--":
		if f.addErr != nil {
			return nil, f.addErr
		}
		f.servers[args[2]] = slices.Clone(args[4:])
		return []byte("Added global MCP server '" + args[2] + "'."), nil
	case len(args) == 3 && args[1] == "remove":
		delete(f.servers, args[2])
		return nil, nil
	}
	return nil, fmt.Errorf("exit status 2: unsupported %q", args)
}

type fakeReader struct{ st codex.Stats }

func (r fakeReader) Totals() codex.Stats { return r.st }

func newService(t *testing.T, f *fakeCodex) (*codexsvc.Service, string) {
	t.Helper()
	data := t.TempDir()
	bin := filepath.Join(data, "bin", "tally")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli := codexcli.New(codexcli.Config{CLI: self, Run: f.run, Dir: t.TempDir()})
	return &codexsvc.Service{CLI: cli, DataDir: data, Exe: func() string { return bin }}, bin
}

func TestUntested(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0.168.2": false, codexcli.TestedVersion: false, codexcli.TestedVersion + "-alpha.3": false, "0.169.1-alpha.1": true, "0.169.1": true, "0.170.0": true, "1.0.0": true} {
		if got := codexsvc.Untested(v); got != want {
			t.Errorf("Untested(%q) = %v", v, got)
		}
	}
}

func TestStatusReader(t *testing.T) {
	f := &fakeCodex{servers: map[string][]string{}}
	s, _ := newService(t, f)
	home := t.TempDir()
	s.Home = func(context.Context) string { return home }
	s.Enabled = func(context.Context) bool { return false }

	// No reader service, no sessions folder: the home it would read.
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r := st.Reader; r.Enabled || r.Running || r.Home != home || r.HomeFound || r.TestedCLIVersion != codexcli.TestedVersion || r.VersionUntested {
		t.Fatalf("idle reader %+v", r)
	}
	if err := os.MkdirAll(filepath.Join(home, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st, _ := s.Status(ctx); !st.Reader.HomeFound {
		t.Fatalf("sessions/ exists: %+v", st.Reader)
	}

	// A running reader: its counters, and a version past the tested one.
	at := time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)
	s.Enabled = nil
	s.Reader = fakeReader{codex.Stats{Enabled: true, Home: "/h", HomeFound: true, Passes: 3, Files: 4, Threads: 2, Events: 9,
		Errors: 1, LastError: "rollout-x.jsonl: boom", LastPass: &at, LastActivity: &at, NewestCLIVersion: "0.170.0"}}
	st, _ = s.Status(ctx)
	r := st.Reader
	if !r.Enabled || !r.Running || r.Home != "/h" || !r.HomeFound || r.Passes != 3 || r.Files != 4 || r.Threads != 2 || r.Events != 9 ||
		r.Errors != 1 || r.LastError == "" || !r.LastActivity.Equal(at) || r.NewestCLIVersion != "0.170.0" || !r.VersionUntested {
		t.Fatalf("running reader %+v", r)
	}
}

func TestMCPStates(t *testing.T) {
	f := &fakeCodex{servers: map[string][]string{}}
	s, bin := newService(t, f)
	state := func() system.CodexMCP {
		t.Helper()
		st, err := s.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return st.MCP
	}
	if m := state(); m.State != "not_registered" || m.Command != bin || !slices.Equal(m.Args, []string{"mcp", "--data-dir", s.DataDir}) || m.CLI == "" {
		t.Fatalf("absent %+v", m)
	}

	// Unregister when absent does nothing; register adds tally's command.
	if err := s.SetMCP(ctx, false, false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMCP(ctx, true, false); err != nil {
		t.Fatal(err)
	}
	if m := state(); m.State != "registered" || !m.Ours || !m.ServerEnabled || m.Summary != "mcp registered" {
		t.Fatalf("registered %+v", m)
	}
	n := len(f.calls)
	if err := s.SetMCP(ctx, true, false); err != nil || slices.ContainsFunc(f.calls[n:], func(a []string) bool { return a[1] == "add" }) {
		t.Fatalf("a second register must not add again: %v %q", err, f.calls[n:])
	}
	if err := s.SetMCP(ctx, false, false); err != nil {
		t.Fatal(err)
	}
	if m := state(); m.State != "not_registered" {
		t.Fatalf("after unregister %+v", m)
	}

	// A foreign server named tally: refused without replace, both ways.
	f.servers["tally"] = []string{"/opt/other/server", "--stdio"}
	if m := state(); m.State != "other" || m.Ours || m.Current != "/opt/other/server --stdio" {
		t.Fatalf("foreign %+v", m)
	}
	for _, register := range []bool{true, false} {
		if err := s.SetMCP(ctx, register, false); !errors.Is(err, system.ErrCodexForeign) {
			t.Fatalf("register=%v without replace: %v", register, err)
		}
	}
	if !slices.Equal(f.servers["tally"], []string{"/opt/other/server", "--stdio"}) {
		t.Fatalf("foreign entry changed: %q", f.servers["tally"])
	}
	if err := s.SetMCP(ctx, true, true); err != nil {
		t.Fatal(err)
	}
	if m := state(); m.State != "registered" {
		t.Fatalf("replaced %+v", m)
	}

	// Ours from another binary: replaced without asking.
	f.servers["tally"] = []string{"/old/tally", "mcp", "--data-dir", s.DataDir}
	if m := state(); m.State != "other" || !m.Ours {
		t.Fatalf("stale ours %+v", m)
	}
	if err := s.SetMCP(ctx, true, false); err != nil {
		t.Fatal(err)
	}

	// A failing codex call is an error that is neither sentinel.
	f.servers = map[string][]string{}
	f.addErr = errors.New("exit status 1: config is read-only")
	if err := s.SetMCP(ctx, true, false); err == nil || errors.Is(err, system.ErrCodexForeign) || errors.Is(err, system.ErrCodexCLIMissing) {
		t.Fatalf("add failure: %v", err)
	}
}

func TestNoCodex(t *testing.T) {
	s := &codexsvc.Service{CLI: codexcli.New(codexcli.Config{CLI: filepath.Join(t.TempDir(), "codex")}), DataDir: t.TempDir(),
		Exe: func() string { return "" }}
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.MCP.State != "codex_not_found" || st.MCP.CLI != "" || st.MCP.Summary != "codex not found" {
		t.Fatalf("no codex %+v", st.MCP)
	}
	for _, register := range []bool{true, false} {
		if err := s.SetMCP(ctx, register, true); !errors.Is(err, system.ErrCodexCLIMissing) {
			t.Fatalf("register=%v: %v", register, err)
		}
	}
}

func TestUnreadableRegistration(t *testing.T) {
	self, _ := os.Executable()
	s := &codexsvc.Service{DataDir: t.TempDir(), Exe: func() string { return "" },
		CLI: codexcli.New(codexcli.Config{CLI: self, Run: func(context.Context, []string, string, string, ...string) ([]byte, error) {
			return nil, errors.New("exit status 101: panicked")
		}})}
	st, err := s.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.MCP.State != "unknown" || st.MCP.Error == "" {
		t.Fatalf("unreadable %+v", st.MCP)
	}
}

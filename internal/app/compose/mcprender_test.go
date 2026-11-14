package compose_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gofrs/flock"

	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// TestMCPSettingRendersPlugin runs the daemon with the real plugin manager
// (the claude CLI isolated away; rendering needs none): a fresh database
// renders .mcp.json, turning mcp.enabled off removes it within one render,
// other settings leave it alone, and resetting the setting (null) brings it
// back (docs/MCP-PLAN.md §3, §12.5).
func TestMCPSettingRendersPlugin(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	exe := filepath.Join(t.TempDir(), "tally")
	if err := os.WriteFile(exe, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan struct{})
	go func() {
		done <- app.RunDaemon(ctx, app.DaemonOptions{Paths: p, Version: "0.0.0-test", Port: 0,
			Logger: slog.New(slog.DiscardHandler), Compose: compose.Options{IsolateClaude: true, Exe: exe}.Wire,
			Ready: func(runtime.DaemonInfo) { close(ready) }})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(app.ShutdownTimeout + 5*time.Second):
			t.Error("daemon did not stop")
		}
	})
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("daemon not ready")
	}
	c, err := client.Connect(p)
	if err != nil {
		t.Fatal(err)
	}
	mkt := p.ClaudeMarketplace
	file := filepath.Join(mkt, filepath.FromSlash(claudeplugin.MCPFile))
	wait := func(want bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for claudeplugin.MCPRendered(mkt) != want {
			if time.Now().After(deadline) {
				t.Fatalf(".mcp.json rendered=%v, want %v", !want, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	put := func(body string) {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		if err := c.DoJSON(context.Background(), http.MethodPut, "/api/settings", doc, nil); err != nil {
			t.Fatal(err)
		}
	}

	wait(true) // the start render, with the default (on)
	var m struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if s := m.MCPServers[claudeplugin.MCPServerName]; s.Command != exe || !slices.Equal(s.Args, []string{"mcp", "--data-dir", p.DataDir}) {
		t.Fatalf(".mcp.json server %+v", s)
	}

	put(`{"mcp":{"enabled":false}}`)
	wait(false)
	put(`{"backups":{"daily_keep":9}}`)
	time.Sleep(200 * time.Millisecond)
	wait(false)
	put(`{"mcp":{"enabled":null}}`)
	wait(true)

	// While a plugin action holds claude-plugin.lock (a CLI `tally claude
	// repair`, a UI action), the re-render waits for it, then runs.
	// The file appearing does not mean the re-render that wrote it has
	// released the lock yet, so wait for it (bounded) rather than try once.
	fl := flock.New(system.PluginLockPath(p.DataDir))
	lctx, lcancel := context.WithTimeout(context.Background(), 5*time.Second)
	ok, err := fl.TryLockContext(lctx, 10*time.Millisecond)
	lcancel()
	if err != nil || !ok {
		t.Fatalf("lock: %v %v", ok, err)
	}
	put(`{"mcp":{"enabled":false}}`)
	time.Sleep(500 * time.Millisecond)
	if !claudeplugin.MCPRendered(mkt) {
		_ = fl.Unlock()
		t.Fatal("the re-render ran while claude-plugin.lock was held")
	}
	if err := fl.Unlock(); err != nil {
		t.Fatal(err)
	}
	wait(false)
	put(`{"mcp":{"enabled":true}}`)
	wait(true)
	// The rest of the plugin is untouched by the switch.
	if _, err := os.Stat(filepath.Join(mkt, filepath.FromSlash(claudeplugin.HooksFile))); err != nil {
		t.Fatal(err)
	}
}

// With the fake manager: only a change of the MCP setting re-renders.
func TestOnlyMCPSettingRerenders(t *testing.T) {
	d := start(t, runtime.NewPaths(t.TempDir(), ""), time.Now)
	renders := func() int {
		n := 0
		for _, c := range d.plugin.Calls() {
			if c == "Render" {
				n++
			}
		}
		return n
	}
	ctx := context.Background()
	base := renders()
	if err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"backups": map[string]any{"daily_keep": 9}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.c.DoJSON(ctx, http.MethodPut, "/api/settings", map[string]any{"mcp": map[string]any{"enabled": false}}, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for renders() == base {
		if time.Now().After(deadline) {
			t.Fatal("no re-render after mcp.enabled changed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if got := renders() - base; got != 1 {
		t.Errorf("%d re-renders, want 1 (the backups change must not render)", got)
	}
}

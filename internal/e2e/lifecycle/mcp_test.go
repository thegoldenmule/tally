package lifecycle

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

// The MCP server through the plugin (docs/MCP-PLAN.md §3, §10 "Lifecycle"):
// the rendered .mcp.json names the installed binary and data dir, and that
// command speaks MCP over real stdio.

// mcpFile is <data>/claude-marketplace/plugins/tally/.mcp.json.
func (s *sandbox) mcpFile() string {
	return filepath.Join(s.paths.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile))
}

// mcpServer reads the rendered .mcp.json and checks that its one server
// runs the installed binary with `mcp --data-dir <data>`.
func (s *sandbox) mcpServer(t *testing.T) []byte {
	t.Helper()
	b := readFile(t, s.mcpFile())
	var m struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf(".mcp.json: %v\n%s", err, b)
	}
	srv, ok := m.MCPServers[claudeplugin.MCPServerName]
	if len(m.MCPServers) != 1 || !ok {
		t.Fatalf(".mcp.json servers: %s", b)
	}
	if srv.Command != s.paths.Bin || !slices.Equal(srv.Args, []string{"mcp", "--data-dir", s.data}) {
		t.Errorf(".mcp.json runs %q %q, want %q [mcp --data-dir %q]", srv.Command, srv.Args, s.paths.Bin, s.data)
	}
	return b
}

// mcpSession runs the command .mcp.json names, as Claude Code does, and
// sends initialize, tools/list and tools/call status over its stdin. stdin
// stays open until every response has been read: the server drops
// responses still in flight when stdin closes. It returns the status
// tool's structured result.
func (s *sandbox) mcpSession(t *testing.T) map[string]any {
	t.Helper()
	cmd := exec.Command(s.paths.Bin, "mcp", "--data-dir", s.data)
	cmd.Env = s.env
	cmd.Dir = s.home
	s.assertIsolated(cmd.Env)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	lines := make(chan []byte)
	stopped := false
	defer func() {
		if !stopped {
			_ = stdin.Close()
			_ = cmd.Process.Kill()
			for range lines {
			}
			<-exited
		}
	}()

	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			lines <- slices.Clone(sc.Bytes())
		}
		close(lines)
		exited <- cmd.Wait()
	}()

	type message struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      *int            `json:"id"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	send := func(v string) {
		t.Helper()
		if _, err := fmt.Fprintln(stdin, v); err != nil {
			t.Fatalf("write %s: %v (stderr %s)", v, err, stderr.String())
		}
	}
	// await reads stdout until the response to id; every line must be
	// JSON-RPC 2.0 (stdout is the protocol).
	await := func(id int, out any) {
		t.Helper()
		timeout := time.After(60 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("tally mcp closed stdout before response %d; stderr:\n%s", id, stderr.String())
				}
				var m message
				if err := json.Unmarshal(line, &m); err != nil || m.JSONRPC != "2.0" {
					t.Fatalf("stdout line is not JSON-RPC 2.0 (%v): %s", err, line)
				}
				if m.ID == nil || *m.ID != id {
					continue // a notification or another response
				}
				if len(m.Error) > 0 {
					t.Fatalf("response %d is an error: %s", id, m.Error)
				}
				if err := json.Unmarshal(m.Result, out); err != nil {
					t.Fatalf("response %d: %v\n%s", id, err, m.Result)
				}
				return
			case <-timeout:
				t.Fatalf("no response %d within 60 s; stderr:\n%s", id, stderr.String())
			}
		}
	}

	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"lifecycle","version":"1"}}}`)
	var init struct {
		ServerInfo   struct{ Name string } `json:"serverInfo"`
		Capabilities map[string]any        `json:"capabilities"`
	}
	await(1, &init)
	if init.ServerInfo.Name != "tally" || init.Capabilities["tools"] == nil {
		t.Errorf("initialize: %+v", init)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var list struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	await(2, &list)
	if !slices.ContainsFunc(list.Tools, func(x struct{ Name string }) bool { return x.Name == "status" }) {
		t.Errorf("tools/list has no status: %+v", list.Tools)
	}

	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"status","arguments":{}}}`)
	var call struct {
		IsError           bool           `json:"isError"`
		StructuredContent map[string]any `json:"structuredContent"`
		Content           []struct{ Text string }
	}
	await(3, &call)
	if call.IsError || call.StructuredContent == nil {
		t.Fatalf("tools/call status: %+v", call)
	}

	// Every response read: closing stdin is a clean exit.
	stopped = true
	_ = stdin.Close()
	for range lines {
	}
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("tally mcp exited with %v; stderr:\n%s", err, stderr.String())
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("tally mcp did not exit after stdin closed")
	}
	if strings.TrimSpace(stderr.String()) != "" {
		t.Logf("tally mcp stderr:\n%s", stderr.String())
	}
	return call.StructuredContent
}

// mcp: after install the plugin declares the server, and the command it
// names answers status for the installed version.
func (s *sandbox) mcp(t *testing.T, version string) {
	s.mcpServer(t)
	st := s.mcpSession(t)
	if st["tally_version"] != version || st["server_version"] != version || st["mcp_enabled"] != true {
		t.Errorf("status = %v, want tally_version and server_version %s, mcp_enabled true", st, version)
	}
}

// mcpOff: a reinstall with --no-mcp turns MCP off and removes .mcp.json; a
// reinstall without it keeps the explicit off; `tally claude mcp on` brings
// the server back.
func (s *sandbox) mcpOff(t *testing.T) {
	downloaded := filepath.Join(s.download, "tally"+exeSuffix())
	r := s.run(false, downloaded, "install", "--claude", "--no-open", "--no-mcp")
	mustContain(t, "install --no-mcp output", r.out, "Turned off Claude's MCP access", "Installed the Claude plugin", "turn it on with `tally claude mcp on`",
		// Codex keeps the entry it had; while MCP is off it refuses every tool but status.
		"tally's MCP server stays registered with Codex")
	s.codexRegistered(t, s.codexOurs())
	if strings.Contains(r.out, "what you ask about is sent") {
		t.Error("install --no-mcp printed the MCP-on notice")
	}
	if exists(s.mcpFile()) {
		t.Fatal(".mcp.json survives install --no-mcp")
	}
	mustContain(t, "claude mcp status", s.run(false, s.paths.Bin, "claude", "mcp", "status").out, "mcp: off, rendered: no")

	r = s.run(false, downloaded, "install", "--claude", "--no-open")
	mustContain(t, "reinstall output", r.out, "turn it on with `tally claude mcp on`")
	if exists(s.mcpFile()) {
		t.Fatal("a reinstall without --no-mcp brought .mcp.json back")
	}
	if strings.Contains(r.out, "what you ask about is sent") {
		t.Error("reinstall printed the MCP-on notice while MCP is off")
	}

	r = s.run(false, s.paths.Bin, "claude", "mcp", "on")
	mustContain(t, "claude mcp on", r.out, "MCP is on", s.mcpFile(), "/reload-plugins")
	s.mcpServer(t)
	mustContain(t, "claude mcp status", s.run(false, s.paths.Bin, "claude", "mcp", "status").out, "mcp: on, rendered: yes")
	mustContain(t, "claude status", s.run(true, s.paths.Bin, "claude", "status").out, "mcp: on, rendered: yes")

	r = s.run(false, s.paths.Bin, "claude", "mcp", "off")
	mustContain(t, "claude mcp off", r.out, "MCP is off")
	if exists(s.mcpFile()) {
		t.Fatal("`tally claude mcp off` left .mcp.json")
	}
	// Leave it on, as the uninstall step expects a normal install.
	s.run(false, s.paths.Bin, "claude", "mcp", "on")
	if !exists(s.mcpFile()) {
		t.Fatal("`tally claude mcp on` did not render .mcp.json")
	}
	if _, err := os.Stat(filepath.Join(s.paths.ClaudeMarketplace, filepath.FromSlash(claudeplugin.HooksFile))); err != nil {
		t.Errorf("hooks.json: %v", err)
	}
}

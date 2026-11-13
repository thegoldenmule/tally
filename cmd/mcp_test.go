package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
)

// envChildArgs makes the test binary run the tally CLI with these
// arguments (separated by \x1f) instead of the tests: a real process with
// real stdio, as Claude Code runs `tally mcp`.
const envChildArgs = "TALLY_TEST_CHILD_ARGS"

// runChild is TestMain's child mode. Spawning a daemon is replaced by a
// failure: the child is the test binary, which must not start itself.
func runChild() int {
	spawnDaemon = func(runtime.Paths, string) error { return errors.New("test child: no daemon here") }
	rootCmd.SetArgs(strings.Split(os.Getenv(envChildArgs), "\x1f"))
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "tally:", err)
		return 1
	}
	return 0
}

// TestMCPStdio is the stdio cleanliness check (docs/MCP-PLAN.md §10):
// `tally mcp` with initialize, tools/list and a tools/call on stdin; every
// stdout line is a JSON-RPC message, a tool call against a missing daemon
// is an isError result, stderr never carries tool arguments, and stdin
// EOF ends the process with exit 0.
func TestMCPStdio(t *testing.T) {
	t.Parallel()
	data := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^$")
	child.Env = append(os.Environ(), envChildArgs+"="+strings.Join([]string{"mcp", "--data-dir", data}, "\x1f"))
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill() }()

	type message struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Result  json.RawMessage `json:"result"`
		Error   json.RawMessage `json:"error"`
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var all []string
	// next reads stdout until the response with id arrives; every line
	// must be a JSON-RPC 2.0 message.
	next := func(id int) message {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("stdout closed waiting for id %d; stderr: %s", id, stderr.String())
				}
				all = append(all, line)
				var m message
				if err := json.Unmarshal([]byte(line), &m); err != nil || m.JSONRPC != "2.0" {
					t.Fatalf("stdout line is not JSON-RPC 2.0: %q", line)
				}
				if string(m.ID) == fmt.Sprint(id) {
					return m
				}
			case <-deadline:
				t.Fatalf("no response %d; stderr: %s", id, stderr.String())
			}
		}
	}
	send := func(s string) {
		t.Helper()
		if _, err := io.WriteString(stdin, s+"\n"); err != nil {
			t.Fatal(err)
		}
	}

	const argCanary = "CANARY-arg-5d2a"
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"stdio-test","version":"1"}}}`)
	if m := next(1); m.Error != nil || !bytes.Contains(m.Result, []byte(`"name":"tally"`)) || !bytes.Contains(m.Result, []byte(`"instructions"`)) {
		t.Fatalf("initialize: %s %s", m.Result, m.Error)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	var list struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	if m := next(2); json.Unmarshal(m.Result, &list) != nil || len(list.Tools) < 6 {
		t.Fatalf("tools/list: %s %s", m.Result, m.Error)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_day","arguments":{"date":"2026-11-02","detail":"` + argCanary + `"}}}`)
	var res struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if m := next(3); json.Unmarshal(m.Result, &res) != nil || !res.IsError || len(res.Content) != 1 ||
		!strings.Contains(res.Content[0].Text, "tally's daemon is not running and could not be started") {
		t.Fatalf("tools/call without a daemon: %s %s", m.Result, m.Error)
	}

	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- child.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("exit after stdin EOF: %v; stderr: %s", err, stderr.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("tally mcp did not exit after stdin EOF")
	}
	for line := range lines {
		all = append(all, line)
		var m message
		if err := json.Unmarshal([]byte(line), &m); err != nil || m.JSONRPC != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC 2.0: %q", line)
		}
	}
	if strings.Contains(stderr.String(), argCanary) {
		t.Fatalf("stderr carries a tool argument: %s", stderr.String())
	}
	if len(all) < 3 {
		t.Fatalf("stdout lines: %q", all)
	}
}

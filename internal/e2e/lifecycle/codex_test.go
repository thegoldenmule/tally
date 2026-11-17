package lifecycle

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Codex (docs/CODEX-PLAN.md §3.6, §6 "Lifecycle"): `tally install`
// registers tally's MCP server with `codex mcp add`, `--no-codex` skips
// it, a reinstall changes nothing, and `tally uninstall` removes it with
// `codex mcp remove`.

const fakeCodexStateEnv = "TALLY_FAKE_CODEX_STATE"

// fakeCodex emulates the `codex mcp` subcommands codexcli calls, with the
// output shapes of Codex 0.169.0 (codex-rs/cli/src/mcp_cmd.rs). The server
// table (name → command and args) is state.json in TALLY_FAKE_CODEX_STATE;
// every call is logged with whether the tally binary existed at that
// moment.
func fakeCodex(args []string, stdout, stderr io.Writer) int {
	dir := os.Getenv(fakeCodexStateEnv)
	line := fmt.Sprintf("%s bin=%t", strings.Join(args, " "), exists(os.Getenv(fakeClaudeBinEnv)))
	if f, err := os.OpenFile(filepath.Join(dir, "argv.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		_, _ = fmt.Fprintln(f, line)
		_ = f.Close()
	}
	servers := map[string][]string{}
	statePath := filepath.Join(dir, "state.json")
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &servers)
	}
	save := func() {
		b, _ := json.Marshal(servers)
		_ = os.WriteFile(statePath, b, 0o600)
	}
	entry := func(name string) map[string]any {
		argv := servers[name]
		return map[string]any{"name": name, "enabled": true, "disabled_reason": nil,
			"transport":           map[string]any{"type": "stdio", "command": argv[0], "args": argv[1:], "env": nil, "env_vars": []string{}, "cwd": nil},
			"startup_timeout_sec": nil, "tool_timeout_sec": nil}
	}
	out := func(v any) int {
		b, _ := json.MarshalIndent(v, "", "  ")
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}
	switch {
	case len(args) == 1 && args[0] == "--version":
		_, _ = fmt.Fprintln(stdout, "codex-cli 0.169.0")
	case len(args) == 3 && args[0] == "mcp" && args[1] == "list" && args[2] == "--json":
		names := make([]string, 0, len(servers))
		for n := range servers {
			names = append(names, n)
		}
		slices.Sort(names)
		list := []map[string]any{}
		for _, n := range names {
			e := entry(n)
			e["auth_status"] = "unsupported"
			list = append(list, e)
		}
		return out(list)
	case len(args) == 4 && args[0] == "mcp" && args[1] == "get" && args[3] == "--json":
		if _, ok := servers[args[2]]; !ok {
			_, _ = fmt.Fprintf(stderr, "Error: No MCP server named '%s' found.\n", args[2])
			return 1
		}
		e := entry(args[2])
		e["enabled_tools"], e["disabled_tools"] = nil, nil
		return out(e)
	case len(args) >= 5 && args[0] == "mcp" && args[1] == "add" && args[3] == "--":
		servers[args[2]] = slices.Clone(args[4:])
		save()
		_, _ = fmt.Fprintf(stdout, "Added global MCP server '%s'.\n", args[2])
	case len(args) == 3 && args[0] == "mcp" && args[1] == "remove":
		if _, ok := servers[args[2]]; !ok {
			_, _ = fmt.Fprintf(stdout, "No MCP server named '%s' found.\n", args[2])
			return 0
		}
		delete(servers, args[2])
		save()
		_, _ = fmt.Fprintf(stdout, "Removed global MCP server '%s'.\n", args[2])
	default:
		_, _ = fmt.Fprintf(stderr, "fake codex: unsupported args %q\n", args)
		return 2
	}
	return 0
}

// codexCalls returns the fake codex's call log.
func (s *sandbox) codexCalls() []string {
	b, _ := os.ReadFile(filepath.Join(s.codexState, "argv.log"))
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// codexOurs is the launcher tally registers: the same as .mcp.json's.
func (s *sandbox) codexOurs() []string { return []string{s.paths.Bin, "mcp", "--data-dir", s.data} }

// setCodexServers replaces the fake codex's server table.
func (s *sandbox) setCodexServers(t *testing.T, servers map[string][]string) {
	t.Helper()
	b, _ := json.Marshal(servers)
	if err := os.WriteFile(filepath.Join(s.codexState, "state.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// codexRegistered checks the fake codex's `tally` entry: want, or none
// when want is nil.
func (s *sandbox) codexRegistered(t *testing.T, want []string) {
	t.Helper()
	servers := map[string][]string{}
	if b, err := os.ReadFile(filepath.Join(s.codexState, "state.json")); err == nil {
		_ = json.Unmarshal(b, &servers)
	}
	got, ok := servers["tally"]
	switch {
	case want == nil && ok:
		t.Errorf("codex still has tally: %q", got)
	case want != nil && !slices.Equal(got, want):
		t.Errorf("codex's tally entry %q, want %q", got, want)
	}
	if len(servers) > 1 || (len(servers) == 1 && !ok) {
		t.Errorf("codex has servers tally never added: %v", servers)
	}
}

// codex: a reinstall is idempotent, --no-codex never runs codex, and a
// server named tally that is not this install's is left alone unless the
// user replaces it.
func (s *sandbox) codex(t *testing.T) {
	downloaded := filepath.Join(s.download, "tally"+exeSuffix())

	n := len(s.codexCalls())
	r := s.run(false, downloaded, "install", "--claude", "--no-open")
	mustContain(t, "reinstall output", r.out, "tally's MCP server is already registered with Codex.")
	for _, c := range s.codexCalls()[n:] {
		if strings.HasPrefix(c, "mcp add") || strings.HasPrefix(c, "mcp remove") {
			t.Errorf("a reinstall changed Codex's config: %q", c)
		}
	}
	s.codexRegistered(t, s.codexOurs())

	n = len(s.codexCalls())
	r = s.run(false, downloaded, "install", "--claude", "--no-open", "--no-codex")
	if calls := s.codexCalls()[n:]; len(calls) != 0 {
		t.Errorf("install --no-codex ran codex: %q", calls)
	}
	if strings.Contains(r.out, "Codex") {
		t.Errorf("install --no-codex talked about Codex:\n%s", r.out)
	}

	// Another server named tally: an install without a yes leaves it (stdin
	// is /dev/null, a character device, so install asks and reads EOF as
	// no; a pipe or file skips the question and warns); `tally codex mcp
	// on` needs --replace to take it.
	foreign := []string{"/usr/local/bin/other-tally", "serve"}
	s.setCodexServers(t, map[string][]string{"tally": foreign})
	r = s.run(false, downloaded, "install", "--claude", "--no-open")
	mustContain(t, "install over a foreign entry", r.out, "MCP server named tally", "/usr/local/bin/other-tally serve", "as it is", "`tally codex mcp on --replace` replaces it.")
	s.codexRegistered(t, foreign)
	mustContain(t, "codex status", s.run(false, s.paths.Bin, "codex", "status").out, "mcp registered with another server named tally", "--replace")
	if r := s.run(true, s.paths.Bin, "codex", "mcp", "on"); r.code == 0 {
		t.Error("`tally codex mcp on` replaced a foreign entry without --replace")
	}
	r = s.run(false, s.paths.Bin, "codex", "mcp", "on", "--replace")
	mustContain(t, "codex mcp on --replace", r.out, "Registered tally's MCP server with Codex ("+s.paths.Bin+" mcp --data-dir "+s.data+")")
	s.codexRegistered(t, s.codexOurs())
	mustContain(t, "codex status", s.run(false, s.paths.Bin, "codex", "status").out, "codex:       mcp registered", "codex CLI:   "+filepath.Join(s.fakebin, "codex"+exeSuffix()))

	// off and on again.
	mustContain(t, "codex mcp off", s.run(false, s.paths.Bin, "codex", "mcp", "off").out, "Removed tally's MCP server from Codex")
	s.codexRegistered(t, nil)
	mustContain(t, "status", s.run(false, s.paths.Bin, "status").out, "codex:          mcp not registered")
	s.run(false, s.paths.Bin, "codex", "mcp", "on")
	s.codexRegistered(t, s.codexOurs())
}

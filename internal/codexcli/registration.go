package codexcli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

// ServerName is the name tally's MCP server is registered under in Codex,
// the same as in the Claude plugin's .mcp.json.
const ServerName = claudeplugin.MCPServerName

// State is how tally's MCP server stands in Codex.
type State string

// State values.
const (
	// StateNoCLI: no codex executable was found.
	StateNoCLI State = "codex_not_found"
	// StateAbsent: Codex has no server named tally.
	StateAbsent State = "not_registered"
	// StateRegistered: Codex runs exactly the command tally would register.
	StateRegistered State = "registered"
	// StateOther: Codex has a server named tally with another launcher (an
	// older binary path, another data directory, or not tally at all).
	StateOther State = "other"
)

// Registration is tally's MCP server as Codex sees it, next to what tally
// would register for one data directory.
type Registration struct {
	State State `json:"state"`
	// Server is Codex's entry named tally (StateRegistered, StateOther).
	Server *Server `json:"server,omitempty"`
	// Ours says the entry runs `tally mcp --data-dir <this data dir>`,
	// possibly from another tally binary: uninstall removes only these.
	Ours bool `json:"ours"`
	// Command and Args are what tally registers: the same as the Claude
	// plugin's .mcp.json (claudeplugin.MCPCommand and MCPArgs).
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// Want returns the command and args tally registers for dataDir:
// <data>/bin/tally once installed, else exe (claudeplugin.MCPCommand), with
// `mcp --data-dir <data>`. command is "" when exe is the hook-only binary.
func Want(dataDir, exe string) (command string, args []string) {
	return claudeplugin.MCPCommand(dataDir, exe), claudeplugin.MCPArgs(dataDir)
}

// Registration reads Codex's entry named tally (`codex mcp get tally
// --json`) and compares it with [Want]. Without a codex executable it
// returns StateNoCLI and no error.
func (c *Client) Registration(ctx context.Context, dataDir, exe string) (Registration, error) {
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return Registration{}, err
	}
	r := Registration{State: StateNoCLI}
	r.Command, r.Args = Want(abs, exe)
	if !c.Available() {
		return r, nil
	}
	srv, ok, err := c.GetMCP(ctx, ServerName)
	switch {
	case errors.Is(err, ErrCLINotFound):
		return r, nil
	case err != nil:
		return r, err
	case !ok:
		r.State = StateAbsent
		return r, nil
	}
	r.Server = &srv
	r.Ours = ours(srv, abs)
	r.State = StateOther
	if r.Ours && r.Command != "" && samePath(srv.Transport.Command, r.Command) {
		r.State = StateRegistered
	}
	return r, nil
}

// Register runs `codex mcp add tally -- <Command> <Args...>`, replacing
// whatever entry named tally Codex has.
func (c *Client) Register(ctx context.Context, r Registration) error {
	if r.Command == "" {
		return errors.New("codexcli: no tally binary to register (only tally-hook was found)")
	}
	return c.AddMCP(ctx, ServerName, r.Command, r.Args)
}

// Unregister runs `codex mcp remove tally`.
func (c *Client) Unregister(ctx context.Context) error {
	return c.RemoveMCP(ctx, ServerName)
}

// Summary is the one-line state for `tally status` and `tally codex
// status`: "mcp registered", "mcp not registered", "codex not found", or
// the other launcher.
func (r Registration) Summary() string {
	switch r.State {
	case StateNoCLI:
		return "codex not found"
	case StateAbsent:
		return "mcp not registered"
	case StateRegistered:
		if r.Server != nil && !r.Server.Enabled {
			return "mcp registered (disabled in Codex)"
		}
		return "mcp registered"
	default:
		what := "another server named " + ServerName
		if r.Ours {
			what = "an older tally command"
		}
		cl := ""
		if r.Server != nil {
			cl = r.Server.CommandLine()
		}
		return fmt.Sprintf("mcp registered with %s (%s)", what, cl)
	}
}

// ours reports whether srv runs `tally mcp --data-dir <dataDir>` over stdio.
func ours(srv Server, dataDir string) bool {
	t := srv.Transport
	if t.Type != "" && t.Type != "stdio" {
		return false
	}
	base := filepath.Base(t.Command)
	if goruntime.GOOS == "windows" {
		base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	}
	return base == "tally" && len(t.Args) == 3 && slices.Equal(t.Args[:2], []string{"mcp", "--data-dir"}) && samePath(t.Args[2], dataDir)
}

// samePath compares two paths after cleaning and resolving symlinks
// (macOS /var vs /private/var), case-insensitively on Windows.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	norm := func(p string) string {
		p = filepath.Clean(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return p
	}
	a, b = norm(a), norm(b)
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

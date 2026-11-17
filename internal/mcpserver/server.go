package mcpserver

import (
	"context"
	"log/slog"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/thegoldenmule/tally/internal/runtime"
)

// Options configure a [Server].
type Options struct {
	// Paths is the data directory whose daemon the server talks to.
	Paths runtime.Paths
	// Version is this binary's version (status reports it as
	// server_version, next to the daemon's).
	Version string
	// EnsureDaemon starts the daemon of Paths when it is down and returns
	// once it answers (cmd passes a closure over startDaemon, the same one
	// `tally open` uses). The server calls it with a 10 s deadline. Nil
	// means a down daemon is an error.
	EnsureDaemon func(context.Context) error
	// Logger receives the server's own log lines (cmd: stderr, warn level).
	// It never gets tool arguments: descriptions are user text. Nil
	// discards.
	Logger *slog.Logger
	// Now is the clock for "today" (default time.Now).
	Now func() time.Time
}

// Server is the tally MCP server. Build it with [New] and serve it with
// [Server.Run]; nothing in this package touches the SDK before that, so
// importing it costs `tally hook` nothing beyond package init.
type Server struct {
	opts Options
	conn *conn
	// clock drives the cache and client TTLs (tests replace it).
	clock func() time.Time

	settingsCache cached[settingsDoc]
	catalogCache  cached[*catalog]

	// testHook, nil in production, lets a test run code at a named point
	// of a tool (for example "update_rule.before_write", between an ETag
	// read and the conditional write). Tools call it through s.hook.
	testHook func(point string)
}

// New returns a server for opts. It does not connect: the daemon is
// reached (and started if needed) on the first tool call.
func New(opts Options) *Server {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Server{opts: opts, clock: time.Now}
	s.conn = newConn(opts.Paths, opts.EnsureDaemon, func() time.Time { return s.clock() })
	return s
}

// registrars add tools and prompts to a new SDK server, one per tools_*.go
// file, each appended by that file's init. Registration order does not
// matter: the SDK lists tools sorted by name.
var registrars []func(*Server, *mcp.Server)

// instructions are sent on initialize (docs/MCP-PLAN.md §5.5).
const instructions = `tally is the user's local timesheet. Each day has suggestions (engine proposals built from coding-agent activity (Claude Code, Codex), calendar meetings and commits; not on the timesheet until accepted), entries (the user's timesheet blocks), gaps (work hours with nothing in them), conflicts (to settle before approving) and a status: open, or approved (locked).
All times are local to the user's time zone, given as RFC 3339 with the local offset; inputs may be HH:MM on the tool's date.
Every write returns a correlation_id; undo reverses it.
Never call set_day_status unless the user explicitly asked for that action in this conversation, and confirm with the user before archiving anything.
To remember a mapping, call suggest_rule, show the user the draft and wait for their confirmation, then call create_rule.
tally never shows prompt or command text; do not ask for it.`

// newSDKServer builds the SDK server with every registered tool.
func (s *Server) newSDKServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "tally", Title: "tally", Version: s.opts.Version}, &mcp.ServerOptions{
		Instructions: instructions,
		Logger:       s.opts.Logger,
		// No logging capability: the server sends no log notifications.
		Capabilities: &mcp.ServerCapabilities{},
	})
	for _, r := range registrars {
		r(s, srv)
	}
	return srv
}

// Run serves MCP on t until the client disconnects (stdin EOF for stdio)
// or ctx ends.
func (s *Server) Run(ctx context.Context, t mcp.Transport) error {
	return s.newSDKServer().Run(ctx, t)
}

// connect serves one session on t without blocking (tests: in-memory
// transports).
func (s *Server) connect(ctx context.Context, t mcp.Transport) (*mcp.ServerSession, error) {
	return s.newSDKServer().Connect(ctx, t, nil)
}

// now is the clock for "today".
func (s *Server) now() time.Time { return s.opts.Now() }

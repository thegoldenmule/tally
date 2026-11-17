package doctorchecks

// Codex checks (docs/CODEX-PLAN.md §3.6): codex_sessions judges the
// session-file reader's counters (GET /control/diagnostics), and codex_mcp
// reads tally's MCP registration in Codex through the codex CLI.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/codex"
	"github.com/thegoldenmule/tally/internal/update"
)

// CodexClient builds the codex CLI client the codex_mcp check asks: by
// default codexsvc.NewClient, so it reads the Codex home the data dir's
// daemon reads (cmd wires its own, so command tests never run a real codex).
var CodexClient = func(env doctor.Env) *codexcli.Client { return codexsvc.NewClient(env.Paths, codexcli.Config{}) }

// CodexStatusTimeout bounds codex_mcp's codex call.
const CodexStatusTimeout = 10 * time.Second

// CodexStuckAfter is how old the reader's last full scan may be before
// codex_sessions calls it stuck: five rescan intervals.
const CodexStuckAfter = 5 * codex.DefaultInterval

// codexEnabled reads codex.enabled from the database (the default, on,
// without one).
func codexEnabled(ctx context.Context, env doctor.Env) bool {
	d, err := openRO(ctx, env.Paths)
	if err != nil {
		return true
	}
	defer d.Close()
	s, err := settings.Load(ctx, d.ReadDB(), update.DefaultSource)
	if err != nil {
		return true
	}
	return s.Codex.Enabled
}

func checkCodexSessions(ctx context.Context, env doctor.Env) doctor.Result {
	if !codexEnabled(ctx, env) {
		return doctor.Result{Status: doctor.Skip, Detail: "the Codex reader is off (codex.enabled); turn it on in Settings → Integrations"}
	}
	dg, res := diagnostics(ctx, env)
	if res != nil {
		return *res
	}
	now := time.Now()
	if env.Now != nil {
		now = env.Now()
	}
	return CodexSessionsResult(dg.Codex, now)
}

// CodexSessionsResult judges the reader's counters: a missing Codex home
// is information (Codex is not used here), file errors or a scan that
// stopped are warnings, and so is a cli_version past
// codexcli.TestedVersion, since the session-file format has no contract.
func CodexSessionsResult(st *codex.Stats, now time.Time) doctor.Result {
	switch {
	case st == nil:
		return doctor.Result{Status: doctor.Skip, Detail: "Codex reader not running"}
	case st.Passes == 0:
		return doctor.Result{Status: doctor.OK, Detail: "first pass not finished yet"}
	case !st.HomeFound:
		return doctor.Result{Status: doctor.OK, Detail: fmt.Sprintf("no Codex sessions at %s (Codex not used here, or codex.home names another folder)", st.Home)}
	}
	detail := fmt.Sprintf("home %s; %d session files, %d threads; since start: %d events, %d unknown lines, %d malformed",
		st.Home, st.Files, st.Threads, st.Events, st.Unknown, st.Malformed)
	if st.LastActivity != nil {
		detail += "; last activity " + st.LastActivity.Local().Format("2006-01-02 15:04")
	}
	if st.NewestCLIVersion != "" {
		detail += "; newest cli_version " + st.NewestCLIVersion
	}
	var warn, fix []string
	if st.LastPass != nil && now.Sub(*st.LastPass) > CodexStuckAfter {
		warn = append(warn, fmt.Sprintf("the last full scan finished %s ago (every %s expected)", now.Sub(*st.LastPass).Round(time.Minute), codex.DefaultInterval))
		fix = append(fix, "check logs/daemon.log, then `tally restart`")
	}
	if st.Errors > 0 {
		warn = append(warn, fmt.Sprintf("%d session files could not be read; last: %s", st.Errors, st.LastError))
		fix = append(fix, "check logs/daemon.log")
	}
	if st.Skipped > 0 {
		warn = append(warn, fmt.Sprintf("%d session files skipped after a reader panic", st.Skipped))
	}
	if codexsvc.Untested(st.NewestCLIVersion) {
		warn = append(warn, fmt.Sprintf("Codex %s is newer than %s, the newest version tally was tested with; its session files are read best-effort",
			st.NewestCLIVersion, codexcli.TestedVersion))
		fix = append(fix, "if Codex time looks wrong or missing, update tally (or report the Codex version)")
	}
	if len(warn) > 0 {
		return doctor.Result{Status: doctor.Warn, Detail: detail + "; " + strings.Join(warn, "; "), Fix: strings.Join(fix, "; ")}
	}
	return doctor.Result{Status: doctor.OK, Detail: detail}
}

func checkCodexMCP(ctx context.Context, env doctor.Env) doctor.Result {
	ctx, cancel := context.WithTimeout(ctx, CodexStatusTimeout)
	defer cancel()
	r, err := CodexClient(env).Registration(ctx, env.Paths.DataDir, env.Exe)
	if err != nil {
		return doctor.Result{Status: doctor.Warn, Detail: "could not read Codex's MCP servers: " + err.Error(), Fix: "run `tally codex status`"}
	}
	d, _ := openRO(ctx, env.Paths)
	if d != nil {
		defer d.Close()
	}
	return CodexMCPResult(r, mcpMode(ctx, d))
}

// CodexMCPResult reports tally's MCP registration in Codex. Registered,
// not registered and no codex are information; an entry named tally that
// runs something else is a warning with the command that fixes it.
func CodexMCPResult(r codexcli.Registration, mode claudeplugin.MCPMode) doctor.Result {
	cl := ""
	if r.Server != nil {
		cl = r.Server.CommandLine()
	}
	switch r.State {
	case codexcli.StateNoCLI:
		return doctor.Result{Status: doctor.OK, Detail: "codex CLI not found; nothing to register"}
	case codexcli.StateAbsent:
		return doctor.Result{Status: doctor.OK, Detail: "tally's MCP server is not registered with Codex (`tally codex mcp on` registers it)"}
	case codexcli.StateRegistered:
		detail := "tally's MCP server is registered with Codex (" + cl + ")"
		if r.Server != nil && !r.Server.Enabled {
			detail += "; disabled in Codex's config"
		}
		if mode == claudeplugin.MCPOff {
			detail += "; mcp.enabled is off, so it refuses every tool but status"
		}
		return doctor.Result{Status: doctor.OK, Detail: detail}
	}
	if r.Ours {
		return doctor.Result{Status: doctor.Warn, Detail: "Codex runs tally's MCP server from another binary (" + cl + ")",
			Fix: "run `tally codex mcp on` to point it at this install"}
	}
	return doctor.Result{Status: doctor.Warn, Detail: "Codex has another MCP server named tally (" + cl + ")",
		Fix: "run `tally codex mcp on --replace` to replace it with tally's"}
}

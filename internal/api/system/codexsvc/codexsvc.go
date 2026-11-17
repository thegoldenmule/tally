// Package codexsvc adapts the Codex session-file reader
// (internal/sources/codex) and the codex CLI wrapper (internal/codexcli) to
// the Integrations API's system.Codex (docs/CODEX-PLAN.md §3.6, §3.7). The
// API slice cannot import the reader itself (codex → app → api would
// cycle), so the composition root builds a [Service] and hands it to
// system.Deps.
//
// Nothing here reads session content: the reader's counters hold none, and
// the MCP state is Codex's entry named tally.
package codexsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/sources/codex"
)

// StatusTimeout bounds the codex CLI call behind a status read (the same
// bound as `tally status`).
const StatusTimeout = 10 * time.Second

// Reader is the part of *codex.Reader the status uses.
type Reader interface {
	Totals() codex.Stats
}

// Service implements system.Codex.
type Service struct {
	// Reader is the running reader service; nil when this daemon runs no
	// background services (the status then reports running false).
	Reader Reader
	// Enabled reports the codex.enabled setting (nil means enabled).
	Enabled func(ctx context.Context) bool
	// Home returns the Codex home the reader reads (shown before its first
	// pass; nil means codex.DefaultHome("")).
	Home func(ctx context.Context) string
	// CLI drives the codex executable. Required.
	CLI *codexcli.Client
	// DataDir is the tally data directory the MCP server is registered for.
	DataDir string
	// Exe is the running tally binary (compose.InvokedExe); it is
	// registered until <data>/bin/tally exists.
	Exe func() string
	// Timeout bounds the status's codex call (default [StatusTimeout]).
	Timeout time.Duration
}

var _ system.Codex = (*Service)(nil)

// Untested reports whether a Codex cli_version is newer than
// codexcli.TestedVersion. "" (no session seen) is not.
func Untested(version string) bool {
	return version != "" && codex.CompareVersions(version, codexcli.TestedVersion) > 0
}

// Status is the reader's counters and the MCP registration.
func (s *Service) Status(ctx context.Context) (system.CodexIntegration, error) {
	var out system.CodexIntegration
	r := &out.Reader
	r.Enabled = s.Enabled == nil || s.Enabled(ctx)
	r.TestedCLIVersion = codexcli.TestedVersion
	if s.Reader != nil {
		st := s.Reader.Totals()
		r.Running = true
		r.Home, r.HomeFound = st.Home, st.HomeFound
		r.Passes, r.Files, r.Threads, r.Events = st.Passes, st.Files, st.Threads, st.Events
		r.Errors, r.LastError = st.Errors, st.LastError
		r.LastPass, r.LastActivity = st.LastPass, st.LastActivity
		r.NewestCLIVersion = st.NewestCLIVersion
	}
	if r.Home == "" {
		// No full scan yet (or the reader is off): the home it would read.
		r.Home = codex.DefaultHome("")
		if s.Home != nil {
			r.Home = s.Home(ctx)
		}
		r.HomeFound = homeFound(r.Home)
	}
	r.VersionUntested = Untested(r.NewestCLIVersion)
	out.MCP = s.mcp(ctx)
	return out, nil
}

// homeFound mirrors the reader: a sessions/ or archived_sessions/ folder.
func homeFound(home string) bool {
	for _, root := range codex.Roots(home) {
		if fi, err := os.Stat(root); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

func (s *Service) exe() string {
	if s.Exe == nil {
		return ""
	}
	return s.Exe()
}

// mcp reads Codex's entry named tally. A failed read is state "unknown"
// with the error, never a failed request.
func (s *Service) mcp(ctx context.Context) system.CodexMCP {
	timeout := s.Timeout
	if timeout == 0 {
		timeout = StatusTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out := system.CodexMCP{}
	out.CLI, _ = s.CLI.Path()
	reg, err := s.CLI.Registration(ctx, s.DataDir, s.exe())
	out.Command, out.Args = reg.Command, reg.Args
	if err != nil {
		out.State, out.Error = "unknown", err.Error()
		out.Summary = "unknown (" + err.Error() + ")"
		return out
	}
	out.State, out.Ours, out.Summary = string(reg.State), reg.Ours, reg.Summary()
	if reg.Server != nil {
		out.ServerEnabled = reg.Server.Enabled
		out.Current = reg.Server.CommandLine()
	}
	return out
}

// SetMCP registers or removes tally's MCP server in Codex with the rules
// of `tally codex mcp on|off`: an entry that is already right is left, and
// a server named tally that is not this install's is replaced or removed
// only with replace.
func (s *Service) SetMCP(ctx context.Context, register, replace bool) error {
	reg, err := s.CLI.Registration(ctx, s.DataDir, s.exe())
	if err != nil {
		return err
	}
	foreign := func() error {
		cl := ""
		if reg.Server != nil {
			cl = reg.Server.CommandLine()
		}
		return fmt.Errorf("%w (%s)", system.ErrCodexForeign, cl)
	}
	if reg.State == codexcli.StateNoCLI {
		return system.ErrCodexCLIMissing
	}
	if register {
		switch {
		case reg.State == codexcli.StateRegistered:
			return nil
		case reg.State == codexcli.StateOther && !reg.Ours && !replace:
			return foreign()
		}
		return cliErr(s.CLI.Register(ctx, reg))
	}
	switch {
	case reg.State == codexcli.StateAbsent:
		return nil
	case !reg.Ours && !replace:
		return foreign()
	}
	return cliErr(s.CLI.Unregister(ctx))
}

// cliErr maps a vanished codex executable to system.ErrCodexCLIMissing and
// another process holding the Codex lock to system.ErrCodexBusy.
func cliErr(err error) error {
	switch {
	case errors.Is(err, codexcli.ErrCLINotFound):
		return fmt.Errorf("%w: %v", system.ErrCodexCLIMissing, err)
	case errors.Is(err, codexcli.ErrBusy):
		return fmt.Errorf("%w: %v", system.ErrCodexBusy, err)
	}
	return err
}

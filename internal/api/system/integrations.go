package system

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gofrs/flock"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

func (h *handlers) manualCommands() ManualCommands {
	dir := h.d.Paths.ClaudeMarketplace
	return ManualCommands{
		Install:   claudeplugin.ManualInstallCommands(dir),
		Repair:    claudeplugin.ManualRepairCommands(dir),
		Uninstall: claudeplugin.ManualUninstallCommands(),
	}
}

func (h *handlers) claudeStatus(ctx context.Context, name string) (*ClaudeStatusOutput, error) {
	if h.d.Plugin == nil {
		return nil, apitypes.NotImplemented(name)
	}
	st, err := h.d.Plugin.Status(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("claude status", err)
	}
	st = normalize(st)
	// One daemon serves one Claude profile: the CLAUDE_CONFIG_DIR of the process that
	// started it (a hook, the CLI or the service manager), for the daemon's life.
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		st.Advice = append(st.Advice, "This daemon follows one Claude profile, the CLAUDE_CONFIG_DIR it was started with ("+dir+"). Sessions using another profile are not tracked here; restart the daemon from that profile's environment to switch.")
	}
	return &ClaudeStatusOutput{Body: ClaudeIntegration{Status: st, ManualCommands: h.manualCommands()}}, nil
}

// normalize makes every array non-nil, so the JSON never has nulls.
func normalize(s claudeplugin.Status) claudeplugin.Status {
	if s.Plugin.Errors == nil {
		s.Plugin.Errors = []string{}
	}
	if s.Plugin.ErrorDetails == nil {
		s.Plugin.ErrorDetails = []claudeplugin.PluginErrorDetail{}
	}
	if s.StaleSessions == nil {
		s.StaleSessions = []claudeplugin.StaleSession{}
	}
	if s.PolicyBlockers == nil {
		s.PolicyBlockers = []claudeplugin.PolicyBlocker{}
	}
	if s.Advice == nil {
		s.Advice = []string{}
	}
	return s
}

func (h *handlers) getClaudeIntegration(ctx context.Context, _ *struct{}) (*ClaudeStatusOutput, error) {
	return h.claudeStatus(ctx, "getClaudeIntegration")
}

// pluginAction runs one lifecycle action and returns the fresh status. A
// failing claude CLI (missing, or a command that failed) is a 424 with the
// manual commands in the detail; a concurrent action is a 409.
func (h *handlers) pluginAction(ctx context.Context, name string, run func(context.Context) error, manual func(ManualCommands) []string) (*ClaudeStatusOutput, error) {
	if h.d.Plugin == nil {
		return nil, apitypes.NotImplemented(name)
	}
	unlock, ok := h.lockPlugin(ctx)
	if !ok {
		return nil, huma.Error409Conflict("another plugin action is running")
	}
	defer unlock()
	if err := run(ctx); err != nil {
		msg, code := err.Error(), CodeClaudeActionFailed
		if errors.Is(err, claudeplugin.ErrCLINotFound) {
			msg, code = "the claude CLI was not found; run these commands yourself", CodeClaudeCLIMissing
		}
		return nil, newCodedError(424, code, msg, manualErrors(manual(h.manualCommands()))...)
	}
	return h.claudeStatus(ctx, name)
}

// manualErrors lists commands as huma error details (the problem's errors).
func manualErrors(cmds []string) []error {
	out := make([]error, len(cmds))
	for i, c := range cmds {
		out[i] = errors.New(c)
	}
	return out
}

func (h *handlers) installClaudePlugin(ctx context.Context, _ *struct{}) (*ClaudeStatusOutput, error) {
	return h.pluginAction(ctx, "installClaudePlugin", func(ctx context.Context) error { return h.d.Plugin.Install(ctx) },
		func(m ManualCommands) []string { return m.Install })
}

func (h *handlers) repairClaudePlugin(ctx context.Context, _ *struct{}) (*ClaudeStatusOutput, error) {
	return h.pluginAction(ctx, "repairClaudePlugin", func(ctx context.Context) error { return h.d.Plugin.Repair(ctx) },
		func(m ManualCommands) []string { return m.Repair })
}

func (h *handlers) uninstallClaudePlugin(ctx context.Context, _ *struct{}) (*ClaudeStatusOutput, error) {
	return h.pluginAction(ctx, "uninstallClaudePlugin", func(ctx context.Context) error { return h.d.Plugin.Uninstall(ctx) },
		func(m ManualCommands) []string { return m.Uninstall })
}

func (h *handlers) setTranscriptRetention(ctx context.Context, in *RetentionInput) (*ClaudeStatusOutput, error) {
	if h.d.Plugin == nil {
		return nil, apitypes.NotImplemented("setTranscriptRetention")
	}
	if !in.Body.Confirm {
		return nil, huma.Error422UnprocessableEntity("changing Claude's transcript retention needs explicit confirmation (confirm: true)")
	}
	cur, err := h.d.Plugin.Status(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("claude status", err)
	}
	if in.Body.CleanupPeriodDays <= cur.Transcripts.CleanupPeriodDays {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf(
			"cleanup_period_days can only be raised: Claude keeps transcripts for %d days now, and %d is not more",
			cur.Transcripts.CleanupPeriodDays, in.Body.CleanupPeriodDays))
	}
	unlock, ok := h.lockPlugin(ctx)
	if !ok {
		return nil, huma.Error409Conflict("another plugin action is running")
	}
	defer unlock()
	if err := h.d.Plugin.SetTranscriptRetention(ctx, in.Body.CleanupPeriodDays); err != nil {
		return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("set cleanupPeriodDays: %v", err))
	}
	return h.claudeStatus(ctx, "setTranscriptRetention")
}

// Problem codes of the integrations actions (the problem document's "code").
const (
	// CodeClaudeCLIMissing: the claude CLI is not on PATH or in a well-known location.
	CodeClaudeCLIMissing = "claude_cli_missing"
	// CodeClaudeActionFailed: a claude CLI command failed.
	CodeClaudeActionFailed = "claude_action_failed"
)

// CodedError is a problem document with a machine-readable code.
type CodedError struct {
	huma.ErrorModel
	Code string `json:"code"`
}

func newCodedError(status int, code, msg string, errs ...error) *CodedError {
	base, _ := huma.NewError(status, msg, errs...).(*huma.ErrorModel)
	if base == nil {
		base = &huma.ErrorModel{Status: status, Title: http.StatusText(status), Detail: msg}
	}
	return &CodedError{ErrorModel: *base, Code: code}
}

// PluginLockPath is the file the CLI and the daemon lock around a plugin
// action, so a CLI install and a UI click never run the claude CLI at once.
func PluginLockPath(dataDir string) string { return filepath.Join(dataDir, "claude-plugin.lock") }

// PluginLockWait is how long a plugin action waits for claude-plugin.lock
// before reporting "another plugin action is running". The daemon's
// re-render after an MCP switch change holds the lock for one render (a few
// milliseconds), so an action started right after a toggle must not fail.
const PluginLockWait = 2 * time.Second

// lockPlugin serialises plugin actions within the daemon and against the
// CLI. A second click in this daemon is refused at once; the file lock,
// which the CLI and the daemon's MCP re-render take, is waited for briefly
// ([PluginLockWait]).
func (h *handlers) lockPlugin(ctx context.Context) (unlock func(), ok bool) {
	if !h.pluginMu.TryLock() {
		return nil, false
	}
	if h.d.Paths.DataDir == "" {
		return h.pluginMu.Unlock, true
	}
	fl := flock.New(PluginLockPath(h.d.Paths.DataDir))
	lctx, cancel := context.WithTimeout(ctx, PluginLockWait)
	defer cancel()
	if got, err := fl.TryLockContext(lctx, 20*time.Millisecond); err != nil || !got {
		h.pluginMu.Unlock()
		return nil, false
	}
	return func() { _ = fl.Unlock(); h.pluginMu.Unlock() }, true
}

// Codex (docs/CODEX-PLAN.md §3.6, §3.7). This package cannot import the
// reader (internal/sources/codex → internal/app → internal/api would
// cycle), so the composition root hands it a [Codex] adapter
// (internal/api/system/codexsvc). Turning the reader on or off is the
// codex.enabled setting (PUT /api/settings), not an operation here.

// Codex is the Codex integration behind GET and POST /api/integrations/codex*.
type Codex interface {
	// Status reads the reader's counters and the MCP registration. A
	// missing codex CLI is a state (codex_not_found), not an error.
	Status(ctx context.Context) (CodexIntegration, error)
	// SetMCP registers (register true) or removes tally's MCP server in
	// Codex, like `tally codex mcp on|off [--replace]`. It returns an
	// error wrapping [ErrCodexCLIMissing] without codex, and
	// [ErrCodexForeign] for a server named tally that is not this
	// install's while replace is false.
	SetMCP(ctx context.Context, register, replace bool) error
}

// Errors a [Codex] adapter wraps so the handler can map them.
var (
	// ErrCodexCLIMissing: no codex executable was found (424).
	ErrCodexCLIMissing = errors.New("the codex CLI was not found")
	// ErrCodexForeign: Codex has a server named tally that is not this
	// install's, and the request did not ask to replace it (409).
	ErrCodexForeign = errors.New("codex has an MCP server named tally that is not this install's")
	// ErrCodexBusy: another tally process (such as `tally codex mcp on`)
	// holds the Codex lock (409).
	ErrCodexBusy = errors.New("another tally process is changing Codex's MCP servers")
)

// Problem codes of the Codex actions.
const (
	// CodeCodexCLIMissing: the codex CLI is not on PATH or in a well-known location.
	CodeCodexCLIMissing = "codex_cli_missing"
	// CodeCodexForeign: a server named tally that is not this install's; repeat with replace.
	CodeCodexForeign = "codex_mcp_foreign"
	// CodeCodexActionFailed: a codex CLI command failed.
	CodeCodexActionFailed = "codex_action_failed"
)

// CodexReader is the Codex session-file reader's state (codex.Stats plus
// the setting and the tested-version check). No field holds content.
type CodexReader struct {
	Enabled          bool       `json:"enabled" doc:"The codex.enabled setting"`
	Running          bool       `json:"running" doc:"Whether this daemon runs the reader service"`
	Home             string     `json:"home" doc:"The Codex home the reader reads"`
	HomeFound        bool       `json:"home_found" doc:"Whether the home has a sessions/ or archived_sessions/ directory"`
	Passes           int        `json:"passes" doc:"Full scans since start"`
	Files            int        `json:"files" doc:"Session files in the last full scan"`
	Threads          int64      `json:"threads" doc:"Threads (session files) with bookkeeping"`
	Events           int        `json:"events" doc:"Events appended since start"`
	Errors           int        `json:"errors" doc:"Files that could not be read since start"`
	LastError        string     `json:"last_error,omitempty" doc:"The last file error (file name and error only)"`
	LastPass         *time.Time `json:"last_pass,omitempty" doc:"When the last full scan finished"`
	LastActivity     *time.Time `json:"last_activity,omitempty" doc:"The newest Codex activity seen"`
	NewestCLIVersion string     `json:"newest_cli_version,omitempty" doc:"The highest cli_version in the session files"`
	TestedCLIVersion string     `json:"tested_cli_version" doc:"The newest Codex version tally has fixtures for"`
	VersionUntested  bool       `json:"version_untested" doc:"newest_cli_version is past tested_cli_version: the files are read best-effort"`
}

// CodexMCP is tally's MCP server registration in Codex.
type CodexMCP struct {
	State         string   `json:"state" enum:"registered,not_registered,other,codex_not_found,unknown" doc:"unknown when the codex CLI could not be asked (see error)"`
	Ours          bool     `json:"ours" doc:"Codex's entry runs this install's data directory (maybe from another tally binary)"`
	ServerEnabled bool     `json:"server_enabled" doc:"Codex's own enabled flag of its entry named tally"`
	Current       string   `json:"current,omitempty" doc:"The command line of Codex's entry named tally"`
	Command       string   `json:"command" doc:"The binary tally registers"`
	Args          []string `json:"args" doc:"The arguments tally registers"`
	CLI           string   `json:"cli,omitempty" doc:"The codex executable"`
	Summary       string   `json:"summary" doc:"One line, as tally status prints it"`
	Error         string   `json:"error,omitempty" doc:"Why the registration could not be read"`
}

// CodexIntegration is GET /api/integrations/codex.
type CodexIntegration struct {
	Reader CodexReader `json:"reader"`
	MCP    CodexMCP    `json:"mcp"`
}

// CodexStatusOutput is the Codex integration status.
type CodexStatusOutput struct {
	Body CodexIntegration
}

// CodexMCPBody registers or removes tally's MCP server in Codex.
type CodexMCPBody struct {
	Action  string `json:"action" enum:"register,unregister" doc:"register runs codex mcp add tally -- <tally> mcp --data-dir <data>; unregister runs codex mcp remove tally"`
	Replace bool   `json:"replace,omitempty" doc:"Also replace or remove a server named tally that is not this install's (after the user confirmed)"`
}

// CodexMCPInput is the setCodexMCP request.
type CodexMCPInput struct {
	Body CodexMCPBody
}

func (h *handlers) getCodexIntegration(ctx context.Context, _ *struct{}) (*CodexStatusOutput, error) {
	return h.codexStatus(ctx, "getCodexIntegration")
}

func (h *handlers) codexStatus(ctx context.Context, name string) (*CodexStatusOutput, error) {
	if h.d.Codex == nil {
		return nil, apitypes.NotImplemented(name)
	}
	st, err := h.d.Codex.Status(ctx)
	if err != nil {
		return nil, huma.Error500InternalServerError("codex status", err)
	}
	if st.MCP.Args == nil {
		st.MCP.Args = []string{}
	}
	return &CodexStatusOutput{Body: st}, nil
}

// setCodexMCP mirrors `tally codex mcp on|off [--replace]` and returns the
// fresh status: 424 without codex or when the CLI fails, 409 for a foreign
// entry without replace or while another Codex action runs.
func (h *handlers) setCodexMCP(ctx context.Context, in *CodexMCPInput) (*CodexStatusOutput, error) {
	if h.d.Codex == nil {
		return nil, apitypes.NotImplemented("setCodexMCP")
	}
	if !h.codexMu.TryLock() {
		return nil, huma.Error409Conflict("another Codex action is running")
	}
	defer h.codexMu.Unlock()
	if err := h.d.Codex.SetMCP(ctx, in.Body.Action == "register", in.Body.Replace); err != nil {
		switch {
		case errors.Is(err, ErrCodexCLIMissing):
			return nil, newCodedError(http.StatusFailedDependency, CodeCodexCLIMissing,
				"the codex CLI was not found; install Codex, then register tally's MCP server here or with `tally codex mcp on`")
		case errors.Is(err, ErrCodexForeign):
			return nil, newCodedError(http.StatusConflict, CodeCodexForeign, err.Error())
		case errors.Is(err, ErrCodexBusy):
			return nil, huma.Error409Conflict("another Codex action is running")
		}
		return nil, newCodedError(http.StatusFailedDependency, CodeCodexActionFailed, err.Error())
	}
	return h.codexStatus(ctx, "setCodexMCP")
}

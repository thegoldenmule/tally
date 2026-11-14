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

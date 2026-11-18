// Package claude is the live Claude Code source (PLAN.md §7.1): the spool
// ingester that turns hook spool records into claude.hook events (with
// their free text in blobs) and emits repo.discovered for new repositories.
// Transcript backfill (§7.2) is added here later by WP K.
package claude

import (
	"encoding/json"
	"slices"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/spool"
)

// Normalize maps a spool record to the claude.hook payload, without blob
// ids (the ingester fills them). Payload fields are read defensively: a
// field with an unexpected JSON type is left empty rather than failing the
// record, because the payload format belongs to Claude Code and drifts.
func Normalize(r *spool.Record) events.ClaudeHookV1 {
	var p map[string]json.RawMessage
	_ = json.Unmarshal(r.Payload, &p)
	str := func(m map[string]json.RawMessage, k string) string {
		var s string
		if v, ok := m[k]; ok {
			_ = json.Unmarshal(v, &s)
		}
		return s
	}
	h := events.ClaudeHookV1{
		HookEvent:           str(p, "hook_event_name"),
		SessionID:           str(p, "session_id"),
		PromptID:            str(p, "prompt_id"),
		Cwd:                 str(p, "cwd"),
		TranscriptPath:      str(p, "transcript_path"),
		PermissionMode:      str(p, "permission_mode"),
		Model:               str(p, "model"),
		ToolName:            str(p, "tool_name"),
		ToolUseID:           str(p, "tool_use_id"),
		AgentID:             str(p, "agent_id"),
		AgentType:           str(p, "agent_type"),
		AgentTranscriptPath: str(p, "agent_transcript_path"),
		Source:              str(p, "source"),
		Reason:              str(p, "reason"),
		NotificationType:    str(p, "notification_type"),
		OldCwd:              str(p, "old_cwd"),
		NewCwd:              str(p, "new_cwd"),
		Trigger:             str(p, "trigger"),
		HookVersion:         r.HookVersion,
		PluginVersion:       r.PluginVersion,
		ReceivedAt:          r.ReceivedAt,
		Entrypoint:          r.Env["CLAUDE_CODE_ENTRYPOINT"],
	}
	if h.HookEvent == spool.ErrorEnumEvent {
		h.StopError = str(p, "error")
	}
	var effort map[string]json.RawMessage
	if json.Unmarshal(p["effort"], &effort) == nil {
		h.Effort = str(effort, "level")
	}
	var ti map[string]json.RawMessage
	if json.Unmarshal(p[spool.ToolInputKey], &ti) == nil {
		for _, k := range []string{"file_path", "path", "notebook_path"} {
			if s := str(ti, k); s != "" && !slices.Contains(h.FilePaths, s) {
				h.FilePaths = append(h.FilePaths, s)
			}
		}
	}
	var dur int64
	if v, ok := p["duration_ms"]; ok && json.Unmarshal(v, &dur) == nil {
		h.DurationMS = &dur
	}
	if v, ok := p["is_interrupt"]; ok {
		_ = json.Unmarshal(v, &h.IsInterrupt)
	}
	if v, ok := r.Env["CLAUDE_CODE_SESSION_ATTENDED"]; ok {
		b := v == "1"
		h.Attended = &b
	}
	if r.Git != nil {
		h.RepoRoot, h.Branch, h.Detached = r.Git.RepoRoot, r.Git.Branch, r.Git.Detached
		h.RepoID, h.CommonRoot, h.CheckoutID = r.Git.RepoID, r.Git.CommonRoot, r.Git.CheckoutID
		if h.RepoID == "" {
			// Older spools did not carry a verified identity.
			h.RepoID, h.CommonRoot, h.CheckoutID = model.RepoIDForRoot(h.RepoRoot), "", ""
		}
	}
	return h
}

// setBlob stores a blob id in the claude.hook field for text field f.
func setBlob(h *events.ClaudeHookV1, f spool.TextField, id string) {
	switch f {
	case spool.TextPrompt:
		h.PromptBlob = id
	case spool.TextCommand:
		h.CommandBlob = id
	case spool.TextLastAssistantMessage:
		h.AssistantBlob = id
	case spool.TextError:
		h.ErrorBlob = id
	case spool.TextErrorDetails:
		h.ErrorDetailsBlob = id
	case spool.TextCompactSummary:
		h.CompactSummaryBlob = id
	case spool.TextCustomInstructions:
		h.CustomInstructionsBlob = id
	}
}

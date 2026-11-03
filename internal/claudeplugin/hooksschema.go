package claudeplugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
)

// KnownHookEvents are the hook events of Claude Code (PLAN.md Appendix A.1).
var KnownHookEvents = []string{
	"PreToolUse", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "UserPromptSubmit",
	"UserPromptExpansion", "MessageDisplay", "Stop", "StopFailure", "SubagentStart", "SubagentStop",
	"PreCompact", "PostCompact", "PreModelSwitch", "PostModelSwitch", "PermissionRequest",
	"PermissionDenied", "SessionStart", "SessionEnd", "Notification", "Setup", "TeammateIdle",
	"TaskCreated", "TaskCompleted", "Elicitation", "ElicitationResult", "ConfigChange",
	"InstructionsLoaded", "WorktreeCreate", "WorktreeRemove", "CwdChanged", "FileChanged",
	"DirectoryAdded",
}

// hooksFile is the strict shape of a rendered hooks.json.
type hooksFile struct {
	Description string                  `json:"description"`
	Hooks       map[string][]hooksEntry `json:"hooks"`
}

type hooksEntry struct {
	Matcher *string       `json:"matcher,omitempty"`
	Hooks   []hookCommand `json:"hooks"`
}

type hookCommand struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Async   *bool    `json:"async,omitempty"`
	Timeout *float64 `json:"timeout,omitempty"`
}

// ValidateHooksJSON schema-checks a hooks.json the way tally renders it.
// `claude plugin validate --strict` does not catch unknown keys (C0), so
// this is stricter: unknown keys anywhere, unknown events, a non-command
// hook, a relative command, a shell string instead of exec form, PreToolUse
// (it could block tools), an async SessionStart/SessionEnd, a SessionStart
// without timeout 5, a SessionEnd timeout (it cannot raise the 1.5 s
// budget), or a sync hook on any other event are all errors. Every event of
// [HookEvents] must be registered.
func ValidateHooksJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f hooksFile
	if err := dec.Decode(&f); err != nil {
		return fmt.Errorf("claudeplugin: hooks.json: %w", err)
	}
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if f.Description == "" {
		bad("description is empty")
	}
	for _, want := range HookEvents {
		if _, ok := f.Hooks[want.Name]; !ok {
			bad("event %s is not registered", want.Name)
		}
	}
	for event, entries := range f.Hooks {
		if !slices.Contains(KnownHookEvents, event) {
			bad("unknown hook event %s", event)
		}
		if event == "PreToolUse" {
			bad("PreToolUse must not be registered")
		}
		if len(entries) == 0 {
			bad("%s has no entries", event)
		}
		for _, e := range entries {
			if e.Matcher != nil && *e.Matcher == "" {
				bad("%s: empty matcher", event)
			}
			if len(e.Hooks) == 0 {
				bad("%s: entry without hooks", event)
			}
			for _, h := range e.Hooks {
				checkCommand(event, h, bad)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("claudeplugin: hooks.json: %w", errors.Join(errs...))
	}
	return nil
}

func checkCommand(event string, h hookCommand, bad func(string, ...any)) {
	if h.Type != "command" {
		bad("%s: hook type %q, want command", event, h.Type)
	}
	if !filepath.IsAbs(h.Command) {
		bad("%s: command %q is not an absolute path", event, h.Command)
	}
	if len(h.Args) == 0 {
		bad("%s: args missing (exec form)", event)
	}
	async := h.Async != nil && *h.Async
	switch event {
	case "SessionStart":
		if async {
			bad("SessionStart must be sync")
		}
		if h.Timeout == nil || *h.Timeout != 5 {
			bad("SessionStart needs timeout 5")
		}
	case "SessionEnd":
		if async {
			bad("SessionEnd must be sync")
		}
		if h.Timeout != nil {
			bad("SessionEnd must not set a timeout (it cannot raise the 1.5 s budget)")
		}
	default:
		if !async {
			bad("%s must be async", event)
		}
	}
}

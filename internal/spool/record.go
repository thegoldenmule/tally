// Package spool defines the spool record, the only interface between
// `tally hook` and the daemon (contract C1, PLAN.md §2, §4.3, §4.4, §7.1).
//
// The hook (WP A) writes one [Record] per hook event to
// <data>/spool/tmp/<id>.json and renames it to <data>/spool/incoming/<id>.json.
// The daemon's ingester (WP B) reads incoming files in ULID order, turns each
// into a claude.hook event (event id = spool id), stores every [Text] field as
// its own blob, deletes the file after commit, and moves malformed files to
// spool/quarantine/.
//
// This file is the contract: the record shape, the directory names, the
// redaction limits and the validator. The writer and reader live elsewhere in
// this package and are owned by WP A and WP B.
//
// This package must stay cheap to import: `tally hook` links it, so it may
// only depend on the standard library.
package spool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Version is the current spool_v. Readers reject records with a newer version
// (they are quarantined, not dropped, so a later binary can ingest them).
const Version = 1

// Directory layout under <data> (PLAN.md §10.1).
const (
	// Dir is the spool root, relative to the data directory.
	Dir = "spool"
	// TmpDir receives files while they are being written.
	TmpDir = "tmp"
	// IncomingDir holds complete records waiting for ingest.
	IncomingDir = "incoming"
	// QuarantineDir holds records the ingester could not parse or validate.
	QuarantineDir = "quarantine"
	// FileExt is the extension of every record file: <ulid>.json.
	FileExt = ".json"
)

// Size limits applied by the hook before a record is written (PLAN.md §4.3
// step 3). Truncation is by bytes, backed off to a UTF-8 boundary, with no
// marker appended, so a value at exactly its limit may have been truncated.
const (
	MaxStdinBytes              = 4 << 20  // stdin read limit; the rest is discarded
	MaxPromptBytes             = 16 << 10 // text.prompt
	MaxCompactSummaryBytes     = 16 << 10 // text.compact_summary
	MaxCommandBytes            = 2 << 10  // text.command (tool_input.command)
	MaxAssistantMessageBytes   = 2 << 10  // text.last_assistant_message
	MaxErrorBytes              = 2 << 10  // text.error (PostToolUseFailure)
	MaxErrorDetailsBytes       = 2 << 10  // text.error_details (StopFailure)
	MaxCustomInstructionsBytes = 2 << 10  // text.custom_instructions
	MaxDescriptionBytes        = 512      // payload.tool_input.description (kept in payload)
)

// KeptToolInputKeys are the only tool_input keys kept in the payload. Every
// other key is dropped and its name recorded in tool_input._dropped
// (sorted). tool_input.command is kept but moved to text.command.
var KeptToolInputKeys = []string{
	"file_path", "path", "notebook_path", "pattern", "glob", "command",
	"description", "url", "query", "subagent_type", "skill",
}

// Payload keys with special handling.
const (
	// DroppedKey lists the names of dropped tool_input keys.
	DroppedKey = "_dropped"
	// ToolResponseKey is replaced by a [ToolResponseMarker].
	ToolResponseKey = "tool_response"
	// ToolInputKey is filtered to [KeptToolInputKeys].
	ToolInputKey = "tool_input"
	// ToolCallsKey is PostToolBatch's tool_calls[]: each call's tool_input is
	// filtered like a top-level tool_input except that command is dropped
	// (listed in _dropped; the PostToolUse of the same call carries it), and
	// each call's tool_response, error and other [FreeTextPayloadKeys] are
	// removed entirely.
	ToolCallsKey = "tool_calls"
)

// CountedPayloadKeys are top-level arrays the hook reduces to a [CountMarker]
// because their items can hold free text (Stop and SubagentStop list the
// session's cron prompts and background task commands).
var CountedPayloadKeys = []string{"session_crons", "background_tasks"}

// DroppedPayloadKeys are top-level keys the hook removes without a trace.
// permission_suggestions (PermissionRequest) repeat the command being approved.
var DroppedPayloadKeys = []string{"permission_suggestions"}

// FreeTextPayloadKeys are top-level payload keys whose values are free text.
// They never appear in [Record.Payload]; their (truncated) values move to
// [Record.Text]. A null value (custom_instructions is often null) is dropped
// without a text entry.
//
// "error" is handled separately: on [ErrorEnumEvent] it is a short enum
// (authentication_failed, model_not_found, …) and stays in the payload; on
// every other event (PostToolUseFailure: stderr or exit text) it moves to
// text.error. error_details (StopFailure) is free text and moves to
// text.error_details.
var FreeTextPayloadKeys = []string{
	"prompt", "last_assistant_message", "compact_summary", "custom_instructions", "error_details",
}

// CountMarker replaces a [CountedPayloadKeys] array: {"_count": n}.
type CountMarker struct {
	Count int `json:"_count"`
}

// ErrorEnumEvent is the only hook event whose top-level "error" is an enum
// that stays in the payload.
const ErrorEnumEvent = "StopFailure"

// EnvAllowlist is the only environment the hook records (PLAN.md §4.3 step 5).
// Variables that are unset are omitted; set-but-empty values are kept as "".
var EnvAllowlist = []string{
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_PID",
	"CLAUDE_PROJECT_DIR",
	"CLAUDE_PLUGIN_ROOT",
	"CLAUDE_CONFIG_DIR",
	"CLAUDE_EFFORT",
	"AI_AGENT",
	"CLAUDE_CODE_REMOTE",
	"CLAUDE_CODE_PROVIDER_MANAGED_BY_HOST",
}

// ForbiddenEnv must never be recorded, even if a later allowlist edit adds it.
const ForbiddenEnv = "CLAUDE_CODE_MESSAGING_TOKEN"

// Record is one spool file (PLAN.md §4.4). Field order matches the JSON.
type Record struct {
	// SpoolV is the record format version, [Version].
	SpoolV int `json:"spool_v"`
	// ID is a ULID minted by the hook. It is the idempotency key: the
	// claude.hook event created from this record has the same id.
	ID string `json:"id"`
	// ReceivedAt is the hook's wall clock when it read stdin, UTC. Claude Code
	// sends no timestamp, so this is the event's occurred_at.
	ReceivedAt time.Time `json:"received_at"`
	// HookVersion is the version of the tally binary that ran the hook.
	HookVersion string `json:"hook_version"`
	// PluginVersion is the --plugin-version argument from hooks.json, i.e. the
	// version of the plugin Claude Code loaded (PLAN.md §11.3 "observed").
	PluginVersion string `json:"plugin_version"`
	// OS is runtime.GOOS.
	OS string `json:"os"`
	// PID and PPID of the hook process. PPID equals CLAUDE_PID (exec form).
	PID  int `json:"pid"`
	PPID int `json:"ppid"`
	// Env holds only [EnvAllowlist] variables that are set.
	Env map[string]string `json:"env"`
	// Git is the repository that contains payload.cwd, or nil outside git.
	Git *Git `json:"git,omitempty"`
	// Payload is Claude Code's stdin JSON object, redacted per PLAN.md §4.3:
	// unknown fields are kept verbatim, tool_input is filtered, tool_response
	// is a [ToolResponseMarker], [CountedPayloadKeys] are [CountMarker]s,
	// [DroppedPayloadKeys] are gone, tool_calls are filtered ([ToolCallsKey]),
	// and no [FreeTextPayloadKeys] remain.
	Payload json.RawMessage `json:"payload"`
	// Text holds the free-text fields removed from Payload.
	Text Text `json:"text"`
}

// Git is the result of the hook's git enrichment (PLAN.md §4.3 step 4): it
// walks up from cwd (at most 64 levels) to a .git directory or gitdir file
// and reads HEAD without spawning git.
type Git struct {
	RepoRoot string `json:"repo_root"`
	RepoID   string `json:"repo_id,omitempty"`
	// ReportedRoot is the verified pre-symlink spelling of RepoRoot, when different.
	ReportedRoot string `json:"reported_root,omitempty"`
	CheckoutID   string `json:"checkout_id,omitempty"`
	// CommonRoot is the main checkout of a linked worktree.
	CommonRoot string `json:"common_root,omitempty"`
	// Branch is the short branch name from "ref: refs/heads/<branch>"; empty
	// when Detached.
	Branch   string `json:"branch,omitempty"`
	Detached bool   `json:"detached"`
}

// Text holds the free-text fields of one hook event, each truncated to its
// limit. The daemon stores each non-empty field as its own blob so retention
// purges really remove them (PLAN.md §5.5). Empty fields are omitted.
type Text struct {
	// Prompt is UserPromptSubmit.prompt.
	Prompt string `json:"prompt,omitempty"`
	// Command is tool_input.command (Bash).
	Command string `json:"command,omitempty"`
	// LastAssistantMessage is from Stop, SubagentStop and StopFailure.
	LastAssistantMessage string `json:"last_assistant_message,omitempty"`
	// Error is PostToolUseFailure.error (stderr / exit text).
	Error string `json:"error,omitempty"`
	// ErrorDetails is StopFailure.error_details.
	ErrorDetails string `json:"error_details,omitempty"`
	// CompactSummary is PostCompact.compact_summary.
	CompactSummary string `json:"compact_summary,omitempty"`
	// CustomInstructions is PreCompact.custom_instructions.
	CustomInstructions string `json:"custom_instructions,omitempty"`
}

// TextField names one [Text] field. The names are the JSON keys and double as
// blob kinds in the store.
type TextField string

// TextField values.
const (
	TextPrompt               TextField = "prompt"
	TextCommand              TextField = "command"
	TextLastAssistantMessage TextField = "last_assistant_message"
	TextError                TextField = "error"
	TextErrorDetails         TextField = "error_details"
	TextCompactSummary       TextField = "compact_summary"
	TextCustomInstructions   TextField = "custom_instructions"
)

// TextFields lists every [TextField] in a fixed order.
var TextFields = []TextField{TextPrompt, TextCommand, TextLastAssistantMessage, TextError, TextErrorDetails, TextCompactSummary, TextCustomInstructions}

// Limit returns the byte limit of f.
func (f TextField) Limit() int {
	switch f {
	case TextPrompt:
		return MaxPromptBytes
	case TextCompactSummary:
		return MaxCompactSummaryBytes
	case TextCommand:
		return MaxCommandBytes
	case TextLastAssistantMessage:
		return MaxAssistantMessageBytes
	case TextError:
		return MaxErrorBytes
	case TextErrorDetails:
		return MaxErrorDetailsBytes
	case TextCustomInstructions:
		return MaxCustomInstructionsBytes
	}
	return 0
}

// Get returns the value of field f.
func (t Text) Get(f TextField) string {
	switch f {
	case TextPrompt:
		return t.Prompt
	case TextCommand:
		return t.Command
	case TextLastAssistantMessage:
		return t.LastAssistantMessage
	case TextError:
		return t.Error
	case TextErrorDetails:
		return t.ErrorDetails
	case TextCompactSummary:
		return t.CompactSummary
	case TextCustomInstructions:
		return t.CustomInstructions
	}
	return ""
}

// ToolResponseMarker replaces payload.tool_response: the hook records only
// that a response existed and its size in bytes.
type ToolResponseMarker struct {
	Present bool `json:"_present"`
	Bytes   int  `json:"_bytes"`
}

// Header is the subset of the payload every record must carry (C0: these four
// fields are present on every event of Claude Code 2.1.317).
type Header struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
}

// Filename returns the spool file name for a record id: "<id>.json".
func Filename(id string) string { return id + FileExt }

// Parse decodes and validates one spool file. Unknown top-level record fields
// are rejected so format drift is caught; unknown payload fields are kept.
func Parse(data []byte) (*Record, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var r Record
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("spool: decode: %w", err)
	}
	if dec.More() {
		return nil, errors.New("spool: trailing data after record")
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return &r, nil
}

// Header decodes the required payload fields.
func (r *Record) Header() (Header, error) {
	var h Header
	if err := json.Unmarshal(r.Payload, &h); err != nil {
		return Header{}, fmt.Errorf("spool: payload: %w", err)
	}
	return h, nil
}

// Validate checks every invariant of the contract and returns all violations
// joined. A record that fails validation is quarantined by the ingester.
func (r *Record) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if r.SpoolV < 1 || r.SpoolV > Version {
		bad("spool_v %d is not supported (this binary reads 1–%d)", r.SpoolV, Version)
	}
	if !isULID(r.ID) {
		bad("id %q is not a ULID", r.ID)
	}
	if r.ReceivedAt.IsZero() {
		bad("received_at is missing")
	} else if r.ReceivedAt.Location() != time.UTC {
		bad("received_at must be UTC")
	}
	if r.OS == "" {
		bad("os is missing")
	}
	if r.Env == nil {
		bad("env is missing (use {})")
	}
	for k := range r.Env {
		if k == ForbiddenEnv {
			bad("env must never contain %s", ForbiddenEnv)
		} else if !slices.Contains(EnvAllowlist, k) {
			bad("env key %s is not in the allowlist", k)
		}
	}
	if r.Git != nil && r.Git.RepoRoot == "" {
		bad("git.repo_root is empty (omit git outside a repo)")
	} else if r.Git != nil && !absPath(r.Git.RepoRoot) {
		bad("git.repo_root is not an absolute path")
	}
	if r.Git != nil && r.Git.ReportedRoot != "" && !absPath(r.Git.ReportedRoot) {
		bad("git.reported_root is not an absolute path")
	}
	if r.Git != nil && r.Git.CommonRoot != "" && !absPath(r.Git.CommonRoot) {
		bad("git.common_root is not an absolute path")
	}
	if r.Git != nil && r.Git.Detached && r.Git.Branch != "" {
		bad("git.branch must be empty when detached")
	}
	for _, f := range TextFields {
		v := r.Text.Get(f)
		if len(v) > f.Limit() {
			bad("text.%s is %d bytes (limit %d)", f, len(v), f.Limit())
		}
		if !utf8.ValidString(v) {
			bad("text.%s is not valid UTF-8", f)
		}
	}
	errs = append(errs, validatePayload(r.Payload)...)
	if len(errs) > 0 {
		return fmt.Errorf("spool: invalid record %s: %w", r.ID, errors.Join(errs...))
	}
	return nil
}

// absPath reports whether p is absolute in the convention of the OS that
// wrote it, whatever OS reads it: a POSIX path ("/…"), a Windows drive path
// ("C:\…" or "C:/…") or a UNC path ("\\server\share…"). A relative root
// ("repo", "..\x", "C:x") would resolve against the daemon's working
// directory.
func absPath(p string) bool {
	switch {
	case strings.HasPrefix(p, "/"), strings.HasPrefix(p, `\\`):
		return true
	case len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/'):
		c := p[0] | 0x20
		return c >= 'a' && c <= 'z'
	}
	return false
}

func validatePayload(raw json.RawMessage) []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	var p map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || p == nil {
		return []error{errors.New("payload must be a JSON object")}
	}
	for _, k := range []string{"session_id", "transcript_path", "cwd", "hook_event_name"} {
		var s string
		if v, ok := p[k]; !ok || json.Unmarshal(v, &s) != nil || s == "" {
			bad("payload.%s must be a non-empty string", k)
		}
	}
	for _, k := range FreeTextPayloadKeys {
		if _, ok := p[k]; ok {
			bad("payload.%s is free text and belongs in text", k)
		}
	}
	var event string
	_ = json.Unmarshal(p["hook_event_name"], &event)
	if _, ok := p["error"]; ok && event != ErrorEnumEvent {
		bad("payload.error on %s is free text and belongs in text.error", event)
	}
	if v, ok := p[ToolResponseKey]; ok && !isMarker(v) {
		bad("payload.tool_response must be {\"_present\": true, \"_bytes\": n}")
	}
	if v, ok := p[ToolInputKey]; ok {
		errs = append(errs, validateToolInput("payload.tool_input", v)...)
	}
	for _, k := range CountedPayloadKeys {
		if v, ok := p[k]; ok && !isCountMarker(v) {
			bad("payload.%s must be reduced to {\"_count\": n}", k)
		}
	}
	for _, k := range DroppedPayloadKeys {
		if _, ok := p[k]; ok {
			bad("payload.%s must be dropped", k)
		}
	}
	if v, ok := p[ToolCallsKey]; ok {
		var calls []map[string]json.RawMessage
		if json.Unmarshal(v, &calls) != nil {
			bad("payload.tool_calls must be an array of objects")
		}
		for i, c := range calls {
			if _, ok := c[ToolResponseKey]; ok {
				bad("payload.tool_calls[%d].tool_response must be dropped", i)
			}
			for _, k := range append([]string{"error"}, FreeTextPayloadKeys...) {
				if _, ok := c[k]; ok {
					bad("payload.tool_calls[%d].%s is free text and must be dropped", i, k)
				}
			}
			if ti, ok := c[ToolInputKey]; ok {
				errs = append(errs, validateToolInput(fmt.Sprintf("payload.tool_calls[%d].tool_input", i), ti)...)
			}
		}
	}
	return errs
}

// validateToolInput checks a filtered tool_input object (top level or inside
// tool_calls): only [KeptToolInputKeys] other than command, plus _dropped.
func validateToolInput(where string, v json.RawMessage) []error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if string(v) == "null" {
		return nil
	}
	var ti map[string]json.RawMessage
	if json.Unmarshal(v, &ti) != nil {
		return []error{fmt.Errorf("%s must be an object", where)}
	}
	for k, kv := range ti {
		switch {
		case k == "command":
			bad("%s.command belongs in text.command (or _dropped inside tool_calls)", where)
		case k == DroppedKey:
			var names []string
			if json.Unmarshal(kv, &names) != nil {
				bad("%s._dropped must be an array of strings", where)
			}
		case !slices.Contains(KeptToolInputKeys, k):
			bad("%s.%s is not an allowed key", where, k)
		case k == "description":
			var s string
			if json.Unmarshal(kv, &s) == nil && len(s) > MaxDescriptionBytes {
				bad("%s.description is %d bytes (limit %d)", where, len(s), MaxDescriptionBytes)
			}
		}
	}
	return errs
}

// isCountMarker reports whether v is a valid [CountMarker].
func isCountMarker(v json.RawMessage) bool {
	var m CountMarker
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.DisallowUnknownFields()
	return dec.Decode(&m) == nil && m.Count >= 0
}

// isMarker reports whether v is a valid [ToolResponseMarker].
func isMarker(v json.RawMessage) bool {
	var m ToolResponseMarker
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.DisallowUnknownFields()
	return dec.Decode(&m) == nil && m.Present && m.Bytes >= 0
}

// isULID reports whether s is a 26-character Crockford base32 ULID whose first
// character keeps it within 48 bits of milliseconds.
func isULID(s string) bool {
	if len(s) != 26 || s[0] > '7' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune("0123456789ABCDEFGHJKMNPQRSTVWXYZ", rune(s[i])) {
			return false
		}
	}
	return true
}

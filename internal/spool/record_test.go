package spool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const refDir = "../../testdata/fixtures/hooks/spool"

// TestReferenceRecordsValidate parses every reference spool record built from
// the C0 payloads and checks it against its source payload.
func TestReferenceRecordsValidate(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(refDir, "*.json"))
	if err != nil || len(files) < 40 {
		t.Fatalf("want >= 40 reference records, got %d (%v)", len(files), err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			h, err := r.Header()
			if err != nil {
				t.Fatal(err)
			}
			src, err := os.ReadFile(filepath.Join(refDir, "..", filepath.Base(f)))
			if err != nil {
				t.Fatal(err)
			}
			var orig map[string]any
			if err := json.Unmarshal(src, &orig); err != nil {
				t.Fatal(err)
			}
			if orig["hook_event_name"] != h.HookEventName || orig["session_id"] != h.SessionID {
				t.Fatalf("header %+v does not match source", h)
			}
			if p, ok := orig["prompt"].(string); ok && r.Text.Prompt != p {
				t.Fatalf("text.prompt %q, want %q", r.Text.Prompt, p)
			}
		})
	}
}

func validRecord() Record {
	return Record{
		SpoolV:        Version,
		ID:            "01KB2Q3W8K2M0000000000000A",
		ReceivedAt:    time.Date(2026, 11, 2, 21, 34, 7, 123456000, time.UTC),
		HookVersion:   "0.3.0",
		PluginVersion: "0.3.0",
		OS:            "darwin",
		PID:           12345,
		PPID:          12001,
		Env:           map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDE_CODE_SESSION_ATTENDED": "1"},
		Git:           &Git{RepoRoot: "/Users/me/src/acme-api", Branch: "feature/ABC-123"},
		Payload:       json.RawMessage(`{"session_id":"s","transcript_path":"/t.jsonl","cwd":"/Users/me/src/acme-api","hook_event_name":"PostToolUse","tool_name":"Bash","tool_input":{"description":"x","_dropped":["timeout"]},"tool_response":{"_present":true,"_bytes":10}}`),
		Text:          Text{Command: "git status"},
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(r *Record){
		"spool_v":           func(r *Record) { r.SpoolV = 2 },
		"id":                func(r *Record) { r.ID = "not-a-ulid" },
		"received_at UTC":   func(r *Record) { r.ReceivedAt = r.ReceivedAt.In(time.FixedZone("x", 3600)) },
		"env allowlist":     func(r *Record) { r.Env["HOME"] = "/Users/me" },
		"forbidden token":   func(r *Record) { r.Env[ForbiddenEnv] = "0000" },
		"prompt in payload": func(r *Record) { r.Payload = setKey(r.Payload, "prompt", "hi") },
		"raw tool_response": func(r *Record) { r.Payload = setKey(r.Payload, "tool_response", map[string]any{"stdout": "x"}) },
		"command in input":  func(r *Record) { r.Payload = setKey(r.Payload, "tool_input", map[string]any{"command": "ls"}) },
		"unknown input key": func(r *Record) { r.Payload = setKey(r.Payload, "tool_input", map[string]any{"old_string": "x"}) },
		"error free text":   func(r *Record) { r.Payload = setKey(r.Payload, "error", "Exit code 1") },
		"text too long":     func(r *Record) { r.Text.Command = strings.Repeat("x", MaxCommandBytes+1) },
		"missing header":    func(r *Record) { r.Payload = json.RawMessage(`{"cwd":"/x"}`) },
		"detached branch":   func(r *Record) { r.Git.Detached = true },
		"relative root":     func(r *Record) { r.Git.RepoRoot = "src/acme-api" },
		"dot root":          func(r *Record) { r.Git.RepoRoot = `..\acme` },
		"drive-relative":    func(r *Record) { r.Git.RepoRoot = `C:acme` },
		"crons not counted": func(r *Record) {
			r.Payload = setKey(r.Payload, "session_crons", []any{map[string]any{"prompt": "every day: deploy"}})
		},
		"tasks not counted": func(r *Record) { r.Payload = setKey(r.Payload, "background_tasks", []any{}) },
		"permission suggestions": func(r *Record) {
			r.Payload = setKey(r.Payload, "permission_suggestions", []any{map[string]any{"type": "addRules"}})
		},
		"error_details in payload": func(r *Record) {
			r.Payload = setKey(setKey(r.Payload, "hook_event_name", "StopFailure"), "error_details", "upstream said no")
		},
		"batch tool_response": func(r *Record) {
			r.Payload = setKey(r.Payload, "tool_calls", []any{map[string]any{"tool_name": "Read", "tool_response": "1\tsecret"}})
		},
		"batch command": func(r *Record) {
			r.Payload = setKey(r.Payload, "tool_calls", []any{map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}})
		},
		"batch unknown input key": func(r *Record) {
			r.Payload = setKey(r.Payload, "tool_calls", []any{map[string]any{"tool_name": "Edit", "tool_input": map[string]any{"old_string": "x"}}})
		},
	}
	base := validRecord()
	if err := base.Validate(); err != nil {
		t.Fatalf("base record invalid: %v", err)
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			r := validRecord()
			mutate(&r)
			if err := r.Validate(); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	// Absolute roots of either OS validate on every OS (L7).
	for _, root := range []string{`C:\Users\me\src\x`, `d:/src/x`, `\\server\share\x`, "/home/me/x"} {
		r := validRecord()
		r.Git.RepoRoot = root
		if err := r.Validate(); err != nil {
			t.Errorf("repo_root %q rejected: %v", root, err)
		}
	}
	// StopFailure keeps its enum error in the payload.
	r := validRecord()
	r.Payload = setKey(setKey(r.Payload, "hook_event_name", "StopFailure"), "error", "model_not_found")
	if err := r.Validate(); err != nil {
		t.Fatalf("StopFailure error enum rejected: %v", err)
	}
	// The redacted forms are accepted.
	r = validRecord()
	r.Payload = setKey(setKey(r.Payload, "session_crons", map[string]any{"_count": 2}), "background_tasks", map[string]any{"_count": 0})
	r.Payload = setKey(r.Payload, "tool_calls", []any{map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"description": "list", "_dropped": []string{"command"}}}})
	r.Text.ErrorDetails = "upstream said no"
	if err := r.Validate(); err != nil {
		t.Fatalf("redacted forms rejected: %v", err)
	}
}

func TestParseRejectsUnknownRecordField(t *testing.T) {
	r := validRecord()
	b, _ := json.Marshal(r)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["extra"] = 1
	b, _ = json.Marshal(m)
	if _, err := Parse(b); err == nil {
		t.Fatal("unknown field accepted")
	}
}

func setKey(raw json.RawMessage, k string, v any) json.RawMessage {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m[k] = v
	b, _ := json.Marshal(m)
	return b
}

// ExampleParse shows the JSON shape of a spool record (PLAN.md §4.4).
func ExampleParse() {
	data := []byte(`{
  "spool_v": 1,
  "id": "01KB2Q3W8K2M0000000000000A",
  "received_at": "2026-11-02T21:34:07.123456Z",
  "hook_version": "0.3.0",
  "plugin_version": "0.3.0",
  "os": "darwin", "pid": 12345, "ppid": 12001,
  "env": {"CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDE_CODE_SESSION_ATTENDED": "1",
          "CLAUDE_PROJECT_DIR": "/Users/me/src/acme-api", "CLAUDE_CODE_REMOTE": ""},
  "git": {"repo_root": "/Users/me/src/acme-api", "branch": "feature/ABC-123", "detached": false},
  "payload": {"session_id": "5dc60f6a-856f-42df-81d1-90f1232deca9",
              "transcript_path": "/Users/me/.claude/projects/-Users-me-src-acme-api/5dc60f6a-856f-42df-81d1-90f1232deca9.jsonl",
              "cwd": "/Users/me/src/acme-api", "prompt_id": "62afc05c-cc84-4bfd-b2c0-d3d3f2ce1441",
              "permission_mode": "default", "hook_event_name": "PostToolUse", "tool_name": "Bash",
              "tool_input": {"description": "Show short git status"},
              "tool_response": {"_present": true, "_bytes": 97},
              "tool_use_id": "toolu_01MGHKWBptLTJD5WZztaYzGE", "duration_ms": 209},
  "text": {"command": "git status --short"}
}`)
	r, err := Parse(data)
	if err != nil {
		fmt.Println(err)
		return
	}
	h, _ := r.Header()
	fmt.Println(h.HookEventName, r.Git.Branch, r.Text.Command)
	// Output: PostToolUse feature/ABC-123 git status --short
}

package hook

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/spool"
)

const hookSecret = "SECRETFREETEXT"

// FuzzHookRun feeds arbitrary stdin to Run: it must not panic (Run recovers
// and reports a panic as an error, which this test treats as a failure), the
// record it writes must be JSON, and free text must stay out of the payload.
func FuzzHookRun(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join(fixtureDir, "*.json"))
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	f.Add([]byte(`{"session_id":"s","transcript_path":"/t","cwd":"/c","hook_event_name":"UserPromptSubmit","prompt":"` + hookSecret + `"}`))
	f.Add([]byte(`{"session_id":"s","cwd":"/c","hook_event_name":"PostToolUse","tool_input":{"command":"` + hookSecret + `","x":1},"tool_response":"` + hookSecret + `"}`))
	f.Add([]byte(`{"hook_event_name":"Stop","last_assistant_message":"` + hookSecret + `","tool_calls":[{"tool_input":{"command":"c"},"error":"` + hookSecret + `"}]`))
	f.Add([]byte(`[]`))
	f.Add([]byte(`{"tool_input":null,"tool_response":null,"session_crons":5,"permission_suggestions":{}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		dir := t.TempDir()
		res, err := Run(Options{
			DataDir: dir, Stdin: bytes.NewReader(data), FindGit: noGit,
			Now:       func() time.Time { return time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC) },
			LookupEnv: func(string) (string, bool) { return "", false },
			PID:       1, PPID: 1,
		})
		if err != nil && strings.Contains(err.Error(), "panic") {
			t.Fatalf("panic: %v", err)
		}
		if res.Record == nil {
			return
		}
		if !json.Valid(res.Record.Payload) {
			t.Fatalf("payload not JSON: %q", res.Record.Payload)
		}
		if bytes.Contains(data, []byte(hookSecret)) {
			var m map[string]json.RawMessage
			_ = json.Unmarshal(res.Record.Payload, &m)
			for k, v := range m {
				if strings.Contains(string(v), hookSecret) && isFreeTextKey(k) {
					t.Fatalf("free text key %q kept in payload: %s", k, v)
				}
			}
		}
		if res.Path != "" {
			b, rerr := os.ReadFile(res.Path)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if _, perr := spool.Parse(b); perr != nil && err == nil {
				t.Fatalf("written record does not parse but Run reported no error: %v", perr)
			}
		}
	})
}

func isFreeTextKey(k string) bool {
	switch k {
	case "prompt", "last_assistant_message", "compact_summary", "custom_instructions", "error_details", "tool_response":
		return true
	}
	return false
}

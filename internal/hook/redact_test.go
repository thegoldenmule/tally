package hook

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/thegoldenmule/tally/internal/spool"
)

// validRecord wraps a redaction result in a record and validates it.
func validRecord(t *testing.T, r Redacted) {
	t.Helper()
	rec := spool.Record{
		SpoolV: spool.Version, ID: "01M6GZ13DKFBR0HNNFAZD72528", ReceivedAt: time.Now().UTC(),
		OS: "test", Env: map[string]string{}, Payload: r.Payload, Text: r.Text,
	}
	if err := rec.Validate(); err != nil {
		t.Fatalf("redacted record invalid: %v\npayload %s", err, r.Payload)
	}
}

func payloadMap(t *testing.T, r Redacted) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Payload, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

const header = `"session_id":"s","transcript_path":"/t.jsonl","cwd":"/r",`

func redact(t *testing.T, body string) Redacted {
	t.Helper()
	r, err := Redact([]byte("{"+header+body+"}"), false)
	if err != nil {
		t.Fatal(err)
	}
	validRecord(t, r)
	return r
}

func TestRedactToolInput(t *testing.T) {
	long := strings.Repeat("é", 400) // 800 bytes
	in := `"hook_event_name":"PostToolUse","tool_input":{"zeta":1,"command":"` + strings.Repeat("x", 3000) +
		`","description":"` + long + `","file_path":"/r/a.go","old_string":"secret","new_string":"s2"}`
	r := redact(t, in)
	ti := payloadMap(t, r)["tool_input"].(map[string]any)
	if _, ok := ti["command"]; ok {
		t.Error("command left in payload")
	}
	if len(r.Text.Command) != spool.MaxCommandBytes {
		t.Errorf("command %d bytes", len(r.Text.Command))
	}
	d := ti["description"].(string)
	if len(d) > spool.MaxDescriptionBytes || !utf8.ValidString(d) || len(d) < spool.MaxDescriptionBytes-1 {
		t.Errorf("description %d bytes, valid %v", len(d), utf8.ValidString(d))
	}
	if got := ti["_dropped"]; !reflect.DeepEqual(got, []any{"new_string", "old_string", "zeta"}) {
		t.Errorf("_dropped %v", got)
	}
	if ti["file_path"] != "/r/a.go" {
		t.Errorf("file_path %v", ti["file_path"])
	}
}

func TestRedactToolInputShapes(t *testing.T) {
	r := redact(t, `"hook_event_name":"PreToolUse","tool_input":null`)
	if v, ok := payloadMap(t, r)["tool_input"]; !ok || v != nil {
		t.Errorf("null tool_input: %v %v", v, ok)
	}
	r = redact(t, `"hook_event_name":"PreToolUse","tool_input":"weird"`)
	if _, ok := payloadMap(t, r)["tool_input"]; ok {
		t.Error("non-object tool_input kept")
	}
	r = redact(t, `"hook_event_name":"PreToolUse","tool_input":{"command":["a","b"]}`)
	if r.Text.Command != `["a","b"]` {
		t.Errorf("non-string command %q", r.Text.Command)
	}
	r = redact(t, `"hook_event_name":"PreToolUse","tool_input":{"_dropped":["x"],"path":"/p"}`)
	if got := payloadMap(t, r)["tool_input"].(map[string]any)["_dropped"]; !reflect.DeepEqual(got, []any{"_dropped"}) {
		t.Errorf("forged _dropped %v", got)
	}
}

func TestRedactMarkers(t *testing.T) {
	r := redact(t, `"hook_event_name":"Stop","tool_response":{"stdout":"aaaa"},"session_crons":[{"prompt":"p"},{"prompt":"q"}],"background_tasks":null,"permission_suggestions":[{"rule":"Bash(x)"}]`)
	m := payloadMap(t, r)
	if got := m["tool_response"]; !reflect.DeepEqual(got, map[string]any{"_present": true, "_bytes": float64(len(`{"stdout":"aaaa"}`))}) {
		t.Errorf("tool_response %v", got)
	}
	if got := m["session_crons"]; !reflect.DeepEqual(got, map[string]any{"_count": float64(2)}) {
		t.Errorf("session_crons %v", got)
	}
	if got := m["background_tasks"]; !reflect.DeepEqual(got, map[string]any{"_count": float64(0)}) {
		t.Errorf("background_tasks %v", got)
	}
	if _, ok := m["permission_suggestions"]; ok {
		t.Error("permission_suggestions kept")
	}
}

func TestRedactToolCalls(t *testing.T) {
	r := redact(t, `"hook_event_name":"PostToolBatch","tool_calls":[{"tool_name":"Bash","tool_input":{"command":"rm -rf x","description":"d"},"tool_response":"out","tool_use_id":"u"},7]`)
	calls := payloadMap(t, r)["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("calls %v", calls)
	}
	c := calls[0].(map[string]any)
	if _, ok := c["tool_response"]; ok {
		t.Error("tool_calls[].tool_response kept")
	}
	ti := c["tool_input"].(map[string]any)
	if !reflect.DeepEqual(ti, map[string]any{"description": "d", "_dropped": []any{"command"}}) {
		t.Errorf("tool_input %v", ti)
	}
	if r.Text.Command != "" {
		t.Errorf("batch command moved to text: %q", r.Text.Command)
	}
	if strings.Contains(string(r.Payload), "rm -rf") {
		t.Error("command text leaked into payload")
	}

	// A failed call's error output and any other free text are dropped.
	r = redact(t, `"hook_event_name":"PostToolBatch","tool_calls":[{"tool_name":"Bash","error":"cat: secret.txt: No such file","prompt":"p","last_assistant_message":"m","tool_use_id":"u"}]`)
	c = payloadMap(t, r)["tool_calls"].([]any)[0].(map[string]any)
	if !reflect.DeepEqual(c, map[string]any{"tool_name": "Bash", "tool_use_id": "u"}) {
		t.Errorf("free text kept in tool_calls[]: %v", c)
	}
}

func TestRedactFreeText(t *testing.T) {
	big := strings.Repeat("a", 20<<10)
	cases := []struct {
		body string
		get  func(spool.Text) string
		lim  int
	}{
		{`"hook_event_name":"UserPromptSubmit","prompt":"` + big + `"`, func(x spool.Text) string { return x.Prompt }, spool.MaxPromptBytes},
		{`"hook_event_name":"Stop","last_assistant_message":"` + big + `"`, func(x spool.Text) string { return x.LastAssistantMessage }, spool.MaxAssistantMessageBytes},
		{`"hook_event_name":"PostCompact","compact_summary":"` + big + `"`, func(x spool.Text) string { return x.CompactSummary }, spool.MaxCompactSummaryBytes},
		{`"hook_event_name":"PreCompact","custom_instructions":"` + big + `"`, func(x spool.Text) string { return x.CustomInstructions }, spool.MaxCustomInstructionsBytes},
		{`"hook_event_name":"StopFailure","error":"rate_limit","error_details":"` + big + `"`, func(x spool.Text) string { return x.ErrorDetails }, spool.MaxErrorDetailsBytes},
		{`"hook_event_name":"PostToolUseFailure","error":"` + big + `"`, func(x spool.Text) string { return x.Error }, spool.MaxErrorBytes},
	}
	for _, c := range cases {
		r := redact(t, c.body)
		if got := len(c.get(r.Text)); got != c.lim {
			t.Errorf("%s: %d bytes, want %d", r.Event, got, c.lim)
		}
		if strings.Contains(string(r.Payload), "aaaa") {
			t.Errorf("%s: free text left in payload", r.Event)
		}
	}
	r := redact(t, `"hook_event_name":"StopFailure","error":"authentication_failed"`)
	if payloadMap(t, r)["error"] != "authentication_failed" || r.Text.Error != "" {
		t.Errorf("StopFailure error enum moved: %s %q", r.Payload, r.Text.Error)
	}
	r = redact(t, `"hook_event_name":"PreCompact","custom_instructions":null,"trigger":"manual"`)
	if _, ok := payloadMap(t, r)["custom_instructions"]; ok || r.Text.CustomInstructions != "" {
		t.Error("null custom_instructions not dropped")
	}
}

func TestTruncateUTF8(t *testing.T) {
	s := "ab€" // € is 3 bytes
	for n, want := range map[int]string{0: "", 2: "ab", 3: "ab", 4: "ab", 5: "ab€", 9: "ab€"} {
		if got := truncate(s, n); got != want {
			t.Errorf("truncate(%d) = %q, want %q", n, got, want)
		}
	}
	r := redact(t, `"hook_event_name":"UserPromptSubmit","prompt":"`+strings.Repeat("€", 6000)+`"`)
	if !utf8.ValidString(r.Text.Prompt) || len(r.Text.Prompt) > spool.MaxPromptBytes {
		t.Errorf("prompt %d bytes", len(r.Text.Prompt))
	}
	r = redact(t, `"hook_event_name":"UserPromptSubmit","prompt":"bad \ud800 surrogate"`)
	if !utf8.ValidString(r.Text.Prompt) {
		t.Error("invalid UTF-8 kept")
	}
}

func TestRedactUnknownFieldsKept(t *testing.T) {
	r := redact(t, `"hook_event_name":"Future","new_field":{"a":[1,2]},"model":"m"`)
	m := payloadMap(t, r)
	if !reflect.DeepEqual(m["new_field"], map[string]any{"a": []any{float64(1), float64(2)}}) || m["model"] != "m" {
		t.Errorf("unknown fields not kept: %s", r.Payload)
	}
}

func TestRedactErrors(t *testing.T) {
	for _, in := range []string{``, `[]`, `"x"`, `{"a":`, `{1:2}`} {
		if _, err := Redact([]byte(in), false); err == nil {
			t.Errorf("Redact(%q) succeeded", in)
		}
	}
	// A payload cut at the stdin limit keeps its leading fields.
	r, err := Redact([]byte(`{`+header+`"hook_event_name":"PostToolUse","tool_response":{"stdout":"aaa`), true)
	if err != nil {
		t.Fatal(err)
	}
	validRecord(t, r)
	m := payloadMap(t, r)
	if m["_truncated"] != true || m["hook_event_name"] != "PostToolUse" {
		t.Errorf("salvage %s", r.Payload)
	}
}

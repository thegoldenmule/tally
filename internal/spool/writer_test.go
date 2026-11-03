package spool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testRecord(id string) *Record {
	return &Record{
		SpoolV: Version, ID: id, ReceivedAt: time.Date(2026, 11, 3, 15, 0, 0, 123456000, time.UTC),
		HookVersion: "0.3.0", PluginVersion: "0.3.0", OS: "darwin", PID: 1, PPID: 2,
		Env:     map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli"},
		Payload: json.RawMessage(`{"session_id":"s","transcript_path":"/t","cwd":"/r","hook_event_name":"UserPromptSubmit"}`),
		Text:    Text{Prompt: "fix <the> bug & ship"},
	}
}

func TestWriteAtomic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "spool") // does not exist yet
	r := testRecord("01M6GZ13DKFBR0HNNFAZD72528")
	path, err := Write(dir, r)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, IncomingDir, Filename(r.ID)) {
		t.Errorf("path %s", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text.Prompt != r.Text.Prompt || !got.ReceivedAt.Equal(r.ReceivedAt) {
		t.Errorf("round trip %+v", got)
	}
	if b[len(b)-1] != '\n' {
		t.Error("record is not newline-terminated")
	}
	if tmp, _ := os.ReadDir(filepath.Join(dir, TmpDir)); len(tmp) != 0 {
		t.Errorf("tmp not empty: %v", tmp)
	}
	// Ids are unique: a second write of the same id must not clobber tmp.
	if err := os.WriteFile(filepath.Join(dir, TmpDir, Filename(r.ID)), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Write(dir, r); err == nil {
		t.Error("exclusive create ignored an existing tmp file")
	}
}

func TestMarshalNoHTMLEscape(t *testing.T) {
	b, err := Marshal(testRecord("01M6GZ13DKFBR0HNNFAZD72528"))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(b) || !strings.Contains(string(b), "fix <the> bug & ship") {
		t.Errorf("marshal %s", b)
	}
}

// TestValidateBatchFreeText covers the tool_calls[] free-text check added to
// Validate for WP A (a failed call's error output, or any other free-text
// key, must not survive inside PostToolBatch.tool_calls).
func TestValidateBatchFreeText(t *testing.T) {
	for _, k := range append([]string{"error"}, FreeTextPayloadKeys...) {
		r := validRecord()
		r.Payload = setKey(r.Payload, "tool_calls", []any{map[string]any{"tool_name": "Bash", k: "cat: secret.txt: No such file"}})
		if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "tool_calls[0]."+k) {
			t.Errorf("tool_calls[].%s accepted: %v", k, err)
		}
	}
}

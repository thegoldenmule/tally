package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fuzzSecret = "SECRETPROMPTTEXT"

// FuzzTranscriptParse feeds arbitrary bytes to TranscriptParser.Parse: no
// panic, consumed bytes stay within the input, and no event carries message
// content.
func FuzzTranscriptParse(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "fixtures", "hooks", "transcript", "*.jsonl"))
	for _, p := range files {
		if b, err := os.ReadFile(p); err == nil {
			f.Add(b)
		}
	}
	line := `{"type":"user","uuid":"u1","sessionId":"s1","timestamp":"2026-11-03T10:00:00.000Z","promptId":"p1","message":{"role":"user","content":"` + fuzzSecret + `"}}` + "\n"
	f.Add([]byte(line))
	f.Add([]byte(line + `{"type":"assistant","uuid":"u2","sessionId":"s1","timestamp":"2026-11-03T10:00:05Z","message":{"content":"` + fuzzSecret + `"}}`))
	f.Add([]byte(`{"type":"attachment","x":` + strings.Repeat("[", 100000)))
	f.Add([]byte(`{"type":"api-request-body"}` + "\r\n\n\n{"))
	f.Add([]byte(`{"type":"user"`))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := &TranscriptParser{Path: "/t.jsonl"}
		n, _ := p.Parse(context.Background(), bytes.NewReader(data))
		if n < 0 || n > int64(len(data)) {
			t.Fatalf("consumed %d of %d", n, len(data))
		}
		if n > 0 && data[n-1] != '\n' {
			t.Fatalf("consumed does not end at a line end")
		}
		if bytes.Contains(data, []byte(fuzzSecret)) {
			for _, ev := range p.Events() {
				b, _ := json.Marshal(ev)
				if strings.Contains(string(b), fuzzSecret) {
					t.Fatalf("event leaks message text: %s", b)
				}
			}
		}
	})
}

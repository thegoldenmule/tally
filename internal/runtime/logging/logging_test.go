package logging

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const token = "4f9c2a1b7d3e8f60a5b4c3d2e1f0a9b8c7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f2"

func TestSensitiveKey(t *testing.T) {
	for _, k := range []string{"token", "auth_token", "authToken", "Authorization", "calendar_url", "calendarURL", "icsUrl", "prompt", "tool_input.command", "cmd", "Cookie", "secret", "X-Prompt-Text"} {
		if !SensitiveKey(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"msg", "port", "pid", "exit_code", "version", "host", "duration", "session_id", "level", "err", "path"} {
		if SensitiveKey(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}

func TestRedactString(t *testing.T) {
	cases := []struct{ in, mustNot, must string }{
		{"Authorization: Bearer " + token, token, "Bearer " + Redacted},
		{"token is " + token, token, Redacted},
		{"fetch https://calendar.google.com/calendar/ical/me%40x.com/private-abc123/basic.ics failed", "private-abc123", "https://calendar.google.com/" + Redacted},
		{"caldav https://user:pw@caldav.icloud.com/123/calendars/", "user:pw", "https://caldav.icloud.com/" + Redacted},
		{"webcal://example.com/feed?key=s3cret", "s3cret", "webcal://example.com/" + Redacted},
		{"listening on http://127.0.0.1:47615", "", "http://127.0.0.1:47615"},
		{"open http://127.0.0.1:47615/auth?code=abcd", "code=abcd", Redacted},
		{"Cookie: tally_session=1767225600.deadbeef", "deadbeef", "tally_session=" + Redacted},
	}
	for _, c := range cases {
		got := RedactString(c.in)
		if c.mustNot != "" && strings.Contains(got, c.mustNot) {
			t.Errorf("%q -> %q still contains %q", c.in, got, c.mustNot)
		}
		if !strings.Contains(got, c.must) {
			t.Errorf("%q -> %q lacks %q", c.in, got, c.must)
		}
	}
}

type secretStringer struct{}

func (secretStringer) String() string { return "url=https://x.example/secret-path" }

func TestLoggerRedactsEverything(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf, slog.LevelDebug)
	log.Info("request with Bearer "+token,
		"token", token,
		"calendar_url", "https://cal.example.com/private/abc.ics",
		"prompt", "please fix my secret project",
		slog.Group("tool_input", "command", "rm -rf ~/secret", "file_path", "/repo/main.go"),
		slog.Group("auth", "anything", "inside"),
		"err", fmt.Errorf("GET %s: %w", "https://cal.example.com/private/abc.ics", errors.New("timeout")),
		"thing", secretStringer{},
		"port", 47615,
		"exit_code", 75,
	)
	out := buf.String()
	for _, leak := range []string{token, "private/abc.ics", "secret project", "rm -rf", "inside", "secret-path"} {
		if strings.Contains(out, leak) {
			t.Errorf("log leaks %q:\n%s", leak, out)
		}
	}
	for _, keep := range []string{`"port":47615`, `"exit_code":75`, `"file_path":"/repo/main.go"`, "timeout", "cal.example.com"} {
		if !strings.Contains(out, keep) {
			t.Errorf("log lost %q:\n%s", keep, out)
		}
	}
}

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "logs", "daemon.log")
	w, err := NewRotatingWriter(path, 100, 2)
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(strings.Repeat("x", 39) + "\n") // 40 bytes
	for i := 0; i < 20; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(line); err == nil {
		t.Fatal("write after close")
	}
	files, _ := filepath.Glob(path + "*")
	if len(files) != 3 {
		t.Fatalf("want live + 2 backups, got %v", files)
	}
	for _, f := range files {
		fi, _ := os.Stat(f)
		if fi.Size() > 100 {
			t.Fatalf("%s is %d bytes", f, fi.Size())
		}
	}
	// Reopening appends to the live file.
	w2, _ := NewRotatingWriter(path, 100, 2)
	before, _ := os.Stat(path)
	_, _ = w2.Write([]byte("y\n"))
	_ = w2.Close()
	after, _ := os.Stat(path)
	if after.Size() != before.Size()+2 && after.Size() != 2 {
		t.Fatalf("reopen did not append: %d -> %d", before.Size(), after.Size())
	}
	if _, err := NewRotatingWriter(path, 0, 1); err == nil {
		t.Fatal("zero limit accepted")
	}
}

func TestNewWritesJSONFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "daemon.log")
	var also bytes.Buffer
	log, c, err := New(path, Options{Also: &also})
	if err != nil {
		t.Fatal(err)
	}
	log.Info("started", "token", token)
	_ = c.Close()
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"msg":"started"`) || strings.Contains(string(b), token) || also.String() != string(b) {
		t.Fatalf("file %q also %q", b, also.String())
	}
	if MaxFileBytes != 5<<20 || Backups+1 != 5 {
		t.Fatal("PLAN.md §10.7 says 5 × 5 MB")
	}
}

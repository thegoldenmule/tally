package logging

import (
	"bytes"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRedactsComposites: maps, structs and slices go through the same
// backstop (an http.Header carrying credentials is the classic leak).
func TestRedactsComposites(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(&buf, slog.LevelInfo)
	h := http.Header{}
	h.Set("Authorization", "Bearer abc.def")
	h.Set("Cookie", "tally_session=v1.123.deadbeef")
	h.Set("X-Custom", "see https://cal.example.com/private/secret.ics")
	h.Set("Accept", "application/json")
	type req struct {
		Path   string
		Token  string `json:"token"`
		Nested map[string][]string
	}
	log.Info("request",
		"headers", h,
		"req", req{Path: "/x", Token: "short", Nested: map[string][]string{"prompt": {"my secret prompt"}}},
		"list", []string{"Bearer zzz", "fine"},
		"n", []int{1, 2},
	)
	out := buf.String()
	for _, leak := range []string{"abc.def", "deadbeef", "private/secret.ics", `"short"`, "my secret prompt", "zzz"} {
		if strings.Contains(out, leak) {
			t.Errorf("leaks %q:\n%s", leak, out)
		}
	}
	for _, keep := range []string{"application/json", "cal.example.com", `\"Path\":\"/x\"`, "fine"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
}

// TestRotationFailureKeepsLogging: when the rename fails, the writer keeps
// appending to the live file instead of going dead.
func TestRotationFailureKeepsLogging(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon.log")
	// path.1 is a non-empty directory: removing it and renaming onto it fail.
	if err := os.MkdirAll(filepath.Join(path+".1", "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := NewRotatingWriter(path, 50, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	line := []byte(strings.Repeat("x", 29) + "\n") // 30 bytes
	for i := 0; i < 5; i++ {
		if _, err := w.Write(line); err != nil {
			t.Fatalf("write %d after a failed rotation: %v", i, err)
		}
	}
	if w.RotateErrors == 0 {
		t.Fatal("the rotation did not fail as set up")
	}
	b, _ := os.ReadFile(path)
	if len(b) != 5*len(line) {
		t.Fatalf("live file has %d bytes, want %d", len(b), 5*len(line))
	}
	// Once the obstacle is gone, rotation works again.
	_ = os.RemoveAll(path + ".1")
	if _, err := w.Write(line); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path + ".1"); err != nil || fi.IsDir() {
		t.Fatalf("rotation did not resume: %v", err)
	}
}

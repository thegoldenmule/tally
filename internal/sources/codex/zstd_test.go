package codex

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// TestOpenZstd round-trips a session-file-shaped stream, including a line
// longer than bufio.Scanner's default 64 KiB limit (docs/CODEX-PLAN.md §1).
func TestOpenZstd(t *testing.T) {
	long := `{"type":"response_item","payload":{"x":"` + strings.Repeat("a", 200<<10) + `"}}`
	plain := `{"timestamp":"2026-11-02T15:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"t1"}}` + "\n" +
		long + "\n" +
		`{"timestamp":"2026-11-02T15:00:01.000Z","ordinal":2,"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	rc, err := OpenZstd(&buf)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	br := bufio.NewReader(rc)
	var lines []string
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			lines = append(lines, line)
		}
		if err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(lines, ""); got != plain {
		t.Fatalf("decoded %d bytes in %d lines, want %d bytes in 3", len(got), len(lines), len(plain))
	}
}

// TestOpenZstdRejectsGarbage: a file that is not zstd fails on read, not
// with a panic or a silent empty stream.
func TestOpenZstdRejectsGarbage(t *testing.T) {
	rc, err := OpenZstd(strings.NewReader(`{"not":"zstd"}` + "\n"))
	if err != nil {
		return // rejected up front is fine too
	}
	defer rc.Close()
	if _, err := io.ReadAll(rc); err == nil {
		t.Fatal("garbage decoded without an error")
	}
}

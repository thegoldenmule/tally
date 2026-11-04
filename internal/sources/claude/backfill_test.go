package claude

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/projections/turns"
)

func promptlessUser(uuid string, at time.Time) string {
	return `{"type":"user","sessionId":"s1","uuid":"` + uuid + `","promptSource":"typed","timestamp":"` + at.Format(time.RFC3339Nano) + `","cwd":"/r"}`
}

// Lines without a promptId are stamped with the key of the prompt before
// them, also when a later read resumes from the stored offset.
func TestBackfillStampsPromptlessLinesAcrossReads(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	root := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	writeTranscript(t, root, []string{promptlessUser("u1", t0), assistantLine("a1", t0.Add(time.Minute))}, false)
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), FallbackRoots: func() []string { return []string{root} }})
	if _, err := b.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, root, []string{assistantLine("a2", t0.Add(5*time.Minute))}, true)
	if _, err := b.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	var key string
	if err := d.ReadDB().QueryRow(`SELECT json_extract(data, '$.prompt_id') FROM events WHERE id = ?`, TranscriptEventID("s1", "a2")).Scan(&key); err != nil {
		t.Fatal(err)
	}
	if key != turns.TranscriptKey("u1") {
		t.Fatalf("a2 stamped %q", key)
	}
	ts, err := turns.List(ctx, d.ReadDB(), t0.Add(-time.Hour), t0.Add(time.Hour))
	if err != nil || len(ts) != 1 || !ts[0].LastHeartbeatAt.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("turns %+v %v", ts, err)
	}
}

// A file rewritten with new content of at least the old size is read again
// from the start (its head changed), not resumed mid-way.
func TestBackfillDetectsRewriteWithoutShrinking(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	root := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	writeTranscript(t, root, []string{userLine("u1", "p1", "typed", t0)}, false)
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), FallbackRoots: func() []string { return []string{root} }})
	if _, err := b.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, root, []string{userLine("u9", "p9", "typed", t0.Add(time.Hour)), userLine("u8", "p8", "typed", t0.Add(2*time.Hour))}, false)
	st, err := b.Pass(ctx)
	if err != nil || st.Truncated != 1 || st.Prompts != 2 {
		t.Fatalf("pass: %+v %v", st, err)
	}
}

// Only regular files under the root are read: a symlink leading out of the
// root is skipped.
func TestBackfillSkipsSymlinksOutOfRoot(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	secret := filepath.Join(outside, "elsewhere.jsonl")
	if err := os.WriteFile(secret, []byte(userLine("u1", "p1", "typed", t0)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "-r"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "-r", "s1.jsonl")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "-out")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if files := transcriptFiles(root); len(files) != 0 {
		t.Fatalf("files %v", files)
	}
}

func TestParseStopsOnContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	p := &TranscriptParser{}
	if _, err := p.Parse(ctx, strings.NewReader(userLine("u1", "p1", "typed", t0)+"\n")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

func TestRootsRejectUNCAndFoldCase(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(),
		FallbackRoots: func() []string { return []string{`\\server\share\projects`, "//server/share/projects"} }})
	if r, _ := b.Roots(ctx); len(r) != 0 {
		t.Fatalf("UNC roots %v", r)
	}
	got := dedupeRoots([]string{"/Users/Me/.claude/projects", "/Users/me/.claude/projects"})
	if want := map[bool]int{true: 1, false: 2}[foldCase]; len(got) != want {
		t.Fatalf("roots %v", got)
	}
}

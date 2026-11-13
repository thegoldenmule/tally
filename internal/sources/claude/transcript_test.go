package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/turns"
)

func fixtureTranscript(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "fixtures", "hooks", "transcript", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parse(t *testing.T, b []byte) *TranscriptParser {
	t.Helper()
	p := &TranscriptParser{Path: "/x/s.jsonl"}
	n, err := p.Parse(context.Background(), bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(b)) {
		t.Fatalf("consumed %d of %d bytes", n, len(b))
	}
	return p
}

// The C0 fixtures hold one line per transcript line shape.
func TestParseC0Transcripts(t *testing.T) {
	for _, tc := range []struct {
		file                string
		prompts, heartbeats int
		skipped             int
		attended            bool
	}{
		// typed prompt; assistant, tool result, then a slash-command user
		// line (no promptSource): heartbeats. mode, permission-mode,
		// session-owner, atis-latch, file-history-snapshot, attachment,
		// api-request*, last-prompt, ai-title, tools-used, system x3,
		// cost-state, and the synthetic pr-link, frame-link, custom-title,
		// agent-name, file-history-delta, artifact-autoreact-ledger and
		// artifact-comment-monitor lines are skipped; Skipped also counts
		// heartbeats thinned out within HeartbeatEvery.
		{file: "interactive-compact-clear.jsonl", prompts: 1, heartbeats: 2, skipped: 24, attended: true},
		{file: "print-subagent-cwd.jsonl", prompts: 1, heartbeats: 1, skipped: 12},
		{file: "print-subagent-cwd.subagent-Explore.jsonl", prompts: 0, heartbeats: 2, skipped: 4},
	} {
		t.Run(tc.file, func(t *testing.T) {
			raw := fixtureTranscript(t, tc.file)
			p := parse(t, raw)
			st := p.Stats
			if st.Unknown != 0 || st.Oversized != 0 || st.Prompts != tc.prompts || st.Heartbeats != tc.heartbeats ||
				st.Lines != bytes.Count(raw, []byte("\n")) || st.Skipped != tc.skipped {
				t.Fatalf("stats %+v", st)
			}
			out := p.Events()
			if len(out) != tc.prompts+tc.heartbeats {
				t.Fatalf("events %+v", out)
			}
			for _, ev := range out {
				if ev.SessionID == "" || ev.UUID == "" || ev.Timestamp.IsZero() || ev.PromptID == "" || ev.TranscriptPath != "/x/s.jsonl" {
					t.Fatalf("event %+v", ev)
				}
				if turns.IsHumanPrompt(ev) && attendedOf(ev) != tc.attended {
					t.Fatalf("prompt %+v attended", ev)
				}
			}
			// Nothing of the skipped lines or of message content leaks.
			js, _ := json.Marshal(out)
			for _, bad := range []string{"00000000-0000-4000-8000-000000000001", "accountUuid", "<user prompt text>", "<tool result>", "message"} {
				if bytes.Contains(js, []byte(bad)) {
					t.Fatalf("events contain %q: %s", bad, js)
				}
			}
		})
	}
	// Line types C0 never ran into are skipped too, not counted unknown.
	for _, typ := range []string{"pr-link", "frame-link", "custom-title", "agent-name", "file-history-delta",
		"artifact-autoreact-ledger", "artifact-comment-monitor"} {
		p := parse(t, []byte(fmt.Sprintf(`{"type":%q,"sessionId":"s1"}`+"\n", typ)))
		if p.Stats.Skipped != 1 || p.Stats.Unknown != 0 {
			t.Fatalf("%s: stats %+v", typ, p.Stats)
		}
	}
}

func attendedOf(ev events.ClaudeTranscriptSeenV1) bool {
	return ev.PromptSource == "typed" || ev.TurnOrigin == "human"
}

func TestParseSubagentLines(t *testing.T) {
	p := parse(t, fixtureTranscript(t, "print-subagent-cwd.subagent-Explore.jsonl"))
	for _, ev := range p.Events() {
		if ev.AgentID != "af96708f6baeed332" || !ev.IsSidechain || ev.PromptID != "6438dcfc-a913-4c03-a588-a35ec0ded43f" {
			t.Fatalf("subagent line %+v", ev)
		}
	}
}

func userLine(uuid, prompt, source string, at time.Time) string {
	return fmt.Sprintf(`{"type":"user","sessionId":"s1","uuid":%q,"promptId":%q,"promptSource":%q,"timestamp":%q,"cwd":"/r","message":{"content":"secret"}}`,
		uuid, prompt, source, at.Format(time.RFC3339Nano))
}

func assistantLine(uuid string, at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","sessionId":"s1","uuid":%q,"timestamp":%q,"cwd":"/r","message":{"content":[]}}`, uuid, at.Format(time.RFC3339Nano))
}

func TestParseUnknownAndPartialLines(t *testing.T) {
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	lines := []string{
		userLine("u1", "p1", "typed", t0),
		`{"type":"user", broken`,
		`{"type":"brand-new-kind","sessionId":"s1"}`,
		`{"type":"assistant","sessionId":"s1","timestamp":"2026-11-02T09:00:01Z"}`, // no uuid
		`[1,2]`,
		``,
		`{"type":"session-owner","accountUuid":"acct"}`,
	}
	body := strings.Join(lines, "\n") + "\n"
	partial := assistantLine("a1", t0.Add(time.Second))[:20]
	p := &TranscriptParser{}
	n, err := p.Parse(context.Background(), strings.NewReader(body+partial))
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(body)) {
		t.Fatalf("consumed %d, want %d (the partial line stays)", n, len(body))
	}
	if p.Stats.Unknown != 4 || p.Stats.Prompts != 1 || p.Stats.Skipped != 2 || p.Stats.Lines != 7 {
		t.Fatalf("stats %+v", p.Stats)
	}
}

func TestParseOversizedLine(t *testing.T) {
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	big := `{"type":"api-request","params":"` + strings.Repeat("x", MaxTranscriptLine+10) + `"}`
	body := big + "\n" + userLine("u1", "p1", "typed", t0) + "\n"
	p := &TranscriptParser{}
	n, err := p.Parse(context.Background(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(body)) || p.Stats.Oversized != 1 || p.Stats.Prompts != 1 {
		t.Fatalf("n=%d stats %+v", n, p.Stats)
	}
}

// Heartbeats are thinned to one per HeartbeatEvery, keeping the latest.
func TestParseThinsHeartbeats(t *testing.T) {
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	lines := []string{userLine("u1", "p1", "typed", t0)}
	for i := 1; i <= 20; i++ {
		lines = append(lines, assistantLine(fmt.Sprint("a", i), t0.Add(time.Duration(i)*5*time.Second)))
	}
	p := parse(t, []byte(strings.Join(lines, "\n")+"\n"))
	out := p.Events()
	last := out[len(out)-1]
	if !last.Timestamp.Equal(t0.Add(100*time.Second)) || last.PromptID != "p1" {
		t.Fatalf("last heartbeat %+v", last)
	}
	// prompt + heartbeats at 30, 60, 90 s + the latest at 100 s.
	if len(out) != 5 {
		t.Fatalf("%d events: %+v", len(out), out)
	}
}

// writeTranscript writes lines to <root>/<enc>/<session>.jsonl.
func writeTranscript(t *testing.T, root string, lines []string, appendMode bool) string {
	t.Helper()
	dir := filepath.Join(root, "-r")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s1.jsonl")
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendMode {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(path, flag, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBackfillService(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	root := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	writeTranscript(t, root, []string{userLine("u1", "p1", "typed", t0), assistantLine("a1", t0.Add(time.Minute))}, false)
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), FallbackRoots: func() []string { return []string{root} }})

	count := func() int {
		var n int
		if err := d.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM events WHERE type = ?`, events.TypeClaudeTranscriptSeen).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	listTurns := func() []model.Turn {
		ts, err := turns.List(ctx, d.ReadDB(), t0.Add(-time.Hour), t0.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return ts
	}

	st, err := b.Pass(ctx)
	if err != nil || st.Files != 1 || st.Prompts != 1 || st.Heartbeats != 1 || count() != 2 {
		t.Fatalf("pass 1: %+v %v (events %d)", st, err, count())
	}
	if ts := listTurns(); len(ts) != 1 || ts[0].Source != turns.SourceBackfill || !ts[0].LastHeartbeatAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("turns %+v", ts)
	}
	// Unchanged: nothing read.
	if st, _ := b.Pass(ctx); st.Files != 0 {
		t.Fatalf("pass 2 read %+v", st)
	}
	// Appended lines: only they are read; the assistant line joins p1 via
	// the stored prompt id.
	writeTranscript(t, root, []string{assistantLine("a2", t0.Add(5*time.Minute))}, true)
	if st, _ := b.Pass(ctx); st.Lines != 1 || st.Heartbeats != 1 || count() != 3 {
		t.Fatalf("pass 3: %+v (events %d)", st, count())
	}
	if ts := listTurns(); len(ts) != 1 || !ts[0].LastHeartbeatAt.Equal(t0.Add(5*time.Minute)) {
		t.Fatalf("turns %+v", ts)
	}
	// Truncated (rewritten shorter): read again from the start; ids dedupe.
	writeTranscript(t, root, []string{userLine("u1", "p1", "typed", t0)}, false)
	if st, _ := b.Pass(ctx); st.Truncated != 1 || st.Prompts != 1 || count() != 3 {
		t.Fatalf("pass 4: %+v (events %d)", st, count())
	}
	tot := b.Totals()
	if tot.Passes != 4 || tot.Truncated != 1 || len(tot.Roots) != 1 || tot.Roots[0] != root || tot.Unknown != 0 {
		t.Fatalf("totals %+v", tot)
	}
}

// The root is learned from the hooks' transcript_path; the fallback is
// used only when no hook reported one.
func TestBackfillLearnsRootFromHooks(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	learned := filepath.Join(t.TempDir(), "projects")
	h := events.ClaudeHookV1{HookEvent: "SessionStart", SessionID: "s9", TranscriptPath: filepath.Join(learned, "-src-x", "s9.jsonl"), Cwd: "/src/x"}
	dr, err := events.NewDraft(events.SessionStream("s9"), h, events.Meta{Source: events.SourceHook, OccurredAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(),
		FallbackRoots: func() []string { return []string{"/nonexistent/fallback"} },
		AllowedRoots:  func() []string { return []string{filepath.Dir(learned), "/nonexistent/fallback"} }})
	if r, _ := b.Roots(ctx); len(r) != 1 || r[0] != filepath.Clean("/nonexistent/fallback") {
		t.Fatalf("roots before any hook %v", r)
	}
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	if r, _ := b.Roots(ctx); len(r) != 1 || r[0] != learned {
		t.Fatalf("roots %v, want %s", r, learned)
	}
	// L5: a transcript_path outside the allowed roots is never scanned,
	// and is reported.
	outside := filepath.Join(t.TempDir(), "etc")
	h2 := events.ClaudeHookV1{HookEvent: "SessionStart", SessionID: "s10", TranscriptPath: filepath.Join(outside, "x", "s10.jsonl"), Cwd: "/src/x"}
	dr2, err := events.NewDraft(events.SessionStream("s10"), h2, events.Meta{Source: events.SourceHook, OccurredAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, []events.Draft{dr2}); err != nil {
		t.Fatal(err)
	}
	if r, _ := b.Roots(ctx); len(r) != 1 || r[0] != learned {
		t.Fatalf("roots %v after an outside path, want %s", r, learned)
	}
	st, err := b.Pass(ctx)
	if err != nil || len(st.IgnoredRoots) != 1 || st.IgnoredRoots[0] != outside {
		t.Fatalf("pass %+v, %v", st, err)
	}
}

// TestBackfillSkipsPanickingFile (M2): a transcript whose parse panics is
// skipped up to its current end; lines appended later are read, and the
// other files are read in the same pass.
func TestBackfillSkipsPanickingFile(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	root := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	writeTranscript(t, root, []string{userLine("u1", "p1", "typed", t0)}, false)
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), FallbackRoots: func() []string { return []string{root} }})
	orig := parseTranscript
	t.Cleanup(func() { parseTranscript = orig })
	parseTranscript = func(context.Context, *TranscriptParser, io.Reader) (int64, error) { panic("prompt text") }
	st, err := b.Pass(ctx)
	if err != nil || st.Skipped != 1 || st.Errors != 1 || strings.Contains(st.LastError, "prompt text") {
		t.Fatalf("panicking pass %+v, %v", st, err)
	}
	parseTranscript = orig
	if st, err := b.Pass(ctx); err != nil || st.Files != 0 || st.Prompts != 0 {
		t.Fatalf("the skipped content was read again: %+v, %v", st, err)
	}
}

// A hook prompt with the same promptId wins over the backfilled turn.
func TestBackfillDedupesAgainstHooks(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	root := t.TempDir()
	t0 := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	writeTranscript(t, root, []string{userLine("u1", "p1", "typed", t0), assistantLine("a1", t0.Add(10*time.Minute))}, false)
	h := events.ClaudeHookV1{HookEvent: "UserPromptSubmit", SessionID: "s1", PromptID: "p1", Cwd: "/r", RepoRoot: "/r", RepoID: "rid"}
	dr, err := events.NewDraft(events.SessionStream("s1"), h, events.Meta{Source: events.SourceHook, OccurredAt: t0.Add(300 * time.Millisecond)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	b := NewBackfill(BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(), FallbackRoots: func() []string { return []string{root} }})
	if _, err := b.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	ts, err := turns.List(ctx, d.ReadDB(), t0.Add(-time.Hour), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 1 || ts[0].Source != turns.SourceHook || ts[0].Segments[0].RepoID != "rid" || !ts[0].LastHeartbeatAt.Equal(ts[0].PromptAt) {
		t.Fatalf("turns %+v", ts)
	}
}

func TestDefaultTranscriptRoot(t *testing.T) {
	if got := DefaultTranscriptRoot("/cfg"); got != filepath.Join("/cfg", "projects") {
		t.Fatal(got)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/env-cfg")
	if got := DefaultTranscriptRoot(""); got != filepath.Join("/env-cfg", "projects") {
		t.Fatal(got)
	}
}

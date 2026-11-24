package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/builtin"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

var update = flag.Bool("update", false, "rewrite the .zst fixture from its plain copy")

var _ app.Service = (*Reader)(nil)

const fixtureHome = "../../../testdata/fixtures/codex/home"

// The fixture threads (testdata/fixtures/codex/home).
const (
	threadA      = "019a8c2e-1111-7000-8000-00000000000a" // plain session
	threadB      = "019a8c2e-1111-7000-8000-00000000000b" // aborted turn
	threadC      = "019a8c2e-1111-7000-8000-00000000000c" // cwd change mid-turn
	threadR      = "019a8c2e-1111-7000-8000-00000000000d" // resumed, older folder
	threadN      = "019a8c2e-1111-7000-8000-00000000000e" // no ordinals
	threadU      = "019a8c2e-1111-7000-8000-00000000000f" // unknown types
	threadParent = "019a8c2e-2222-7000-8000-000000000001" // parent of three helpers
)

var (
	fileA = "sessions/2026/11/16/rollout-2026-11-16T09-00-00-" + threadA + ".jsonl"
	fileR = "sessions/2026/11/10/rollout-2026-11-10T08-00-00-" + threadR + ".jsonl"
	fileZ = "../../../testdata/fixtures/codex/compressed/rollout-2026-11-16T09-00-00-" + threadA + ".jsonl.zst"
	// testNow is the day after the fixtures.
	testNow = time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
)

func openStore(t *testing.T) *store.DB {
	t.Helper()
	return openStoreWith(t, nil)
}

func openStoreWith(t *testing.T, onAppend func([]events.Envelope)) *store.DB {
	t.Helper()
	reg, err := builtin.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "tally.db"), store.Options{Projections: reg, OnAppend: onAppend, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// fakeGit is FindGit over the fixtures' made-up paths: /work/<repo>/… is
// in the repository /work/<repo> on branch main.
func fakeGit(cwd string) *spool.Git {
	rest, ok := strings.CutPrefix(filepath.ToSlash(cwd), "/work/")
	if !ok {
		return nil
	}
	repo, _, _ := strings.Cut(rest, "/")
	return &spool.Git{RepoRoot: "/work/" + repo, Branch: "main"}
}

func fakeGitInfo(_ context.Context, root string) claude.GitInfo {
	return claude.GitInfo{RemoteURL: "https://example.com/acme/" + filepath.Base(root) + ".git", UserEmail: "me@example.com", MainRoot: root}
}

// copyHome copies the fixture home into a temp dir and returns it.
func copyHome(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(fixtureHome, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(fixtureHome, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	return dst
}

func newReader(d *store.DB, home string, days int) *Reader {
	return New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(),
		Home:          func(context.Context) string { return home },
		RetentionDays: func(context.Context) int { return days },
		FindGit:       fakeGit, GitInfo: fakeGitInfo,
		Now: func() time.Time { return testNow }})
}

func pass(t *testing.T, r *Reader) Stats {
	t.Helper()
	st, err := r.Pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Errors != 0 {
		t.Fatalf("pass errors: %+v", st)
	}
	return st
}

// seen is a decoded codex.rollout_seen with its envelope.
type seen struct {
	events.CodexRolloutSeenV1
	Env events.Envelope
}

func allEvents(t *testing.T, d *store.DB) []events.Envelope {
	t.Helper()
	envs, err := d.ReadAfter(context.Background(), 0, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	return envs
}

func codexEvents(t *testing.T, d *store.DB) []seen {
	t.Helper()
	var out []seen
	for _, e := range allEvents(t, d) {
		if e.Type != events.TypeCodexRolloutSeen {
			continue
		}
		var s seen
		if err := json.Unmarshal(e.Data, &s.CodexRolloutSeenV1); err != nil {
			t.Fatal(err)
		}
		s.Env = e
		out = append(out, s)
	}
	return out
}

func ofThread(evs []seen, thread string) []seen {
	var out []seen
	for _, e := range evs {
		if e.ThreadID == thread {
			out = append(out, e)
		}
	}
	return out
}

func kinds(evs []seen) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = string(e.Kind)
	}
	return out
}

func blobText(t *testing.T, d *store.DB, id string) string {
	t.Helper()
	b, err := d.GetBlob(context.Background(), id)
	if err != nil {
		t.Fatalf("blob %s: %v", id, err)
	}
	return string(b.Bytes)
}

func ts(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// The fixture home imports into the events of docs/CODEX-PLAN.md §3.2.
func TestImportFixtures(t *testing.T) {
	d := openStore(t)
	r := newReader(d, copyHome(t), -1)
	st := pass(t, r)
	if st.Files != 10 || st.FilesRead != 10 || st.HomeFound != true || st.Threads != 10 {
		t.Fatalf("stats %+v", st)
	}
	evs := codexEvents(t, d)

	a := ofThread(evs, threadA)
	if got, want := kinds(a), []string{"session", "turn_started", "prompt", "activity", "activity", "activity", "turn_completed"}; !slices.Equal(got, want) {
		t.Fatalf("A kinds %v, want %v", got, want)
	}
	for _, e := range a {
		if e.Env.Stream != events.CodexStream(threadA) || e.Env.Source != events.SourceBackfill || e.RootThreadID != threadA ||
			e.CLIVersion != "0.169.0" || e.Originator != "codex-tui" || e.ThreadSource != "user" || !strings.HasSuffix(e.RolloutPath, filepath.Base(fileA)) {
			t.Fatalf("A event %+v", e)
		}
		if !e.Env.OccurredAt.Equal(e.At) {
			t.Fatalf("occurred_at %v, at %v", e.Env.OccurredAt, e.At)
		}
	}
	if s := a[0]; s.Cwd != "/work/acme-api" || s.RepoRoot != "/work/acme-api" || s.RepoID != model.RepoIDForRoot("/work/acme-api") ||
		s.Branch != "feature/ACME-12" || !s.At.Equal(ts("2026-11-16T15:00:00Z")) {
		t.Fatalf("session %+v", s)
	}
	if s := a[1]; s.TurnID != "turn-a1" || s.Trigger != "user" || !s.At.Equal(ts("2026-11-16T15:00:01Z")) {
		t.Fatalf("turn_started %+v", s)
	}
	if s := a[2]; s.TurnID != "turn-a1" || !s.At.Equal(ts("2026-11-16T15:00:01Z")) || blobText(t, d, s.PromptBlob) != "MARKER_PROMPT_A1 fix the flaky test" {
		t.Fatalf("prompt %+v", s)
	}
	if s := a[4]; s.Cwd != filepath.FromSlash("/work/acme-api") || s.Branch != "feature/ACME-12" || !s.At.Equal(ts("2026-11-16T15:01:00Z")) ||
		blobText(t, d, s.CommandBlob) != "/bin/zsh -lc go test ./... MARKER_COMMAND_A1" {
		t.Fatalf("command %+v", s)
	}
	if s := a[6]; !s.At.Equal(ts("2026-11-16T15:03:00Z")) || blobText(t, d, s.AssistantBlob) != "MARKER_ASSISTANT_A1 all green" {
		t.Fatalf("turn_completed %+v", s)
	}

	// The aborted turn ends at the line's timestamp.
	b := ofThread(evs, threadB)
	if last := b[len(b)-1]; last.Kind != events.CodexKindTurnAborted || last.TurnID != "turn-b1" || !last.At.Equal(ts("2026-11-16T16:04:30Z")) {
		t.Fatalf("aborted %+v", last)
	}

	// The cwd moves to the other repo mid-turn.
	c := ofThread(evs, threadC)
	if got, want := kinds(c), []string{"session", "turn_started", "prompt", "activity", "cwd", "activity", "turn_completed"}; !slices.Equal(got, want) {
		t.Fatalf("C kinds %v", got)
	}
	if cw := c[4]; cw.Cwd != "/work/acme-web" || cw.RepoRoot != "/work/acme-web" || cw.Branch != "main" || cw.TurnID != "turn-c1" || !cw.At.Equal(ts("2026-11-16T18:05:00Z")) {
		t.Fatalf("cwd %+v", cw)
	}
	if cmd := c[5]; cmd.Cwd != filepath.FromSlash("/work/acme-web/packages/client") || cmd.RepoRoot != "/work/acme-web" {
		t.Fatalf("command in the other repo %+v", cmd)
	}

	// The resumed thread's turns on both days.
	if got := kinds(ofThread(evs, threadR)); len(got) != 7 {
		t.Fatalf("R kinds %v", got)
	}

	// No ordinals: the root is the thread, times come from the lines.
	n := ofThread(evs, threadN)
	if got, want := kinds(n), []string{"session", "turn_started", "turn_completed"}; !slices.Equal(got, want) {
		t.Fatalf("N kinds %v", got)
	}
	if n[0].RootThreadID != threadN || n[0].CLIVersion != "0.40.0" || n[0].Branch != "main" || !n[2].At.Equal(ts("2026-11-16T19:32:00Z")) {
		t.Fatalf("N %+v", n)
	}

	// Unknown types are skipped; an unknown item is a heartbeat.
	u := ofThread(evs, threadU)
	if got, want := kinds(u), []string{"session", "turn_started", "activity", "turn_completed"}; !slices.Equal(got, want) {
		t.Fatalf("U kinds %v", got)
	}
	if u[0].Originator != "codex_exec" || u[3].AssistantBlob != "" {
		t.Fatalf("U %+v", u)
	}
	if st.Unknown != 2 {
		t.Fatalf("unknown %d, want 2", st.Unknown)
	}

	// One repo.discovered per repository.
	var repos []string
	for _, e := range allEvents(t, d) {
		if e.Type == events.TypeRepoDiscovered {
			var rd events.RepoDiscoveredV1
			_ = json.Unmarshal(e.Data, &rd)
			if rd.MainRoot != rd.Root {
				t.Errorf("main root = %q, want %q", rd.MainRoot, rd.Root)
			}
			repos = append(repos, rd.Root+" "+rd.RemoteURL)
		}
	}
	slices.Sort(repos)
	if want := []string{"/work/acme-api https://example.com/acme/acme-api.git", "/work/acme-web https://example.com/acme/acme-web.git"}; !slices.Equal(repos, want) {
		t.Fatalf("repos %v", repos)
	}
	tot := r.Totals()
	if tot.Events != len(evs) || tot.Repos != 2 || tot.NewestCLIVersion != "0.169.0" || tot.LastActivity == nil ||
		!tot.LastActivity.Equal(ts("2026-11-16T20:02:00Z")) || tot.Passes != 1 || !tot.Enabled {
		t.Fatalf("totals %+v (events %d)", tot, len(evs))
	}
}

func TestRolloutSourceAttendance(t *testing.T) {
	for _, tc := range []struct {
		source, originator string
		attended           bool
	}{
		{"exec", "", false},
		{"exec", "codex-tui", false},
		{"cli", "", true},
		{"vscode", "", true},
		{"", "codex_exec", false},
		{"", "", true},
	} {
		t.Run(tc.source+"/"+tc.originator, func(t *testing.T) {
			d := openStore(t)
			home := t.TempDir()
			lines := readLines(t, filepath.Join(fixtureHome, fileA))
			meta := map[string]string{"id": threadA}
			if tc.source != "" {
				meta["source"] = tc.source
			}
			if tc.originator != "" {
				meta["originator"] = tc.originator
			}
			raw, err := json.Marshal(map[string]any{"type": "session_meta", "timestamp": "2026-11-16T15:00:00Z", "payload": meta})
			if err != nil {
				t.Fatal(err)
			}
			lines[0] = string(raw)
			writeFile(t, filepath.Join(home, fileA), strings.Join(lines, "\n")+"\n")
			pass(t, newReader(d, home, -1))
			turn, err := db.New(d.ReadDB()).GetTurn(t.Context(), db.GetTurnParams{SessionID: threadA, PromptID: "turn-a1"})
			if err != nil {
				t.Fatal(err)
			}
			if (turn.Attended != 0) != tc.attended {
				t.Errorf("turn attended = %d, want %v", turn.Attended, tc.attended)
			}
		})
	}
}

// Helper threads: the replayed parent prefix is skipped, their lines go to
// the root's stream, and their turns point at the parent turn.
func TestHelperPrefixSkipped(t *testing.T) {
	d := openStore(t)
	st := pass(t, newReader(d, copyHome(t), -1))
	if st.Prefix != 15 {
		t.Fatalf("prefix lines %d, want 15", st.Prefix)
	}
	evs := codexEvents(t, d)
	for n := range 3 {
		h := fmt.Sprintf("019a8c2e-2222-7000-8000-00000000000%d", n+2)
		got := ofThread(evs, h)
		if want := []string{"session", "turn_started", "prompt", "activity", "turn_completed"}; !slices.Equal(kinds(got), want) {
			t.Fatalf("helper %d kinds %v", n, kinds(got))
		}
		for _, e := range got {
			if e.Env.Stream != events.CodexStream(threadParent) || e.RootThreadID != threadParent || e.ParentThreadID != threadParent ||
				e.ThreadSource != "subagent" || e.TurnID == "turn-p1" || strings.Contains(e.Cwd, "replayed") {
				t.Fatalf("helper event %+v", e)
			}
		}
		if s := got[1]; s.ParentTurnID != "turn-p1" || s.Trigger != "subagent" {
			t.Fatalf("helper turn %+v", s)
		}
	}
	if p := ofThread(evs, threadParent); len(p) != 8 || p[0].ParentThreadID != "" {
		t.Fatalf("parent %v", kinds(p))
	}
}

// Reading again, with or without the bookkeeping, appends nothing.
func TestIdempotentRereads(t *testing.T) {
	ctx := context.Background()
	d := openStore(t)
	home := copyHome(t)
	pass(t, newReader(d, home, -1))
	before := len(allEvents(t, d))
	blobs := countBlobs(t, d)
	st := pass(t, newReader(d, home, -1))
	if st.FilesRead != 0 || st.Events != 0 {
		t.Fatalf("second pass %+v", st)
	}
	if _, err := d.WriteDB().ExecContext(ctx, `DELETE FROM codex_offsets`); err != nil {
		t.Fatal(err)
	}
	st = pass(t, newReader(d, home, -1))
	if st.FilesRead != 10 || st.Events != 0 || st.Blobs != 0 || st.Repos != 0 {
		t.Fatalf("pass without bookkeeping %+v", st)
	}
	if len(allEvents(t, d)) != before || countBlobs(t, d) != blobs {
		t.Fatal("re-read appended events or blobs")
	}
}

func countBlobs(t *testing.T, d *store.DB) int {
	t.Helper()
	var n int
	if err := d.ReadDB().QueryRow(`SELECT COUNT(*) FROM blobs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func readLines(t *testing.T, p string) []string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, p, content string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

// The cursor follows appends (also across a restart, which replays the
// state), waits for an unterminated last line, and notices truncation and
// rewrites without appending duplicates.
func TestCursor(t *testing.T) {
	d := openStore(t)
	home := t.TempDir()
	lines := readLines(t, filepath.Join(fixtureHome, fileA))
	p := filepath.Join(home, fileA)
	writeFile(t, p, strings.Join(lines[:5], "\n")+"\n")
	r := newReader(d, home, -1)
	pass(t, r)
	if got := kinds(codexEvents(t, d)); !slices.Equal(got, []string{"session", "turn_started"}) {
		t.Fatalf("first read %v", got)
	}
	// Append two lines and half of the next one.
	half := lines[7][:len(lines[7])/2]
	appendFile(t, p, lines[5]+"\n"+lines[6]+"\n"+half)
	st := pass(t, r)
	if st.Events != 1 {
		t.Fatalf("append: %+v", st)
	}
	// The rest of the line arrives; a new reader (a restart) has no cache.
	appendFile(t, p, lines[7][len(half):]+"\n")
	r2 := newReader(d, home, -1)
	if st := pass(t, r2); st.Events != 1 {
		t.Fatalf("completed line: %+v", st)
	}
	appendFile(t, p, strings.Join(lines[8:], "\n")+"\n")
	if st := pass(t, r2); st.Events != 3 {
		t.Fatalf("rest: %+v", st)
	}
	evs := codexEvents(t, d)
	if got := kinds(evs); !slices.Equal(got, []string{"session", "turn_started", "prompt", "activity", "activity", "activity", "turn_completed"}) {
		t.Fatalf("all %v", got)
	}
	for i, e := range evs {
		want := events.SourceRollout
		if i < 2 {
			want = events.SourceBackfill
		}
		if e.Env.Source != want {
			t.Fatalf("event %d source %s", i, e.Env.Source)
		}
	}

	// Truncated to its first lines: read again from the start, nothing new.
	writeFile(t, p, strings.Join(lines[:3], "\n")+"\n")
	st = pass(t, r2)
	if st.Rewritten != 1 || st.Events != 0 {
		t.Fatalf("truncated: %+v", st)
	}
	// Rewritten with a changed start and a new last line: only the line
	// past the stored ordinal is new.
	extra := `{"timestamp":"2026-11-16T15:09:00.000Z","ordinal":20,"type":"event_msg","payload":{"type":"task_started","turn_id":"turn-a2","started_at":1794841740}}`
	changed := strings.Replace(lines[0], "15:00:00.000Z", "15:00:00.001Z", 1)
	writeFile(t, p, strings.Join(append([]string{changed}, append(lines[1:], extra)...), "\n")+"\n")
	st = pass(t, r2)
	if st.Rewritten != 1 || st.Events != 1 {
		t.Fatalf("rewritten: %+v", st)
	}
	if got := codexEvents(t, d); got[len(got)-1].TurnID != "turn-a2" {
		t.Fatalf("last %+v", got[len(got)-1])
	}
	row, err := db.New(d.ReadDB()).GetCodexOffset(context.Background(), threadA)
	if err != nil || row.LastOrdinal != 20 || row.Path != p || row.OpenTurnID != "turn-a2" {
		t.Fatalf("row %+v %v", row, err)
	}
}

// The .zst fixture is the plain session compressed. go test -update
// rewrites it.
func TestZstFixture(t *testing.T) {
	plain, err := os.ReadFile(filepath.Join(fixtureHome, fileA))
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(fileZ), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fileZ, enc.EncodeAll(plain, nil), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Open(fileZ)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := OpenZstd(f)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("decompressed fixture differs from the plain one (%v); run go test -update", err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dst, string(b))
}

// A .zst file read first imports like the plain file; Codex's compression
// rename and a move to archived_sessions/ re-import nothing; a second copy
// next to the current one is skipped.
func TestCompressionAndArchive(t *testing.T) {
	plainEvents := func() int {
		d := openStore(t)
		home := t.TempDir()
		copyFile(t, filepath.Join(fixtureHome, fileA), filepath.Join(home, fileA))
		pass(t, newReader(d, home, -1))
		return len(codexEvents(t, d))
	}()

	d := openStore(t)
	home := t.TempDir()
	zstPath := filepath.Join(home, fileA+".zst")
	copyFile(t, fileZ, zstPath)
	r := newReader(d, home, -1)
	if st := pass(t, r); st.Events != plainEvents {
		t.Fatalf("zst import %+v, want %d events", st, plainEvents)
	}

	d = openStore(t)
	home = t.TempDir()
	plain := filepath.Join(home, fileA)
	copyFile(t, filepath.Join(fixtureHome, fileA), plain)
	r = newReader(d, home, 90)
	pass(t, r)
	before := len(allEvents(t, d))
	blobs := countBlobs(t, d)

	// Both copies exist for a moment: the newer is not read yet.
	zstPath = plain + ".zst"
	copyFile(t, fileZ, zstPath)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(zstPath, old, old); err != nil {
		t.Fatal(err)
	}
	if st := pass(t, r); st.Duplicates != 1 || st.FilesRead != 0 {
		t.Fatalf("both copies: %+v", st)
	}
	// Compression finishes: the plain file goes.
	if err := os.Remove(plain); err != nil {
		t.Fatal(err)
	}
	if st := pass(t, r); st.FilesRead != 1 || st.Events != 0 {
		t.Fatalf("after compression: %+v", st)
	}
	if st := pass(t, r); st.FilesRead != 0 {
		t.Fatalf("unchanged .zst read again: %+v", st)
	}
	// Archived.
	archived := filepath.Join(home, ArchivedSessionsDir, filepath.Base(zstPath))
	if err := os.MkdirAll(filepath.Dir(archived), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(zstPath, archived); err != nil {
		t.Fatal(err)
	}
	if st := pass(t, r); st.FilesRead != 1 || st.Events != 0 {
		t.Fatalf("after archive: %+v", st)
	}
	if len(allEvents(t, d)) != before || countBlobs(t, d) != blobs {
		t.Fatal("rename or move appended events or blobs")
	}
	row, err := db.New(d.ReadDB()).GetCodexOffset(context.Background(), threadA)
	if err != nil || row.Path != archived {
		t.Fatalf("row %+v %v", row, err)
	}
}

// Lines over 1 MB are read whole; their text is capped like the spool's.
func TestLongLines(t *testing.T) {
	d := openStore(t)
	home := t.TempDir()
	thread := "019a8c2e-3333-7000-8000-000000000001"
	big := strings.Repeat("é", 1<<20) // 2 MiB
	itemLine := func(ord int, it map[string]any) string {
		b, _ := json.Marshal(map[string]any{"timestamp": "2026-11-16T21:00:05.000Z", "ordinal": ord, "type": "event_msg",
			"payload": map[string]any{"type": "item_completed", "thread_id": thread, "turn_id": "t1", "completed_at_ms": 1794862805000, "item": it}})
		return string(b)
	}
	lines := []string{
		`{"timestamp":"2026-11-16T21:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"` + thread + `","session_id":"` + thread + `","timestamp":"2026-11-16T21:00:00.000Z","cwd":"/work/acme-api","originator":"codex-tui","cli_version":"0.169.0","source":"cli","base_instructions":{"text":"` + strings.Repeat("CANARY ", 200000) + `"}}}`,
		itemLine(1, map[string]any{"type": "UserMessage", "id": "u", "content": []any{map[string]any{"type": "text", "text": big}}}),
		itemLine(2, map[string]any{"type": "CommandExecution", "id": "c", "command": []string{"sh", "-c", big}, "cwd": "file:///work/acme-api", "aggregated_output": big}),
	}
	writeFile(t, filepath.Join(home, "sessions/2026/11/16/rollout-2026-11-16T15-00-00-"+thread+".jsonl"), strings.Join(lines, "\n")+"\n")
	if len(lines[1]) < 1<<20 {
		t.Fatal("line too short")
	}
	pass(t, newReader(d, home, -1))
	evs := codexEvents(t, d)
	if got := kinds(evs); !slices.Equal(got, []string{"session", "prompt", "activity"}) {
		t.Fatalf("kinds %v", got)
	}
	prompt, cmd := blobText(t, d, evs[1].PromptBlob), blobText(t, d, evs[2].CommandBlob)
	if len(prompt) > spool.MaxPromptBytes || len(prompt) < spool.MaxPromptBytes-1 || !strings.HasPrefix(big, prompt) {
		t.Fatalf("prompt blob %d bytes", len(prompt))
	}
	if len(cmd) > spool.MaxCommandBytes || !strings.HasPrefix(cmd, "sh -c é") {
		t.Fatalf("command blob %d bytes", len(cmd))
	}
}

// Text is stored only when prompt_retention_days allows it and the line
// is inside the window.
func TestRetentionGatesBlobs(t *testing.T) {
	for _, tc := range []struct {
		days       int
		old, fresh bool // blobs for 2026-11-10 and 2026-11-16 lines
	}{{-1, true, true}, {0, false, false}, {3, false, true}, {30, true, true}} {
		t.Run(fmt.Sprint(tc.days), func(t *testing.T) {
			d := openStore(t)
			home := t.TempDir()
			copyFile(t, filepath.Join(fixtureHome, fileR), filepath.Join(home, fileR))
			pass(t, newReader(d, home, tc.days))
			for _, e := range codexEvents(t, d) {
				has := e.PromptBlob != "" || e.AssistantBlob != ""
				want := tc.fresh
				if e.At.Before(ts("2026-11-14T00:00:00Z")) {
					want = tc.old
				}
				if (e.Kind == events.CodexKindPrompt || e.Kind == events.CodexKindTurnCompleted) && has != want {
					t.Fatalf("%s at %s: blob %v, want %v", e.Kind, e.At, has, want)
				}
				if has {
					if b, err := d.GetBlob(context.Background(), firstSet(e.PromptBlob, e.AssistantBlob)); err != nil || !b.CreatedAt.Equal(e.At) {
						t.Fatalf("blob %+v %v", b, err)
					}
				}
			}
		})
	}
}

func firstSet(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Privacy canary (docs/CODEX-PLAN.md §4): marker strings planted in every
// content field of the fixtures never reach an event, and blobs hold only
// the three allowed fields' text.
func TestPrivacyCanary(t *testing.T) {
	d := openStore(t)
	home := copyHome(t)
	copyFile(t, fileZ, filepath.Join(home, ArchivedSessionsDir, "rollout-2026-11-16T09-00-00-019a8c2e-1111-7000-8000-0000000000aa.jsonl.zst"))
	pass(t, newReader(d, home, -1))
	for _, e := range allEvents(t, d) {
		raw, _ := json.Marshal(e)
		if bytes.Contains(raw, []byte("CANARY")) || bytes.Contains(raw, []byte("MARKER")) {
			t.Fatalf("content in event %s: %s", e.Type, raw)
		}
	}
	rows, err := d.ReadDB().Query(`SELECT kind, bytes FROM blobs`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	allowed := map[store.BlobKind]string{store.BlobPrompt: "MARKER_PROMPT_", store.BlobCommand: "MARKER_COMMAND_", store.BlobLastAssistantMessage: "MARKER_ASSISTANT_"}
	helper := map[store.BlobKind]string{store.BlobPrompt: "MARKER_HELPER_PROMPT_", store.BlobCommand: "MARKER_HELPER_COMMAND_", store.BlobLastAssistantMessage: "MARKER_HELPER_ASSISTANT_"}
	n := 0
	for rows.Next() {
		var kind string
		var b []byte
		if err := rows.Scan(&kind, &b); err != nil {
			t.Fatal(err)
		}
		n++
		k := store.BlobKind(kind)
		if bytes.Contains(b, []byte("CANARY")) || bytes.Contains(b, []byte("MARKER_REPLAYED")) ||
			(!bytes.Contains(b, []byte(allowed[k])) && !bytes.Contains(b, []byte(helper[k]))) || allowed[k] == "" {
			t.Fatalf("blob %s: %q", kind, b)
		}
	}
	if n == 0 {
		t.Fatal("no blobs")
	}
}

// While codex.enabled is off, a pass reads nothing.
func TestDisabled(t *testing.T) {
	d := openStore(t)
	r := New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Home: func(context.Context) string { return copyHome(t) },
		Enabled: func(context.Context) bool { return false }})
	st, err := r.Pass(context.Background())
	if err != nil || st.Enabled || st.FilesRead != 0 || len(allEvents(t, d)) != 0 || r.Totals().Enabled {
		t.Fatalf("disabled pass %+v %v", st, err)
	}
}

// The service reads a live session in today's folder through fsnotify,
// and a resumed thread in an older folder through the rescan.
func TestServiceWatchAndRescan(t *testing.T) {
	got := make(chan string, 256)
	d := openStoreWith(t, func(envs []events.Envelope) {
		for _, e := range envs {
			if e.Type == events.TypeCodexRolloutSeen {
				var s events.CodexRolloutSeenV1
				_ = json.Unmarshal(e.Data, &s)
				got <- s.ThreadID
			}
		}
	})
	home := t.TempDir()
	today := time.Now()
	todayDir := filepath.Join(home, SessionsDir, today.Format("2006"), today.Format("01"), today.Format("02"))
	if err := os.MkdirAll(todayDir, 0o700); err != nil {
		t.Fatal(err)
	}
	r := New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Home: func(context.Context) string { return home },
		FindGit: fakeGit, GitInfo: fakeGitInfo, Debounce: 50 * time.Millisecond, Interval: time.Hour})
	ctx := context.Background()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Stop(ctx) }()
	if err := r.Start(ctx); err == nil {
		t.Fatal("second Start succeeded")
	}
	wait := func(thread string) {
		t.Helper()
		timeout := time.After(10 * time.Second)
		for {
			select {
			case th := <-got:
				if th == thread {
					return
				}
			case <-timeout:
				t.Fatalf("no event for %s", thread)
			}
		}
	}
	// Wait for the first (empty) pass to have set up the watches.
	deadline := time.Now().Add(10 * time.Second)
	for r.Totals().Passes == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	live := filepath.Join(todayDir, "rollout-"+today.Format("2006-01-02T15-04-05")+"-"+threadA+".jsonl")
	copyFile(t, filepath.Join(fixtureHome, fileA), live)
	wait(threadA)
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	// Rescan: a file appears in an unwatched older folder.
	r = New(Options{Store: d, Read: d.ReadDB(), Write: d.WriteDB(), Home: func(context.Context) string { return home },
		FindGit: fakeGit, GitInfo: fakeGitInfo, Debounce: 50 * time.Millisecond, Interval: 200 * time.Millisecond})
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Stop(ctx) }()
	copyFile(t, filepath.Join(fixtureHome, fileR), filepath.Join(home, fileR))
	wait(threadR)
}

func TestParseFileName(t *testing.T) {
	for name, want := range map[string]fileKey{
		"rollout-2026-11-16T09-00-00-" + threadA + ".jsonl":                                      {Thread: threadA},
		"rollout-2026-11-16T09-00-00-" + threadA + ".jsonl.zst":                                  {Thread: threadA},
		"rollout-2026-11-16T09-00-00-" + threadA + "_019a8c2e-9999-7000-8000-000000000001.jsonl": {Thread: threadA, Rollout: "019a8c2e-9999-7000-8000-000000000001"},
	} {
		k, _, ok := parseFileName(name)
		if !ok || k != want {
			t.Errorf("%s: %+v %v", name, k, ok)
		}
	}
	for _, bad := range []string{"history.jsonl", "rollout-x.jsonl", "rollout-2026-11-16T09-00-00-" + threadA + ".json", "rollout-2026-13-16T09-00-00-x.jsonl"} {
		if _, _, ok := parseFileName(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
}

// TestRealLineTypesAreKnown: the top-level line types real 0.169.0 files
// write besides the ones the reader maps (seen in the e2e dry run on real
// sessions) are ignored, not counted as unknown;
// a type nobody has seen still is.
func TestRealLineTypesAreKnown(t *testing.T) {
	st := newFileState(fileKey{Thread: threadA})
	meta := `{"timestamp":"2026-11-16T15:00:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"` + threadA + `","session_id":"` + threadA + `","cwd":"/work/acme-api"}}`
	if _, res := st.line([]byte(meta), "x"); res != lineEmitted {
		t.Fatalf("session_meta: %v", res)
	}
	for i, typ := range []string{"token_usage_record", "inter_agent_communication_metadata", "response_item", "world_state", "compacted"} {
		line := fmt.Sprintf(`{"timestamp":"2026-11-16T15:00:01.000Z","ordinal":%d,"type":%q,"payload":{"CANARY":"x"}}`, i+1, typ)
		if _, res := st.line([]byte(line), "x"); res != lineIgnored {
			t.Errorf("%s: %v, want ignored", typ, res)
		}
	}
	if _, res := st.line([]byte(`{"timestamp":"2026-11-16T15:00:02.000Z","ordinal":9,"type":"future_line_type","payload":{}}`), "x"); res != lineUnknown {
		t.Errorf("future_line_type: %v, want unknown", res)
	}
}

func TestPathFromURI(t *testing.T) {
	if filepath.Separator != '/' {
		t.Skip("POSIX paths")
	}
	for in, want := range map[string]string{
		"file:///work/acme-api":       "/work/acme-api",
		"file:///work/with%20space":   "/work/with space",
		"/plain/path":                 "/plain/path",
		"file://otherhost/x":          "",
		"https://example.com/x":       "",
		"relative":                    "",
		"":                            "",
		"file://localhost/work/a-b_c": "/work/a-b_c",
	} {
		if got := pathFromURI(in); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.169.0", "0.40.0", 1},
		{"0.40.0", "0.169.0", -1},
		{"0.169.0", "0.169.0", 0},
		{"", "0.1.0", -1},
		{"0.1.0", "", 1},
		{"0.170.0-alpha.1", "0.169.0", 1},
		{"0.169", "0.169.1", -1},
		// A pre-release sorts before its release (semver §11).
		{"0.169.0-alpha.3", "0.169.0", -1},
		{"0.169.0", "0.169.0-alpha.3", 1},
		{"0.169.0-beta.1", "0.169.1", -1},
		{"0.169.0-alpha.3", "0.168.9", 1},
		// Between pre-releases: identifiers in order, numbers numerically,
		// a number below text, a prefix below the longer list.
		{"0.169.0-alpha.3", "0.169.0-alpha.10", -1},
		{"0.169.0-alpha", "0.169.0-alpha.1", -1},
		{"0.169.0-alpha.1", "0.169.0-beta", -1},
		{"0.169.0-1", "0.169.0-alpha", -1},
		{"0.169.0-rc.1", "0.169.0-rc.1", 0},
		// Build metadata does not count.
		{"0.169.0+build.5", "0.169.0", 0},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("%s vs %s = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestWatchDirs(t *testing.T) {
	now := time.Date(2026, 1, 1, 9, 0, 0, 0, time.Local)
	got := watchDirs("/h", now)
	for _, want := range []string{"/h/sessions", "/h/sessions/2026/01/01", "/h/sessions/2025/12/31"} {
		if !slices.Contains(got, filepath.FromSlash(want)) {
			t.Errorf("watchDirs %v lacks %s", got, want)
		}
	}
}

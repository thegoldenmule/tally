package codexe2e_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/thegoldenmule/tally/internal/app/compose/composetest"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/sources/codex"
)

// The fixture threads (testdata/fixtures/codex/README.md).
const (
	threadA = "019a8c2e-1111-7000-8000-00000000000a" // plain turn
	threadB = "019a8c2e-1111-7000-8000-00000000000b" // aborted turn
	threadC = "019a8c2e-1111-7000-8000-00000000000c" // cwd moves to acme-web mid-turn
	threadR = "019a8c2e-1111-7000-8000-00000000000d" // resumed in its 11-10 file
	threadN = "019a8c2e-1111-7000-8000-00000000000e" // no ordinals (cli 0.40.0)
	threadU = "019a8c2e-1111-7000-8000-00000000000f" // unknown types, codex_exec
	threadP = "019a8c2e-2222-7000-8000-000000000001" // parent of three helpers
)

// helpers are the helper threads of threadP; none may surface as a session.
var helpers = []string{"019a8c2e-2222-7000-8000-000000000002", "019a8c2e-2222-7000-8000-000000000003", "019a8c2e-2222-7000-8000-000000000004"}

// The fixtures' file names and folders are local times in America/Chicago
// (UTC-6 in November); their JSON times are UTC.
const zone = "America/Chicago"

var (
	day16 = model.LocalDate{Year: 2026, Month: time.November, Day: 16}
	day10 = model.LocalDate{Year: 2026, Month: time.November, Day: 10}
	// base is the daemon clock's start: 15:00 local on 11-16, after every
	// fixture line. The clock advances in real time so the reader's
	// debounce comes due.
	base = time.Date(2026, 11, 16, 21, 0, 0, 0, time.UTC)
)

// env is the daemon under test and its scratch Codex home.
type env struct {
	t    *testing.T
	d    *composetest.Daemon
	home string // <data>/codex-home-test: the IsolateClaude Codex home
	work string // holds work/acme-api (a git repo) and work/acme-web (not one)
	rw   func([]byte) []byte
	// bodies are every API response, for the privacy scan.
	bodies map[string][]byte
}

// TestCodexEndToEnd runs the composed daemon on a scratch copy of the
// Codex fixtures and checks, through GET /api/days, /api/live and the
// store, that the reader, the projectors, the engine and the API agree
// with what the files say (docs/CODEX-PLAN.md §3, §4, §6):
//
//   - every user turn is a codex block in lanes.agents, on the repo or
//     dir: lane of its cwd, from its prompt to its task_complete or
//     turn_aborted, to the second;
//   - helper threads add no turn, no session and no time;
//   - the resumed thread, a .zst copy, the compression rename and the move
//     to archived_sessions/ add no event and change no day;
//   - a line appended to a live file reaches the day and Live through the
//     watcher, without a rescan; an unterminated line waits;
//   - no marker text of the fixtures reaches an API response or any table
//     but blobs, and blobs hold only the three allowed fields.
func TestCodexEndToEnd(t *testing.T) {
	e := setup(t)
	ctx := context.Background()

	// --- The first import: every fixture turn, exact times, lane keys.
	if _, err := e.d.Wired.Codex.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(filepath.Join(e.work, "work", "acme-api"))
	if err != nil {
		t.Fatal(err)
	}
	repo := model.RepoIDForRoot(root)
	web := model.DirKey(filepath.Join(e.work, "work", "acme-web"))
	client := model.DirKey(filepath.Join(e.work, "work", "acme-web", "packages", "client"))
	// With lead_in and tail_after_stop 0, a turn block is the turn: its
	// UserMessage started_at_ms to task_complete.completed_at, or to the
	// turn_aborted line. 000e (no UserMessage) starts at task_started.
	want16 := []string{
		repo + " " + threadA + " turn-a1 15:00:01 15:03:00 feature/ACME-12",
		repo + " " + threadB + " turn-b1 16:00:01 16:04:30 main", // aborted
		repo + " " + threadP + " turn-p1 17:00:01 17:07:00 main", // three helpers
		repo + " " + threadC + " turn-c1 18:00:01 18:05:00 main",
		web + " " + threadC + " turn-c1 18:05:00 18:06:00 ",      // turn_context cwd
		client + " " + threadC + " turn-c1 18:06:00 18:07:00 ",   // command cwd
		repo + " " + threadR + " turn-r2 19:00:01 19:04:00 main", // resumed on 11-16
		repo + " " + threadN + " turn-n1 19:30:01 19:32:00 main", // no ordinals
		repo + " " + threadU + " turn-u1 20:00:01 20:02:00 main", // codex exec
	}
	want10 := []string{repo + " " + threadR + " turn-r1 14:00:01 14:05:00 main"}
	dm16 := e.waitTurns(day16, want16)
	e.waitTurns(day10, want10)

	// Lanes: acme-api is a repo lane with its root; acme-web is not a repo,
	// so its cwds are dir: lanes. Nothing from a helper's replayed prefix
	// (its turn_context in /work/replayed-cwd) makes a lane.
	var keys []string
	for _, l := range dm16.Lanes.Agents {
		keys = append(keys, l.Key)
		if strings.Contains(l.Key, "replayed-cwd") {
			t.Errorf("a helper's replayed prefix made lane %s", l.Key)
		}
		if l.Key == repo && (l.Label != "acme-api" || l.RepoRoot != root) {
			t.Errorf("repo lane %+v", l)
		}
	}
	if want := []string{repo, web, client}; !sameSet(keys, want) {
		t.Errorf("lane keys %v, want %v", keys, want)
	}

	// Helpers: one turn and one attention span for the parent, 17:00:01 to
	// 17:07:00 (419 s), whatever the helpers did in between; no helper id
	// anywhere.
	var parentTurns int
	var parentAttention time.Duration
	for _, l := range dm16.Lanes.Agents {
		for _, b := range l.Blocks {
			if b.SessionID != threadP {
				continue
			}
			switch b.Kind {
			case model.ActivityTurn:
				parentTurns++
			case model.ActivityAttention:
				parentAttention += b.End.Sub(b.Start)
			}
		}
	}
	if parentTurns != 1 || parentAttention != 419*time.Second {
		t.Errorf("parent thread: %d turn blocks, %s attention; want 1 and 6m59s", parentTurns, parentAttention)
	}

	// Live: the seven root sessions, agent codex; exec is unattended.
	live := e.live()
	var ids []string
	for _, s := range live.Sessions {
		ids = append(ids, s.SessionID)
		if s.Agent != model.AgentCodex {
			t.Errorf("live session %s agent %q", s.SessionID, s.Agent)
		}
		switch s.SessionID {
		case threadU:
			if s.Attended || s.Surface != "codex_exec" {
				t.Errorf("exec session %+v", s)
			}
		case threadC:
			// Its turn ended: the thread's cwd (its turn_context), which
			// the turn end carries, not its last command's subdirectory.
			if s.Cwd != filepath.Join(e.work, "work", "acme-web") || s.RepoID != "" {
				t.Errorf("session C %+v", s)
			}
		default:
			if !s.Attended || s.RepoName != "acme-api" {
				t.Errorf("session %+v", s)
			}
		}
	}
	if want := []string{threadA, threadB, threadC, threadR, threadN, threadU, threadP}; !sameSet(ids, want) {
		t.Errorf("live sessions %v, want %v", ids, want)
	}
	e.noHelperIDs()

	// --- Re-reads, compression and archiving add nothing.
	n0 := e.codexEvents()
	agents16 := e.marshal(dm16.Lanes.Agents)
	nameA := "rollout-2026-11-16T09-00-00-" + threadA + ".jsonl"
	plainA := filepath.Join(e.home, "sessions", "2026", "11", "16", nameA)
	zstA := plainA + ".zst"
	// The fixture .zst is the plain fixture compressed; map its paths like
	// the plain copy's and compress it again.
	fixtures := filepath.Join(repoRoot(t), "testdata", "fixtures", "codex")
	fixtureZst := unzstd(t, filepath.Join(fixtures, "compressed", nameA+".zst"))
	fixturePlain, err := os.ReadFile(filepath.Join(fixtures, "home", "sessions", "2026", "11", "16", nameA))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fixtureZst, fixturePlain) {
		t.Fatal("the .zst fixture is not the plain fixture compressed")
	}
	steps := []struct {
		name string
		do   func() error
	}{
		{"second pass", func() error { return nil }},
		{".zst beside the plain file", func() error { return os.WriteFile(zstA, zstdBytes(t, e.rw(fixtureZst)), 0o644) }},
		{"plain file removed", func() error { return os.Remove(plainA) }},
		{".zst moved to archived_sessions", func() error {
			dir := filepath.Join(e.home, "archived_sessions", "2026", "11", "16")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			return os.Rename(zstA, filepath.Join(dir, nameA+".zst"))
		}},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if _, err := e.d.Wired.Codex.Pass(ctx); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if n := e.codexEvents(); n != n0 {
			t.Errorf("%s: %d codex events, want %d", s.name, n, n0)
		}
		if got := e.marshal(e.waitTurns(day16, want16).Lanes.Agents); !bytes.Equal(got, agents16) {
			t.Errorf("%s: the day's agent lanes changed", s.name)
		}
	}
	if tot := e.d.Wired.Codex.Totals(); tot.Errors != 0 || tot.Skipped != 0 || tot.Malformed != 0 || tot.Unknown != 2 {
		t.Errorf("reader totals %+v; want no errors, and the two unknown types of 000f", tot)
	}

	// --- A resumed thread appends to its old file, outside the watched
	// folders: the rescan reads the new turn, and nothing before it again.
	resumed := filepath.Join(e.home, "sessions", "2026", "11", "10", "rollout-2026-11-10T08-00-00-"+threadR+".jsonl")
	turnR3 := e.turnLines(threadR, "turn-r3", 9, time.Date(2026, 11, 16, 20, 45, 0, 0, time.UTC), "R3")
	e.appendFile(resumed, strings.Join(turnR3, ""))
	if _, err := e.d.Wired.Codex.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	want16 = append(want16, repo+" "+threadR+" turn-r3 20:45:02 20:55:00 main")
	e.waitTurns(day16, want16)
	e.waitTurns(day10, want10)
	// One event per line but the turn_context, whose cwd is unchanged.
	if n, want := e.codexEvents(), n0+len(turnR3)-1; n != want {
		t.Errorf("after the resumed turn: %d codex events, want %d", n, want)
	}

	// --- Live: a turn appended to a file in today's folder reaches the day
	// and Live through fsnotify (no Pass here; the rescan is minutes off).
	// Its last line is written without its newline first, as a write in
	// progress: the turn shows as open until the line is complete.
	liveB := filepath.Join(e.home, "sessions", "2026", "11", "16", "rollout-2026-11-16T10-00-00-"+threadB+".jsonl")
	start := time.Date(2026, 11, 16, 20, 30, 0, 0, time.UTC)
	turnB2 := e.turnLines(threadB, "turn-b2", 6, start, "LIVE")
	last := turnB2[len(turnB2)-1]
	e.appendFile(liveB, strings.Join(turnB2[:len(turnB2)-1], "")+strings.TrimSuffix(last, "\n"))
	open := e.waitDay(day16, "the live turn, open", func(dm model.DayModel) bool {
		b, ok := findTurn(dm, threadB, "turn-b2")
		return ok && b.Start.Equal(start.Add(2*time.Second)) && !b.End.Equal(start.Add(10*time.Minute))
	})
	if b, _ := findTurn(open, threadB, "turn-b2"); b.Agent != model.AgentCodex {
		t.Errorf("live block %+v", b)
	}
	if s, ok := liveSession(e.live(), threadB); !ok || s.CurrentTurn == nil || s.CurrentTurn.PromptID != "turn-b2" || s.LastHookEvent != string(events.CodexKindActivity) {
		t.Errorf("live session B while its turn runs: %+v %+v", s, s.CurrentTurn)
	}
	e.appendFile(liveB, "\n")
	want16 = append(want16, repo+" "+threadB+" turn-b2 20:30:02 20:40:00 main")
	e.waitTurns(day16, want16)
	if s, ok := liveSession(e.live(), threadB); !ok || s.CurrentTurn != nil || s.LastHookEvent != string(events.CodexKindTurnCompleted) {
		t.Errorf("live session B after its turn: %+v", s)
	}
	if n, want := e.codexEvents(), n0+len(turnR3)-1+len(turnB2)-1; n != want {
		t.Errorf("after the live turn: %d codex events, want %d", n, want)
	}

	// --- Privacy.
	e.privacy()
}

// setup stages the fixture home into a fresh data dir, with /work mapped
// into a temp dir where acme-api is a git repository, starts the daemon
// and sets the zone, and no lead-in or tail so blocks are the turns.
func setup(t *testing.T) *env {
	t.Helper()
	work := t.TempDir()
	for _, d := range []string{filepath.Join("work", "acme-api", ".git"), filepath.Join("work", "acme-web", "packages", "client")} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "work", "acme-api", ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := runtime.NewPaths(t.TempDir(), "")
	e := &env{t: t, home: filepath.Join(p.DataDir, "codex-home-test"), work: work, rw: rewriter(work), bodies: map[string][]byte{}}
	copyTree(t, filepath.Join(repoRoot(t), "testdata", "fixtures", "codex", "home"), e.home, e.rw)
	started := time.Now()
	e.d = composetest.Start(t, p, func() time.Time { return base.Add(time.Since(started)) })
	if err := e.d.Client.DoJSON(context.Background(), http.MethodPut, "/api/settings",
		map[string]any{"timezone": zone, "lead_in": "0s", "tail_after_stop": "0s"}, nil); err != nil {
		t.Fatal(err)
	}
	return e
}

// turnLines are the lines of one more user turn of thread, from ordinal
// first on, starting at start: turn_context, task_started at +1 s, a
// UserMessage from +2 s, a command ending at +3 min, task_complete at
// +10 min. Its text fields carry MARKER_*_<tag>, and a field the reader
// must not read carries a CANARY.
func (e *env) turnLines(thread, turn string, first int, start time.Time, tag string) []string {
	cwd := filepath.ToSlash(filepath.Join(e.work, "work", "acme-api"))
	uri := "file://" + cwd
	if !strings.HasPrefix(cwd, "/") {
		uri = "file:///" + cwd
	}
	ts := func(d time.Duration) string { return start.Add(d).UTC().Format("2006-01-02T15:04:05.000Z") }
	ms := func(d time.Duration) int64 { return start.Add(d).UnixMilli() }
	s := func(d time.Duration) int64 { return start.Add(d).Unix() }
	lines := []any{
		map[string]any{"timestamp": ts(0), "ordinal": first, "type": "turn_context", "payload": map[string]any{"turn_id": turn, "cwd": filepath.FromSlash(cwd)}},
		map[string]any{"timestamp": ts(time.Second), "ordinal": first + 1, "type": "event_msg", "payload": map[string]any{
			"type": "task_started", "turn_id": turn, "started_at": s(time.Second),
			"turn_attribution": map[string]any{"turn_id": turn, "turn_trigger": "user", "parent_turn_id": nil}}},
		map[string]any{"timestamp": ts(3 * time.Second), "ordinal": first + 2, "type": "event_msg", "payload": map[string]any{
			"type": "item_completed", "thread_id": thread, "turn_id": turn, "started_at_ms": ms(2 * time.Second), "completed_at_ms": ms(3 * time.Second),
			"item": map[string]any{"type": "UserMessage", "content": []any{map[string]any{"type": "text", "text": "MARKER_PROMPT_" + tag}}}}},
		map[string]any{"timestamp": ts(3 * time.Minute), "ordinal": first + 3, "type": "event_msg", "payload": map[string]any{
			"type": "item_completed", "thread_id": thread, "turn_id": turn, "started_at_ms": ms(2 * time.Minute), "completed_at_ms": ms(3 * time.Minute),
			"item": map[string]any{"type": "CommandExecution", "command": []string{"make", "MARKER_COMMAND_" + tag}, "cwd": uri,
				"aggregated_output": "CANARY_AGGREGATED_OUTPUT_" + tag}}},
		map[string]any{"timestamp": ts(10 * time.Minute), "ordinal": first + 4, "type": "event_msg", "payload": map[string]any{
			"type": "task_complete", "turn_id": turn, "last_agent_message": "MARKER_ASSISTANT_" + tag,
			"started_at": s(time.Second), "completed_at": s(10 * time.Minute)}},
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			e.t.Fatal(err)
		}
		out[i] = string(b) + "\n"
	}
	return out
}

func (e *env) appendFile(path, s string) {
	e.t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		e.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		e.t.Fatal(err)
	}
}

// get is GET path with the daemon's token; the body is kept for the
// privacy scan.
func (e *env) get(path string) []byte {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.d.Client.BaseURL()+path, nil)
	req.Header.Set("Authorization", "Bearer "+e.d.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", path, resp.StatusCode, b)
	}
	e.bodies[path] = b
	return b
}

func (e *env) day(date model.LocalDate) model.DayModel {
	e.t.Helper()
	var dm model.DayModel
	if err := json.Unmarshal(e.get("/api/days/"+date.String()), &dm); err != nil {
		e.t.Fatal(err)
	}
	return dm
}

func (e *env) live() model.LiveModel {
	e.t.Helper()
	var lm model.LiveModel
	if err := json.Unmarshal(e.get("/api/live"), &lm); err != nil {
		e.t.Fatal(err)
	}
	return lm
}

// waitDay polls the day until ok (15 s at most).
func (e *env) waitDay(date model.LocalDate, what string, ok func(model.DayModel) bool) model.DayModel {
	e.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		dm := e.day(date)
		if ok(dm) {
			return dm
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("%s %s: not reached; turn blocks %v", date, what, turnBlocks(dm))
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitTurns waits until the day's turn blocks are want (any order), all
// of them codex.
func (e *env) waitTurns(date model.LocalDate, want []string) model.DayModel {
	e.t.Helper()
	return e.waitDay(date, fmt.Sprintf("turn blocks %v", want), func(dm model.DayModel) bool {
		return sameSet(turnBlocks(dm), want) && allCodex(dm)
	})
}

// turnBlocks are a day's turn blocks as "lane session prompt start end
// branch", times in UTC.
func turnBlocks(dm model.DayModel) []string {
	var out []string
	for _, l := range dm.Lanes.Agents {
		for _, b := range l.Blocks {
			if b.Kind == model.ActivityTurn {
				out = append(out, fmt.Sprintf("%s %s %s %s %s %s", l.Key, b.SessionID, b.PromptID,
					b.Start.UTC().Format(time.TimeOnly), b.End.UTC().Format(time.TimeOnly), b.Branch))
			}
		}
	}
	return out
}

func allCodex(dm model.DayModel) bool {
	for _, l := range dm.Lanes.Agents {
		for _, b := range l.Blocks {
			if b.Agent != model.AgentCodex {
				return false
			}
		}
	}
	return true
}

func findTurn(dm model.DayModel, session, prompt string) (model.ActivityBlock, bool) {
	for _, l := range dm.Lanes.Agents {
		for _, b := range l.Blocks {
			if b.Kind == model.ActivityTurn && b.SessionID == session && b.PromptID == prompt {
				return b, true
			}
		}
	}
	return model.ActivityBlock{}, false
}

func liveSession(lm model.LiveModel, id string) (model.LiveSession, bool) {
	for _, s := range lm.Sessions {
		if s.SessionID == id {
			return s, true
		}
	}
	return model.LiveSession{}, false
}

// noHelperIDs: no helper thread id in a day or Live response so far.
func (e *env) noHelperIDs() {
	e.t.Helper()
	for path, b := range e.bodies {
		for _, h := range helpers {
			if bytes.Contains(b, []byte(h)) {
				e.t.Errorf("helper thread %s in GET %s", h, path)
			}
		}
	}
}

// codexEvents is the number of codex.rollout_seen events in the log.
func (e *env) codexEvents() int {
	e.t.Helper()
	var n int
	if err := e.d.Wired.Store.ReadDB().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM events WHERE type = ?`, events.TypeCodexRolloutSeen).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) marshal(v any) []byte {
	e.t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// markerRE finds the fixtures' marker strings.
var markerRE = regexp.MustCompile(`(MARKER|CANARY)_[A-Z0-9_]*`)

// allowedInBlob are the marker prefixes a blob of each kind may hold: the
// prompt, the command and the last assistant message (docs/CODEX-PLAN.md
// §3.3), of root and helper threads.
var allowedInBlob = map[string][]string{
	"prompt":                 {"MARKER_PROMPT_", "MARKER_HELPER_PROMPT_"},
	"command":                {"MARKER_COMMAND_", "MARKER_HELPER_COMMAND_"},
	"last_assistant_message": {"MARKER_ASSISTANT_", "MARKER_HELPER_ASSISTANT_"},
}

// allowedMarker reports whether m is a marker some blob kind may hold.
func allowedMarker(m []byte) bool {
	for _, ps := range allowedInBlob {
		for _, p := range ps {
			if bytes.HasPrefix(m, []byte(p)) {
				return true
			}
		}
	}
	return false
}

// privacy scans API responses and every table for marker text (plan §4):
// none outside blobs; in blobs, only the allowed markers of their kind, and
// every allowed marker of the fixtures and the appended turns is stored.
func (e *env) privacy() {
	t := e.t
	t.Helper()
	// More responses: the week, repos, diagnostics and the whole event log.
	e.get("/api/weeks/2026-W47")
	e.get("/api/repos")
	e.get("/control/diagnostics")
	for after := int64(0); ; {
		var page struct {
			Events []struct {
				Seq int64 `json:"seq"`
			} `json:"events"`
		}
		path := fmt.Sprintf("/api/events?after_seq=%d&limit=1000", after)
		if err := json.Unmarshal(e.get(path), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Events) == 0 {
			break
		}
		after = page.Events[len(page.Events)-1].Seq
	}
	if len(e.bodies) < 8 {
		t.Fatalf("only %d responses scanned", len(e.bodies))
	}
	for path, b := range e.bodies {
		if m := markerRE.Find(b); m != nil {
			t.Errorf("GET %s serves %s", path, m)
		}
	}

	ctx := context.Background()
	q := e.d.Wired.Store.ReadDB()
	rows, err := q.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	_ = rows.Close()
	if !slices.Contains(tables, "events") || !slices.Contains(tables, "blobs") {
		t.Fatalf("tables %v", tables)
	}
	for _, table := range tables {
		if table != "blobs" {
			scanTable(t, q, table)
		}
	}

	stored := map[string]bool{}
	rows, err = q.QueryContext(ctx, `SELECT kind, bytes FROM blobs`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var kind string
		var b []byte
		if err := rows.Scan(&kind, &b); err != nil {
			t.Fatal(err)
		}
		ms := markerRE.FindAll(b, -1)
		if len(ms) == 0 {
			t.Errorf("a %s blob without a marker", kind)
		}
		for _, m := range ms {
			ok := false
			for _, p := range allowedInBlob[kind] {
				ok = ok || bytes.HasPrefix(m, []byte(p))
			}
			if !ok {
				t.Errorf("a %s blob holds %s", kind, m)
			}
			stored[string(m)] = true
		}
	}
	_ = rows.Close()
	// Every allowed marker of the files is stored: the three fields of
	// every user and helper turn (000e's legacy prompt is not mapped).
	want := map[string]bool{}
	for _, tag := range []string{"R3", "LIVE"} {
		for _, k := range []string{"PROMPT", "COMMAND", "ASSISTANT"} {
			want["MARKER_"+k+"_"+tag] = true
		}
	}
	err = filepath.WalkDir(filepath.Join(repoRoot(t), "testdata", "fixtures", "codex", "home"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		for _, m := range markerRE.FindAll(b, -1) {
			if allowedMarker(m) {
				want[string(m)] = true
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for m := range want {
		if !stored[m] {
			t.Errorf("%s is not stored in a blob", m)
		}
	}
	for m := range stored {
		if !want[m] {
			t.Errorf("unexpected blob text %s", m)
		}
	}
}

// scanTable fails the test when any column of any row of table holds a
// marker.
func scanTable(t *testing.T, q *sql.DB, table string) {
	t.Helper()
	rows, err := q.QueryContext(context.Background(), `SELECT * FROM "`+table+`"`)
	if err != nil {
		t.Fatalf("%s: %v", table, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	vals := make([]sql.RawBytes, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		for i, v := range vals {
			if m := markerRE.Find(v); m != nil {
				t.Errorf("table %s column %s holds %s", table, cols[i], m)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s: %v", table, err)
	}
}

func sameSet(got, want []string) bool {
	g, w := slices.Clone(got), slices.Clone(want)
	slices.Sort(g)
	slices.Sort(w)
	return slices.Equal(g, w)
}

// repoRoot is the module root, from this package's directory.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "..", "..", "..")
}

// rewriter maps the fixtures' /work/ paths, plain and as file: URIs, into
// dir.
func rewriter(dir string) func([]byte) []byte {
	slash := filepath.ToSlash(dir)
	uri := "file://" + slash
	if !strings.HasPrefix(slash, "/") {
		uri = "file:///" + slash // C:/… on Windows
	}
	return func(b []byte) []byte {
		const ph = "\x00URI\x00"
		b = bytes.ReplaceAll(b, []byte("file:///work/"), []byte(ph))
		b = bytes.ReplaceAll(b, []byte("/work/"), []byte(slash+"/work/"))
		return bytes.ReplaceAll(b, []byte(ph), []byte(uri+"/work/"))
	}
}

// copyTree copies the tree src into dst through rw.
func copyTree(t *testing.T, src, dst string, rw func([]byte) []byte) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, rw(b), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func zstdBytes(t *testing.T, plain []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func unzstd(t *testing.T, path string) []byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := codex.OpenZstd(f)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

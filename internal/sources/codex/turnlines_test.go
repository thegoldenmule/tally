package codex

import (
	"strconv"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Turn starts and ends carry the thread's current cwd and its repository,
// so a live turn end can nudge the git scanner (internal/sources/git).
func TestTurnLinesCarryRepo(t *testing.T) {
	d := openStore(t)
	pass(t, newReader(d, copyHome(t), -1))
	evs := codexEvents(t, d)
	api, web := model.RepoIDForRoot("/work/acme-api"), model.RepoIDForRoot("/work/acme-web")
	for _, c := range []struct {
		thread string
		kind   events.CodexRolloutKind
		cwd    string
		repoID string
	}{
		{threadA, events.CodexKindTurnStarted, "/work/acme-api", api},
		{threadA, events.CodexKindTurnCompleted, "/work/acme-api", api},
		{threadB, events.CodexKindTurnAborted, "/work/acme-api", api},
		{threadC, events.CodexKindTurnCompleted, "/work/acme-web", web}, // after its cwd moved
		{threadN, events.CodexKindTurnCompleted, "/work/acme-api", api}, // no ordinals, no git block
	} {
		found := false
		for _, e := range ofThread(evs, c.thread) {
			if e.Kind != c.kind {
				continue
			}
			found = true
			if e.Cwd != c.cwd || e.RepoID != c.repoID || e.RepoRoot == "" {
				t.Fatalf("%s %s: cwd %q repo %q root %q", c.thread, c.kind, e.Cwd, e.RepoID, e.RepoRoot)
			}
		}
		if !found {
			t.Fatalf("%s: no %s", c.thread, c.kind)
		}
	}
	// History in the session's cwd keeps session_meta's branch.
	for _, e := range ofThread(evs, threadA) {
		if e.Kind == events.CodexKindTurnCompleted && e.Branch != "feature/ACME-12" {
			t.Fatalf("backfilled turn end branch %q", e.Branch)
		}
	}
}

// A turn's start and end take the line's millisecond timestamp when it is
// in the started_at / completed_at second, else that second.
func TestTurnTimesKeepMilliseconds(t *testing.T) {
	st := newFileState(fileKey{Thread: "t"})
	line := func(raw string) events.CodexRolloutSeenV1 {
		t.Helper()
		out, res := st.line([]byte(raw), "/x.jsonl")
		if res != lineEmitted {
			t.Fatalf("line %s: %v", raw, res)
		}
		return out.Ev
	}
	sec := strconv.FormatInt(ts("2026-11-16T15:00:01Z").Unix(), 10)
	s := line(`{"timestamp":"2026-11-16T15:00:01.250Z","ordinal":1,"type":"event_msg","payload":{"type":"task_started","turn_id":"t1","started_at":` + sec + `}}`)
	c := line(`{"timestamp":"2026-11-16T15:00:01.900Z","ordinal":2,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","completed_at":` + sec + `}}`)
	if !s.At.Equal(ts("2026-11-16T15:00:01.25Z")) || !c.At.Equal(ts("2026-11-16T15:00:01.9Z")) {
		t.Fatalf("same second: start %v end %v", s.At, c.At)
	}
	// A line written in a later second keeps the payload's second.
	c = line(`{"timestamp":"2026-11-16T15:00:03.100Z","ordinal":3,"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","completed_at":` + sec + `}}`)
	if !c.At.Equal(ts("2026-11-16T15:00:01Z")) {
		t.Fatalf("other second: end %v", c.At)
	}
}

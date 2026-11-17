package sessions

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

// A Codex session is its root thread: helper lines touch it too, the root
// session line gives the surface and attended, and it never ends.
func TestCodexSessions(t *testing.T) {
	h := projtest.New(t, New())
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	line := func(kind events.CodexRolloutKind, at time.Time, set func(*events.CodexRolloutSeenV1)) events.Draft {
		v := events.CodexRolloutSeenV1{Kind: kind, ThreadID: "root", RootThreadID: "root", At: at, RolloutPath: "/x.jsonl"}
		if set != nil {
			set(&v)
		}
		// OccurredAt differs from At on purpose: the projector uses At.
		d, err := events.NewDraft(events.CodexStream("root"), v, events.Meta{Source: events.SourceRollout, OccurredAt: t0.Add(24 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	helper := func(v *events.CodexRolloutSeenV1) {
		v.ThreadID, v.ParentThreadID, v.ThreadSource, v.Originator, v.Cwd = "h", "root", "subagent", "codex_exec", "/elsewhere"
	}
	h.Append(
		line(events.CodexKindActivity, t0.Add(time.Hour), helper), // a helper line first
		line(events.CodexKindSession, t0, func(v *events.CodexRolloutSeenV1) { v.Cwd, v.Originator = "/src/api", "codex-tui" }),
		line(events.CodexKindSession, t0.Add(30*time.Minute), helper),
		line(events.CodexKindTurnCompleted, t0.Add(2*time.Hour), nil),
	)
	got, err := SeenSince(context.Background(), h.DB, t0)
	if err != nil || len(got) != 1 {
		t.Fatalf("sessions %+v %v", got, err)
	}
	s := got[0]
	if s.SessionID != "root" || s.Agent != model.AgentCodex || !s.StartedAt.Equal(t0) || !s.LastSeenAt.Equal(t0.Add(2*time.Hour)) ||
		s.EndedAt != nil || s.Surface != "codex-tui" || s.Attended == nil || !*s.Attended || s.FirstCwd != "/src/api" ||
		s.TranscriptPath != "" {
		t.Fatalf("session %+v", s)
	}
	h.Append(line(events.CodexKindSession, t0.Add(-time.Minute), func(v *events.CodexRolloutSeenV1) { v.Originator = "codex_exec" }))
	got, _ = SeenSince(context.Background(), h.DB, t0.Add(-time.Hour))
	if got[0].Attended == nil || *got[0].Attended || !got[0].StartedAt.Equal(t0.Add(-time.Minute)) {
		t.Fatalf("exec session %+v", got[0])
	}
}

func TestSessions(t *testing.T) {
	h := projtest.New(t, New())
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	yes := true
	hook := func(ev string, at time.Time, extra func(*events.ClaudeHookV1)) events.Draft {
		v := events.ClaudeHookV1{HookEvent: ev, SessionID: "s1", Cwd: "/src/api", Entrypoint: "cli", PluginVersion: "0.3.0", Attended: &yes}
		if extra != nil {
			extra(&v)
		}
		d, err := events.NewDraft(events.SessionStream("s1"), v, events.Meta{Source: events.SourceHook, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h.Append(
		hook("SessionStart", t0, nil),
		hook("UserPromptSubmit", t0.Add(time.Minute), func(v *events.ClaudeHookV1) { v.PluginVersion = "0.4.0" }),
		hook("SessionEnd", t0.Add(time.Hour), func(v *events.ClaudeHookV1) { v.Reason, v.PluginVersion = "other", "" }),
	)
	got, err := SeenSince(context.Background(), h.DB, t0)
	if err != nil || len(got) != 1 {
		t.Fatalf("sessions %+v %v", got, err)
	}
	s := got[0]
	if !s.StartedAt.Equal(t0) || s.EndedAt == nil || !s.EndedAt.Equal(t0.Add(time.Hour)) || s.EndReason != "other" ||
		s.Surface != "cli" || s.Attended == nil || !*s.Attended || s.FirstCwd != "/src/api" || s.PluginVersionLast != "0.4.0" {
		t.Fatalf("session %+v", s)
	}
	// Resume clears the end.
	h.Append(hook("SessionStart", t0.Add(2*time.Hour), func(v *events.ClaudeHookV1) { v.Source = "resume" }))
	got, _ = SeenSince(context.Background(), h.DB, t0)
	if got[0].EndedAt != nil || !got[0].LastSeenAt.Equal(t0.Add(2*time.Hour)) {
		t.Fatalf("resumed %+v", got[0])
	}
	if got, _ := SeenSince(context.Background(), h.DB, t0.Add(3*time.Hour)); len(got) != 0 {
		t.Fatal("since filter")
	}
}

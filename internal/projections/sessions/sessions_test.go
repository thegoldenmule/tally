package sessions

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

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

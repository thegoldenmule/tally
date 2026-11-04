package turns

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

func TestTurnFacts(t *testing.T) {
	h := projtest.New(t, New())
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	n := 0
	hook := func(ev, prompt string, set func(*events.ClaudeHookV1)) events.Draft {
		n++
		v := events.ClaudeHookV1{HookEvent: ev, SessionID: "s", PromptID: prompt, Cwd: "/r"}
		if set != nil {
			set(&v)
		}
		d, err := events.NewDraft(events.SessionStream("s"), v, events.Meta{Source: events.SourceHook, OccurredAt: t0.Add(time.Duration(n) * time.Minute)})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h.Append(
		hook("UserPromptSubmit", "p1", nil), // 1
		hook("PostToolUse", "p1", func(v *events.ClaudeHookV1) { v.FilePaths = []string{"/r/b.go", "/r/a.go"} }), // 2
		hook("SubagentStart", "p1", func(v *events.ClaudeHookV1) { v.Cwd = "/r/sub"; v.AgentType = "Explore" }),  // 3
		hook("SubagentStop", "p1", nil),     // 4: internal agent, ignored
		hook("PostToolUse", "p2", nil),      // 5: no such turn
		hook("StopFailure", "p1", nil),      // 6
		hook("PostToolUse", "p1", nil),      // 7: after the end, ignored
		hook("Stop", "p1", nil),             // 8: already ended
		hook("UserPromptSubmit", "p1", nil), // 9: repeated id, ignored
		hook("UserPromptSubmit", "", nil),   // 10: no prompt id
		hook("Notification", "", func(v *events.ClaudeHookV1) { v.NotificationType = "auth_success" }), // not an interaction
	)
	got, err := List(context.Background(), h.DB, t0, t0.Add(time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("turns %+v %v", got, err)
	}
	p1 := got[0]
	if p1.PromptID != "p1" || p1.EndKind != model.TurnEndStopFailure || p1.EndedAt == nil || !p1.EndedAt.Equal(t0.Add(6*time.Minute)) ||
		!p1.LastHeartbeatAt.Equal(t0.Add(3*time.Minute)) || p1.ToolCount != 1 || p1.SubagentCount != 1 ||
		len(p1.FilePaths) != 2 || p1.FilePaths[0] != "/r/a.go" || len(p1.Segments) != 2 || p1.Segments[1].Cwd != "/r/sub" {
		t.Fatalf("p1 %+v", p1)
	}
	if got[1].PromptID == "" || got[1].EndedAt != nil {
		t.Fatalf("prompt without id %+v", got[1])
	}
	inter, err := Interactions(context.Background(), h.DB, t0, t0.Add(time.Hour))
	if err != nil || len(inter) != 3 {
		t.Fatalf("interactions %+v %v", inter, err)
	}
}

package engine

import (
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

// agentInputs is one attended turn with a Stop in a repo, plus its prompt
// interaction, both from agent a.
func agentInputs(a model.Agent) model.Inputs {
	stop := at("15:20:00")
	seg := model.TurnSegment{At: at("15:00:00"), Cwd: "/src/api", RepoID: "r1", RepoRoot: "/src/api", Branch: "main"}
	return model.Inputs{
		Turns: []model.Turn{{SessionID: "s", PromptID: "p", PromptAt: at("15:00:00"), EndedAt: &stop,
			EndKind: model.TurnEndStop, LastHeartbeatAt: at("15:15:00"), Attended: true,
			Segments: []model.TurnSegment{seg}, FilePaths: []string{}, Source: model.TurnSourceHook, Agent: a}},
		Interactions: []model.Interaction{{SessionID: "s", At: at("15:00:00"), Kind: model.InteractionPrompt,
			PromptID: "p", Cwd: "/src/api", RepoID: "r1", Agent: a}},
	}
}

// TestEmptyAgentIsClaude: an input without an agent is claude everywhere
// (CCR CODEX-1). It hashes like an explicit claude, so fixtures and rows
// written before the field existed keep their inputs_hash, and its blocks
// carry agent claude.
func TestEmptyAgentIsClaude(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	s := model.DefaultSettings(model.UpdateSourceOff)
	empty, claude, codex := agentInputs(""), agentInputs(model.AgentClaude), agentInputs(model.AgentCodex)
	if InputsHash(day, time.UTC, empty, s) != InputsHash(day, time.UTC, claude, s) {
		t.Error("an empty agent hashes differently from claude")
	}
	if InputsHash(day, time.UTC, claude, s) == InputsHash(day, time.UTC, codex, s) {
		t.Error("the agent is not part of the inputs hash")
	}
	for _, c := range []struct {
		in   model.Inputs
		want model.Agent
	}{{empty, model.AgentClaude}, {claude, model.AgentClaude}, {codex, model.AgentCodex}} {
		dm := Propose(day, time.UTC, c.in, s)
		if len(dm.Lanes.Agents) != 1 {
			t.Fatalf("lanes %+v", dm.Lanes.Agents)
		}
		var kinds []model.ActivityBlockKind
		for _, b := range dm.Lanes.Agents[0].Blocks {
			kinds = append(kinds, b.Kind)
			if b.Agent != c.want {
				t.Errorf("input agent %q: %s block has agent %q, want %q", c.in.Turns[0].Agent, b.Kind, b.Agent, c.want)
			}
		}
		if len(kinds) < 2 {
			t.Errorf("want turn and attention blocks, got %v", kinds)
		}
	}
}

// TestMeetingConflictNamesAgent: the multitasking detail names the agents
// that were prompted during the meeting (plan §3.5).
func TestMeetingConflictNamesAgent(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	s := model.DefaultSettings(model.UpdateSourceOff)
	s.MeetingPrecedence = model.ClaudeOverMeeting // meeting_over_claude raises no card
	standup := meeting("standup", "Standup", "2026-11-03T15:05:00Z", "2026-11-03T15:30:00Z", nil)
	session := func(a model.Agent, sid string, shift time.Duration) model.Inputs {
		in := agentInputs(a)
		for i := range in.Turns {
			in.Turns[i].SessionID = sid
			in.Turns[i].PromptAt = in.Turns[i].PromptAt.Add(shift)
		}
		for i := range in.Interactions {
			in.Interactions[i].SessionID = sid
			in.Interactions[i].At = in.Interactions[i].At.Add(shift)
		}
		return in
	}
	detail := func(in model.Inputs) string {
		in.Meetings = []model.CalendarOccurrence{standup}
		dm := Propose(day, time.UTC, in, s)
		for _, c := range dm.Conflicts {
			if c.Kind == model.ConflictMultitasking {
				return c.Detail
			}
		}
		t.Fatalf("no multitasking conflict in %+v", dm.Conflicts)
		return ""
	}
	codex := session(model.AgentCodex, "x", 10*time.Minute)
	if got := detail(codex); got != "Prompted Codex during a meeting" {
		t.Errorf("codex: %q", got)
	}
	if got := detail(session("", "c", 10*time.Minute)); got != "Prompted Claude during a meeting" {
		t.Errorf("claude: %q", got)
	}
	both := session(model.AgentClaude, "c", 12*time.Minute)
	both.Turns = append(both.Turns, codex.Turns...)
	both.Interactions = append(both.Interactions, codex.Interactions...)
	if got := detail(both); got != "Prompted Claude and Codex during a meeting" {
		t.Errorf("both: %q", got)
	}
}

// TestInterruptedEndsLikeStop: a Codex turn_aborted (EndKind interrupted)
// closes the turn at its EndedAt exactly like a Stop.
func TestInterruptedEndsLikeStop(t *testing.T) {
	day := model.MustParseLocalDate("2026-11-03")
	s := model.DefaultSettings(model.UpdateSourceOff)
	stop, cut := agentInputs(model.AgentCodex), agentInputs(model.AgentCodex)
	cut.Turns[0].EndKind = model.TurnEndInterrupted
	a, b := Propose(day, time.UTC, stop, s), Propose(day, time.UTC, cut, s)
	if len(a.Lanes.Agents) != 1 || len(b.Lanes.Agents) != 1 || len(a.Lanes.Agents[0].Blocks) != len(b.Lanes.Agents[0].Blocks) {
		t.Fatalf("lanes %+v / %+v", a.Lanes.Agents, b.Lanes.Agents)
	}
	for i, x := range a.Lanes.Agents[0].Blocks {
		y := b.Lanes.Agents[0].Blocks[i]
		if !x.Start.Equal(y.Start) || !x.End.Equal(y.End) {
			t.Errorf("block %d: stop %v–%v, interrupted %v–%v", i, x.Start, x.End, y.Start, y.End)
		}
	}
	if len(a.Proposals) != len(b.Proposals) || len(a.Conflicts) != len(b.Conflicts) {
		t.Fatalf("proposals %d/%d conflicts %d/%d", len(a.Proposals), len(b.Proposals), len(a.Conflicts), len(b.Conflicts))
	}
	for i := range a.Proposals {
		if !a.Proposals[i].Start.Equal(b.Proposals[i].Start) || !a.Proposals[i].End.Equal(b.Proposals[i].End) ||
			a.Proposals[i].Confidence != b.Proposals[i].Confidence {
			t.Errorf("proposal %d differs: %+v / %+v", i, a.Proposals[i], b.Proposals[i])
		}
	}
}

func TestAgentOrClaude(t *testing.T) {
	for in, want := range map[model.Agent]model.Agent{"": model.AgentClaude, model.AgentClaude: model.AgentClaude, model.AgentCodex: model.AgentCodex} {
		if got := in.OrClaude(); got != want {
			t.Errorf("%q.OrClaude() = %q, want %q", in, got, want)
		}
	}
}

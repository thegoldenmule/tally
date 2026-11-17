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

func TestAgentOrClaude(t *testing.T) {
	for in, want := range map[model.Agent]model.Agent{"": model.AgentClaude, model.AgentClaude: model.AgentClaude, model.AgentCodex: model.AgentCodex} {
		if got := in.OrClaude(); got != want {
			t.Errorf("%q.OrClaude() = %q, want %q", in, got, want)
		}
	}
}

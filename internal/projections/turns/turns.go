// Package turns is the turns projector (PLAN.md §5.4): one row per human
// prompt (claude.hook UserPromptSubmit) with the facts of the work that
// followed, plus the interactions table (prompts, session starts and ends,
// idle and permission notifications) the engine uses for attribution and for
// closing turns.
//
// The projection records facts only. ended_at is set only by the Stop or
// StopFailure with the same prompt_id; the engine owns the single turn-close
// rule (PLAN.md §6.1 step 1, model.Turn). The derivation rules are those of
// testdata/fixtures/days/README.md.
//
// The projection does not depend on ingest order. Hooks run async, so a
// Stop or PostToolUse can be ingested before its UserPromptSubmit. Every
// turn-related hook event is kept as a fact in turn_facts (a fact without
// its prompt yet is a stub that the prompt later completes), and the turns
// row is recomputed from all facts of its (session, prompt_id) by event
// time, never by seq: any order of the same events yields the same rows.
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections/pjutil"
	"tally/internal/store/db"
)

// Name is the projector name (projection_checkpoints key).
const Name = "turns"

// Hook event names the projector interprets (Claude Code 2.1.317, C0).
const (
	hookUserPromptSubmit   = "UserPromptSubmit"
	hookStop               = "Stop"
	hookStopFailure        = "StopFailure"
	hookPostToolUse        = "PostToolUse"
	hookPostToolUseFailure = "PostToolUseFailure"
	hookSubagentStart      = "SubagentStart"
	hookSubagentStop       = "SubagentStop"
	hookSessionStart       = "SessionStart"
	hookSessionEnd         = "SessionEnd"
	hookNotification       = "Notification"
)

// Projector maintains the turns, turn_facts and interactions tables.
type Projector struct{}

// New returns the turns projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector.
func (Projector) SchemaVersion() int { return 1 }

// Handles implements projections.Projector.
func (Projector) Handles() []string { return []string{events.TypeClaudeHook} }

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"turns", "turn_facts", "interactions"} }

// Apply implements projections.Projector.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	h, ok := v.(events.ClaudeHookV1)
	if !ok {
		return nil
	}
	q := db.New(tx)
	switch h.HookEvent {
	case hookUserPromptSubmit:
		if err := interaction(ctx, q, env, h, model.InteractionPrompt, ""); err != nil {
			return err
		}
		return fact(ctx, q, env, h, promptKey(env, h))
	case hookStop, hookStopFailure, hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
		if h.HookEvent == hookSubagentStop && h.AgentType == "" {
			return nil // internal agent (compaction, title generator): not a heartbeat
		}
		if h.PromptID == "" {
			return nil // cannot join a turn
		}
		return fact(ctx, q, env, h, h.PromptID)
	case hookSessionStart:
		return interaction(ctx, q, env, h, model.InteractionSessionStart, h.Source)
	case hookSessionEnd:
		return interaction(ctx, q, env, h, model.InteractionSessionEnd, h.Reason)
	case hookNotification:
		switch h.NotificationType {
		case string(model.InteractionIdlePrompt):
			return interaction(ctx, q, env, h, model.InteractionIdlePrompt, "")
		case string(model.InteractionPermissionPrompt):
			return interaction(ctx, q, env, h, model.InteractionPermissionPrompt, "")
		}
	}
	return nil
}

func interaction(ctx context.Context, q *db.Queries, env events.Envelope, h events.ClaudeHookV1, kind model.InteractionKind, detail string) error {
	return q.InsertInteraction(ctx, db.InsertInteractionParams{
		EventID: env.ID, SessionID: h.SessionID, At: pjutil.Time(env.OccurredAt), Kind: string(kind),
		Detail: detail, PromptID: h.PromptID, Cwd: h.Cwd, RepoID: h.RepoID,
	})
}

// promptKey is the turn key of a prompt: its prompt_id. A prompt without
// one (never observed in C0) is keyed by its event id, so it still forms a
// turn, though no other event can join it.
func promptKey(env events.Envelope, h events.ClaudeHookV1) string {
	if h.PromptID != "" {
		return h.PromptID
	}
	return "event:" + env.ID
}

// fact records the event under (session, key) and recomputes that turn.
func fact(ctx context.Context, q *db.Queries, env events.Envelope, h events.ClaudeHookV1, key string) error {
	if err := q.InsertTurnFact(ctx, db.InsertTurnFactParams{
		EventID: env.ID, SessionID: h.SessionID, PromptID: key, At: pjutil.Time(env.OccurredAt),
		HookEvent: h.HookEvent, Cwd: h.Cwd, RepoID: h.RepoID, RepoRoot: h.RepoRoot, Branch: h.Branch,
		Attended: pjutil.Int(h.Attended != nil && *h.Attended), FilePathsJson: pjutil.JSON(h.FilePaths, "[]"),
	}); err != nil {
		return err
	}
	return recompute(ctx, q, h.SessionID, key)
}

func segmentOf(f db.TurnFact) (model.TurnSegment, error) {
	at, err := pjutil.ParseTime(f.At)
	return model.TurnSegment{At: at, Cwd: f.Cwd, RepoID: f.RepoID, RepoRoot: f.RepoRoot, Branch: f.Branch}, err
}

// recompute derives the turns row of (session, key) from its facts, sorted
// by (time, event id), with the day-fixture README rules: the earliest
// prompt starts the turn; the first Stop/StopFailure at or after it ends
// it; heartbeats count from the prompt up to the end (inclusive). Without a
// prompt fact there is no row yet.
func recompute(ctx context.Context, q *db.Queries, session, key string) error {
	facts, err := q.ListTurnFacts(ctx, db.ListTurnFactsParams{SessionID: session, PromptID: key})
	if err != nil {
		return err
	}
	pi := slices.IndexFunc(facts, func(f db.TurnFact) bool { return f.HookEvent == hookUserPromptSubmit })
	if pi < 0 {
		return q.DeleteTurn(ctx, db.DeleteTurnParams{SessionID: session, PromptID: key})
	}
	p := facts[pi]
	first, err := segmentOf(p)
	if err != nil {
		return err
	}
	t := db.Turn{
		SessionID: session, PromptID: key, StartedAt: p.At, LastHeartbeatAt: p.At,
		RepoID: p.RepoID, Branch: p.Branch, Attended: p.Attended, Source: "hook",
	}
	for _, f := range facts {
		if (f.HookEvent == hookStop || f.HookEvent == hookStopFailure) && f.At >= p.At {
			t.EndedAt = sql.NullString{String: f.At, Valid: true}
			t.EndKind = string(model.TurnEndStop)
			if f.HookEvent == hookStopFailure {
				t.EndKind = string(model.TurnEndStopFailure)
			}
			break
		}
	}
	segs := []model.TurnSegment{first}
	paths := []string{}
	for _, f := range facts {
		switch f.HookEvent {
		case hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
		default:
			continue
		}
		if f.At < p.At || (t.EndedAt.Valid && f.At > t.EndedAt.String) {
			continue
		}
		if f.At > t.LastHeartbeatAt {
			t.LastHeartbeatAt = f.At
		}
		switch f.HookEvent {
		case hookPostToolUse, hookPostToolUseFailure:
			t.ToolCount++
		case hookSubagentStart:
			t.SubagentCount++
		}
		var fp []string
		if err := json.Unmarshal([]byte(f.FilePathsJson), &fp); err != nil {
			return fmt.Errorf("turns: file_paths_json: %w", err)
		}
		for _, s := range fp {
			if s != "" && !slices.Contains(paths, s) {
				paths = append(paths, s)
			}
		}
		if f.Cwd != "" && segs[len(segs)-1].Cwd != f.Cwd {
			seg, err := segmentOf(f)
			if err != nil {
				return err
			}
			segs = append(segs, seg)
		}
	}
	slices.Sort(paths)
	t.FilePathsJson = pjutil.JSON(paths, "[]")
	t.CwdChangesJson = pjutil.JSON(segs, "[]")
	return q.UpsertTurn(ctx, db.UpsertTurnParams(t))
}

// List returns the turns whose prompt is in [from, to), ordered by prompt
// time, as engine inputs.
func List(ctx context.Context, q db.DBTX, from, to time.Time) ([]model.Turn, error) {
	rows, err := db.New(q).ListTurnsStartedBetween(ctx, db.ListTurnsStartedBetweenParams{FromAt: pjutil.Time(from), ToAt: pjutil.Time(to)})
	if err != nil {
		return nil, err
	}
	out := make([]model.Turn, 0, len(rows))
	for _, r := range rows {
		t, err := toModel(r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func toModel(r db.Turn) (model.Turn, error) {
	prompt, err := pjutil.ParseTime(r.StartedAt)
	if err != nil {
		return model.Turn{}, err
	}
	hb, err := pjutil.ParseTime(r.LastHeartbeatAt)
	if err != nil {
		return model.Turn{}, err
	}
	ended, err := pjutil.ParseNullTime(r.EndedAt)
	if err != nil {
		return model.Turn{}, err
	}
	t := model.Turn{
		SessionID: r.SessionID, PromptID: r.PromptID, PromptAt: prompt, EndedAt: ended,
		EndKind: model.TurnEndKind(r.EndKind), LastHeartbeatAt: hb, Attended: pjutil.Bool(r.Attended),
		ToolCount: int(r.ToolCount), SubagentCount: int(r.SubagentCount), Source: r.Source,
		FilePaths: []string{}, Segments: []model.TurnSegment{},
	}
	if err := json.Unmarshal([]byte(r.FilePathsJson), &t.FilePaths); err != nil {
		return model.Turn{}, fmt.Errorf("turns: file_paths_json: %w", err)
	}
	if err := json.Unmarshal([]byte(r.CwdChangesJson), &t.Segments); err != nil {
		return model.Turn{}, fmt.Errorf("turns: cwd_changes_json: %w", err)
	}
	return t, nil
}

// Interactions returns the interactions in [from, to), ordered by time.
func Interactions(ctx context.Context, q db.DBTX, from, to time.Time) ([]model.Interaction, error) {
	rows, err := db.New(q).ListInteractionsBetween(ctx, db.ListInteractionsBetweenParams{FromAt: pjutil.Time(from), ToAt: pjutil.Time(to)})
	if err != nil {
		return nil, err
	}
	out := make([]model.Interaction, 0, len(rows))
	for _, r := range rows {
		at, err := pjutil.ParseTime(r.At)
		if err != nil {
			return nil, err
		}
		out = append(out, model.Interaction{
			SessionID: r.SessionID, At: at, Kind: model.InteractionKind(r.Kind), Detail: r.Detail,
			PromptID: r.PromptID, Cwd: r.Cwd, RepoID: r.RepoID,
		})
	}
	return out, nil
}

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

// Projector maintains the turns and interactions tables.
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
func (Projector) Tables() []string { return []string{"turns", "interactions"} }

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
	at := env.OccurredAt
	switch h.HookEvent {
	case hookUserPromptSubmit:
		if err := interaction(ctx, q, env, h, model.InteractionPrompt, ""); err != nil {
			return err
		}
		return startTurn(ctx, q, env, h)
	case hookStop, hookStopFailure:
		t, err := openTurn(ctx, q, h)
		if err != nil || t == nil {
			return err
		}
		t.EndedAt = sql.NullString{String: pjutil.Time(at), Valid: true}
		t.EndKind = string(model.TurnEndStop)
		if h.HookEvent == hookStopFailure {
			t.EndKind = string(model.TurnEndStopFailure)
		}
		return save(ctx, q, *t)
	case hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
		if h.HookEvent == hookSubagentStop && h.AgentType == "" {
			return nil // internal agent (compaction, title generator): not a heartbeat
		}
		t, err := openTurn(ctx, q, h)
		if err != nil || t == nil {
			return err
		}
		return heartbeat(ctx, q, t, at, h)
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

// promptKey is the turn key of a hook event: its prompt_id. A prompt
// without one (never observed in C0) is keyed by its event id, so it still
// forms a turn, though no heartbeat can join it.
func promptKey(env events.Envelope, h events.ClaudeHookV1) string {
	if h.PromptID != "" {
		return h.PromptID
	}
	return "event:" + env.ID
}

func segment(at time.Time, h events.ClaudeHookV1) model.TurnSegment {
	return model.TurnSegment{At: at, Cwd: h.Cwd, RepoID: h.RepoID, RepoRoot: h.RepoRoot, Branch: h.Branch}
}

func startTurn(ctx context.Context, q *db.Queries, env events.Envelope, h events.ClaudeHookV1) error {
	key := promptKey(env, h)
	if _, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: h.SessionID, PromptID: key}); err == nil {
		return nil // a repeated prompt id keeps the first turn
	} else if !pjutil.NotFound(err) {
		return err
	}
	at := env.OccurredAt
	segs := []model.TurnSegment{segment(at, h)}
	return save(ctx, q, db.Turn{
		SessionID: h.SessionID, PromptID: key, StartedAt: pjutil.Time(at),
		LastHeartbeatAt: pjutil.Time(at), RepoID: h.RepoID, Branch: h.Branch,
		Attended: pjutil.Int(h.Attended != nil && *h.Attended), FilePathsJson: "[]",
		CwdChangesJson: pjutil.JSON(segs, "[]"), Source: "hook",
	})
}

// openTurn returns the not-yet-ended turn h belongs to, or nil.
func openTurn(ctx context.Context, q *db.Queries, h events.ClaudeHookV1) (*db.Turn, error) {
	if h.PromptID == "" {
		return nil, nil
	}
	t, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: h.SessionID, PromptID: h.PromptID})
	if pjutil.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if t.EndedAt.Valid {
		return nil, nil
	}
	return &t, nil
}

func heartbeat(ctx context.Context, q *db.Queries, t *db.Turn, at time.Time, h events.ClaudeHookV1) error {
	if last, err := pjutil.ParseTime(t.LastHeartbeatAt); err != nil {
		return err
	} else if at.After(last) {
		t.LastHeartbeatAt = pjutil.Time(at)
	}
	switch h.HookEvent {
	case hookPostToolUse, hookPostToolUseFailure:
		t.ToolCount++
	case hookSubagentStart:
		t.SubagentCount++
	}
	if len(h.FilePaths) > 0 {
		var paths []string
		if err := json.Unmarshal([]byte(t.FilePathsJson), &paths); err != nil {
			return fmt.Errorf("turns: file_paths_json: %w", err)
		}
		for _, p := range h.FilePaths {
			if p != "" && !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
		slices.Sort(paths)
		t.FilePathsJson = pjutil.JSON(paths, "[]")
	}
	if h.Cwd != "" {
		var segs []model.TurnSegment
		if err := json.Unmarshal([]byte(t.CwdChangesJson), &segs); err != nil {
			return fmt.Errorf("turns: cwd_changes_json: %w", err)
		}
		if len(segs) == 0 || segs[len(segs)-1].Cwd != h.Cwd {
			segs = append(segs, segment(at, h))
			t.CwdChangesJson = pjutil.JSON(segs, "[]")
		}
	}
	return save(ctx, q, *t)
}

func save(ctx context.Context, q *db.Queries, t db.Turn) error {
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

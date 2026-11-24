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
//
// Transcript backfill (WP K, PLAN.md §7.2). claude.transcript_seen events
// become facts too: a human prompt line (promptSource typed|sdk, or
// turnOrigin human|sdk, outside a subagent) is a transcript prompt; every
// other line is a transcript heartbeat of the prompt it belongs to.
// Transcripts only fill holes:
//   - a turn with a hook UserPromptSubmit ignores every transcript fact;
//   - otherwise a transcript prompt starts the turn (source "backfill",
//     plus a prompt interaction), and transcript heartbeats count with the
//     hook facts (a hook Stop still ends it);
//   - deduplication joins on promptId first (the hook prompt_id), across
//     sessions too: promptId is a global UUID and a forked session's
//     transcript repeats its parent's prompts, so the first prompt by
//     (time, session) wins; a transcript prompt without one (older Claude
//     Code) is dropped when a hook UserPromptSubmit of the same session lies
//     within ±2 s;
//   - a backfilled line is attributed to the known repo whose root is the
//     longest prefix of its cwd.
//
// Both directions are recomputed, so a hook prompt ingested after its
// transcript line still replaces the backfilled turn.
//
// Codex (docs/CODEX-PLAN.md §3.4): codex.rollout_seen lines become facts
// and turns with agent codex and source rollout; codex.go has the rules.
package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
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

	// Transcript fact kinds (turn_facts.hook_event for claude.transcript_seen).
	factTranscriptPrompt    = "transcript.prompt"
	factTranscriptHeartbeat = "transcript.heartbeat"
)

// transcriptKeyPrefix keys a transcript prompt that carries no promptId.
const transcriptKeyPrefix = "transcript:"

// DedupeTolerance is how close a transcript prompt without a promptId must
// be to a hook UserPromptSubmit of the same session to count as the same
// prompt (PLAN.md §7.2).
const DedupeTolerance = 2 * time.Second

// SourceHook, SourceBackfill and SourceRollout are the turns.source values
// (model.TurnSource*). Rollout (a Codex session file) is written by the
// Codex handling of wp/codex-projections.
const (
	SourceHook     = model.TurnSourceHook
	SourceBackfill = model.TurnSourceBackfill
	SourceRollout  = model.TurnSourceRollout
)

// agentClaude is the agent column of every row made from claude.* events.
// The column defaults to claude too, but sqlc always writes the Go value,
// so each insert names it.
const agentClaude = string(model.AgentClaude)

// Projector maintains the turns, turn_facts and interactions tables.
type Projector struct {
	// recomputeOnly disables the incremental path (tests compare both).
	recomputeOnly bool
}

// New returns the turns projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector. Version 2 (WP K) adds
// claude.transcript_seen, version 3 (wp/codex-projections) adds
// codex.rollout_seen, and version 4 corrects overlapping Codex turns'
// session-level heartbeat ownership.
func (Projector) SchemaVersion() int { return 4 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeClaudeHook, events.TypeClaudeTranscriptSeen, events.TypeCodexRolloutSeen}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"turns", "turn_facts", "interactions"} }

// Apply implements projections.Projector.
func (p Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	if tr, ok := v.(events.ClaudeTranscriptSeenV1); ok {
		return transcript(ctx, q, env, tr)
	}
	if c, ok := v.(events.CodexRolloutSeenV1); ok {
		return p.codex(ctx, q, env, c)
	}
	h, ok := v.(events.ClaudeHookV1)
	if !ok {
		return nil
	}
	switch h.HookEvent {
	case hookUserPromptSubmit:
		if err := interaction(ctx, q, env, h, model.InteractionPrompt, ""); err != nil {
			return err
		}
		if err := p.fact(ctx, q, env, h, promptKey(env, h)); err != nil {
			return err
		}
		if err := recomputeTranscriptNear(ctx, q, h.SessionID, env.OccurredAt); err != nil {
			return err
		}
		return recomputeOtherSessions(ctx, q, h.SessionID, h.PromptID)
	case hookStop, hookStopFailure, hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
		if h.HookEvent == hookSubagentStop && h.AgentType == "" {
			return nil // internal agent (compaction, title generator): not a heartbeat
		}
		if h.PromptID == "" {
			return nil // cannot join a turn
		}
		return p.fact(ctx, q, env, h, h.PromptID)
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
		Detail: detail, PromptID: h.PromptID, Cwd: h.Cwd, RepoID: h.RepoID, Agent: agentClaude,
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

// fact records the event under (session, key) and updates that turn:
// incrementally when the fact comes after every fact the turn has (events
// in time order, the common case), else by a full recompute.
func (p Projector) fact(ctx context.Context, q *db.Queries, env events.Envelope, h events.ClaudeHookV1, key string) error {
	f := db.InsertTurnFactParams{
		EventID: env.ID, SessionID: h.SessionID, PromptID: key, At: pjutil.Time(env.OccurredAt),
		HookEvent: h.HookEvent, Cwd: h.Cwd, RepoID: h.RepoID, RepoRoot: h.RepoRoot, Branch: h.Branch,
		Attended: pjutil.Int(h.Attended != nil && *h.Attended), FilePathsJson: pjutil.JSON(h.FilePaths, "[]"),
		Agent: agentClaude,
	}
	next, ok, err := appended(ctx, q, f)
	if err != nil {
		return err
	}
	if err := q.InsertTurnFact(ctx, f); err != nil {
		return err
	}
	switch {
	case !ok || p.recomputeOnly:
		return recompute(ctx, q, h.SessionID, key)
	case next != nil:
		return q.UpdateTurnProgress(ctx, db.UpdateTurnProgressParams{
			EndedAt: next.EndedAt, EndKind: next.EndKind, LastHeartbeatAt: next.LastHeartbeatAt,
			ToolCount: next.ToolCount, SubagentCount: next.SubagentCount, FilePathsJson: next.FilePathsJson,
			CwdChangesJson: next.CwdChangesJson, SessionID: next.SessionID, PromptID: next.PromptID,
		})
	}
	return nil
}

// appended derives the turns row after adding hook fact f (not yet
// inserted) without re-reading the turn's facts (WP P5-perf: the full
// recompute reads every fact of the turn for every new fact, quadratic in
// the turn's length). It applies only when f is a Stop, StopFailure or
// heartbeat that sorts after every fact of its key by (at, event id) and
// the key has a hook-sourced turn row: [recompute] would then read the same
// facts plus f last, so its result is the current row updated by f with
// the same rules. ok is false when the full recompute is needed; next is
// nil when f changes nothing (a heartbeat or Stop after the turn's Stop).
func appended(ctx context.Context, q *db.Queries, f db.InsertTurnFactParams) (next *db.Turn, ok bool, err error) {
	switch f.HookEvent {
	case hookStop, hookStopFailure, hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
	default:
		return nil, false, nil
	}
	last, err := q.LastTurnFact(ctx, db.LastTurnFactParams{SessionID: f.SessionID, PromptID: f.PromptID})
	if pjutil.NotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if f.At < last.At || (f.At == last.At && f.EventID <= last.EventID) {
		return nil, false, nil // not the last fact (or already stored)
	}
	t, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: f.SessionID, PromptID: f.PromptID})
	if pjutil.NotFound(err) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	if t.Source != SourceHook {
		return nil, false, nil
	}
	// f sorts after the prompt, so f.At >= started_at.
	if f.HookEvent == hookStop || f.HookEvent == hookStopFailure {
		if t.EndedAt.Valid {
			return nil, true, nil // the first Stop at or after the prompt ends the turn
		}
		t.EndedAt = sql.NullString{String: f.At, Valid: true}
		t.EndKind = string(model.TurnEndStop)
		if f.HookEvent == hookStopFailure {
			t.EndKind = string(model.TurnEndStopFailure)
		}
		return &t, true, nil
	}
	if t.EndedAt.Valid && f.At > t.EndedAt.String {
		return nil, true, nil // after the turn's end: not one of its heartbeats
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
	if f.FilePathsJson != "[]" {
		var paths, fp []string
		if err := json.Unmarshal([]byte(t.FilePathsJson), &paths); err != nil {
			return nil, false, fmt.Errorf("turns: file_paths_json: %w", err)
		}
		if err := json.Unmarshal([]byte(f.FilePathsJson), &fp); err != nil {
			return nil, false, fmt.Errorf("turns: file_paths_json: %w", err)
		}
		for _, s := range fp {
			if s != "" && !slices.Contains(paths, s) {
				paths = append(paths, s)
			}
		}
		slices.Sort(paths)
		t.FilePathsJson = pjutil.JSON(paths, "[]")
	}
	if f.Cwd != "" {
		var segs []model.TurnSegment
		if err := json.Unmarshal([]byte(t.CwdChangesJson), &segs); err != nil {
			return nil, false, fmt.Errorf("turns: cwd_changes_json: %w", err)
		}
		if len(segs) == 0 {
			return nil, false, nil // a row always has its first segment
		}
		if segs[len(segs)-1].Cwd != f.Cwd {
			seg, err := segmentOf(db.TurnFact{At: f.At, Cwd: f.Cwd, RepoID: f.RepoID, RepoRoot: f.RepoRoot, Branch: f.Branch})
			if err != nil {
				return nil, false, err
			}
			t.CwdChangesJson = pjutil.JSON(append(segs, seg), "[]")
		}
	}
	return &t, true, nil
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
	source := SourceHook
	pi := slices.IndexFunc(facts, func(f db.TurnFact) bool { return f.HookEvent == hookUserPromptSubmit })
	// Transcript prompts of this key only fill a hole: they must not show
	// up as prompt interactions next to a hook prompt.
	keep := ""
	if pi < 0 {
		ti := slices.IndexFunc(facts, func(f db.TurnFact) bool { return f.HookEvent == factTranscriptPrompt })
		if ti >= 0 {
			dup, err := transcriptDuplicate(ctx, q, session, key, facts[ti])
			if err != nil {
				return err
			}
			if !dup {
				pi, source, keep = ti, SourceBackfill, facts[ti].EventID
			}
		}
	}
	if err := syncTranscriptInteractions(ctx, q, facts, key, keep); err != nil {
		return err
	}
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
		RepoID: p.RepoID, Branch: p.Branch, Attended: p.Attended, Source: source, Agent: p.Agent,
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
		if !claudeHeartbeat(source, f.HookEvent) {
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

// maxEvidenceLookback limits how far a recorded end can extend a day read.
const maxEvidenceLookback = 24 * time.Hour

// ForDay reads the turns that can reach the padded day and their activity
// evidence. Read heartbeat history only when it could lift the length cap.
func ForDay(ctx context.Context, conn db.DBTX, dayStart, dayEnd time.Time, s model.Settings) ([]model.Turn, error) {
	q := db.New(conn)
	pad := s.IdleThreshold.Std()
	endedAfter := dayStart.Add(-pad - s.TailAfterStop.Std())
	from := endedAfter.Add(-s.MaxUnattendedTurn.Std())
	early, err := q.EarlierAttendedPrompt(ctx, db.EarlierAttendedPromptParams{
		FromAt: pjutil.Time(dayStart.Add(-maxEvidenceLookback)), EndedAfter: pjutil.NullTime(&endedAfter), BeforeAt: pjutil.Time(from),
	})
	if err == nil {
		from, err = pjutil.ParseTime(early)
	}
	if err != nil && !pjutil.NotFound(err) {
		return nil, err
	}
	ts, err := List(ctx, conn, from, dayEnd.Add(pad))
	if err != nil {
		return nil, err
	}
	for i := range ts {
		t := &ts[i]
		if !t.Attended || t.EndedAt == nil || t.EndedAt.Sub(t.PromptAt) <= s.MaxUnattendedTurn.Std() {
			continue
		}
		t.Heartbeats, err = turnHeartbeats(ctx, q, t)
		if err != nil {
			return nil, err
		}
	}
	return ts, nil
}

func turnHeartbeats(ctx context.Context, q *db.Queries, t *model.Turn) ([]time.Time, error) {
	fromAt := pjutil.Time(t.PromptAt.Add(time.Nanosecond))
	toAt := pjutil.Time(t.EndedAt.Add(time.Nanosecond))
	facts, err := q.ListTurnFactsBetween(ctx, db.ListTurnFactsBetweenParams{
		SessionID: t.SessionID, PromptID: t.PromptID, FromAt: fromAt, ToAt: toAt,
	})
	if err != nil {
		return nil, err
	}
	if t.Agent == model.AgentCodex {
		foreign, err := codexSessionFacts(ctx, q, t.SessionID, t.PromptID, pjutil.Time(t.PromptAt), toAt)
		if err != nil {
			return nil, err
		}
		facts = append(facts, foreign...)
	}
	var beats []time.Time
	for _, f := range facts {
		if f.At < fromAt || !activityFact(t, f) {
			continue
		}
		at, err := pjutil.ParseTime(f.At)
		if err != nil {
			return nil, err
		}
		beats = append(beats, at)
	}
	slices.SortFunc(beats, time.Time.Compare)
	return slices.CompactFunc(beats, time.Time.Equal), nil
}

// Use the same heartbeat sources as the turns projection. A Codex turn's
// own end is the endpoint being checked, never corroborating activity.
func activityFact(t *model.Turn, f db.TurnFact) bool {
	if t.Agent == model.AgentCodex {
		if f.PromptID == t.PromptID && (f.HookEvent == codexTurnStarted || f.HookEvent == codexCompleted || f.HookEvent == codexAborted) {
			return false
		}
		return codexHeartbeat(f.HookEvent)
	}
	return claudeHeartbeat(t.Source, f.HookEvent)
}

func claudeHeartbeat(source, kind string) bool {
	switch kind {
	case hookPostToolUse, hookPostToolUseFailure, hookSubagentStart, hookSubagentStop:
		return true
	case factTranscriptHeartbeat:
		return source == SourceBackfill
	}
	return false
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
		Agent: model.Agent(r.Agent).OrClaude(), FilePaths: []string{}, Segments: []model.TurnSegment{},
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
			PromptID: r.PromptID, Cwd: r.Cwd, RepoID: r.RepoID, Agent: model.Agent(r.Agent).OrClaude(),
		})
	}
	return out, nil
}

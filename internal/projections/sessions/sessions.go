// Package sessions is the sessions projector (PLAN.md §5.4): one row per
// Claude Code session id seen in claude.hook events, and one per Codex
// session (root thread id) seen in codex.rollout_seen events
// (docs/CODEX-PLAN.md §3.4).
package sessions

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "sessions"

// Projector maintains the sessions table.
type Projector struct{}

// New returns the sessions projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector. Version 2
// (wp/codex-projections) adds codex.rollout_seen.
func (Projector) SchemaVersion() int { return 2 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeClaudeHook, events.TypeCodexRolloutSeen}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"sessions"} }

// Apply implements projections.Projector. started_at is the earliest event,
// last_seen_at the latest; ended_at is the latest SessionEnd and is cleared
// by a later SessionStart (resume); surface, attended and the plugin version
// follow the latest event that reports them.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	if c, ok := v.(events.CodexRolloutSeenV1); ok {
		return codex(ctx, projections.Queries(ctx, tx), env, c)
	}
	h, ok := v.(events.ClaudeHookV1)
	if !ok || h.SessionID == "" {
		return nil
	}
	q := projections.Queries(ctx, tx)
	at := env.OccurredAt
	s, err := q.GetSession(ctx, h.SessionID)
	switch {
	case pjutil.NotFound(err):
		s = db.Session{SessionID: h.SessionID, StartedAt: pjutil.Time(at), LastSeenAt: pjutil.Time(at), FirstCwd: h.Cwd,
			Agent: string(model.AgentClaude)}
	case err != nil:
		return err
	}
	started, err := pjutil.ParseTime(s.StartedAt)
	if err != nil {
		return err
	}
	if at.Before(started) {
		s.StartedAt = pjutil.Time(at)
		if h.Cwd != "" {
			s.FirstCwd = h.Cwd
		}
	}
	last, err := pjutil.ParseTime(s.LastSeenAt)
	if err != nil {
		return err
	}
	if !at.Before(last) {
		s.LastSeenAt = pjutil.Time(at)
		if h.Entrypoint != "" {
			s.Surface = h.Entrypoint
		}
		if h.Attended != nil {
			s.Attended = sql.NullInt64{Int64: pjutil.Int(*h.Attended), Valid: true}
		}
		if h.PluginVersion != "" {
			s.PluginVersionLast = h.PluginVersion
		}
		if h.TranscriptPath != "" {
			s.TranscriptPath = h.TranscriptPath
		}
	}
	if s.FirstCwd == "" {
		s.FirstCwd = h.Cwd
	}
	switch h.HookEvent {
	case "SessionEnd":
		if ended, err := pjutil.ParseNullTime(s.EndedAt); err != nil {
			return err
		} else if ended == nil || !at.Before(*ended) {
			s.EndedAt = pjutil.NullTime(&at)
			s.EndReason = h.Reason
		}
	case "SessionStart":
		if ended, err := pjutil.ParseNullTime(s.EndedAt); err != nil {
			return err
		} else if ended != nil && at.After(*ended) {
			s.EndedAt, s.EndReason = sql.NullString{}, ""
		}
	}
	return q.UpsertSession(ctx, db.UpsertSessionParams(s))
}

// codex applies one Codex line to its root thread's session (agent codex).
// started_at and first_cwd come from the earliest line, last_seen_at from
// the latest. surface (the originator) and attended come from the root
// thread's session line, so they do not depend on ingest order. Codex
// writes no session end, so ended_at stays empty: the Live view ages the
// session out after LiveHorizon. transcript_path stays empty (it lists
// Claude transcripts for the backfill).
func codex(ctx context.Context, q *db.Queries, env events.Envelope, c events.CodexRolloutSeenV1) error {
	if c.RootThreadID == "" {
		return nil
	}
	at := c.At
	if at.IsZero() {
		at = env.OccurredAt
	}
	ts := pjutil.Time(at)
	s, err := q.GetSession(ctx, c.RootThreadID)
	switch {
	case pjutil.NotFound(err):
		s = db.Session{SessionID: c.RootThreadID, StartedAt: ts, LastSeenAt: ts, FirstCwd: c.Cwd}
	case err != nil:
		return err
	}
	s.Agent = string(model.AgentCodex)
	root := c.ParentThreadID == "" && c.ThreadSource != "subagent" && (c.ThreadID == "" || c.ThreadID == c.RootThreadID)
	sessionLine := c.Kind == events.CodexKindSession && root
	if ts < s.StartedAt {
		s.StartedAt = ts
		if c.Cwd != "" {
			s.FirstCwd = c.Cwd
		}
	}
	if s.FirstCwd == "" {
		s.FirstCwd = c.Cwd
	}
	if ts > s.LastSeenAt {
		s.LastSeenAt = ts
	}
	if sessionLine && c.Originator != "" {
		s.Surface = c.Originator
		s.Attended = sql.NullInt64{Int64: pjutil.Int(!strings.Contains(strings.ToLower(c.Originator), "exec")), Valid: true}
	}
	return q.UpsertSession(ctx, db.UpsertSessionParams(s))
}

// Session is one row of the sessions projection.
type Session struct {
	SessionID         string     `json:"session_id"`
	StartedAt         time.Time  `json:"started_at"`
	EndedAt           *time.Time `json:"ended_at,omitempty"`
	EndReason         string     `json:"end_reason,omitempty"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	Surface           string     `json:"surface,omitempty"`
	Attended          *bool      `json:"attended,omitempty"`
	FirstCwd          string     `json:"first_cwd"`
	TranscriptPath    string     `json:"transcript_path,omitempty"`
	PluginVersionLast string     `json:"plugin_version_last,omitempty"`
	// Agent is the session's coding agent (never empty: claude for rows
	// written before the column existed).
	Agent model.Agent `json:"agent"`
}

// SeenSince returns the sessions with an event at or after since.
func SeenSince(ctx context.Context, q db.DBTX, since time.Time) ([]Session, error) {
	rows, err := db.New(q).ListSessionsSeenAfter(ctx, pjutil.Time(since))
	if err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(rows))
	for _, r := range rows {
		s := Session{SessionID: r.SessionID, EndReason: r.EndReason, Surface: r.Surface, FirstCwd: r.FirstCwd,
			TranscriptPath: r.TranscriptPath, PluginVersionLast: r.PluginVersionLast, Agent: model.Agent(r.Agent).OrClaude()}
		if s.StartedAt, err = pjutil.ParseTime(r.StartedAt); err != nil {
			return nil, err
		}
		if s.LastSeenAt, err = pjutil.ParseTime(r.LastSeenAt); err != nil {
			return nil, err
		}
		if s.EndedAt, err = pjutil.ParseNullTime(r.EndedAt); err != nil {
			return nil, err
		}
		if r.Attended.Valid {
			b := r.Attended.Int64 != 0
			s.Attended = &b
		}
		out = append(out, s)
	}
	return out, nil
}

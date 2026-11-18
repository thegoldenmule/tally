package daymodel

import (
	"context"
	"fmt"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/projections/sessions"
	"github.com/thegoldenmule/tally/internal/projections/turns"
	"github.com/thegoldenmule/tally/internal/store"
)

// LiveHorizon is how long a session without SessionEnd stays on the Live
// page after its last hook event. Claude Code sends no event when a
// terminal is closed or the process dies, so open-ended sessions age out.
// Codex writes no session end at all, so every Codex session ages out
// this way.
const LiveHorizon = 12 * time.Hour

// Live returns the open sessions (no SessionEnd yet, seen within
// LiveHorizon) and each one's open turn (no Stop yet, within
// max_unattended_turn). r reads each session's latest hook event for
// its current cwd, repo, branch and last hook event name; for a Codex
// session (agent codex) its latest codex.rollout_seen lines, the kind of
// the newest one standing in for the hook event name. A Codex turn is in
// progress from its turn_started until its turn_completed or turn_aborted.
func (b *Builder) Live(ctx context.Context, r store.Reader) (model.LiveModel, error) {
	now := b.now().UTC()
	out := model.LiveModel{Now: now, Sessions: []model.LiveSession{}}
	s, err := b.Settings(ctx)
	if err != nil {
		return out, fmt.Errorf("daymodel: settings: %w", err)
	}
	ss, err := sessions.SeenSince(ctx, b.DB, now.Add(-LiveHorizon))
	if err != nil {
		return out, fmt.Errorf("daymodel: sessions: %w", err)
	}
	index, err := repos.Load(ctx, b.DB)
	if err != nil {
		return out, fmt.Errorf("daymodel: repos: %w", err)
	}
	repoName := map[string]string{}
	for _, x := range index.Repos {
		repoName[x.ID] = x.Name
	}
	capd := s.MaxUnattendedTurn.Std()
	ts, err := turns.List(ctx, b.DB, now.Add(-LiveHorizon), now.Add(time.Minute))
	if err != nil {
		return out, fmt.Errorf("daymodel: turns: %w", err)
	}
	latest := map[string]model.Turn{}
	for _, t := range ts { // ordered by prompt time: the last one wins
		if !t.PromptAt.After(now) {
			latest[t.SessionID] = t
		}
	}
	for _, x := range ss {
		// Facts stamped after now (a skewed clock, or a test clock) do not
		// count yet: a session is open until its SessionEnd has happened.
		if (x.EndedAt != nil && !x.EndedAt.After(now)) || x.StartedAt.After(now) {
			continue
		}
		ls := model.LiveSession{SessionID: x.SessionID, Agent: x.Agent.OrClaude(), Surface: x.Surface, Cwd: x.FirstCwd,
			StartedAt: x.StartedAt, LastSeenAt: x.LastSeenAt, PluginVersion: x.PluginVersionLast}
		if x.Attended != nil {
			ls.Attended = *x.Attended
		}
		if x.Agent.OrClaude() == model.AgentCodex {
			if c, ok, err := lastCodex(ctx, r, x.SessionID); err != nil {
				return out, err
			} else if ok {
				ls.LastHookEvent, ls.Branch = c.kind, c.branch
				if c.cwd != "" {
					ls.Cwd = c.cwd
				}
				if c.repoRoot != "" {
					ls.RepoID = index.ID(c.repoID)
					if ls.RepoID == "" {
						ls.RepoID = index.ID(model.RepoIDForRoot(c.repoRoot))
					}
					ls.RepoName = repoName[ls.RepoID]
				}
			}
		} else if h, ok, err := lastHook(ctx, r, x.SessionID); err != nil {
			return out, err
		} else if ok {
			ls.LastHookEvent, ls.Branch = h.HookEvent, h.Branch
			if h.Cwd != "" {
				ls.Cwd = h.Cwd
			}
			if h.RepoRoot != "" {
				ls.RepoID = index.ID(h.RepoID)
				if ls.RepoID == "" {
					ls.RepoID = index.ID(model.RepoIDForRoot(h.RepoRoot))
				}
				ls.RepoName = repoName[ls.RepoID]
			}
		}
		if t, ok := latest[x.SessionID]; ok && (t.EndedAt == nil || t.EndedAt.After(now)) && now.Sub(t.PromptAt) <= capd {
			ls.CurrentTurn = &model.LiveTurn{PromptID: t.PromptID, StartedAt: t.PromptAt,
				LastHeartbeatAt: t.LastHeartbeatAt, ToolCount: t.ToolCount}
		}
		out.Sessions = append(out.Sessions, ls)
	}
	return out, nil
}

// codexLive is what the Live view shows of a Codex session's latest lines.
type codexLive struct {
	kind                          string // the newest line's kind (turn_started, activity, …)
	cwd, repoRoot, repoID, branch string // from the newest root-thread line with a cwd
}

// codexLiveWindow is how many of a Codex stream's newest events lastCodex
// reads: enough to find a root-thread line with a cwd behind a burst of
// helper activity, few enough to stay cheap.
const codexLiveWindow = 64

// lastCodex returns the newest decodable lines of a Codex session (stream
// codex:<root thread id>). Helper threads write to the same stream, so the
// cwd comes from the newest root-thread line that has one; the session
// line's cwd is the fallback the caller already has (first_cwd).
func lastCodex(ctx context.Context, r store.Reader, sessionID string) (codexLive, bool, error) {
	stream := events.CodexStream(sessionID)
	v, err := r.StreamVersion(ctx, stream)
	if err != nil || v == 0 {
		return codexLive{}, false, err
	}
	envs, err := r.ReadStream(ctx, stream, max(0, v-codexLiveWindow))
	if err != nil {
		return codexLive{}, false, err
	}
	var out codexLive
	found := false
	for i := len(envs) - 1; i >= 0; i-- {
		if envs[i].Type != events.TypeCodexRolloutSeen {
			continue
		}
		c, err := events.DecodeAs[events.CodexRolloutSeenV1](events.Default, envs[i])
		if err != nil {
			continue
		}
		if !found {
			out.kind, found = string(c.Kind), true
		}
		root := !c.IsHelper()
		if root && c.Cwd != "" {
			out.cwd, out.repoRoot, out.repoID, out.branch = c.Cwd, c.RepoRoot, c.RepoID, c.Branch
			break
		}
	}
	return out, found, nil
}

// lastHook returns the newest decodable claude.hook event of a session.
func lastHook(ctx context.Context, r store.Reader, sessionID string) (events.ClaudeHookV1, bool, error) {
	stream := events.SessionStream(sessionID)
	v, err := r.StreamVersion(ctx, stream)
	if err != nil || v == 0 {
		return events.ClaudeHookV1{}, false, err
	}
	// The last few events are enough: other session-stream types
	// (transcript_seen) may follow the last hook.
	envs, err := r.ReadStream(ctx, stream, max(0, v-8))
	if err != nil {
		return events.ClaudeHookV1{}, false, err
	}
	for i := len(envs) - 1; i >= 0; i-- {
		if envs[i].Type != events.TypeClaudeHook {
			continue
		}
		if h, err := events.DecodeAs[events.ClaudeHookV1](events.Default, envs[i]); err == nil {
			return h, true, nil
		}
	}
	return events.ClaudeHookV1{}, false, nil
}

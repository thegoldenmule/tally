package turns

import (
	"context"
	"errors"
	"strings"
	"time"

	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections"
	"tally/internal/projections/pjutil"
	"tally/internal/store/db"
)

// IsHumanPrompt reports whether a transcript line is a prompt a person (or
// a headless caller) submitted: a main-thread user line with promptSource
// typed|sdk or turnOrigin human|sdk. Tool results, slash commands and
// subagent lines carry neither (C0, PLAN.md §7.2).
func IsHumanPrompt(tr events.ClaudeTranscriptSeenV1) bool {
	if tr.LineType != "user" || tr.IsSidechain || tr.AgentID != "" {
		return false
	}
	switch tr.PromptSource {
	case "typed", "sdk":
		return true
	}
	switch tr.TurnOrigin {
	case "human", "sdk":
		return true
	}
	return false
}

// attendedPrompt reports whether a human prompt was typed interactively.
func attendedPrompt(tr events.ClaudeTranscriptSeenV1) bool {
	return tr.PromptSource == "typed" || tr.TurnOrigin == "human"
}

// transcript records one claude.transcript_seen line as a turn fact and
// recomputes the turn it belongs to.
func transcript(ctx context.Context, q *db.Queries, env events.Envelope, tr events.ClaudeTranscriptSeenV1) error {
	if tr.SessionID == "" {
		return projections.Skip(errors.New("turns: transcript line without a session id"))
	}
	at := pjutil.Time(env.OccurredAt)
	kind, key, attended := factTranscriptHeartbeat, tr.PromptID, false
	if IsHumanPrompt(tr) {
		kind, attended = factTranscriptPrompt, attendedPrompt(tr)
		if key == "" {
			key = transcriptKeyPrefix + tr.UUID
		}
	} else if key == "" {
		// No promptId (older Claude Code): the line belongs to the latest
		// transcript prompt of the session at or before it.
		p, err := q.LatestTurnFactOfKindAtOrBefore(ctx, db.LatestTurnFactOfKindAtOrBeforeParams{
			SessionID: tr.SessionID, HookEvent: factTranscriptPrompt, At: at})
		if pjutil.NotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		key = p.PromptID
	}
	if err := q.InsertTurnFact(ctx, db.InsertTurnFactParams{
		EventID: env.ID, SessionID: tr.SessionID, PromptID: key, At: at, HookEvent: kind,
		Cwd: tr.Cwd, Branch: tr.GitBranch, Attended: pjutil.Int(attended), FilePathsJson: "[]",
	}); err != nil {
		return err
	}
	return recompute(ctx, q, tr.SessionID, key)
}

// near returns the stored-time bounds at ± DedupeTolerance.
func near(at string) (string, string, error) {
	t, err := pjutil.ParseTime(at)
	if err != nil {
		return "", "", err
	}
	return pjutil.Time(t.Add(-DedupeTolerance)), pjutil.Time(t.Add(DedupeTolerance)), nil
}

// hookPromptNear reports whether the transcript prompt keyed key, at at,
// duplicates a hook UserPromptSubmit of the same session that has another
// key: a transcript prompt without a promptId matches any hook prompt
// within ±2 s; one with a promptId matches only hook prompts that carry no
// prompt_id themselves (keyed by event id). Same-key hook prompts are
// found by the caller.
func hookPromptNear(ctx context.Context, q *db.Queries, session, key, at string) (bool, error) {
	from, to, err := near(at)
	if err != nil {
		return false, err
	}
	hooks, err := q.ListTurnFactsOfKindNear(ctx, db.ListTurnFactsOfKindNearParams{
		SessionID: session, HookEvent: hookUserPromptSubmit, FromAt: from, ToAt: to})
	if err != nil {
		return false, err
	}
	noID := strings.HasPrefix(key, transcriptKeyPrefix)
	for _, h := range hooks {
		if h.PromptID == key {
			continue
		}
		if noID || strings.HasPrefix(h.PromptID, "event:") {
			return true, nil
		}
	}
	return false, nil
}

// syncTranscriptInteractions keeps exactly one prompt interaction for the
// transcript prompt that starts the turn (keep, an event id; "" for none)
// and removes those of every other transcript prompt of the key.
func syncTranscriptInteractions(ctx context.Context, q *db.Queries, facts []db.TurnFact, key, keep string) error {
	for _, f := range facts {
		if f.HookEvent != factTranscriptPrompt {
			continue
		}
		if f.EventID != keep {
			if err := q.DeleteInteraction(ctx, f.EventID); err != nil {
				return err
			}
			continue
		}
		pid := key
		if strings.HasPrefix(key, transcriptKeyPrefix) {
			pid = ""
		}
		if err := q.InsertInteraction(ctx, db.InsertInteractionParams{
			EventID: f.EventID, SessionID: f.SessionID, At: f.At, Kind: string(model.InteractionPrompt),
			PromptID: pid, Cwd: f.Cwd, RepoID: f.RepoID,
		}); err != nil {
			return err
		}
	}
	return nil
}

// recomputeTranscriptNear recomputes the turns of transcript prompts within
// ±2 s of a hook prompt of the session, which may now be duplicates.
func recomputeTranscriptNear(ctx context.Context, q *db.Queries, session string, at time.Time) error {
	from, to, err := near(pjutil.Time(at))
	if err != nil {
		return err
	}
	facts, err := q.ListTurnFactsOfKindNear(ctx, db.ListTurnFactsOfKindNearParams{
		SessionID: session, HookEvent: factTranscriptPrompt, FromAt: from, ToAt: to})
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, f := range facts {
		if done[f.PromptID] {
			continue
		}
		done[f.PromptID] = true
		if err := recompute(ctx, q, session, f.PromptID); err != nil {
			return err
		}
	}
	return nil
}

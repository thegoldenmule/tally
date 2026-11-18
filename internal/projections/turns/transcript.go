package turns

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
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

// TranscriptKey is the turn key of a human transcript prompt that carries no
// promptId (older Claude Code): "transcript:" + its line uuid. Backfill
// stamps it, in file order, into the prompt_id of the lines that follow
// such a prompt, so the projection never has to guess which turn a line
// belongs to.
func TranscriptKey(uuid string) string { return transcriptKeyPrefix + uuid }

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
	kind, key, attended := factTranscriptHeartbeat, tr.PromptID, false
	if IsHumanPrompt(tr) {
		kind, attended = factTranscriptPrompt, attendedPrompt(tr)
		if key == "" {
			key = TranscriptKey(tr.UUID)
		}
	} else if key == "" {
		return nil // belongs to no prompt (backfill stamps the key in file order)
	}
	repoID, repoRoot, err := repoForCwd(ctx, q, tr.Cwd)
	if err != nil {
		return err
	}
	if err := q.InsertTurnFact(ctx, db.InsertTurnFactParams{
		EventID: env.ID, SessionID: tr.SessionID, PromptID: key, At: pjutil.Time(env.OccurredAt), HookEvent: kind,
		Cwd: tr.Cwd, RepoID: repoID, RepoRoot: repoRoot, Branch: tr.GitBranch, Attended: pjutil.Int(attended), FilePathsJson: "[]",
		Agent: agentClaude,
	}); err != nil {
		return err
	}
	if err := recompute(ctx, q, tr.SessionID, key); err != nil {
		return err
	}
	if kind == factTranscriptPrompt {
		return recomputeOtherSessions(ctx, q, tr.SessionID, key)
	}
	return nil
}

// foldCase reports whether paths compare case-insensitively on this OS.
var foldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

func normPath(p string) string {
	p = filepath.ToSlash(filepath.Clean(p))
	if foldCase {
		p = strings.ToLower(p)
	}
	return p
}

// repoForCwd maps a transcript line's cwd to the known repo whose root is
// the longest path prefix of it (transcripts carry no repo root). Paths are
// case-folded on Windows and macOS.
func repoForCwd(ctx context.Context, q *db.Queries, cwd string) (string, string, error) {
	if cwd == "" {
		return "", "", nil
	}
	rs, err := q.ListRepos(ctx)
	if err != nil {
		return "", "", err
	}
	c := normPath(cwd)
	var id, root string
	best := -1
	consider := func(repoID, repoRoot string) {
		if repoRoot == "" {
			return
		}
		rr := normPath(repoRoot)
		if (c == rr || strings.HasPrefix(c, strings.TrimSuffix(rr, "/")+"/")) && len(rr) > best {
			id, root, best = repoID, repoRoot, len(rr)
		}
	}
	links, err := q.ListRepoWorktrees(ctx)
	if err != nil {
		return "", "", err
	}
	for _, link := range links {
		consider(model.RepoIDForRoot(link.CommonRoot), link.CheckoutRoot)
	}
	for _, r := range rs {
		consider(r.ID, r.Root)
	}
	return id, root, nil
}

// near returns the stored-time bounds at ± DedupeTolerance.
func near(at string) (string, string, error) {
	t, err := pjutil.ParseTime(at)
	if err != nil {
		return "", "", err
	}
	return pjutil.Time(t.Add(-DedupeTolerance)), pjutil.Time(t.Add(DedupeTolerance)), nil
}

// transcriptDuplicate reports whether the transcript prompt p (keyed key in
// session) duplicates a prompt seen elsewhere:
//   - with a promptId (a global UUID): a hook prompt with that id in
//     another session, or a transcript prompt with that id in another
//     session that sorts first by (time, session, event id) (a forked
//     session's transcript repeats its parent's prompts);
//   - in the same session: a hook prompt of another key within ±2 s, when
//     either side has no promptId of its own.
//
// Same-key hook prompts of the session are found by the caller.
func transcriptDuplicate(ctx context.Context, q *db.Queries, session, key string, p db.TurnFact) (bool, error) {
	noID := strings.HasPrefix(key, transcriptKeyPrefix)
	if !noID {
		facts, err := q.ListPromptFactsByPromptID(ctx, key)
		if err != nil {
			return false, err
		}
		for _, f := range facts {
			if f.SessionID == session {
				continue
			}
			if f.HookEvent == hookUserPromptSubmit {
				return true, nil
			}
			if f.At < p.At || (f.At == p.At && (f.SessionID < session || (f.SessionID == session && f.EventID < p.EventID))) {
				return true, nil
			}
		}
	}
	from, to, err := near(p.At)
	if err != nil {
		return false, err
	}
	hooks, err := q.ListPromptFactsNear(ctx, db.ListPromptFactsNearParams{
		SessionID: session, HookEvent: hookUserPromptSubmit, FromAt: from, ToAt: to})
	if err != nil {
		return false, err
	}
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
			PromptID: pid, Cwd: f.Cwd, RepoID: f.RepoID, Agent: f.Agent,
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
	facts, err := q.ListPromptFactsNear(ctx, db.ListPromptFactsNearParams{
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

// recomputeOtherSessions recomputes the turns of key in every other
// session after a prompt with that promptId arrived in session (forked
// sessions share prompt ids). Only sessions with a prompt fact of key can
// have a turn of it: recomputing one without would delete a row that does
// not exist.
func recomputeOtherSessions(ctx context.Context, q *db.Queries, session, key string) error {
	if key == "" || strings.HasPrefix(key, transcriptKeyPrefix) || strings.HasPrefix(key, "event:") {
		return nil
	}
	sessions, err := q.ListPromptSessions(ctx, key)
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s == session {
			continue
		}
		if err := recompute(ctx, q, s, key); err != nil {
			return err
		}
	}
	return nil
}

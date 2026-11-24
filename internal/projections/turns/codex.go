package turns

// Codex turns (docs/CODEX-PLAN.md §3.4). codex.rollout_seen events become
// facts in turn_facts, with agent codex, and the turns rows are derived
// from the facts like the Claude ones: by event time, never by seq, so any
// ingest order of the same events gives the same rows (the reader emits
// one file at a time, so a helper thread's lines can come before or after
// its root's).
//
// Each fact is stored under a key of the session (the root thread id):
//   - a root-thread line of a user turn: the turn id (the turn key);
//   - a helper-thread line with a ParentTurnID (the reader sets it on a
//     helper's turn_started): that root turn;
//   - the session line and the cwd lines: "codex:ctx" (a cwd line is also
//     kept under its turn key, as event id + "#ctx" under codex:ctx);
//   - a root turn some other trigger started, and the lines of that turn:
//     "codex:other:<turn id>";
//   - activity with no turn to join, such as a helper's session line and
//     its other lines (they carry the helper's own turn id): "codex:open".
//
// A helper thread never makes a turn; its session line counts one subagent
// of the root turn open at its time, and its lines are heartbeats of the
// root turn they map to.
//
// A user turn (a root turn_started with trigger "user" or none) is one
// turns row, keyed by its turn id. Its prompt is its first prompt line, or
// its turn_started; its end is its first turn_completed (stop) or
// turn_aborted (interrupted). Its heartbeats are its own activity and
// helper lines up to its end, plus the session-level activity (codex:open,
// codex:other:*) from its prompt up to its end or, while it is open, the
// next turn's prompt: the root turn that was open at that time.
// Segments start with the cwd the turn opened in: its own turn_context cwd
// line when that comes before its first activity, else the latest session
// or cwd line before it; each later cwd line or command cwd that differs
// starts a new segment. Helper lines never change segments.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// agentCodex is the agent column of every row made from codex.* events.
const agentCodex = string(model.AgentCodex)

// Codex fact kinds (turn_facts.hook_event). Root-thread lines keep the
// event kind; helper-thread lines are prefixed with codex.helper.
const (
	codexSession      = "codex.session"
	codexCwd          = "codex.cwd"
	codexTurnStarted  = "codex.turn_started"
	codexOtherStarted = "codex.turn_started.other" // a root turn no user started
	codexCompleted    = "codex.turn_completed"
	codexAborted      = "codex.turn_aborted"
	codexPrompt       = "codex.prompt"
	codexActivity     = "codex.activity"
	codexCommand      = "codex.command" // activity with a cwd or a command blob
	codexHelper       = "codex.helper."
	codexHelperThread = codexHelper + "session" // one per helper thread: a subagent
	codexHelperCmd    = codexHelper + "command"
)

// Session-level keys of Codex facts.
const (
	codexKeyCtx   = "codex:ctx"
	codexKeyOpen  = "codex:open"
	codexKeyOther = "codex:other:"
	codexCtxID    = "#ctx" // suffix of the codex:ctx copy of a cwd line
)

// Attended values of a Codex fact (turn_facts.attended): the originator is
// known to be interactive, known to be codex exec, or not reported.
const (
	codexAttended   = 1
	codexUnattended = 0
	codexAttendedNA = -1
)

// codexFarFuture bounds an open window.
const codexFarFuture = "9999-12-31T23:59:59.999999999Z"

// codexUserTrigger reports whether a turn_started was a user's (older
// files have no attribution).
func codexUserTrigger(trigger string) bool { return trigger == "" || trigger == "user" }

// codexAttendedOf is the attended value of a line's originator: codex exec
// (originator codex_exec, or any originator naming exec) is unattended.
func codexAttendedOf(originator string) int64 {
	switch {
	case originator == "":
		return codexAttendedNA
	case strings.Contains(strings.ToLower(originator), "exec"):
		return codexUnattended
	}
	return codexAttended
}

// codexAt is the exact instant of a line, or the envelope's when it has none.
func codexAt(env events.Envelope, c events.CodexRolloutSeenV1) time.Time {
	if !c.At.IsZero() {
		return c.At
	}
	return env.OccurredAt
}

func isCodexUserKey(key string) bool { return key != "" && !strings.HasPrefix(key, "codex:") }

// codexKindOf is the fact kind of a line.
func codexKindOf(c events.CodexRolloutSeenV1) string {
	kind := string(c.Kind)
	switch c.Kind {
	case events.CodexKindActivity:
		if c.Cwd != "" || c.CommandBlob != "" {
			kind = "command"
		}
	case events.CodexKindTurnStarted:
		if !c.IsHelper() && !codexUserTrigger(c.Trigger) {
			return codexOtherStarted
		}
	}
	if c.IsHelper() {
		return codexHelper + kind
	}
	return "codex." + kind
}

// codexHeartbeat reports whether a fact kind counts as activity of the turn
// it is attributed to (own or session-level).
func codexHeartbeat(kind string) bool {
	switch kind {
	case codexActivity, codexCommand, codexPrompt, codexCompleted, codexAborted, codexOtherStarted, codexTurnStarted:
		return true
	}
	return strings.HasPrefix(kind, codexHelper)
}

// codex records one codex.rollout_seen line as a fact and updates the turns
// it can change.
func (p Projector) codex(ctx context.Context, q *db.Queries, env events.Envelope, c events.CodexRolloutSeenV1) error {
	sid := c.RootThreadID
	if sid == "" {
		return projections.Skip(errors.New("turns: codex line without a root thread id"))
	}
	at := codexAt(env, c)
	kind := codexKindOf(c)
	f := db.InsertTurnFactParams{
		EventID: env.ID, SessionID: sid, At: pjutil.Time(at), HookEvent: kind, Cwd: c.Cwd, RepoID: c.RepoID,
		RepoRoot: c.RepoRoot, Branch: c.Branch, Attended: codexAttendedOf(c.Originator), FilePathsJson: "[]", Agent: agentCodex,
	}
	if f.RepoID == "" && f.RepoRoot != "" {
		f.RepoID = model.RepoIDForRoot(f.RepoRoot)
	}
	helper := c.IsHelper()
	switch {
	case kind == codexSession:
		f.PromptID = codexKeyCtx
		if err := q.InsertTurnFact(ctx, f); err != nil {
			return err
		}
		if err := q.InsertInteraction(ctx, db.InsertInteractionParams{
			EventID: env.ID, SessionID: sid, At: f.At, Kind: string(model.InteractionSessionStart), Detail: "startup",
			Cwd: c.Cwd, RepoID: f.RepoID, Agent: agentCodex,
		}); err != nil {
			return err
		}
		return codexRecomputeFrom(ctx, q, sid, "") // attendance and inherited cwd of every turn
	case kind == codexCwd:
		dup := f
		dup.EventID, dup.PromptID = env.ID+codexCtxID, codexKeyCtx
		if err := q.InsertTurnFact(ctx, dup); err != nil {
			return err
		}
		if c.TurnID != "" {
			key, err := codexKey(ctx, q, sid, c.TurnID)
			if err != nil {
				return err
			}
			f.PromptID = key
			if err := q.InsertTurnFact(ctx, f); err != nil {
				return err
			}
		}
		// Its turn (open at its time, or the one whose prompt follows) and
		// the turns after it, which inherit the cwd.
		from := ""
		if o, err := q.CodexTurnOwning(ctx, db.CodexTurnOwningParams{SessionID: sid, At: f.At}); err == nil {
			from = o.StartedAt
		} else if !pjutil.NotFound(err) {
			return err
		}
		return codexRecomputeFrom(ctx, q, sid, from)
	case kind == codexOtherStarted:
		return codexOther(ctx, q, f, c.TurnID)
	}

	turn := c.TurnID
	if helper {
		turn = c.ParentTurnID
	}
	key := codexKeyOpen
	if turn != "" {
		var err error
		if key, err = codexKey(ctx, q, sid, turn); err != nil {
			return err
		}
	}
	f.PromptID = key
	if !isCodexUserKey(key) {
		return codexForeign(ctx, q, f)
	}
	switch kind {
	case codexTurnStarted, codexPrompt:
		old, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: sid, PromptID: key})
		if err != nil && !pjutil.NotFound(err) {
			return err
		}
		if err := q.InsertTurnFact(ctx, f); err != nil {
			return err
		}
		if err := codexRecompute(ctx, q, sid, key); err != nil {
			return err
		}
		// The previous turn's window ends at this turn's prompt.
		anchors := []string{old.StartedAt}
		if cur, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: sid, PromptID: key}); err == nil {
			anchors = append(anchors, cur.StartedAt)
		} else if !pjutil.NotFound(err) {
			return err
		}
		done := map[string]bool{key: true}
		for _, a := range anchors {
			if a == "" {
				continue
			}
			prev, err := q.CodexTurnBefore(ctx, db.CodexTurnBeforeParams{SessionID: sid, At: a, PromptID: key})
			if pjutil.NotFound(err) {
				continue
			} else if err != nil {
				return err
			}
			if !done[prev.PromptID] {
				done[prev.PromptID] = true
				if err := codexRecompute(ctx, q, sid, prev.PromptID); err != nil {
					return err
				}
			}
		}
		return nil
	case codexCompleted, codexAborted:
		if err := q.InsertTurnFact(ctx, f); err != nil {
			return err
		}
		return codexRecompute(ctx, q, sid, key)
	}
	return p.codexOwnHeartbeat(ctx, q, f)
}

// codexKey is the key of a line of root turn turnID: the turn id, or the
// codex:other key once the turn is known to be no user's.
func codexKey(ctx context.Context, q *db.Queries, sid, turnID string) (string, error) {
	other := codexKeyOther + turnID
	if _, err := q.LastTurnFact(ctx, db.LastTurnFactParams{SessionID: sid, PromptID: other}); err == nil {
		return other, nil
	} else if !pjutil.NotFound(err) {
		return "", err
	}
	return turnID, nil
}

// codexOther records the turn_started of a root turn no user started: the
// turn and every line of it already stored become session-level activity
// of the user turn open at the time.
func codexOther(ctx context.Context, q *db.Queries, f db.InsertTurnFactParams, turnID string) error {
	sid := f.SessionID
	other := codexKeyOther + turnID
	f.PromptID = other
	facts, err := q.ListTurnFacts(ctx, db.ListTurnFactsParams{SessionID: sid, PromptID: turnID})
	if err != nil {
		return err
	}
	lo, hi := f.At, f.At
	for _, x := range facts {
		lo, hi = min(lo, x.At), max(hi, x.At)
		if err := q.DeleteInteraction(ctx, x.EventID); err != nil { // a prompt interaction it may have had
			return err
		}
	}
	if err := q.RekeyTurnFacts(ctx, db.RekeyTurnFactsParams{ToKey: other, SessionID: sid, FromKey: turnID}); err != nil {
		return err
	}
	if err := q.InsertTurnFact(ctx, f); err != nil {
		return err
	}
	if err := codexRecompute(ctx, q, sid, turnID); err != nil { // drops a row it may have had
		return err
	}
	return codexRecomputeSpan(ctx, q, sid, lo, hi)
}

// codexForeign records a session-level fact (codex:open, codex:other:*) and
// adds it to the user turn open at its time. Like the incremental path of
// the own facts, the result equals codexRecompute of that turn: the fact
// lies in the turn's window exactly when the turn was open at its time.
func codexForeign(ctx context.Context, q *db.Queries, f db.InsertTurnFactParams) error {
	if n, err := q.TurnFactExists(ctx, f.EventID); err != nil || n != 0 {
		return err // already stored: counted once
	}
	if err := q.InsertTurnFact(ctx, f); err != nil {
		return err
	}
	if !codexHeartbeat(f.HookEvent) {
		return nil
	}
	o, err := q.CodexTurnOwning(ctx, db.CodexTurnOwningParams{SessionID: f.SessionID, At: f.At})
	if pjutil.NotFound(err) {
		return nil
	} else if err != nil {
		return err
	}
	if o.EndedAt.Valid && f.At > o.EndedAt.String {
		return nil
	}
	t, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: f.SessionID, PromptID: o.PromptID})
	if err != nil {
		return err
	}
	codexCount(&t, f.HookEvent, f.At)
	return codexProgress(ctx, q, t)
}

// codexOwnHeartbeat records a heartbeat of a user turn. When it sorts after
// every fact of its turn it updates the row in place (the full recompute
// would read the same facts plus this one last); otherwise the turn is
// recomputed.
func (p Projector) codexOwnHeartbeat(ctx context.Context, q *db.Queries, f db.InsertTurnFactParams) error {
	sid, key := f.SessionID, f.PromptID
	if n, err := q.TurnFactExists(ctx, f.EventID); err != nil || n != 0 {
		return err
	}
	last, lerr := q.LastTurnFact(ctx, db.LastTurnFactParams{SessionID: sid, PromptID: key})
	if lerr != nil && !pjutil.NotFound(lerr) {
		return lerr
	}
	if err := q.InsertTurnFact(ctx, f); err != nil {
		return err
	}
	t, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: sid, PromptID: key})
	if pjutil.NotFound(err) {
		return nil // no turn_started yet: the turn's recompute will count it
	} else if err != nil {
		return err
	}
	if p.recomputeOnly || lerr != nil || f.At < last.At || (f.At == last.At && f.EventID < last.EventID) {
		return codexRecompute(ctx, q, sid, key)
	}
	if t.EndedAt.Valid && f.At > t.EndedAt.String {
		return nil // after the turn's end
	}
	if f.HookEvent == codexCommand && f.Cwd != "" {
		segs, err := decodeSegments(t.CwdChangesJson)
		if err != nil {
			return err
		}
		lastSeg := segs[len(segs)-1]
		if lastSeg.Cwd != f.Cwd {
			// The first cwd of a turn that opened without one, or a cwd
			// before the prompt: the full rule decides.
			if (len(segs) == 1 && lastSeg.Cwd == "") || f.At <= t.StartedAt {
				return codexRecompute(ctx, q, sid, key)
			}
			seg, err := segmentOf(db.TurnFact{At: f.At, Cwd: f.Cwd, RepoID: f.RepoID, RepoRoot: f.RepoRoot, Branch: f.Branch})
			if err != nil {
				return err
			}
			t.CwdChangesJson = pjutil.JSON(append(segs, seg), "[]")
		}
	}
	codexCount(&t, f.HookEvent, f.At)
	return codexProgress(ctx, q, t)
}

// codexCount adds one heartbeat of kind at to t.
func codexCount(t *db.Turn, kind, at string) {
	if at > t.LastHeartbeatAt {
		t.LastHeartbeatAt = at
	}
	switch kind {
	case codexCommand, codexHelperCmd:
		t.ToolCount++
	case codexHelperThread:
		t.SubagentCount++
	}
}

func codexProgress(ctx context.Context, q *db.Queries, t db.Turn) error {
	return q.UpdateTurnProgress(ctx, db.UpdateTurnProgressParams{
		EndedAt: t.EndedAt, EndKind: t.EndKind, LastHeartbeatAt: t.LastHeartbeatAt, ToolCount: t.ToolCount,
		SubagentCount: t.SubagentCount, FilePathsJson: t.FilePathsJson, CwdChangesJson: t.CwdChangesJson,
		SessionID: t.SessionID, PromptID: t.PromptID,
	})
}

// codexRecomputeFrom recomputes every Codex turn of a session whose prompt
// is at or after from ("" for all).
func codexRecomputeFrom(ctx context.Context, q *db.Queries, sid, from string) error {
	keys, err := q.ListCodexTurnsFrom(ctx, db.ListCodexTurnsFromParams{SessionID: sid, FromAt: from})
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := codexRecompute(ctx, q, sid, k); err != nil {
			return err
		}
	}
	return nil
}

// codexRecomputeSpan recomputes the Codex turns open at some instant of
// [lo, hi]: the one open at lo and every one whose prompt is in (lo, hi].
func codexRecomputeSpan(ctx context.Context, q *db.Queries, sid, lo, hi string) error {
	from := lo
	if o, err := q.CodexTurnOwning(ctx, db.CodexTurnOwningParams{SessionID: sid, At: lo}); err == nil {
		from = o.StartedAt
	} else if !pjutil.NotFound(err) {
		return err
	}
	keys, err := q.ListCodexTurnsFrom(ctx, db.ListCodexTurnsFromParams{SessionID: sid, FromAt: from})
	if err != nil {
		return err
	}
	for _, k := range keys {
		t, err := q.GetTurn(ctx, db.GetTurnParams{SessionID: sid, PromptID: k})
		if err != nil {
			return err
		}
		if t.StartedAt > hi {
			break
		}
		if err := codexRecompute(ctx, q, sid, k); err != nil {
			return err
		}
	}
	return nil
}

func decodeSegments(s string) ([]model.TurnSegment, error) {
	var segs []model.TurnSegment
	if err := json.Unmarshal([]byte(s), &segs); err != nil {
		return nil, fmt.Errorf("turns: cwd_changes_json: %w", err)
	}
	if len(segs) == 0 {
		return []model.TurnSegment{{}}, nil
	}
	return segs, nil
}

func before(a, b db.TurnFact) bool { return a.At < b.At || (a.At == b.At && a.EventID < b.EventID) }

// codexSessionFacts returns the helper and non-user turn facts joined by
// time to a root turn in [from, to).
func codexSessionFacts(ctx context.Context, q *db.Queries, sid, from, to string) ([]db.TurnFact, error) {
	open, err := q.ListTurnFactsBetween(ctx, db.ListTurnFactsBetweenParams{SessionID: sid, PromptID: codexKeyOpen, FromAt: from, ToAt: to})
	if err != nil {
		return nil, err
	}
	other, err := q.ListCodexOtherFactsBetween(ctx, db.ListCodexOtherFactsBetweenParams{SessionID: sid, FromAt: from, ToAt: to})
	return append(open, other...), err
}

// codexRecompute derives the turns row of user turn key of session sid from
// its facts and the session-level facts (see the file comment).
func codexRecompute(ctx context.Context, q *db.Queries, sid, key string) error {
	facts, err := q.ListTurnFacts(ctx, db.ListTurnFactsParams{SessionID: sid, PromptID: key})
	if err != nil {
		return err
	}
	si := slices.IndexFunc(facts, func(f db.TurnFact) bool { return f.HookEvent == codexTurnStarted })
	pi := slices.IndexFunc(facts, func(f db.TurnFact) bool { return f.HookEvent == codexPrompt })
	for _, f := range facts { // the chosen one is inserted again below
		if f.HookEvent == codexTurnStarted || f.HookEvent == codexPrompt {
			if err := q.DeleteInteraction(ctx, f.EventID); err != nil {
				return err
			}
		}
	}
	if si < 0 {
		return q.DeleteTurn(ctx, db.DeleteTurnParams{SessionID: sid, PromptID: key})
	}
	start := facts[si]
	chosen := start
	if pi >= 0 {
		chosen = facts[pi]
	}
	promptAt, lower := chosen.At, min(start.At, chosen.At)
	t := db.Turn{
		SessionID: sid, PromptID: key, StartedAt: promptAt, LastHeartbeatAt: promptAt, Source: SourceRollout,
		Agent: agentCodex, FilePathsJson: "[]",
	}
	for _, f := range facts {
		if (f.HookEvent == codexCompleted || f.HookEvent == codexAborted) && f.At >= lower {
			t.EndedAt = sql.NullString{String: f.At, Valid: true}
			t.EndKind = string(model.TurnEndStop)
			if f.HookEvent == codexAborted {
				t.EndKind = string(model.TurnEndInterrupted)
			}
			break
		}
	}
	inTurn := func(at string) bool { return at >= lower && (!t.EndedAt.Valid || at <= t.EndedAt.String) }

	// Attended: the turn_started's originator, else the session line's.
	att := start.Attended
	if att == codexAttendedNA {
		if s, err := q.FirstCodexSessionFact(ctx, sid); err == nil {
			att = s.Attended
		} else if !pjutil.NotFound(err) {
			return err
		}
	}
	t.Attended = pjutil.Int(att != codexUnattended)

	// Heartbeats: own facts in the turn, session-level facts in its window.
	to := codexFarFuture
	if t.EndedAt.Valid {
		end, err := pjutil.ParseTime(t.EndedAt.String)
		if err != nil {
			return err
		}
		to = pjutil.Time(end.Add(time.Nanosecond))
	} else if next, err := q.CodexTurnAfter(ctx, db.CodexTurnAfterParams{SessionID: sid, At: promptAt, PromptID: key}); err == nil {
		to = next.StartedAt
	} else if !pjutil.NotFound(err) {
		return err
	}
	for _, f := range facts {
		if f.EventID == start.EventID || f.EventID == chosen.EventID || f.HookEvent == codexCompleted ||
			f.HookEvent == codexAborted || !codexHeartbeat(f.HookEvent) || !inTurn(f.At) {
			continue
		}
		codexCount(&t, f.HookEvent, f.At)
	}
	foreign, err := codexSessionFacts(ctx, q, sid, promptAt, to)
	if err != nil {
		return err
	}
	for _, f := range foreign {
		if codexHeartbeat(f.HookEvent) {
			codexCount(&t, f.HookEvent, f.At)
		}
	}

	// Segments.
	var changes []db.TurnFact // own cwd lines and root command cwds, in order
	var firstAct *db.TurnFact
	for i, f := range facts {
		switch f.HookEvent {
		case codexCwd:
			changes = append(changes, f)
		case codexActivity, codexCommand:
			if !inTurn(f.At) {
				continue
			}
			if firstAct == nil {
				firstAct = &facts[i]
			}
			if f.HookEvent == codexCommand && f.Cwd != "" {
				changes = append(changes, f)
			}
		}
	}
	var first db.TurnFact
	switch {
	case len(changes) > 0 && changes[0].HookEvent == codexCwd && (firstAct == nil || !before(*firstAct, changes[0])):
		first, changes = changes[0], changes[1:] // the turn's own turn_context
	default:
		c, err := q.LatestCodexCwdBefore(ctx, db.LatestCodexCwdBeforeParams{SessionID: sid, Before: start.At})
		if err == nil {
			first = c
		} else if !pjutil.NotFound(err) {
			return err
		}
		if first.Cwd == "" && len(changes) > 0 {
			first, changes = changes[0], changes[1:] // no cwd yet: the first one opens the turn
		}
	}
	first.At = promptAt
	seg0, err := segmentOf(first)
	if err != nil {
		return err
	}
	segs := []model.TurnSegment{seg0}
	for _, f := range changes {
		if !inTurn(f.At) || f.Cwd == segs[len(segs)-1].Cwd {
			continue
		}
		seg, err := segmentOf(f)
		if err != nil {
			return err
		}
		if f.At <= promptAt {
			seg.At = segs[len(segs)-1].At
			segs[len(segs)-1] = seg
			continue
		}
		segs = append(segs, seg)
	}
	seg0 = segs[0]
	t.RepoID, t.Branch = seg0.RepoID, seg0.Branch
	t.CwdChangesJson = pjutil.JSON(segs, "[]")
	if err := q.InsertInteraction(ctx, db.InsertInteractionParams{
		EventID: chosen.EventID, SessionID: sid, At: promptAt, Kind: string(model.InteractionPrompt), PromptID: key,
		Cwd: seg0.Cwd, RepoID: seg0.RepoID, Agent: agentCodex,
	}); err != nil {
		return err
	}
	return q.UpsertTurn(ctx, db.UpsertTurnParams(t))
}

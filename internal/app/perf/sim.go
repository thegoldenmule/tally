package perf

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/spool"
)

// HookVersion is the hook and plugin version stamped on generated records.
const HookVersion = "0.1.0"

// daySim simulates the Claude sessions of one day.
type daySim struct {
	g                    *Generator
	r                    *rand.Rand
	d                    model.LocalDate
	idx                  int
	start, end           time.Time
	lunchStart, lunchEnd time.Time
	meetings             []model.CalendarOccurrence

	items    []item
	err      error
	last     time.Time
	sessions int
	turns    int
	// activity is when each repo was worked in (turn ends), for commits
	// and for the review's block projects.
	activity []repoTime
}

type repoTime struct {
	at   time.Time
	repo *repo
}

// session is one running Claude Code session.
type session struct {
	id, transcript, cwd string
	pid                 int
	repo                *repo
	prompt              string // current prompt id ("" before the first prompt)
	attended            bool
}

// lane runs back-to-back sessions from start to the end of the day,
// choosing each session's repo from pool.
func (s *daySim) lane(l int, start time.Time, pool []*repo) {
	r := s.r
	t := start
	for t.Before(s.end) && s.err == nil {
		rp := pool[r.IntN(len(pool))]
		s.branch(rp)
		sess := &session{id: uuid(r), pid: 20000 + r.IntN(60000), repo: rp, cwd: rp.root, attended: true}
		sess.transcript = "/Users/me/.claude/projects/" + strings.ReplaceAll(rp.root, "/", "-") + "/" + sess.id + ".jsonl"
		if !rp.discovered {
			rp.discovered = true
			it, err := draft(events.RepoStream(rp.id), events.RepoDiscoveredV1{Root: rp.root, MainRoot: rp.root, RemoteURL: rp.remote, Name: rp.name,
				UserEmail: "me@example.com"}, t, events.SourceHook, "")
			if err != nil {
				s.err = err
				return
			}
			s.items = append(s.items, it)
		}
		s.sessions++
		src := "startup"
		if r.Float64() < 0.12 {
			src = "resume"
		}
		s.hook(t, sess, "SessionStart", map[string]any{"source": src, "model": "claude-opus-5-5"}, spool.Text{})
		sessEnd := t.Add(between(r, 50*60, 240*60))
		if sessEnd.After(s.end) {
			sessEnd = s.end
		}
		t = t.Add(between(r, 5, 90))
		lastAct := t
		for t.Before(sessEnd) && s.err == nil {
			t = s.avoid(l, t)
			if !t.Before(sessEnd) {
				break
			}
			t = s.turn(sess, t)
			lastAct = t
			think := s.think()
			if think > 75*time.Second && r.Float64() < 0.7 {
				s.hook(t.Add(60*time.Second), sess, "Notification", map[string]any{"notification_type": "idle_prompt", "message": "Claude is waiting for your input"}, spool.Text{})
			}
			t = t.Add(think)
		}
		if r.Float64() < 0.8 {
			endAt := lastAct.Add(between(r, 30, 20*60))
			reason := []string{"prompt_input_exit", "other", "clear", "logout"}[r.IntN(4)]
			s.hook(endAt, sess, "SessionEnd", map[string]any{"reason": reason}, spool.Text{})
			lastAct = endAt
		}
		if lastAct.After(s.last) {
			s.last = lastAct
		}
		t = lastAct.Add(between(r, 60, 20*60))
	}
}

// think is the pause between a turn's end and the next prompt.
func (s *daySim) think() time.Duration {
	r := s.r
	switch x := r.Float64(); {
	case x < 0.55:
		return between(r, 10, 90)
	case x < 0.9:
		return between(r, 90, 6*60)
	default:
		return between(r, 6*60, 14*60)
	}
}

// avoid moves t out of lunch, and usually out of meetings (lane 0 almost
// always waits; other lanes keep going more often).
func (s *daySim) avoid(l int, t time.Time) time.Time {
	if !t.Before(s.lunchStart) && t.Before(s.lunchEnd) {
		t = s.lunchEnd.Add(between(s.r, 0, 8*60))
	}
	for _, m := range s.meetings {
		if m.AllDay || m.MyRSVP == model.RSVPDeclined || m.Transparency == model.Transparent {
			continue
		}
		if !t.Before(m.Start) && t.Before(m.End) {
			p := 0.9
			if l > 0 {
				p = 0.5
			}
			if s.r.Float64() < p {
				t = m.End.Add(between(s.r, 0, 5*60))
			}
		}
	}
	return t
}

// branch moves a repo to a new ticket branch every few days.
func (s *daySim) branch(rp *repo) {
	if rp.branch != "" && s.idx <= rp.branchUntil {
		return
	}
	s.g.state.ticket++
	n := 100 + s.g.state.ticket
	switch {
	case rp.ticket == "":
		rp.branch = "main"
	case s.r.Float64() < 0.08:
		rp.branch = fmt.Sprintf("hotfix/%s-%d", rp.ticket, n)
	default:
		rp.branch = fmt.Sprintf("feature/%s-%d-%s", rp.ticket, n, words(s.r, 1))
	}
	rp.branchUntil = s.idx + 1 + s.r.IntN(5)
}

var tools = []string{"Read", "Read", "Read", "Edit", "Edit", "Bash", "Bash", "Grep", "Glob", "Write", "TodoWrite"}

// turn simulates one prompt starting at p and returns when it ended.
func (s *daySim) turn(sess *session, p time.Time) time.Time {
	r := s.r
	s.turns++
	sess.prompt = uuid(r)
	switch x := r.Float64(); {
	case x < 0.15 && len(sess.repo.subdirs) > 0:
		sess.cwd = sess.repo.root + "/" + sess.repo.subdirs[r.IntN(len(sess.repo.subdirs))]
	case x < 0.25:
		sess.cwd = sess.repo.root
	}
	s.hook(p, sess, "UserPromptSubmit", nil, spool.Text{Prompt: sentence(r, 40, 400)})
	t := p.Add(between(r, 2, 12))
	if r.Float64() < 0.08 { // an internal agent (title generator)
		s.hook(t, sess, "SubagentStop", map[string]any{"agent_id": hexOf(r), "agent_type": ""}, spool.Text{LastAssistantMessage: words(r, 4)})
	}
	n := minTools + r.IntN(maxTools-minTools+1)
	sub := -1
	if r.Float64() < 0.12 {
		sub = r.IntN(n)
	}
	perm := -1
	if r.Float64() < 0.12 {
		perm = r.IntN(n)
	}
	for k := 0; k < n; k++ {
		t = t.Add(between(r, minToolGap, maxToolGap))
		if k == perm {
			s.hook(t, sess, "Notification", map[string]any{"notification_type": "permission_prompt", "message": "Claude needs your permission to use Bash"}, spool.Text{})
			t = t.Add(between(r, 6, 120))
		}
		if k == sub {
			agent := hexOf(r)
			s.hook(t, sess, "SubagentStart", map[string]any{"agent_id": agent, "agent_type": "Explore"}, spool.Text{})
			for j, m := 0, 3+r.IntN(10); j < m; j++ {
				t = t.Add(between(r, 2, 15))
				s.tool(t, sess, agent)
			}
			t = t.Add(between(r, 2, 10))
			s.hook(t, sess, "SubagentStop", map[string]any{"agent_id": agent, "agent_type": "Explore",
				"agent_transcript_path": strings.TrimSuffix(sess.transcript, ".jsonl") + "/subagents/agent-" + agent + ".jsonl"},
				spool.Text{LastAssistantMessage: sentence(r, 100, 1500)})
			continue
		}
		s.tool(t, sess, "")
	}
	if r.Float64() < 0.02 {
		t = t.Add(between(r, 2, 10))
		s.hook(t, sess, "PreCompact", map[string]any{"trigger": "auto"}, spool.Text{})
		t = t.Add(between(r, 20, 60))
		s.hook(t, sess, "PostCompact", map[string]any{"trigger": "auto"}, spool.Text{CompactSummary: sentence(r, 2000, 6000)})
	}
	t = t.Add(between(r, 3, 30))
	switch x := r.Float64(); {
	case x < 0.93:
		s.hook(t, sess, "Stop", map[string]any{"stop_hook_active": false}, spool.Text{LastAssistantMessage: sentence(r, 200, 1800)})
	case x < 0.94:
		s.hook(t, sess, "StopFailure", map[string]any{"error": "rate_limit"}, spool.Text{ErrorDetails: sentence(r, 40, 200)})
	default: // interrupted (Esc): no Stop
	}
	s.activity = append(s.activity, repoTime{at: t, repo: sess.repo})
	return t
}

// tool records one PostToolUse (or, rarely, PostToolUseFailure).
func (s *daySim) tool(t time.Time, sess *session, agent string) {
	r := s.r
	name := tools[r.IntN(len(tools))]
	input := map[string]any{}
	var text spool.Text
	switch name {
	case "Read", "Edit", "Write":
		input["file_path"] = sess.repo.files[r.IntN(len(sess.repo.files))]
	case "Bash":
		text.Command = []string{"go test ./...", "git status", "pnpm -C ui test", "make lint", "ls -la", "git diff --stat"}[r.IntN(6)]
		input["description"] = "Run " + words(r, 2)
	case "Grep":
		input["pattern"] = words(r, 1)
		input["path"] = sess.cwd
	case "Glob":
		input["pattern"] = "**/*.go"
	case "TodoWrite":
	}
	fields := map[string]any{
		"tool_name": name, "tool_input": input, "tool_use_id": "toolu_" + hexOf(r) + hexOf(r)[:8],
		"tool_response": map[string]any{"_present": true, "_bytes": 50 + r.IntN(20000)}, "duration_ms": 5 + r.IntN(4000),
	}
	if agent != "" {
		fields["agent_id"] = agent
		fields["agent_type"] = "Explore"
	}
	ev := "PostToolUse"
	if r.Float64() < 0.03 {
		ev = "PostToolUseFailure"
		delete(fields, "tool_response")
		fields["is_interrupt"] = false
		text.Error = "exit status 1: " + sentence(r, 20, 300)
	}
	s.hook(t, sess, ev, fields, text)
}

// hook adds one spool record for sess at at.
func (s *daySim) hook(at time.Time, sess *session, event string, fields map[string]any, text spool.Text) {
	r := s.r
	at = at.UTC().Truncate(time.Millisecond)
	payload := map[string]any{
		"session_id": sess.id, "transcript_path": sess.transcript, "cwd": sess.cwd, "hook_event_name": event,
	}
	if sess.prompt != "" {
		payload["prompt_id"] = sess.prompt
	}
	switch event {
	case "UserPromptSubmit", "PostToolUse", "PostToolUseFailure", "Stop", "SubagentStop":
		payload["permission_mode"] = "default"
		payload["effort"] = map[string]any{"level": "medium"}
	}
	for k, v := range fields {
		payload[k] = v
	}
	b, err := json.Marshal(payload)
	if err != nil {
		s.err = err
		return
	}
	attended := "0"
	if sess.attended {
		attended = "1"
	}
	rec := &spool.Record{
		SpoolV: spool.Version, ID: mintULID(at, r), ReceivedAt: at, HookVersion: HookVersion, PluginVersion: HookVersion,
		OS: "darwin", PID: 30000 + r.IntN(30000), PPID: sess.pid,
		Env: map[string]string{
			"CLAUDE_CODE_ENTRYPOINT": "cli", "CLAUDE_CODE_SESSION_ATTENDED": attended, "CLAUDE_CODE_SESSION_ID": sess.id,
			"CLAUDE_PID": strconv.Itoa(sess.pid), "CLAUDE_PROJECT_DIR": sess.repo.root, "AI_AGENT": "claude-code_2-1-317_harness",
		},
		Git:     &spool.Git{RepoRoot: sess.repo.root, Branch: sess.repo.branch},
		Payload: b, Text: text,
	}
	s.items = append(s.items, item{at: at, rec: rec})
}

// repoAt is the repo worked in nearest to t (the primary repo when idle).
func (s *daySim) repoAt(t time.Time) *repo {
	var best *repo
	var bestD time.Duration
	for _, a := range s.activity {
		d := a.at.Sub(t)
		if d < 0 {
			d = -d
		}
		if best == nil || d < bestD {
			best, bestD = a.repo, d
		}
	}
	if best == nil {
		return s.g.repos[0]
	}
	return best
}

// commits are the day's git commits: a few per repo worked in, at turn
// ends, seen by the git scanner a few minutes later.
func (s *daySim) commits() ([]item, error) {
	r := s.r
	byRepo := map[*repo][]time.Time{}
	var order []*repo
	for _, a := range s.activity {
		if _, ok := byRepo[a.repo]; !ok {
			order = append(order, a.repo)
		}
		byRepo[a.repo] = append(byRepo[a.repo], a.at)
	}
	var out []item
	for _, rp := range order {
		ends := byRepo[rp]
		for k, n := 0, r.IntN(6); k < n; k++ {
			at := ends[r.IntN(len(ends))].Add(between(r, 5, 120)).UTC().Truncate(time.Second)
			files := make([]string, 0, 4)
			for j, m := 0, 1+r.IntN(4); j < m; j++ {
				files = append(files, strings.TrimPrefix(rp.files[r.IntN(len(rp.files))], rp.root+"/"))
			}
			subject := rp.branch + ": " + sentence(r, 15, 60)
			if rp.ticket != "" {
				subject = fmt.Sprintf("%s-%d: %s", rp.ticket, 100+s.g.state.ticket, sentence(r, 15, 60))
			}
			it, err := draft(events.RepoStream(rp.id), events.GitCommitSeenV1{Commit: model.Commit{
				RepoID: rp.id, SHA: hexOf(r) + hexOf(r) + hexOf(r)[:8], AuthorTime: at, CommitterTime: at,
				Subject: subject, FilesChanged: files, AuthorEmail: "me@example.com",
			}}, at.Add(between(r, 60, 15*60)), events.SourceGit, events.ActorDaemon)
			if err != nil {
				return nil, err
			}
			out = append(out, it)
		}
	}
	return out, nil
}

var vocabulary = strings.Fields(`the a handler store request response error test fix add remove update refactor
	cache index query schema migration endpoint client server timeout retry config build deploy lint
	type interface struct field method function package module router auth token session user day entry
	proposal timeline grid snap merge split shift calendar meeting commit branch repo file path log`)

func words(r *rand.Rand, n int) string {
	w := make([]string, n)
	for i := range w {
		w[i] = vocabulary[r.IntN(len(vocabulary))]
	}
	return strings.Join(w, "-")
}

// sentence returns lo–hi bytes of words.
func sentence(r *rand.Rand, lo, hi int) string {
	n := lo + r.IntN(hi-lo+1)
	var b strings.Builder
	for b.Len() < n {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(vocabulary[r.IntN(len(vocabulary))])
	}
	return b.String()[:n]
}

func hexOf(r *rand.Rand) string { return fmt.Sprintf("%016x", r.Uint64()) }

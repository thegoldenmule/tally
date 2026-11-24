package codex

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/spool"
)

// The decoder reads only what docs/CODEX-PLAN.md §1 and §3.2 name. Each
// line is decoded in steps: the envelope (payload kept as raw bytes), then
// payload.type, then a per-type struct with only the listed fields. The
// payloads of response_item, world_state and every other line type, and
// the fields base_instructions, developer_instructions, the AgentMessage
// and Reasoning items and aggregated_output, are never decoded into Go
// values: encoding/json skips fields a struct does not name.

// envelope is one session-file line (codex-rs/history RolloutLine).
type envelope struct {
	Timestamp string          `json:"timestamp"`
	Ordinal   *int64          `json:"ordinal"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// typeOnly decodes only a "type" field.
type typeOnly struct {
	Type string `json:"type"`
}

// sessionMeta is the session_meta payload (protocol.rs SessionMetaLine),
// without base_instructions, dynamic_tools and the rest.
type sessionMeta struct {
	ID                          string          `json:"id"`
	SessionID                   string          `json:"session_id"`
	Timestamp                   string          `json:"timestamp"`
	Cwd                         string          `json:"cwd"`
	Originator                  string          `json:"originator"`
	CLIVersion                  string          `json:"cli_version"`
	Source                      json.RawMessage `json:"source"`
	ThreadSource                string          `json:"thread_source"`
	ParentThreadID              string          `json:"parent_thread_id"`
	SubagentHistoryStartOrdinal *int64          `json:"subagent_history_start_ordinal"`
	Git                         *struct {
		Branch string `json:"branch"`
	} `json:"git"`
}

// sessionSource is the object form of session_meta.source:
// {"subagent":{"thread_spawn":{"parent_thread_id":…}}}.
type sessionSource struct {
	Subagent *struct {
		ThreadSpawn *struct {
			ParentThreadID string `json:"parent_thread_id"`
		} `json:"thread_spawn"`
	} `json:"subagent"`
}

// turnContext is the turn_context payload: only turn_id and cwd.
type turnContext struct {
	TurnID string `json:"turn_id"`
	Cwd    string `json:"cwd"`
}

// taskStarted is event_msg task_started (alias turn_started).
type taskStarted struct {
	TurnID          string `json:"turn_id"`
	StartedAt       *int64 `json:"started_at"`
	TurnAttribution *struct {
		TurnTrigger  string `json:"turn_trigger"`
		ParentTurnID string `json:"parent_turn_id"`
	} `json:"turn_attribution"`
}

// taskComplete is event_msg task_complete (alias turn_complete).
type taskComplete struct {
	TurnID           string  `json:"turn_id"`
	CompletedAt      *int64  `json:"completed_at"`
	LastAgentMessage *string `json:"last_agent_message"`
}

// turnAborted is event_msg turn_aborted.
type turnAborted struct {
	TurnID *string `json:"turn_id"`
}

// itemCompleted is event_msg item_completed with only the item's type;
// the item's fields are decoded by type, from the payload again.
type itemCompleted struct {
	TurnID        string   `json:"turn_id"`
	StartedAtMS   *int64   `json:"started_at_ms"`
	CompletedAtMS int64    `json:"completed_at_ms"`
	Item          typeOnly `json:"item"`
}

// userMessageItem is the UserMessage item: only its text inputs.
type userMessageItem struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// commandItem is the CommandExecution item: only command and cwd.
type commandItem struct {
	Command json.RawMessage `json:"command"`
	Cwd     string          `json:"cwd"`
}

// Line and item types the reader maps (docs/CODEX-PLAN.md §3.2).
const (
	lineSessionMeta = "session_meta"
	lineTurnContext = "turn_context"
	lineEventMsg    = "event_msg"

	msgTaskStarted   = "task_started"
	msgTurnStarted   = "turn_started" // v2 alias of task_started
	msgTaskComplete  = "task_complete"
	msgTurnComplete  = "turn_complete" // v2 alias of task_complete
	msgTurnAborted   = "turn_aborted"
	msgItemCompleted = "item_completed"

	itemUserMessage      = "UserMessage"
	itemCommandExecution = "CommandExecution"
)

// knownLineTypes are line types the reader recognises, mapped or not;
// anything else counts as unknown in the stats. token_usage_record and
// inter_agent_communication_metadata are top-level line types in real
// 0.169.0 files (about one line in seven of a session), not event_msg
// types; they carry nothing the reader maps.
var knownLineTypes = map[string]bool{
	lineSessionMeta: true, lineTurnContext: true, lineEventMsg: true,
	"response_item": true, "world_state": true, "compacted": true,
	"token_usage_record": true, "inter_agent_communication_metadata": true,
}

// lineOut is what one line produces: the event, its id and the free text
// for its blobs (empty when none).
type lineOut struct {
	ID        string
	Ev        events.CodexRolloutSeenV1
	Prompt    string
	Command   string
	Assistant string
	// Line is the 0-based line number, Ordinal the line's ordinal or -1.
	Line    int64
	Ordinal int64
}

// fileState is what a reader knows about one session file after reading
// a prefix of it: line 0's session_meta and the running cwd and turn.
type fileState struct {
	// IDKey is the thread id used in event ids: session_meta.id, with the
	// file name's _<rollout id> suffix for a reverted thread's file.
	IDKey          string
	ThreadID       string
	RootThreadID   string
	ParentThreadID string
	Originator     string
	SessionSource  string
	ThreadSource   string
	CLIVersion     string
	// StartOrdinal is subagent_history_start_ordinal (helper threads), or -1.
	StartOrdinal int64
	SessionCwd   string
	// SessionBranch is session_meta.git.branch.
	SessionBranch string
	// Cwd is the latest session or turn_context cwd; Turn the open turn.
	Cwd  string
	Turn string
	// Lines is the number of complete lines read; Offset the byte offset
	// after the last one; LastOrdinal the highest ordinal seen (-1 none).
	Lines       int64
	Offset      int64
	LastOrdinal int64
}

func newFileState(key fileKey) *fileState {
	return &fileState{IDKey: key.ID(), ThreadID: key.Thread, RootThreadID: key.Thread, StartOrdinal: -1, LastOrdinal: -1}
}

// lineResult says what [fileState.line] did with a line.
type lineResult int

const (
	lineIgnored   lineResult = iota // a known line that maps to nothing
	lineEmitted                     // out is set
	lineUnknown                     // unknown line or event_msg type
	lineMalformed                   // not a JSON object envelope
	linePrefix                      // a helper thread's replayed prefix
)

// line decodes one complete line (without its newline) and advances the
// state. It returns lineEmitted with out filled when the line maps to an
// event (docs/CODEX-PLAN.md §3.2). path is the file the line came from.
func (s *fileState) line(raw []byte, path string) (out lineOut, res lineResult) {
	n := s.Lines
	s.Lines++
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Type == "" {
		return out, lineMalformed
	}
	ord := int64(-1)
	if env.Ordinal != nil {
		ord = *env.Ordinal
		s.LastOrdinal = max(s.LastOrdinal, ord)
	}
	lineAt := parseTimestamp(env.Timestamp)
	out = lineOut{Line: n, Ordinal: ord}
	out.ID = EventID(s.IDKey, env.Ordinal, n, env.Timestamp)
	// Line 0 is the session_meta; without one, the file name's thread is
	// the root.
	if n == 0 && env.Type == lineSessionMeta {
		return s.sessionMeta(env, lineAt, path, out)
	}
	// A helper thread replays its parent's prefix (with a second
	// session_meta): only line 0's meta counts, and lines before
	// subagent_history_start_ordinal are skipped. A line without an
	// ordinal in a helper file cannot be placed and is skipped too.
	if s.StartOrdinal >= 0 && (ord < 0 || ord < s.StartOrdinal) {
		return out, linePrefix
	}
	base := s.base(path)
	switch env.Type {
	case lineSessionMeta:
		return out, lineIgnored
	case lineTurnContext:
		var tc turnContext
		if json.Unmarshal(env.Payload, &tc) != nil {
			return out, lineMalformed
		}
		if tc.TurnID != "" {
			s.Turn = tc.TurnID
		}
		if tc.Cwd == "" || tc.Cwd == s.Cwd {
			return out, lineIgnored
		}
		s.Cwd = tc.Cwd
		base.Kind, base.At, base.Cwd = events.CodexKindCwd, lineAt, tc.Cwd
		out.Ev = base
		return out, lineEmitted
	case lineEventMsg:
	default:
		if knownLineTypes[env.Type] {
			return out, lineIgnored
		}
		return out, lineUnknown
	}
	var msg typeOnly
	if json.Unmarshal(env.Payload, &msg) != nil {
		return out, lineMalformed
	}
	switch msg.Type {
	case msgTaskStarted, msgTurnStarted:
		var p taskStarted
		if json.Unmarshal(env.Payload, &p) != nil {
			return out, lineMalformed
		}
		s.Turn = p.TurnID
		base.Kind, base.TurnID, base.At = events.CodexKindTurnStarted, p.TurnID, unixOr(p.StartedAt, lineAt)
		base.Cwd = s.Cwd
		if a := p.TurnAttribution; a != nil {
			base.Trigger, base.ParentTurnID = a.TurnTrigger, a.ParentTurnID
		}
	case msgTaskComplete, msgTurnComplete:
		var p taskComplete
		if json.Unmarshal(env.Payload, &p) != nil {
			return out, lineMalformed
		}
		if s.Turn == p.TurnID {
			s.Turn = ""
		}
		base.Kind, base.TurnID, base.At, base.Cwd = events.CodexKindTurnCompleted, p.TurnID, unixOr(p.CompletedAt, lineAt), s.Cwd
		if p.LastAgentMessage != nil {
			out.Assistant = truncate(*p.LastAgentMessage, spool.MaxAssistantMessageBytes)
		}
	case msgTurnAborted:
		var p turnAborted
		if json.Unmarshal(env.Payload, &p) != nil {
			return out, lineMalformed
		}
		base.Kind, base.At, base.Cwd = events.CodexKindTurnAborted, lineAt, s.Cwd
		if p.TurnID != nil {
			base.TurnID = *p.TurnID
			if s.Turn == base.TurnID {
				s.Turn = ""
			}
		}
	case msgItemCompleted:
		var p itemCompleted
		if json.Unmarshal(env.Payload, &p) != nil {
			return out, lineMalformed
		}
		base.Kind = events.CodexKindActivity
		if p.TurnID != "" {
			base.TurnID = p.TurnID
		}
		base.At = msOr(p.CompletedAtMS, lineAt)
		switch p.Item.Type {
		case itemUserMessage:
			var u struct {
				Item userMessageItem `json:"item"`
			}
			_ = json.Unmarshal(env.Payload, &u)
			base.Kind = events.CodexKindPrompt
			if p.StartedAtMS != nil {
				base.At = msOr(*p.StartedAtMS, base.At)
			}
			var parts []string
			for _, c := range u.Item.Content {
				if c.Type == "text" && c.Text != "" {
					parts = append(parts, c.Text)
				}
			}
			out.Prompt = truncate(strings.Join(parts, "\n"), spool.MaxPromptBytes)
		case itemCommandExecution:
			var c struct {
				Item commandItem `json:"item"`
			}
			_ = json.Unmarshal(env.Payload, &c)
			base.Cwd = pathFromURI(c.Item.Cwd)
			out.Command = truncate(commandText(c.Item.Command), spool.MaxCommandBytes)
		}
	default:
		if knownEventMsg(msg.Type) {
			return out, lineIgnored
		}
		return out, lineUnknown
	}
	out.Ev = base
	return out, lineEmitted
}

// sessionMeta handles line 0.
func (s *fileState) sessionMeta(env envelope, lineAt time.Time, path string, out lineOut) (lineOut, lineResult) {
	var m sessionMeta
	if json.Unmarshal(env.Payload, &m) != nil {
		return out, lineMalformed
	}
	if m.ID != "" {
		s.ThreadID = m.ID
		s.IDKey = idKey(m.ID, s.IDKey)
		out.ID = EventID(s.IDKey, env.Ordinal, out.Line, env.Timestamp)
	}
	s.RootThreadID = s.ThreadID
	if m.SessionID != "" {
		s.RootThreadID = m.SessionID
	}
	s.ParentThreadID = m.ParentThreadID
	if len(m.Source) > 0 && m.Source[0] == '"' {
		_ = json.Unmarshal(m.Source, &s.SessionSource)
	}
	if s.ParentThreadID == "" && len(m.Source) > 0 && m.Source[0] == '{' {
		var src sessionSource
		if json.Unmarshal(m.Source, &src) == nil && src.Subagent != nil && src.Subagent.ThreadSpawn != nil {
			s.ParentThreadID = src.Subagent.ThreadSpawn.ParentThreadID
		}
	}
	s.Originator, s.ThreadSource, s.CLIVersion = m.Originator, m.ThreadSource, m.CLIVersion
	if m.SubagentHistoryStartOrdinal != nil {
		s.StartOrdinal = *m.SubagentHistoryStartOrdinal
	}
	s.SessionCwd, s.Cwd = m.Cwd, m.Cwd
	if m.Git != nil {
		s.SessionBranch = m.Git.Branch
	}
	ev := s.base(path)
	ev.Kind, ev.Cwd = events.CodexKindSession, m.Cwd
	ev.At = lineAt
	if t := parseTimestamp(m.Timestamp); !t.IsZero() {
		ev.At = t
	}
	out.Ev = ev
	return out, lineEmitted
}

// base is the event with the thread's provenance filled in.
func (s *fileState) base(path string) events.CodexRolloutSeenV1 {
	return events.CodexRolloutSeenV1{
		ThreadID: s.ThreadID, RootThreadID: s.RootThreadID, ParentThreadID: s.ParentThreadID,
		Originator: s.Originator, SessionSource: s.SessionSource, ThreadSource: s.ThreadSource, CLIVersion: s.CLIVersion,
		TurnID: s.Turn, RolloutPath: path,
	}
}

// knownEventMsg are event_msg types the reader leaves out on purpose
// (docs/CODEX-PLAN.md §3.2); other types count as unknown.
func knownEventMsg(t string) bool {
	switch t {
	case "token_count", "token_usage_record", "thread_settings_applied", "thread_goal_updated",
		"thread_rolled_back", "user_message", "agent_message", "agent_reasoning",
		"agent_reasoning_raw_content", "entered_review_mode", "exited_review_mode",
		"patch_apply_end", "context_compacted", "mcp_tool_call_end", "web_search_end",
		"image_generation_end", "sub_agent_activity", "item_started":
		return true
	}
	return false
}

// EventID is the event id of a session-file line: a hash of (thread id,
// ordinal), or of (thread id, line number, line timestamp) when the line
// has no ordinal, so a re-read appends nothing (docs/CODEX-PLAN.md §3.2).
// threadKey is session_meta.id, with "_<rollout id>" for a reverted
// thread's file.
func EventID(threadKey string, ordinal *int64, line int64, timestamp string) string {
	h := sha256.New()
	h.Write([]byte("codex.rollout_seen\x00" + threadKey + "\x00"))
	if ordinal != nil {
		h.Write([]byte("ordinal\x00" + strconv.FormatInt(*ordinal, 10)))
	} else {
		h.Write([]byte("line\x00" + strconv.FormatInt(line, 10) + "\x00" + timestamp))
	}
	return "codex:" + hex.EncodeToString(h.Sum(nil))[:32]
}

// idKey replaces the thread part of a file's id key with thread, keeping
// a reverted file's "_<rollout id>" suffix.
func idKey(thread, cur string) string {
	if _, suffix, ok := strings.Cut(cur, "_"); ok {
		return thread + "_" + suffix
	}
	return thread
}

// parseTimestamp parses an RFC 3339 timestamp, or returns the zero time.
func parseTimestamp(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// unixOr is the unix-seconds time v, or def when v is absent or zero.
// def is the line's millisecond timestamp: when it falls in second v it is
// the same instant, more precisely, and is returned instead, so a turn's
// start or end does not sort before its own lines of the same second.
func unixOr(v *int64, def time.Time) time.Time {
	if v == nil || *v <= 0 {
		return def
	}
	if !def.IsZero() && def.Unix() == *v {
		return def
	}
	return time.Unix(*v, 0).UTC()
}

// msOr is the unix-milliseconds time v, or def when v is zero.
func msOr(v int64, def time.Time) time.Time {
	if v <= 0 {
		return def
	}
	return time.UnixMilli(v).UTC()
}

// commandText is CommandExecution.command as one string: the argv joined
// with spaces (or the string, for a shape that has one).
func commandText(raw json.RawMessage) string {
	var argv []string
	if json.Unmarshal(raw, &argv) == nil {
		return strings.Join(argv, " ")
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// pathFromURI turns CommandExecution.cwd, a file: URI (codex-rs PathUri),
// into a local path. A plain path is returned cleaned; anything else ("").
func pathFromURI(s string) string {
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "file:") {
		if filepath.IsAbs(s) || strings.HasPrefix(s, "/") {
			return s
		}
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///C:/x → C:\x; file://server/share → \\server\share.
		if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
			p = p[1:]
		} else if u.Host != "" {
			p = "//" + u.Host + p
		}
		return filepath.FromSlash(p)
	}
	if u.Host != "" && u.Host != "localhost" {
		return ""
	}
	return p
}

// truncate cuts s to at most n bytes, backing off to a UTF-8 boundary, with
// no marker: the spool's rule (internal/spool, PLAN.md §4.3).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

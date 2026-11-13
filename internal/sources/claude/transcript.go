package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections/turns"
)

// Transcript parsing (WP K, PLAN.md §7.2). The transcript format is internal
// to Claude Code and changes between versions, so the parser is defensive:
// it decodes only the metadata of user and assistant lines, skips the known
// non-message line types without decoding them, and counts everything else
// as unknown. It never reads message content, session-owner lines (account
// and organization ids) or api-request bodies; only the fields of
// events.ClaudeTranscriptSeenV1 leave it.

// MaxTranscriptLine is the longest line the parser decodes; longer lines
// (whole API request bodies, huge tool results) are skipped and counted.
const MaxTranscriptLine = 4 << 20

// HeartbeatEvery thins transcript heartbeats: within one prompt a heartbeat
// is emitted at most this often, plus the latest one at the end of a prompt
// or a read. The turn-close fallback (last heartbeat + 1 min) loses at most
// this much.
const HeartbeatEvery = 30 * time.Second

// skippedLineTypes are the known non-message line types (C0's survey plus
// those seen since); they are skipped without being decoded, so the account
// ids in session-owner and artifact-autoreact-ledger are never read. Any type
// starting with "api-request" is skipped too.
var skippedLineTypes = map[string]bool{
	"attachment": true, "system": true, "cost-state": true, "session-owner": true, "last-prompt": true,
	"tools-used": true, "atis-latch": true, "queue-operation": true, "mode": true, "permission-mode": true,
	"file-history-snapshot": true, "ai-title": true, "summary": true,
	"pr-link": true, "frame-link": true, "custom-title": true, "agent-name": true, "file-history-delta": true,
	"artifact-autoreact-ledger": true, "artifact-comment-monitor": true,
}

// TranscriptStats counts what a parse saw.
type TranscriptStats struct {
	// Lines is the number of complete lines read.
	Lines int `json:"lines"`
	// Prompts and Heartbeats are the events produced.
	Prompts    int `json:"prompts"`
	Heartbeats int `json:"heartbeats"`
	// Skipped lines are known non-message types (and heartbeats thinned out).
	Skipped int `json:"skipped"`
	// Unknown lines are malformed, of an unknown type, or user/assistant
	// lines missing a session id, uuid or timestamp (doctor shows them).
	Unknown int `json:"unknown"`
	// Oversized lines exceeded [MaxTranscriptLine].
	Oversized int `json:"oversized"`
}

func (s *TranscriptStats) add(o TranscriptStats) {
	s.Lines += o.Lines
	s.Prompts += o.Prompts
	s.Heartbeats += o.Heartbeats
	s.Skipped += o.Skipped
	s.Unknown += o.Unknown
	s.Oversized += o.Oversized
}

// TranscriptState carries what a later read of the same file needs: the
// turn key of the last prompt read (a promptId, or turns.TranscriptKey of a
// prompt that had none). Lines without a promptId belong to it.
type TranscriptState struct {
	PromptID string
}

// transcriptLine is the decoded metadata of one line.
type transcriptLine struct {
	Type           string `json:"type"`
	SessionID      string `json:"sessionId"`
	UUID           string `json:"uuid"`
	ParentUUID     string `json:"parentUuid"`
	Timestamp      string `json:"timestamp"`
	Cwd            string `json:"cwd"`
	GitBranch      string `json:"gitBranch"`
	Entrypoint     string `json:"entrypoint"`
	Version        string `json:"version"`
	PromptID       string `json:"promptId"`
	PromptSource   string `json:"promptSource"`
	TurnOrigin     string `json:"turnOrigin"`
	PermissionMode string `json:"permissionMode"`
	IsSidechain    bool   `json:"isSidechain"`
	AgentID        string `json:"agentId"`
}

// lineType reads only the "type" member of a line, so skipped line types
// (which may hold account ids or whole request bodies) are never decoded.
func lineType(line []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(line))
	tok, err := dec.Token()
	if err != nil {
		return "", err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", errors.New("not an object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return "", err
		}
		key, _ := tok.(string)
		if key == "type" {
			var t string
			if err := dec.Decode(&t); err != nil {
				return "", err
			}
			return t, nil
		}
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return "", err
		}
	}
	return "", errors.New("no type")
}

// TranscriptParser turns the complete lines of one transcript file into
// claude.transcript_seen payloads.
type TranscriptParser struct {
	// Path is the transcript file (recorded in each payload).
	Path  string
	State TranscriptState
	Stats TranscriptStats

	out     []events.ClaudeTranscriptSeenV1
	lastHB  time.Time                      // last heartbeat emitted for State.PromptID
	pending *events.ClaudeTranscriptSeenV1 // latest heartbeat not emitted yet
}

// Parse reads complete lines from r and returns the bytes consumed: up to
// the end of the last complete line. A trailing partial line (Claude is
// still writing it) is left for the next read.
// It stops early, keeping what it read, when ctx ends.
func (p *TranscriptParser) Parse(ctx context.Context, r io.Reader) (int64, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var consumed int64
	for {
		if p.Stats.Lines%256 == 0 && ctx.Err() != nil {
			p.flush()
			return consumed, ctx.Err()
		}
		line, n, complete, err := readLine(br)
		if !complete {
			if err == nil || errors.Is(err, io.EOF) {
				p.flush()
				return consumed, nil
			}
			p.flush()
			return consumed, err
		}
		consumed += n
		p.Stats.Lines++
		if line == nil {
			p.Stats.Oversized++
			continue
		}
		p.line(line)
	}
}

// Events returns the payloads produced so far, in file order.
func (p *TranscriptParser) Events() []events.ClaudeTranscriptSeenV1 { return p.out }

// readLine reads one '\n'-terminated line. It returns the line without the
// terminator (nil when longer than MaxTranscriptLine), the bytes consumed,
// and whether the line was complete.
func readLine(br *bufio.Reader) ([]byte, int64, bool, error) {
	var buf []byte
	var n int64
	over := false
	for {
		chunk, err := br.ReadSlice('\n')
		n += int64(len(chunk))
		if !over {
			if len(buf)+len(chunk) > MaxTranscriptLine+1 {
				over, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			if over {
				return nil, n, true, nil
			}
			return bytes.TrimRight(buf, "\r\n"), n, true, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		default:
			return nil, n, false, err
		}
	}
}

func (p *TranscriptParser) line(raw []byte) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		p.Stats.Skipped++
		return
	}
	typ, err := lineType(raw)
	if err != nil {
		p.Stats.Unknown++
		return
	}
	if skippedLineTypes[typ] || strings.HasPrefix(typ, "api-request") {
		p.Stats.Skipped++
		return
	}
	if typ != "user" && typ != "assistant" {
		p.Stats.Unknown++
		return
	}
	var l transcriptLine
	if err := json.Unmarshal(raw, &l); err != nil {
		p.Stats.Unknown++
		return
	}
	ts, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil || l.SessionID == "" || l.UUID == "" {
		p.Stats.Unknown++
		return
	}
	ev := events.ClaudeTranscriptSeenV1{
		SessionID: l.SessionID, UUID: l.UUID, ParentUUID: l.ParentUUID, Timestamp: ts.UTC(), LineType: l.Type,
		Cwd: l.Cwd, GitBranch: l.GitBranch, Entrypoint: l.Entrypoint, Version: l.Version,
		PromptSource: l.PromptSource, TurnOrigin: l.TurnOrigin, PermissionMode: l.PermissionMode,
		IsSidechain: l.IsSidechain, AgentID: l.AgentID, TranscriptPath: p.Path,
	}
	ev.PromptID = l.PromptID
	human := turns.IsHumanPrompt(ev)
	// The turn key this line opens or continues: its promptId, or for a
	// human prompt without one (older Claude Code) turns.TranscriptKey of
	// its uuid. Lines without a promptId are stamped, in file order, with
	// the key of the prompt before them, so the projection needs no lookup.
	key := l.PromptID
	if key == "" && human {
		key = turns.TranscriptKey(l.UUID)
	}
	if key != "" && key != p.State.PromptID {
		p.flush()
		p.State.PromptID, p.lastHB = key, time.Time{}
	}
	if ev.PromptID == "" && !human {
		ev.PromptID = p.State.PromptID
	}
	if human {
		p.flush()
		p.out = append(p.out, ev)
		p.Stats.Prompts++
		p.lastHB = ts
		return
	}
	if p.lastHB.IsZero() || ts.Sub(p.lastHB) >= HeartbeatEvery {
		p.pending = nil
		p.out = append(p.out, ev)
		p.Stats.Heartbeats++
		p.lastHB = ts
		return
	}
	if p.pending != nil {
		p.Stats.Skipped++ // thinned out
	}
	p.pending = &ev
}

// flush emits the pending latest heartbeat.
func (p *TranscriptParser) flush() {
	if p.pending == nil {
		return
	}
	p.out = append(p.out, *p.pending)
	p.Stats.Heartbeats++
	p.lastHB = p.pending.Timestamp
	p.pending = nil
}

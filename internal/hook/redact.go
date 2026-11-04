package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/thegoldenmule/tally/internal/spool"
)

// member is one key/value pair of a JSON object, value kept verbatim.
type member struct {
	key string
	val json.RawMessage
}

// object is a JSON object that keeps its key order, so a redacted payload
// reads like the original.
type object []member

func (o object) get(key string) (json.RawMessage, bool) {
	for _, m := range o {
		if m.key == key {
			return m.val, true
		}
	}
	return nil, false
}

// set replaces key's value in place, or appends it.
func (o *object) set(key string, val json.RawMessage) {
	for i := range *o {
		if (*o)[i].key == key {
			(*o)[i].val = val
			return
		}
	}
	*o = append(*o, member{key, val})
}

// parseObject decodes a JSON object without reordering it. A repeated key
// keeps its first position and its last value (encoding/json semantics). On
// a syntax error it returns the members decoded so far together with the
// error, so a payload cut off at the stdin limit can still be salvaged.
func parseObject(data []byte) (object, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not a JSON object")
	}
	var o object
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return o, err
		}
		key, ok := tok.(string)
		if !ok {
			return o, errors.New("object key is not a string")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return o, err
		}
		o.set(key, raw)
	}
	if _, err := dec.Token(); err != nil {
		return o, err
	}
	return o, nil
}

// encode writes o as compact JSON. Values are compacted, never re-encoded.
func (o object) encode() json.RawMessage {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(mustString(m.key))
		buf.WriteByte(':')
		if err := json.Compact(&buf, m.val); err != nil {
			buf.WriteString("null")
		}
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

// mustString encodes s as a JSON string without HTML escaping.
func mustString(s string) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // strings always encode
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

// truncate cuts s to at most n bytes, backing off to a UTF-8 boundary, with
// no marker (spool limits, PLAN.md §4.3).
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// textOf turns a free-text value into a string: JSON strings are decoded
// (invalid UTF-8 becomes U+FFFD), null is "", and anything else is kept as
// its compact JSON text so no content is lost into the payload.
func textOf(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return ""
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return ""
	}
	return string(bytes.ToValidUTF8(buf.Bytes(), []byte("�")))
}

// stringField returns the string value of key, or "".
func (o object) stringField(key string) string {
	v, ok := o.get(key)
	if !ok {
		return ""
	}
	var s string
	_ = json.Unmarshal(v, &s)
	return s
}

// textTarget maps a free-text payload key to its spool text field.
var textTarget = map[string]spool.TextField{
	"prompt":                 spool.TextPrompt,
	"last_assistant_message": spool.TextLastAssistantMessage,
	"compact_summary":        spool.TextCompactSummary,
	"custom_instructions":    spool.TextCustomInstructions,
	"error_details":          spool.TextErrorDetails,
}

func setText(t *spool.Text, f spool.TextField, v string) {
	v = truncate(v, f.Limit())
	switch f {
	case spool.TextPrompt:
		t.Prompt = v
	case spool.TextCommand:
		t.Command = v
	case spool.TextLastAssistantMessage:
		t.LastAssistantMessage = v
	case spool.TextError:
		t.Error = v
	case spool.TextErrorDetails:
		t.ErrorDetails = v
	case spool.TextCompactSummary:
		t.CompactSummary = v
	case spool.TextCustomInstructions:
		t.CustomInstructions = v
	}
}

// Redacted is the result of [Redact].
type Redacted struct {
	// Payload is the redacted payload object (compact JSON).
	Payload json.RawMessage
	// Text holds the free-text fields moved out of the payload.
	Text spool.Text
	// Event, SessionID and Cwd are copied from the payload header.
	Event, SessionID, Cwd string
}

// Redact applies the size and privacy rules of PLAN.md §4.3 step 3 to one
// hook payload (the exact rules spool.Validate enforces):
//   - tool_input keeps only spool.KeptToolInputKeys; command moves to
//     text.command, description is cut to 512 B, other keys are listed in
//     tool_input._dropped (sorted);
//   - tool_response becomes {"_present": true, "_bytes": n}, n being its
//     size on stdin;
//   - session_crons and background_tasks become {"_count": n};
//   - permission_suggestions is removed;
//   - tool_calls[] items get the same tool_input filter, except that command
//     is dropped, and lose tool_response, error and every other free-text key;
//   - prompt, last_assistant_message, compact_summary, custom_instructions,
//     error_details and (except on StopFailure, where it is an enum) error
//     move to text, truncated to their limits; null values vanish;
//   - every other field is kept verbatim, in its original order.
//
// If truncated is true (stdin hit the limit) and the JSON is cut off, the
// members decoded so far are kept and "_truncated": true is added.
func Redact(raw []byte, truncated bool) (Redacted, error) {
	in, err := parseObject(raw)
	if err != nil {
		if !truncated || len(in) == 0 {
			return Redacted{}, fmt.Errorf("hook: payload: %w", err)
		}
		in.set("_truncated", json.RawMessage("true"))
	}
	r := Redacted{
		Event:     in.stringField("hook_event_name"),
		SessionID: in.stringField("session_id"),
		Cwd:       in.stringField("cwd"),
	}
	out := make(object, 0, len(in))
	for _, m := range in {
		switch {
		case m.key == spool.ToolInputKey:
			ti, cmd, ok := filterToolInput(m.val, false)
			if !ok {
				continue
			}
			if cmd != "" {
				setText(&r.Text, spool.TextCommand, cmd)
			}
			out = append(out, member{m.key, ti})
		case m.key == spool.ToolResponseKey:
			out = append(out, member{m.key, mustJSON(spool.ToolResponseMarker{Present: true, Bytes: len(m.val)})})
		case slices.Contains(spool.CountedPayloadKeys, m.key):
			var items []json.RawMessage
			_ = json.Unmarshal(m.val, &items)
			out = append(out, member{m.key, mustJSON(spool.CountMarker{Count: len(items)})})
		case slices.Contains(spool.DroppedPayloadKeys, m.key):
		case m.key == spool.ToolCallsKey:
			if calls, ok := filterToolCalls(m.val); ok {
				out = append(out, member{m.key, calls})
			}
		case m.key == "error":
			if r.Event == spool.ErrorEnumEvent {
				out = append(out, m)
			} else if s := textOf(m.val); s != "" {
				setText(&r.Text, spool.TextError, s)
			}
		default:
			if f, ok := textTarget[m.key]; ok {
				if s := textOf(m.val); s != "" {
					setText(&r.Text, f, s)
				}
				continue
			}
			out = append(out, m)
		}
	}
	r.Payload = out.encode()
	return r, nil
}

// filterToolInput filters a tool_input object. inBatch selects the
// tool_calls variant (command dropped instead of moved). ok is false when
// the value should be removed (not an object and not null).
func filterToolInput(raw json.RawMessage, inBatch bool) (filtered json.RawMessage, command string, ok bool) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return json.RawMessage("null"), "", true
	}
	in, err := parseObject(raw)
	if err != nil {
		return nil, "", false
	}
	out := make(object, 0, len(in))
	var dropped []string
	for _, m := range in {
		switch {
		case m.key == "command":
			if inBatch {
				dropped = append(dropped, m.key)
			} else {
				command = textOf(m.val)
			}
		case m.key == "description":
			var s string
			if json.Unmarshal(m.val, &s) == nil && len(s) > spool.MaxDescriptionBytes {
				m.val = mustString(truncate(s, spool.MaxDescriptionBytes))
			}
			out = append(out, m)
		case slices.Contains(spool.KeptToolInputKeys, m.key):
			out = append(out, m)
		default:
			dropped = append(dropped, m.key)
		}
	}
	if len(dropped) > 0 {
		slices.Sort(dropped)
		out = append(out, member{spool.DroppedKey, mustJSON(slices.Compact(dropped))})
	}
	return out.encode(), command, true
}

// filterToolCalls filters PostToolBatch's tool_calls[]. Items that are not
// objects are dropped; ok is false when the value is not an array.
func filterToolCalls(raw json.RawMessage) (json.RawMessage, bool) {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil {
		return nil, false
	}
	var buf bytes.Buffer
	buf.WriteByte('[')
	n := 0
	for _, it := range items {
		call, err := parseObject(it)
		if err != nil {
			continue
		}
		out := make(object, 0, len(call))
		for _, m := range call {
			switch {
			case m.key == spool.ToolResponseKey, m.key == "error", slices.Contains(spool.FreeTextPayloadKeys, m.key):
				// Free text (a failed call's error output, ...) has no place
				// in a batch summary: the call's own PostToolUse(Failure)
				// carries it into text.
			case m.key == spool.ToolInputKey:
				if ti, _, ok := filterToolInput(m.val, true); ok {
					out = append(out, member{m.key, ti})
				}
			default:
				out = append(out, m)
			}
		}
		if n > 0 {
			buf.WriteByte(',')
		}
		buf.Write(out.encode())
		n++
	}
	buf.WriteByte(']')
	return buf.Bytes(), true
}

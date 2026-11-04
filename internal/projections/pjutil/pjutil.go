// Package pjutil holds small helpers shared by the WP B projectors
// (internal/projections/<name>): decoding with skip semantics, the stored
// time format and stream-id parsing.
package pjutil

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store"
)

// Decode decodes env with events.Default. Every failure (unknown type or
// version, undecodable data) is returned wrapped as a [projections.ErrSkip],
// so the framework counts it instead of aborting: projectors must never fail
// on an event they cannot interpret (PLAN.md §5.2 forward compatibility).
//
// claude.hook events (the bulk of the log) are decoded by three projectors
// in a row; the last one decoded is remembered, so each is decoded once per
// append or replay (WP P5-perf). Callers must not modify the slices or
// pointers inside the returned value.
func Decode(env events.Envelope) (any, error) {
	if env.Type == events.TypeClaudeHook && len(env.Data) > 0 {
		if v, ok, err := lastHook.get(env); ok {
			return v, err
		}
	}
	v, _, err := events.Decode(env)
	if err != nil {
		err = projections.Skip(err)
		v = nil
	}
	if env.Type == events.TypeClaudeHook && len(env.Data) > 0 {
		lastHook.put(env, v, err)
	}
	return v, err
}

// hookMemo remembers the last decoded claude.hook event, keyed by the
// envelope's identity and its data buffer (projectors of one event share
// the envelope, so the same backing array).
type hookMemo struct {
	mu   sync.Mutex
	id   string
	seq  int64
	ver  int
	data *byte
	n    int
	v    any
	err  error
}

var lastHook hookMemo

func (m *hookMemo) get(env events.Envelope) (any, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == &env.Data[0] && m.n == len(env.Data) && m.id == env.ID && m.seq == env.Seq && m.ver == env.TypeVersion {
		return m.v, true, m.err
	}
	return nil, false, nil
}

func (m *hookMemo) put(env events.Envelope, v any, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.id, m.seq, m.ver, m.data, m.n, m.v, m.err = env.ID, env.Seq, env.TypeVersion, &env.Data[0], len(env.Data), v, err
}

// Time formats t for a TEXT column ([store.FormatTime]).
func Time(t time.Time) string { return store.FormatTime(t) }

// NullTime formats t, or NULL for a nil or zero t.
func NullTime(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: store.FormatTime(*t), Valid: true}
}

// ParseTime parses a TEXT instant ([store.ParseTime]).
func ParseTime(s string) (time.Time, error) { return store.ParseTime(s) }

// ParseNullTime parses a nullable TEXT instant; NULL is nil.
func ParseNullTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	t, err := store.ParseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// StreamID returns the id part of a "<prefix>:<id>" stream name, or a skip
// error when the stream does not have that prefix.
func StreamID(env events.Envelope, prefix string) (string, error) {
	id, ok := strings.CutPrefix(env.Stream, prefix+":")
	if !ok || id == "" {
		return "", projections.Skip(fmt.Errorf("%s on stream %q, want %s:<id>", env.Type, env.Stream, prefix))
	}
	return id, nil
}

// Bool converts a SQLite INTEGER flag.
func Bool(i int64) bool { return i != 0 }

// Int converts a bool to a SQLite INTEGER flag.
func Int(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// JSON marshals v for a TEXT column; nil slices and maps marshal as [] and {}
// when empty is given.
func JSON(v any, empty string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return empty
	}
	return string(b)
}

// NotFound reports whether err is sql.ErrNoRows.
func NotFound(err error) bool { return errors.Is(err, sql.ErrNoRows) }

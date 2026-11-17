// Package events is the event catalog of tally (contract C2, PLAN.md §5.2,
// §5.3): the stored [Envelope], the [Draft] that commands and sensors append,
// the typed payload [Registry] with upcasters, and every v1 payload type.
//
// Every state change in tally is an event in one append-only SQLite table
// (PLAN.md §5.1). Payloads are typed through the registry:
//
//	d, err := events.NewDraft(events.EntryStream(id), events.EntryCreatedV1{…}, events.Meta{Source: events.SourceUser})
//	envs, err := appender.Append(ctx, []events.Draft{d})
//	v, spec, err := events.Decode(envs[0]) // v is the latest version's Go value
//
// Versioning rules:
//   - Never change a published payload shape. Add type_version 2 with a new Go
//     type and register an upcaster func(v1) (v2, error); [Registry.Decode]
//     applies upcasters when reading, so consumers only see the latest shape.
//   - Unknown types and versions newer than this binary knows are not errors
//     for the store; projectors skip them and count them ([ErrUnknownType],
//     [ErrUnknownVersion]). That is what lets an older binary keep events a
//     newer binary wrote (PLAN.md §12.3).
//
// This package may import internal/model and the standard library only.
package events

import (
	"context"
	"encoding/json"
	"time"
)

// Source says which part of the system produced an event (events.source).
type Source string

// Source values (PLAN.md §5.1).
const (
	SourceHook     Source = "hook"
	SourceBackfill Source = "backfill"
	// SourceRollout is the Codex session-file reader after its first import
	// of a file (docs/CODEX-PLAN.md §3.2); the first import is backfill.
	SourceRollout  Source = "rollout"
	SourceCalendar Source = "calendar"
	SourceGit      Source = "git"
	SourceUser     Source = "user"
	SourceEngine   Source = "engine"
	SourceSystem   Source = "system"
)

// Actor says who caused an event (events.actor); empty for sensors.
type Actor string

// Actor values (PLAN.md §5.1).
const (
	ActorUser   Actor = "user"
	ActorDaemon Actor = "daemon"
	ActorCLI    Actor = "cli"
	// ActorMCP marks a change the user asked for through `tally mcp`, the
	// MCP server their Claude runs (docs/MCP-PLAN.md §8). The source stays
	// user: the user directed the change.
	ActorMCP Actor = "mcp"
)

// actorKey is the context key of [WithActor].
type actorKey struct{}

// WithActor returns ctx carrying a, the actor of the request it serves. The
// API's security middleware sets it from the bearer-only X-Tally-Actor
// header; user commands read it back with [ActorFrom].
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor stored by [WithActor], or [ActorUser] when ctx
// carries none (a browser request, a test, an internal call).
func ActorFrom(ctx context.Context) Actor {
	if a, ok := ctx.Value(actorKey{}).(Actor); ok && a != "" {
		return a
	}
	return ActorUser
}

// Envelope is one stored event: a row of the events table (PLAN.md §5.1).
type Envelope struct {
	// Seq is the global, gap-free-per-database order (INTEGER PRIMARY KEY
	// AUTOINCREMENT). It is the SSE Last-Event-ID and the projection checkpoint.
	Seq int64 `json:"seq"`
	// ID is a ULID and the idempotency key; for hook events it is the spool id.
	ID string `json:"id"`
	// Stream groups events of one aggregate, e.g. "entry:<ulid>" (see streams.go).
	Stream string `json:"stream"`
	// StreamVersion is 1 for the first event of a stream and increases by one.
	StreamVersion int64 `json:"stream_version"`
	// Type and TypeVersion select the payload Go type in the [Registry].
	Type        string `json:"type"`
	TypeVersion int    `json:"type_version"`
	// OccurredAt is when the fact happened (hook received_at, meeting fetch, …), UTC.
	OccurredAt time.Time `json:"occurred_at"`
	// RecordedAt is when the store appended it, UTC.
	RecordedAt time.Time `json:"recorded_at"`
	Source     Source    `json:"source" enum:"hook,backfill,rollout,calendar,git,user,engine,system"`
	Actor      Actor     `json:"actor,omitempty" enum:"user,daemon,cli,mcp"`
	// CausationID is the id of the event or command that caused this one.
	CausationID string `json:"causation_id,omitempty"`
	// CorrelationID groups the events of one user action (a split appends
	// several events with one correlation id); undo/redo target it.
	CorrelationID string `json:"correlation_id,omitempty"`
	// Data is the JSON payload of Type at TypeVersion, exactly as stored.
	Data json.RawMessage `json:"data"`
}

// Expected-version values for [Draft.ExpectedVersion] (PLAN.md §5.2
// optimistic concurrency). Positive values demand that exact current version.
const (
	// ExpectAny skips the check (the zero value).
	ExpectAny int64 = 0
	// ExpectNew demands that the stream has no events yet.
	ExpectNew int64 = -1
)

// Draft is an event to append. The store assigns Seq, StreamVersion and
// RecordedAt; it mints a ULID when ID is empty and uses RecordedAt when
// OccurredAt is zero.
type Draft struct {
	// ID is optional. Appending a draft whose ID already exists is a no-op
	// that returns the stored envelope (idempotent ingest).
	ID     string
	Stream string
	// ExpectedVersion is checked against the stream's version at the moment
	// this draft is appended, which includes earlier drafts of the same
	// batch. A mismatch fails the whole batch with a version-conflict error
	// (HTTP 409). See [ExpectAny] and [ExpectNew].
	ExpectedVersion int64
	Type            string
	TypeVersion     int
	OccurredAt      time.Time
	Source          Source
	Actor           Actor
	CausationID     string
	CorrelationID   string
	Data            json.RawMessage
}

// Meta carries the envelope fields for [NewDraft].
type Meta struct {
	ID              string
	ExpectedVersion int64
	OccurredAt      time.Time
	Source          Source
	Actor           Actor
	CausationID     string
	CorrelationID   string
}

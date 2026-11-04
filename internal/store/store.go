// Package store is the append-only SQLite event store (contracts C3 and C6,
// PLAN.md §5). This file is the contract every track codes against: the
// [Appender], [Reader], [Blobs] and [Commander] interfaces, their errors,
// the connection string and the migration runner. WP B implements the real
// store; storetest.NewMemory is an in-memory fake with the same semantics.
//
// Generated typed queries live in internal/store/db (sqlc; core queries in
// queries/core.sql). Migrations live in internal/store/migrations.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Appender appends events.
type Appender interface {
	// Append appends drafts atomically, in order, and returns one envelope
	// per draft. Semantics (identical in the real store and the fake):
	//   - Empty Draft.ID: a ULID is minted. Zero OccurredAt: RecordedAt is used.
	//   - A draft whose ID already exists is skipped and the stored envelope is
	//     returned in its place (idempotent ingest); its ExpectedVersion is not
	//     checked.
	//   - ExpectedVersion is checked against the stream version at the moment
	//     the draft is appended, including earlier drafts of the same batch.
	//     A mismatch aborts the whole batch with a [*VersionConflictError].
	//   - Invalid drafts (empty stream, type or source, TypeVersion < 1, data
	//     that is not a JSON object) abort the batch with [ErrInvalidDraft].
	//   - The real store applies the registered projectors in the same
	//     transaction (PLAN.md §5.4).
	Append(ctx context.Context, drafts []events.Draft) ([]events.Envelope, error)
}

// Reader reads events.
type Reader interface {
	// ReadStream returns the events of stream with StreamVersion > afterVersion,
	// in stream order. An unknown stream yields an empty slice.
	ReadStream(ctx context.Context, stream string, afterVersion int64) ([]events.Envelope, error)
	// ReadAfter returns up to limit events with Seq > afterSeq, in Seq order.
	ReadAfter(ctx context.Context, afterSeq int64, limit int) ([]events.Envelope, error)
	// StreamVersion returns the current version of stream (0 if it has no events).
	StreamVersion(ctx context.Context, stream string) (int64, error)
	// EventByID returns the event with the given id, or [ErrNotFound].
	EventByID(ctx context.Context, id string) (events.Envelope, error)
	// MaxSeq returns the highest Seq (0 for an empty store).
	MaxSeq(ctx context.Context) (int64, error)
}

// BlobKind classifies a blob. Free-text kinds use the spool text field names
// (spool.TextField) so `tally purge --kind prompt` maps one to one.
type BlobKind string

// BlobKind values.
const (
	BlobPrompt               BlobKind = "prompt"
	BlobCommand              BlobKind = "command"
	BlobLastAssistantMessage BlobKind = "last_assistant_message"
	BlobError                BlobKind = "error"
	BlobErrorDetails         BlobKind = "error_details"
	BlobCompactSummary       BlobKind = "compact_summary"
	BlobCustomInstructions   BlobKind = "custom_instructions"
	// BlobHookPayload is the redacted spool payload. The spool text fields
	// are split out of it, but it still holds free text the hook does not
	// split (tool_input.description, WebSearch/WebFetch/Grep query, url and
	// pattern, Notification message and title, unknown future fields), so it
	// is purged with the text kinds. Nothing reads it back: projections use
	// the normalized fields in the claude.hook event data.
	BlobHookPayload BlobKind = "hook_payload"
)

// TextBlobKinds are every kind that may hold free text: one per spool text
// field, plus [BlobHookPayload]. The prompt_retention_days setting and an
// all-kinds purge (`tally purge --kind text`, POST /api/system/purge
// without a kind) delete all of them (PLAN.md §5.5). The purge API's kind
// enum (internal/api/system.PurgeBody) lists the same names.
var TextBlobKinds = []BlobKind{
	BlobPrompt, BlobCommand, BlobLastAssistantMessage, BlobError, BlobErrorDetails,
	BlobCompactSummary, BlobCustomInstructions, BlobHookPayload,
}

// Blob is a stored, deletable payload referenced from event data by its id.
type Blob struct {
	// ID is a random ULID. Blobs are never content-addressed: a hash of a
	// prompt in the append-only log would outlive the purge of the prompt.
	ID   string
	Kind BlobKind
	// Bytes is the payload.
	Bytes []byte
	// CreatedAt is the occurred_at of the event that references the blob;
	// retention purges by it.
	CreatedAt time.Time
}

// Blobs stores deletable payloads (PLAN.md §5.5).
type Blobs interface {
	// PutBlob stores data and returns a new random blob id. There is no
	// dedupe: the same text stored twice gets two ids. createdAt must be the
	// referencing event's occurred_at. Prefer Tx.PutBlob inside a Command so
	// the blob commits with its event.
	PutBlob(ctx context.Context, kind BlobKind, data []byte, createdAt time.Time) (string, error)
	// GetBlob returns the blob or [ErrNotFound] (never stored, or purged).
	// Projections and the UI must tolerate purged blobs.
	GetBlob(ctx context.Context, id string) (Blob, error)
	// PurgeBlobs deletes blobs of kind with CreatedAt before the cutoff and
	// returns how many it deleted.
	PurgeBlobs(ctx context.Context, kind BlobKind, before time.Time) (int64, error)
}

// Tx is what a [Commander] function sees inside the write transaction.
type Tx interface {
	// Reader reads events as of the transaction (nothing else can write
	// until it ends, because the transaction is IMMEDIATE).
	Reader
	// PutBlob stages a blob; it is committed only if the command commits.
	PutBlob(ctx context.Context, kind BlobKind, data []byte, createdAt time.Time) (string, error)
	// DB is the transaction itself, for reading projection tables with sqlc
	// (db.New(tx.DB())). Command functions must only read through it; writes
	// happen through the returned drafts and the projectors. storetest.Memory
	// returns nil unless its SQL field is set.
	DB() db.DBTX
}

// Commander runs a command atomically: read projections, decide, append.
type Commander interface {
	// Command runs fn inside one IMMEDIATE write transaction, then appends the
	// drafts fn returns (with [Appender.Append] semantics), applies the
	// projectors and commits. Because no other writer can interleave, checks
	// fn makes against projections (the 423 approved-day lock, approve's
	// entries_hash, expected versions) hold at commit time. If fn returns an
	// error, nothing is written (staged blobs included) and that error is
	// returned unchanged, so handlers can map their own sentinels to HTTP
	// statuses. Returning no drafts commits only the staged blobs.
	Command(ctx context.Context, fn func(ctx context.Context, tx Tx) ([]events.Draft, error)) ([]events.Envelope, error)
}

// Store is the full store contract.
type Store interface {
	Appender
	Reader
	Blobs
	Commander
}

// Errors.
var (
	// ErrNotFound is returned for unknown event ids and missing blobs.
	ErrNotFound = errors.New("store: not found")
	// ErrInvalidDraft is returned for drafts that cannot be appended.
	ErrInvalidDraft = errors.New("store: invalid draft")
	// ErrVersionConflict matches every [*VersionConflictError] with errors.Is.
	ErrVersionConflict = errors.New("store: stream version conflict")
)

// VersionConflictError reports an optimistic-concurrency failure; the API
// maps it to HTTP 409.
type VersionConflictError struct {
	Stream   string
	Expected int64 // as given in the draft (events.ExpectNew is -1)
	Actual   int64
}

// Error reports the stream with its actual and expected versions.
func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("store: stream %s is at version %d, expected %d", e.Stream, e.Actual, e.Expected)
}

// Is makes errors.Is(err, ErrVersionConflict) true.
func (e *VersionConflictError) Is(target error) bool { return target == ErrVersionConflict }

// CheckExpected returns a [*VersionConflictError] when a draft's expected
// version does not match the stream's current version.
func CheckExpected(stream string, expected, current int64) error {
	switch {
	case expected == events.ExpectAny:
		return nil
	case expected == events.ExpectNew && current == 0:
		return nil
	case expected == current:
		return nil
	}
	return &VersionConflictError{Stream: stream, Expected: expected, Actual: current}
}

// ValidateDraft checks the fields every appended draft needs.
func ValidateDraft(d events.Draft) error {
	switch {
	case d.Stream == "":
		return fmt.Errorf("%w: empty stream", ErrInvalidDraft)
	case d.Type == "":
		return fmt.Errorf("%w: empty type", ErrInvalidDraft)
	case d.TypeVersion < 1:
		return fmt.Errorf("%w: %s has type_version %d", ErrInvalidDraft, d.Type, d.TypeVersion)
	case d.Source == "":
		return fmt.Errorf("%w: %s has no source", ErrInvalidDraft, d.Type)
	case len(d.Data) == 0 || d.Data[0] != '{':
		return fmt.Errorf("%w: %s data must be a JSON object", ErrInvalidDraft, d.Type)
	case d.ExpectedVersion < events.ExpectNew:
		return fmt.Errorf("%w: expected version %d", ErrInvalidDraft, d.ExpectedVersion)
	}
	return nil
}

// TimeLayout is how instants are stored in TEXT columns (RFC 3339 with
// nanoseconds, UTC), so they sort lexically.
const TimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// DSN returns the connection string for the database file at path, with the
// pragmas of PLAN.md §5.1 (WAL, busy_timeout 5000, synchronous NORMAL,
// foreign keys, immediate transactions) plus secure_delete, which zeroes
// deleted content so purged text does not survive in free pages (PLAN.md
// §5.5; it costs only on deletes), for the modernc.org/sqlite driver
// ("sqlite"). The writer handle must use SetMaxOpenConns(1). Characters that
// are special in SQLite URI file names (%, ?, #) are percent-escaped and
// backslashes become slashes. WP B verifies Windows drive paths end to end.
func DSN(path string) string {
	p := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(filepath.ToSlash(path))
	return "file:" + p + "?" + dsnPragmas
}

const dsnPragmas = "_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=secure_delete(ON)&_txlock=immediate"

// Migrate applies every pending goose migration in fsys (normally
// migrations.FS) and returns the schema versions before and after.
func Migrate(ctx context.Context, db *sql.DB, fsys fs.FS) (from, to int64, err error) {
	p, err := goose.NewProvider(goose.DialectSQLite3, db, fsys)
	if err != nil {
		return 0, 0, fmt.Errorf("store: migrations: %w", err)
	}
	if from, err = p.GetDBVersion(ctx); err != nil {
		return 0, 0, fmt.Errorf("store: schema version: %w", err)
	}
	if _, err = p.Up(ctx); err != nil {
		return from, 0, fmt.Errorf("store: migrate: %w", err)
	}
	if to, err = p.GetDBVersion(ctx); err != nil {
		return from, 0, fmt.Errorf("store: schema version: %w", err)
	}
	return from, to, nil
}

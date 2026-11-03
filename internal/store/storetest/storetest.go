// Package storetest provides test doubles for the store contract (C6):
// [NewMemory], an in-memory [store.Store] with the documented Append
// semantics, and [OpenSQLite], a migrated in-memory SQLite database for tests
// that need real SQL (projectors, queries).
package storetest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"tally/internal/events"
	"tally/internal/store"
	"tally/internal/store/migrations"
)

// Memory is an in-memory [store.Store]. It is safe for concurrent use. It
// runs no projectors.
type Memory struct {
	// Now is the clock used for RecordedAt (default: time.Now().UTC()).
	Now func() time.Time
	// NewID mints ids for drafts without one (default: ulid.Make()).
	NewID func() string

	mu       sync.Mutex
	log      []events.Envelope
	byID     map[string]int
	versions map[string]int64
	blobs    map[string]store.Blob
}

var _ store.Store = (*Memory)(nil)

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory {
	return &Memory{
		Now:      func() time.Time { return time.Now().UTC() },
		NewID:    func() string { return ulid.Make().String() },
		byID:     map[string]int{},
		versions: map[string]int64{},
		blobs:    map[string]store.Blob{},
	}
}

// Append implements [store.Appender].
func (m *Memory) Append(ctx context.Context, drafts []events.Draft) ([]events.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.Now().UTC()
	out := make([]events.Envelope, 0, len(drafts))
	var staged []events.Envelope
	versions := map[string]int64{}
	batchIDs := map[string]int{}
	version := func(s string) int64 {
		if v, ok := versions[s]; ok {
			return v
		}
		return m.versions[s]
	}
	for _, d := range drafts {
		if err := store.ValidateDraft(d); err != nil {
			return nil, err
		}
		if d.ID != "" {
			if i, ok := m.byID[d.ID]; ok {
				out = append(out, m.log[i])
				continue
			}
			if i, ok := batchIDs[d.ID]; ok {
				out = append(out, staged[i])
				continue
			}
		}
		cur := version(d.Stream)
		if err := store.CheckExpected(d.Stream, d.ExpectedVersion, cur); err != nil {
			return nil, err
		}
		if !json.Valid(d.Data) {
			return nil, fmt.Errorf("%w: %s data is not valid JSON", store.ErrInvalidDraft, d.Type)
		}
		id := d.ID
		if id == "" {
			id = m.NewID()
		}
		occurred := d.OccurredAt.UTC()
		if d.OccurredAt.IsZero() {
			occurred = now
		}
		env := events.Envelope{
			Seq: int64(len(m.log) + len(staged) + 1), ID: id, Stream: d.Stream, StreamVersion: cur + 1,
			Type: d.Type, TypeVersion: d.TypeVersion, OccurredAt: occurred, RecordedAt: now,
			Source: d.Source, Actor: d.Actor, CausationID: d.CausationID, CorrelationID: d.CorrelationID,
			Data: slices.Clone(d.Data),
		}
		versions[d.Stream] = cur + 1
		batchIDs[id] = len(staged)
		staged = append(staged, env)
		out = append(out, env)
	}
	for _, env := range staged {
		m.byID[env.ID] = len(m.log)
		m.log = append(m.log, env)
	}
	for s, v := range versions {
		m.versions[s] = v
	}
	return out, nil
}

// ReadStream implements [store.Reader].
func (m *Memory) ReadStream(_ context.Context, stream string, afterVersion int64) ([]events.Envelope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []events.Envelope{}
	for _, e := range m.log {
		if e.Stream == stream && e.StreamVersion > afterVersion {
			out = append(out, e)
		}
	}
	return out, nil
}

// ReadAfter implements [store.Reader].
func (m *Memory) ReadAfter(_ context.Context, afterSeq int64, limit int) ([]events.Envelope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []events.Envelope{}
	for _, e := range m.log {
		if limit > 0 && len(out) >= limit {
			break
		}
		if e.Seq > afterSeq {
			out = append(out, e)
		}
	}
	return out, nil
}

// StreamVersion implements [store.Reader].
func (m *Memory) StreamVersion(_ context.Context, stream string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.versions[stream], nil
}

// EventByID implements [store.Reader].
func (m *Memory) EventByID(_ context.Context, id string) (events.Envelope, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i, ok := m.byID[id]
	if !ok {
		return events.Envelope{}, fmt.Errorf("%w: event %s", store.ErrNotFound, id)
	}
	return m.log[i], nil
}

// MaxSeq implements [store.Reader].
func (m *Memory) MaxSeq(context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(len(m.log)), nil
}

// PutBlob implements [store.Blobs].
func (m *Memory) PutBlob(_ context.Context, kind store.BlobKind, data []byte) (string, error) {
	h := store.BlobHash(data)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.blobs[h]; !ok {
		m.blobs[h] = store.Blob{Hash: h, Kind: kind, Bytes: slices.Clone(data), CreatedAt: m.Now().UTC()}
	}
	return h, nil
}

// GetBlob implements [store.Blobs].
func (m *Memory) GetBlob(_ context.Context, hash string) (store.Blob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.blobs[hash]
	if !ok {
		return store.Blob{}, fmt.Errorf("%w: blob %s", store.ErrNotFound, hash)
	}
	b.Bytes = slices.Clone(b.Bytes)
	return b, nil
}

// DeleteBlob removes a blob, simulating a retention purge.
func (m *Memory) DeleteBlob(hash string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.blobs, hash)
}

var memCounter atomic.Int64

// OpenSQLite opens a private in-memory SQLite database (modernc driver) with
// every migration in migrations.FS applied, closed when the test ends.
func OpenSQLite(t testing.TB) *sql.DB {
	t.Helper()
	return OpenSQLiteWith(t, migrations.FS)
}

// OpenSQLiteWith is [OpenSQLite] with an explicit migration set (a goose
// directory: *.sql files at the root of fsys). The pool has one connection,
// so the in-memory database lives exactly as long as the handle.
func OpenSQLiteWith(t testing.TB, fsys fs.FS) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:storetest%d?mode=memory&cache=private&_pragma=foreign_keys(1)&_txlock=immediate", memCounter.Add(1))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	if _, _, err := store.Migrate(context.Background(), db, fsys); err != nil {
		t.Fatal(err)
	}
	return db
}

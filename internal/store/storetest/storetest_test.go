package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
)

func draft(stream string, expected int64) events.Draft {
	return events.Draft{Stream: stream, ExpectedVersion: expected, Type: "test.event", TypeVersion: 1,
		Source: events.SourceUser, Data: json.RawMessage(`{"n":1}`)}
}

func TestMemoryAppendAndRead(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	m.Now = func() time.Time { return at }
	envs, err := m.Append(ctx, []events.Draft{draft("entry:a", events.ExpectNew), draft("entry:a", 1), draft("entry:b", events.ExpectAny)})
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 3 || envs[0].Seq != 1 || envs[1].StreamVersion != 2 || envs[2].StreamVersion != 1 {
		t.Fatalf("envelopes %+v", envs)
	}
	if envs[0].ID == "" || envs[0].ID == envs[1].ID || !envs[0].RecordedAt.Equal(at) || !envs[0].OccurredAt.Equal(at) {
		t.Fatalf("ids/times %+v", envs[0])
	}
	s, _ := m.ReadStream(ctx, "entry:a", 1)
	if len(s) != 1 || s[0].StreamVersion != 2 {
		t.Fatalf("read stream %+v", s)
	}
	all, _ := m.ReadAfter(ctx, 1, 1)
	if len(all) != 1 || all[0].Seq != 2 {
		t.Fatalf("read after %+v", all)
	}
	if v, _ := m.StreamVersion(ctx, "entry:a"); v != 2 {
		t.Fatalf("version %d", v)
	}
	if n, _ := m.MaxSeq(ctx); n != 3 {
		t.Fatalf("max seq %d", n)
	}
	got, err := m.EventByID(ctx, envs[2].ID)
	if err != nil || got.Stream != "entry:b" {
		t.Fatalf("by id %+v %v", got, err)
	}
	if _, err := m.EventByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing id: %v", err)
	}
}

func TestMemoryIdempotentID(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	d := draft("session:s", events.ExpectAny)
	d.ID = "01M6H0V0000000000000000001"
	first, err := m.Append(ctx, []events.Draft{d})
	if err != nil {
		t.Fatal(err)
	}
	d.ExpectedVersion = 7 // not checked for an existing id
	again, err := m.Append(ctx, []events.Draft{d, d})
	if err != nil {
		t.Fatal(err)
	}
	if again[0].Seq != first[0].Seq || again[1].Seq != first[0].Seq {
		t.Fatalf("re-append produced new events: %+v", again)
	}
	if n, _ := m.MaxSeq(ctx); n != 1 {
		t.Fatalf("max seq %d", n)
	}
}

func TestMemoryVersionConflictIsAtomic(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	if _, err := m.Append(ctx, []events.Draft{draft("entry:a", events.ExpectNew)}); err != nil {
		t.Fatal(err)
	}
	_, err := m.Append(ctx, []events.Draft{draft("entry:b", events.ExpectNew), draft("entry:a", events.ExpectNew)})
	var vc *store.VersionConflictError
	if !errors.Is(err, store.ErrVersionConflict) || !errors.As(err, &vc) || vc.Stream != "entry:a" || vc.Actual != 1 {
		t.Fatalf("want conflict on entry:a, got %v", err)
	}
	if v, _ := m.StreamVersion(ctx, "entry:b"); v != 0 {
		t.Fatal("failed batch was partly applied")
	}
	if _, err := m.Append(ctx, []events.Draft{draft("entry:a", 2)}); !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("stale expected version: %v", err)
	}
}

func TestMemoryRejectsInvalidDrafts(t *testing.T) {
	m := NewMemory()
	bad := []events.Draft{
		{Type: "t", TypeVersion: 1, Source: events.SourceUser, Data: json.RawMessage(`{}`)},
		{Stream: "s", TypeVersion: 1, Source: events.SourceUser, Data: json.RawMessage(`{}`)},
		{Stream: "s", Type: "t", Source: events.SourceUser, Data: json.RawMessage(`{}`)},
		{Stream: "s", Type: "t", TypeVersion: 1, Data: json.RawMessage(`{}`)},
		{Stream: "s", Type: "t", TypeVersion: 1, Source: events.SourceUser, Data: json.RawMessage(`[1]`)},
		{Stream: "s", Type: "t", TypeVersion: 1, Source: events.SourceUser, Data: json.RawMessage(`{bad`)},
	}
	for i, d := range bad {
		if _, err := m.Append(context.Background(), []events.Draft{d}); !errors.Is(err, store.ErrInvalidDraft) {
			t.Errorf("draft %d: got %v", i, err)
		}
	}
}

func TestMemoryBlobs(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	day := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	a, err := m.PutBlob(ctx, store.BlobPrompt, []byte("fix the bug"), day)
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := m.PutBlob(ctx, store.BlobPrompt, []byte("fix the bug"), day.AddDate(0, 0, 100))
	if a == b2 || len(a) != 26 {
		t.Fatalf("blob ids must be random ULIDs without dedupe: %s %s", a, b2)
	}
	cmd, _ := m.PutBlob(ctx, store.BlobCommand, []byte("ls"), day)
	b, err := m.GetBlob(ctx, a)
	if err != nil || string(b.Bytes) != "fix the bug" || b.Kind != store.BlobPrompt || !b.CreatedAt.Equal(day) {
		t.Fatalf("get %+v %v", b, err)
	}
	n, err := m.PurgeBlobs(ctx, store.BlobPrompt, day.AddDate(0, 0, 90))
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := m.GetBlob(ctx, a); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("purged blob: %v", err)
	}
	for _, id := range []string{b2, cmd} {
		if _, err := m.GetBlob(ctx, id); err != nil {
			t.Fatalf("purge removed %s: %v", id, err)
		}
	}
}

var errLocked = errors.New("day is approved")

func TestMemoryCommandIsAtomic(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	day := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)

	// A command reads, stages a blob and appends; everything commits together.
	var blobID string
	envs, err := m.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		if v, _ := tx.StreamVersion(ctx, "entry:a"); v != 0 {
			t.Fatalf("version %d", v)
		}
		if tx.DB() != nil {
			t.Fatal("DB() must be nil without Memory.SQL")
		}
		var err error
		blobID, err = tx.PutBlob(ctx, store.BlobPrompt, []byte("hi"), day)
		return []events.Draft{draft("entry:a", events.ExpectNew)}, err
	})
	if err != nil || len(envs) != 1 {
		t.Fatalf("command %v %v", envs, err)
	}
	if _, err := m.GetBlob(ctx, blobID); err != nil {
		t.Fatalf("staged blob not committed: %v", err)
	}

	// A refusing command writes nothing and returns its own error unchanged.
	var refused string
	_, err = m.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		refused, _ = tx.PutBlob(ctx, store.BlobPrompt, []byte("no"), day)
		return nil, errLocked
	})
	if err != errLocked {
		t.Fatalf("want the command's own error, got %v", err)
	}
	if _, err := m.GetBlob(ctx, refused); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("blob of a refused command was kept")
	}

	// A version conflict in the returned drafts also discards staged blobs.
	var conflicted string
	_, err = m.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		conflicted, _ = tx.PutBlob(ctx, store.BlobPrompt, []byte("late"), day)
		return []events.Draft{draft("entry:a", events.ExpectNew)}, nil
	})
	if !errors.Is(err, store.ErrVersionConflict) {
		t.Fatalf("want conflict, got %v", err)
	}
	if _, err := m.GetBlob(ctx, conflicted); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("blob of a conflicting command was kept")
	}
	if n, _ := m.MaxSeq(ctx); n != 1 {
		t.Fatalf("max seq %d", n)
	}
}

func TestMemoryCommandSQL(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	m.SQL = OpenSQLite(t)
	if _, err := m.SQL.Exec(`CREATE TABLE days_test (date TEXT PRIMARY KEY, status TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SQL.Exec(`INSERT INTO days_test VALUES ('2026-11-02', 'approved')`); err != nil {
		t.Fatal(err)
	}
	_, err := m.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		var status string
		if err := tx.DB().QueryRowContext(ctx, `SELECT status FROM days_test WHERE date = '2026-11-02'`).Scan(&status); err != nil {
			return nil, err
		}
		if status == "approved" {
			return nil, errLocked
		}
		return []events.Draft{draft("entry:a", events.ExpectNew)}, nil
	})
	if err != errLocked {
		t.Fatalf("projection read through Tx.DB failed: %v", err)
	}
}

func TestOpenSQLiteIsPrivate(t *testing.T) {
	a, b := OpenSQLite(t), OpenSQLite(t)
	if _, err := a.Exec(`INSERT INTO blobs (id, kind, bytes, created_at) VALUES ('h', 'k', x'00', 'now')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(`SELECT COUNT(*) FROM blobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("databases are shared: %d %v", n, err)
	}
}

package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"tally/internal/events"
	"tally/internal/store"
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
	h, err := m.PutBlob(ctx, store.BlobPrompt, []byte("fix the bug"))
	if err != nil || h != store.BlobHash([]byte("fix the bug")) {
		t.Fatalf("put %s %v", h, err)
	}
	b, err := m.GetBlob(ctx, h)
	if err != nil || string(b.Bytes) != "fix the bug" || b.Kind != store.BlobPrompt {
		t.Fatalf("get %+v %v", b, err)
	}
	m.DeleteBlob(h)
	if _, err := m.GetBlob(ctx, h); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("purged blob: %v", err)
	}
}

func TestOpenSQLiteIsPrivate(t *testing.T) {
	a, b := OpenSQLite(t), OpenSQLite(t)
	if _, err := a.Exec(`INSERT INTO blobs (hash, kind, bytes, created_at) VALUES ('h', 'k', x'00', 'now')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(`SELECT COUNT(*) FROM blobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("databases are shared: %d %v", n, err)
	}
}

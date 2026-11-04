package store_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

func insert(t *testing.T, q *db.Queries, id, stream string, version int64) error {
	t.Helper()
	_, err := q.InsertEvent(context.Background(), db.InsertEventParams{
		ID: id, Stream: stream, StreamVersion: version, Type: "test.event", TypeVersion: 1,
		OccurredAt: "2026-11-02T15:00:00.000000000Z", RecordedAt: "2026-11-02T15:00:00.000000000Z",
		Source: "system", Actor: sql.NullString{String: "daemon", Valid: true}, Data: `{"n":1}`,
	})
	return err
}

func TestMigrationApplies(t *testing.T) {
	conn := storetest.OpenSQLite(t)
	// Migrating again is a no-op.
	from, to, err := store.Migrate(context.Background(), conn, migrations.FS)
	if err != nil || from != to || to < 1 {
		t.Fatalf("re-migrate: from %d to %d err %v", from, to, err)
	}
}

func TestEventsAreAppendOnly(t *testing.T) {
	conn := storetest.OpenSQLite(t)
	q := db.New(conn)
	if err := insert(t, q, "01M6H0V0000000000000000001", "system", 1); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`UPDATE events SET data = '{"n":2}' WHERE seq = 1`,
		`UPDATE events SET stream_version = 9`,
		`DELETE FROM events WHERE seq = 1`,
		`DELETE FROM events`,
	} {
		_, err := conn.Exec(stmt)
		if err == nil || !strings.Contains(err.Error(), "events are append-only") {
			t.Errorf("%s: want append-only error, got %v", stmt, err)
		}
	}
	got, err := q.GetEventByID(context.Background(), "01M6H0V0000000000000000001")
	if err != nil || got.Data != `{"n":1}` {
		t.Fatalf("row changed: %+v %v", got, err)
	}
}

func TestStreamVersionIsUnique(t *testing.T) {
	q := db.New(storetest.OpenSQLite(t))
	if err := insert(t, q, "01M6H0V0000000000000000001", "entry:a", 1); err != nil {
		t.Fatal(err)
	}
	err := insert(t, q, "01M6H0V0000000000000000002", "entry:a", 1)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate (stream, stream_version) accepted: %v", err)
	}
	if err := insert(t, q, "01M6H0V0000000000000000003", "entry:b", 1); err != nil {
		t.Fatalf("same version on another stream: %v", err)
	}
	v, err := q.StreamVersion(context.Background(), "entry:a")
	if err != nil || v != 1 {
		t.Fatalf("stream version %d %v", v, err)
	}
	if v, _ := q.StreamVersion(context.Background(), "entry:none"); v != 0 {
		t.Fatalf("empty stream version %d", v)
	}
}

func TestEventIDIsIdempotencyKey(t *testing.T) {
	q := db.New(storetest.OpenSQLite(t))
	if err := insert(t, q, "01M6H0V0000000000000000001", "session:s", 1); err != nil {
		t.Fatal(err)
	}
	err := insert(t, q, "01M6H0V0000000000000000001", "session:s", 2)
	if err == nil || !strings.Contains(err.Error(), "UNIQUE") {
		t.Fatalf("duplicate id accepted: %v", err)
	}
	if n, _ := q.MaxSeq(context.Background()); n != 1 {
		t.Fatalf("max seq %d", n)
	}
}

func TestDataMustBeJSON(t *testing.T) {
	conn := storetest.OpenSQLite(t)
	_, err := conn.Exec(`INSERT INTO events (id, stream, stream_version, type, occurred_at, recorded_at, source, data)
		VALUES ('x', 's', 1, 't', 'now', 'now', 'system', 'not json')`)
	if err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestReadQueriesAndBlobs(t *testing.T) {
	ctx := context.Background()
	q := db.New(storetest.OpenSQLite(t))
	for i, s := range []string{"a", "b", "a", "a"} {
		v, _ := q.StreamVersion(ctx, "entry:"+s)
		if err := insert(t, q, "01M6H0V000000000000000000"+string(rune('1'+i)), "entry:"+s, v+1); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := q.ReadStream(ctx, db.ReadStreamParams{Stream: "entry:a", FromVersion: 1})
	if err != nil || len(rows) != 2 || rows[0].StreamVersion != 2 {
		t.Fatalf("read stream %+v %v", rows, err)
	}
	rows, err = q.ReadAfterSeq(ctx, db.ReadAfterSeqParams{AfterSeq: 1, MaxRows: 2})
	if err != nil || len(rows) != 2 || rows[0].Seq != 2 || rows[1].Seq != 3 {
		t.Fatalf("read after %+v %v", rows, err)
	}
	// Blobs: random ids, no dedupe, purge by kind and created_at.
	blobs := []db.PutBlobParams{
		{ID: "01M6H0V00000000000000BLOB1", Kind: string(store.BlobCommand), Bytes: []byte("git status"), CreatedAt: "2026-08-01T15:00:00.000000000Z"},
		{ID: "01M6H0V00000000000000BLOB2", Kind: string(store.BlobCommand), Bytes: []byte("git status"), CreatedAt: "2026-11-02T15:00:00.000000000Z"},
		{ID: "01M6H0V00000000000000BLOB3", Kind: string(store.BlobPrompt), Bytes: []byte("hi"), CreatedAt: "2026-08-01T15:00:00.000000000Z"},
	}
	for _, p := range blobs {
		if err := q.PutBlob(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.PutBlob(ctx, blobs[0]); err == nil {
		t.Fatal("duplicate blob id accepted")
	}
	b, err := q.GetBlob(ctx, blobs[1].ID)
	if err != nil || string(b.Bytes) != "git status" || b.Kind != "command" {
		t.Fatalf("blob %+v %v", b, err)
	}
	n, err := q.PurgeBlobs(ctx, db.PurgeBlobsParams{Kind: string(store.BlobCommand), Before: "2026-09-01T00:00:00.000000000Z"})
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := q.GetBlob(ctx, blobs[0].ID); err == nil {
		t.Fatal("old command blob survived the purge")
	}
	if _, err := q.GetBlob(ctx, blobs[2].ID); err != nil {
		t.Fatal("purge of one kind removed another")
	}
}

func TestDSN(t *testing.T) {
	got := store.DSN("/Users/me/Library/Application Support/tally/tally.db")
	want := "file:/Users/me/Library/Application Support/tally/tally.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=secure_delete(ON)&_txlock=immediate"
	if got != want {
		t.Fatalf("got %s", got)
	}
	if !strings.Contains(store.DSN("/tmp/a?b#c%d.db"), "a%3fb%23c%25d.db?") {
		t.Fatal(store.DSN("/tmp/a?b#c%d.db"))
	}
}

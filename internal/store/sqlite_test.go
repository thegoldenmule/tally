package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

var ctx = context.Background()

func draft(stream string, expected int64) events.Draft {
	return events.Draft{Stream: stream, ExpectedVersion: expected, Type: "test.event", TypeVersion: 1,
		Source: events.SourceUser, Data: json.RawMessage(`{"n":1}`)}
}

func openAt(t *testing.T, path string, opts store.Options) *store.DB {
	t.Helper()
	d, err := store.Open(ctx, path, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func openTemp(t *testing.T, opts store.Options) *store.DB {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "tally.db"), opts)
}

// impls runs f against the real store and the in-memory fake, so both keep
// the documented Append/Command semantics.
func impls(t *testing.T, f func(t *testing.T, s store.Store)) {
	t.Run("sqlite", func(t *testing.T) { f(t, openTemp(t, store.Options{})) })
	t.Run("memory", func(t *testing.T) { f(t, storetest.NewMemory()) })
}

func TestAppendAndRead(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		envs, err := s.Append(ctx, []events.Draft{draft("entry:a", events.ExpectNew), draft("entry:a", 1), draft("entry:b", events.ExpectAny)})
		if err != nil {
			t.Fatal(err)
		}
		if len(envs) != 3 || envs[0].Seq != 1 || envs[1].StreamVersion != 2 || envs[2].StreamVersion != 1 {
			t.Fatalf("envelopes %+v", envs)
		}
		if envs[0].ID == "" || envs[0].ID == envs[1].ID || envs[0].OccurredAt.IsZero() || !envs[0].OccurredAt.Equal(envs[0].RecordedAt) {
			t.Fatalf("ids/times %+v", envs[0])
		}
		got, err := s.EventByID(ctx, envs[1].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.OccurredAt.Equal(envs[1].OccurredAt) || got.Seq != 2 || string(got.Data) != `{"n":1}` || got.Source != events.SourceUser {
			t.Fatalf("by id %+v vs %+v", got, envs[1])
		}
		if st, _ := s.ReadStream(ctx, "entry:a", 1); len(st) != 1 || st[0].StreamVersion != 2 {
			t.Fatalf("read stream %+v", st)
		}
		if st, _ := s.ReadStream(ctx, "nope", 0); st == nil || len(st) != 0 {
			t.Fatalf("unknown stream %#v", st)
		}
		if all, _ := s.ReadAfter(ctx, 1, 1); len(all) != 1 || all[0].Seq != 2 {
			t.Fatalf("read after %+v", all)
		}
		if all, _ := s.ReadAfter(ctx, 0, 0); len(all) != 3 {
			t.Fatalf("read after without limit: %d", len(all))
		}
		if v, _ := s.StreamVersion(ctx, "entry:a"); v != 2 {
			t.Fatalf("version %d", v)
		}
		if n, _ := s.MaxSeq(ctx); n != 3 {
			t.Fatalf("max seq %d", n)
		}
		if _, err := s.EventByID(ctx, "nope"); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("missing id: %v", err)
		}
	})
}

func TestAppendKeepsEnvelopeFields(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		at := time.Date(2026, 11, 2, 15, 0, 0, 123456789, time.FixedZone("x", 3600))
		d := draft("entry:a", 0)
		d.ID, d.OccurredAt, d.Actor, d.CausationID, d.CorrelationID = "01M6H0V0000000000000000001", at, events.ActorCLI, "c1", "k1"
		if _, err := s.Append(ctx, []events.Draft{d}); err != nil {
			t.Fatal(err)
		}
		got, err := s.EventByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.OccurredAt.Equal(at) || got.OccurredAt.Location() != time.UTC || got.Actor != events.ActorCLI ||
			got.CausationID != "c1" || got.CorrelationID != "k1" || got.TypeVersion != 1 {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestIdempotentID(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		d := draft("session:s", events.ExpectAny)
		d.ID = "01M6H0V0000000000000000001"
		first, err := s.Append(ctx, []events.Draft{d})
		if err != nil {
			t.Fatal(err)
		}
		d.ExpectedVersion = 7 // not checked for an existing id
		again, err := s.Append(ctx, []events.Draft{d, d})
		if err != nil {
			t.Fatal(err)
		}
		if again[0].Seq != first[0].Seq || again[1].Seq != first[0].Seq {
			t.Fatalf("re-append produced new events: %+v", again)
		}
		if n, _ := s.MaxSeq(ctx); n != 1 {
			t.Fatalf("max seq %d", n)
		}
	})
}

func TestVersionConflictIsAtomic(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		if _, err := s.Append(ctx, []events.Draft{draft("entry:a", events.ExpectNew)}); err != nil {
			t.Fatal(err)
		}
		_, err := s.Append(ctx, []events.Draft{draft("entry:b", events.ExpectNew), draft("entry:a", events.ExpectNew)})
		var vc *store.VersionConflictError
		if !errors.As(err, &vc) || !errors.Is(err, store.ErrVersionConflict) || vc.Actual != 1 || vc.Expected != -1 {
			t.Fatalf("want conflict, got %v", err)
		}
		if v, _ := s.StreamVersion(ctx, "entry:b"); v != 0 {
			t.Fatal("partial batch was written")
		}
		// Expected versions see earlier drafts of the same batch.
		if _, err := s.Append(ctx, []events.Draft{draft("entry:a", 1), draft("entry:a", 2)}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(ctx, []events.Draft{draft("entry:a", 2)}); !errors.Is(err, store.ErrVersionConflict) {
			t.Fatalf("stale version: %v", err)
		}
		if n, _ := s.MaxSeq(ctx); n != 3 {
			t.Fatalf("max seq %d", n)
		}
	})
}

func TestInvalidDrafts(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		for name, mut := range map[string]func(*events.Draft){
			"stream":   func(d *events.Draft) { d.Stream = "" },
			"type":     func(d *events.Draft) { d.Type = "" },
			"version":  func(d *events.Draft) { d.TypeVersion = 0 },
			"source":   func(d *events.Draft) { d.Source = "" },
			"array":    func(d *events.Draft) { d.Data = json.RawMessage(`[1]`) },
			"bad json": func(d *events.Draft) { d.Data = json.RawMessage(`{"n":`) },
			"expected": func(d *events.Draft) { d.ExpectedVersion = -2 },
		} {
			d := draft("entry:a", 0)
			mut(&d)
			if _, err := s.Append(ctx, []events.Draft{draft("entry:z", 0), d}); !errors.Is(err, store.ErrInvalidDraft) {
				t.Errorf("%s: want ErrInvalidDraft, got %v", name, err)
			}
		}
		if n, _ := s.MaxSeq(ctx); n != 0 {
			t.Fatalf("invalid batch wrote %d events", n)
		}
	})
}

func TestCommandSemantics(t *testing.T) {
	impls(t, func(t *testing.T, s store.Store) {
		at := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
		var blobID string
		envs, err := s.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			id, err := tx.PutBlob(ctx, store.BlobPrompt, []byte("hi"), at)
			blobID = id
			return []events.Draft{draft("entry:a", events.ExpectNew)}, err
		})
		if err != nil || len(envs) != 1 {
			t.Fatalf("command: %v %+v", err, envs)
		}
		if b, err := s.GetBlob(ctx, blobID); err != nil || string(b.Bytes) != "hi" || !b.CreatedAt.Equal(at) || b.Kind != store.BlobPrompt {
			t.Fatalf("blob %+v %v", b, err)
		}
		// fn sees committed state and its error comes back unchanged.
		sentinel := errors.New("locked")
		var staged string
		_, err = s.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			if v, _ := tx.StreamVersion(ctx, "entry:a"); v != 1 {
				t.Errorf("tx version %d", v)
			}
			if n, _ := tx.MaxSeq(ctx); n != 1 {
				t.Errorf("tx max seq %d", n)
			}
			if got, err := tx.EventByID(ctx, envs[0].ID); err != nil || got.Seq != 1 {
				t.Errorf("tx by id %v", err)
			}
			if st, _ := tx.ReadStream(ctx, "entry:a", 0); len(st) != 1 {
				t.Errorf("tx stream %d", len(st))
			}
			if all, _ := tx.ReadAfter(ctx, 0, 10); len(all) != 1 {
				t.Errorf("tx read after %d", len(all))
			}
			staged, _ = tx.PutBlob(ctx, store.BlobPrompt, []byte("x"), at)
			return []events.Draft{draft("entry:b", 0)}, sentinel
		})
		if err != sentinel {
			t.Fatalf("want sentinel unchanged, got %v", err)
		}
		if _, err := s.GetBlob(ctx, staged); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("staged blob survived a failed command: %v", err)
		}
		// A version conflict discards staged blobs too.
		_, err = s.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			staged, _ = tx.PutBlob(ctx, store.BlobPrompt, []byte("y"), at)
			return []events.Draft{draft("entry:a", events.ExpectNew)}, nil
		})
		if !errors.Is(err, store.ErrVersionConflict) {
			t.Fatalf("want conflict: %v", err)
		}
		if _, err := s.GetBlob(ctx, staged); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("staged blob survived a conflict: %v", err)
		}
		// No drafts commits the staged blobs only.
		if _, err := s.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			staged, _ = tx.PutBlob(ctx, store.BlobCommand, []byte("z"), at)
			return nil, nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.GetBlob(ctx, staged); err != nil {
			t.Fatalf("blob-only command: %v", err)
		}
		if n, _ := s.MaxSeq(ctx); n != 1 {
			t.Fatalf("max seq %d", n)
		}
	})
}

// Commands are serialized: concurrent read-then-append with an exact
// expected version never conflicts.
func TestCommandsSerialize(t *testing.T) {
	d := openTemp(t, store.Options{})
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Go(func() {
			_, err := d.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
				v, err := tx.StreamVersion(ctx, "entry:a")
				if err != nil {
					return nil, err
				}
				exp := v
				if v == 0 {
					exp = events.ExpectNew
				}
				return []events.Draft{draft("entry:a", exp)}, nil
			})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if v, _ := d.StreamVersion(ctx, "entry:a"); v != 20 {
		t.Fatalf("version %d", v)
	}
}

// blockingProjector blocks in Apply until released, holding the write
// transaction open with an uncommitted event.
type blockingProjector struct {
	entered chan struct{}
	release chan struct{}
}

func (blockingProjector) Name() string       { return "blocking" }
func (blockingProjector) SchemaVersion() int { return 1 }
func (blockingProjector) Handles() []string  { return []string{"test.block"} }
func (blockingProjector) Tables() []string   { return nil }
func (p blockingProjector) Apply(context.Context, *sql.Tx, events.Envelope) error {
	close(p.entered)
	<-p.release
	return nil
}

// WAL: readers neither wait for an open write transaction nor see its
// uncommitted rows.
func TestWALReaderDuringWriter(t *testing.T) {
	p := blockingProjector{entered: make(chan struct{}), release: make(chan struct{})}
	reg := projections.NewRegistry()
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	d := openTemp(t, store.Options{Projections: reg})
	if _, err := d.Append(ctx, []events.Draft{draft("entry:a", 0)}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		blk := draft("entry:b", 0)
		blk.Type = "test.block"
		_, err := d.Append(ctx, []events.Draft{blk})
		done <- err
	}()
	<-p.entered
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	n, err := d.MaxSeq(rctx)
	if err != nil || n != 1 {
		t.Fatalf("reader during writer: seq %d err %v", n, err)
	}
	if envs, err := d.ReadAfter(rctx, 0, 0); err != nil || len(envs) != 1 {
		t.Fatalf("reader saw %d events, err %v", len(envs), err)
	}
	close(p.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n, _ := d.MaxSeq(ctx); n != 2 {
		t.Fatalf("after commit seq %d", n)
	}
}

// A second store handle (another process, e.g. `tally purge` while the
// daemon runs) waits on busy_timeout instead of failing.
func TestSecondWriterWaits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	a := openAt(t, path, store.Options{})
	b := openAt(t, path, store.Options{})
	hold := make(chan struct{})
	entered := make(chan struct{})
	aDone := make(chan error, 1)
	go func() {
		_, err := a.Command(ctx, func(context.Context, store.Tx) ([]events.Draft, error) {
			close(entered)
			<-hold
			return []events.Draft{draft("entry:a", 0)}, nil
		})
		aDone <- err
	}()
	<-entered
	// a holds the write lock until hold closes, so b's append can only
	// complete after a commits; it must wait (busy_timeout), not fail.
	bDone := make(chan error, 1)
	go func() {
		_, err := b.Append(ctx, []events.Draft{draft("entry:a", 0)})
		bDone <- err
	}()
	close(hold)
	if err := <-aDone; err != nil {
		t.Fatalf("first writer: %v", err)
	}
	if err := <-bDone; err != nil {
		t.Fatalf("second writer: %v", err)
	}
	if v, _ := b.StreamVersion(ctx, "entry:a"); v != 2 {
		t.Fatalf("version %d", v)
	}
}

func TestBlobs(t *testing.T) {
	d := openTemp(t, store.Options{})
	t0 := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	a, _ := d.PutBlob(ctx, store.BlobPrompt, []byte("same"), t0)
	b, _ := d.PutBlob(ctx, store.BlobPrompt, []byte("same"), t0.Add(48*time.Hour))
	c, _ := d.PutBlob(ctx, store.BlobCommand, []byte("ls"), t0)
	if a == b {
		t.Fatal("blobs are deduplicated")
	}
	n, err := d.PurgeBlobs(ctx, store.BlobPrompt, t0.Add(time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("purged %d %v", n, err)
	}
	if _, err := d.GetBlob(ctx, a); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("purged blob still there")
	}
	for _, id := range []string{b, c} {
		if _, err := d.GetBlob(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	rec, err := store.Purge(ctx, d, store.TextBlobKinds, t0.Add(72*time.Hour), store.PurgeUser)
	if err != nil || rec.Deleted != 2 {
		t.Fatalf("purge text %+v %v", rec, err)
	}
}

// File names with URI-special characters land at exactly the given path;
// on Windows the temp dir also exercises a drive-letter path in the DSN.
func TestDSNPaths(t *testing.T) {
	base := t.TempDir()
	if runtime.GOOS == "windows" && filepath.VolumeName(base) == "" {
		t.Fatalf("temp dir %q has no drive letter", base)
	}
	for _, name := range []string{"plain.db", "with space.db", "hash#x.db", "pct%41.db", "q?x.db"} {
		if runtime.GOOS == "windows" && strings.ContainsAny(name, "?") {
			continue // not a legal Windows file name
		}
		path := filepath.Join(base, "dir "+strings.TrimSuffix(name, ".db"), name)
		d := openAt(t, path, store.Options{})
		if _, err := d.Append(ctx, []events.Draft{draft("entry:a", 0)}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = d.Close()
		if fi, err := os.Stat(path); err != nil || fi.Size() == 0 {
			t.Fatalf("%s: database not at %s: %v", name, path, err)
		}
		r, err := store.OpenReadOnly(ctx, path)
		if err != nil {
			t.Fatalf("%s: read-only: %v", name, err)
		}
		if n, err := r.MaxSeq(ctx); err != nil || n != 1 {
			t.Fatalf("%s: read-only seq %d %v", name, n, err)
		}
		_ = r.Close()
	}
}

func TestReadOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	d := openAt(t, path, store.Options{})
	if _, err := d.Append(ctx, []events.Draft{draft("entry:a", 0)}); err != nil {
		t.Fatal(err)
	}
	r, err := store.OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := r.Append(ctx, []events.Draft{draft("entry:a", 0)}); !errors.Is(err, store.ErrReadOnly) {
		t.Fatalf("append: %v", err)
	}
	if _, err := r.PutBlob(ctx, store.BlobPrompt, nil, time.Now()); !errors.Is(err, store.ErrReadOnly) {
		t.Fatalf("put blob: %v", err)
	}
	if _, err := r.ReadDB().ExecContext(ctx, `INSERT INTO blobs VALUES ('x','prompt',x'00','')`); err == nil {
		t.Fatal("read pool accepted a write")
	}
	if _, err := store.OpenReadOnly(ctx, filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Fatal("opened a missing database")
	}
}

func TestOnAppend(t *testing.T) {
	var got []events.Envelope
	d := openTemp(t, store.Options{OnAppend: func(e []events.Envelope) { got = append(got, e...) }})
	dr := draft("entry:a", 0)
	dr.ID = "01M6H0V0000000000000000001"
	if _, err := d.Append(ctx, []events.Draft{dr, draft("entry:b", 0)}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil { // duplicate: no callback
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != dr.ID {
		t.Fatalf("on append %+v", got)
	}
}

// countingProjector counts gap.marked events into its own table, which a
// test migration creates. version selects its schema version.
type countingProjector struct{ version int }

func (countingProjector) Name() string         { return "counting" }
func (p countingProjector) SchemaVersion() int { return p.version }
func (countingProjector) Handles() []string    { return []string{events.TypeGapMarked} }
func (countingProjector) Tables() []string     { return []string{"counting"} }
func (p countingProjector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	if _, _, err := events.Decode(env); err != nil {
		return projections.Skip(err)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO counting (seq, version) VALUES (?, ?)`, env.Seq, p.version)
	return err
}

// withMigrations returns migrations.FS plus extra files.
func withMigrations(t *testing.T, extra map[string]string) fs.FS {
	t.Helper()
	m := fstest.MapFS{}
	ents, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := fs.ReadFile(migrations.FS, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		m[e.Name()] = &fstest.MapFile{Data: b}
	}
	for k, v := range extra {
		m[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return m
}

const countingMigration = "-- +goose Up\nCREATE TABLE counting (seq INTEGER NOT NULL, version INTEGER NOT NULL);\n-- +goose Down\nDROP TABLE counting;\n"

func gapDraft(id string) events.Draft {
	d, err := events.NewDraft("day:2026-11-02", events.GapMarkedV1{GapID: id, Kind: "break",
		Start: time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), End: time.Date(2026, 11, 2, 13, 0, 0, 0, time.UTC)},
		events.Meta{Source: events.SourceUser})
	if err != nil {
		panic(err)
	}
	return d
}

func counting(t *testing.T, d *store.DB) (n, version int) {
	t.Helper()
	if err := d.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(version), 0) FROM counting`).Scan(&n, &version); err != nil {
		t.Fatal(err)
	}
	return n, version
}

func registry(t *testing.T, ps ...projections.Projector) *projections.Registry {
	t.Helper()
	r := projections.NewRegistry()
	for _, p := range ps {
		if err := r.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// Checkpoints: a projector registered late catches up; a schema-version
// change rebuilds; a manual Rebuild replays everything.
func TestProjectionSyncAndRebuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	fsys := withMigrations(t, map[string]string{"99990000000001_test_counting.sql": countingMigration})
	d := openAt(t, path, store.Options{Migrations: fsys})
	if _, err := d.Append(ctx, []events.Draft{gapDraft("g1"), gapDraft("g2")}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()

	d = openAt(t, path, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{1})})
	if rep := d.ProjectionSync(); len(rep.Rebuilt) != 1 {
		t.Fatalf("first registration should build: %+v", rep)
	}
	if n, v := counting(t, d); n != 2 || v != 1 {
		t.Fatalf("after first sync %d rows v%d", n, v)
	}
	if _, err := d.Append(ctx, []events.Draft{gapDraft("g3")}); err != nil {
		t.Fatal(err)
	}
	if n, _ := counting(t, d); n != 3 {
		t.Fatalf("incremental apply: %d rows", n)
	}
	_ = d.Close()

	// Events appended without the projector are caught up at open.
	d = openAt(t, path, store.Options{Migrations: fsys})
	if _, err := d.Append(ctx, []events.Draft{gapDraft("g4")}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	d = openAt(t, path, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{1})})
	if rep := d.ProjectionSync(); len(rep.CaughtUp) != 1 || len(rep.Rebuilt) != 0 {
		t.Fatalf("want catch-up: %+v", rep)
	}
	if n, _ := counting(t, d); n != 4 {
		t.Fatalf("after catch-up %d rows", n)
	}
	_ = d.Close()

	// Unchanged schema and checkpoint: nothing to do.
	d = openAt(t, path, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{1})})
	if rep := d.ProjectionSync(); len(rep.CaughtUp)+len(rep.Rebuilt) != 0 {
		t.Fatalf("want no-op: %+v", rep)
	}
	_ = d.Close()

	// A schema bump deletes the rows and replays.
	d = openAt(t, path, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{2})})
	if rep := d.ProjectionSync(); len(rep.Rebuilt) != 1 {
		t.Fatalf("want rebuild: %+v", rep)
	}
	if n, v := counting(t, d); n != 4 || v != 2 {
		t.Fatalf("after bump %d rows v%d", n, v)
	}
	done, err := d.Rebuild(ctx, "counting")
	if err != nil || len(done) != 1 {
		t.Fatalf("rebuild %v %v", done, err)
	}
	if n, _ := counting(t, d); n != 4 {
		t.Fatalf("after rebuild %d rows", n)
	}
	if _, err := d.Rebuild(ctx, "nope"); !errors.Is(err, projections.ErrUnknownProjector) {
		t.Fatalf("unknown projector: %v", err)
	}
	cps, err := projections.LoadCheckpoints(ctx, d.ReadDB())
	if err != nil || cps["counting"].LastSeq != 4 || cps["counting"].SchemaVersion != 2 {
		t.Fatalf("checkpoint %+v %v", cps, err)
	}
}

// Unknown types and versions are stored and counted, never fatal.
func TestUnknownEventsAreSkippedAndCounted(t *testing.T) {
	fsys := withMigrations(t, map[string]string{"99990000000001_test_counting.sql": countingMigration})
	d := openTemp(t, store.Options{Migrations: fsys, Projections: registry(t, countingProjector{1})})
	future := gapDraft("g1")
	future.TypeVersion = 99
	alien := draft("x:1", 0)
	alien.Type = "from.the.future"
	if _, err := d.Append(ctx, []events.Draft{future, alien, gapDraft("g2")}); err != nil {
		t.Fatal(err)
	}
	sk := d.Skipped()
	if sk[projections.SkipKey{Projector: "counting", Type: events.TypeGapMarked}] != 1 ||
		sk[projections.SkipKey{Projector: projections.UnknownTypeProjector, Type: "from.the.future"}] != 1 {
		t.Fatalf("skips %+v", sk)
	}
	if n, _ := counting(t, d); n != 1 {
		t.Fatalf("rows %d", n)
	}
}

// Migration up from an older schema: pending migrations trigger a
// pre-migrate backup, existing events survive, the new projections are
// built from them and the upgrade is recorded as events.
func TestMigrationUpFromOlderSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tally.db")
	backups := filepath.Join(dir, "backups")
	init, err := fs.ReadFile(migrations.FS, "00001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	v1 := fstest.MapFS{"00001_init.sql": &fstest.MapFile{Data: init}}
	old := openAt(t, path, store.Options{Migrations: v1, BackupDir: backups})
	if m := old.Migration(); m.From != 0 || m.To != 1 || m.Backup != "" {
		t.Fatalf("fresh database: %+v", m)
	}
	if _, err := old.Append(ctx, []events.Draft{gapDraft("g1")}); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()

	fsys := withMigrations(t, map[string]string{"99990000000001_test_counting.sql": countingMigration})
	d := openAt(t, path, store.Options{Migrations: fsys, BackupDir: backups, Projections: registry(t, countingProjector{1})})
	m := d.Migration()
	if m.From != 1 || m.To != 99990000000001 || filepath.Base(m.Backup) != "pre-migrate-1-99990000000001.db" {
		t.Fatalf("migration %+v", m)
	}
	// The backup is the old schema with the old event.
	bk, err := store.OpenReadOnly(ctx, m.Backup)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := bk.MaxSeq(ctx); n != 1 {
		t.Fatalf("backup has %d events", n)
	}
	var tables int
	_ = bk.ReadDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'counting'`).Scan(&tables)
	_ = bk.Close()
	if tables != 0 {
		t.Fatal("backup was taken after migrating")
	}
	if n, _ := counting(t, d); n != 1 {
		t.Fatalf("projection not built from old events: %d", n)
	}
	envs, err := d.ReadStream(ctx, events.SystemStream, 0)
	if err != nil || len(envs) != 2 || envs[0].Type != events.TypeSystemBackupCreated || envs[1].Type != events.TypeSystemMigrated {
		t.Fatalf("system events %+v %v", envs, err)
	}
	var mig events.SystemMigratedV1
	_ = json.Unmarshal(envs[1].Data, &mig)
	if mig.From != 1 || mig.To != 99990000000001 {
		t.Fatalf("system.migrated %+v", mig)
	}
	_ = d.Close()

	// Nothing pending: no backup, no events.
	d = openAt(t, path, store.Options{Migrations: fsys, BackupDir: backups, Projections: registry(t, countingProjector{1})})
	if m := d.Migration(); m.From != m.To || m.Backup != "" {
		t.Fatalf("second open %+v", m)
	}
	if n, _ := d.MaxSeq(ctx); n != 3 {
		t.Fatalf("seq %d", n)
	}
	// The real migration set applies on top of the test one's base.
	if _, err := db.New(d.ReadDB()).ListCheckpoints(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestEnvelopeMapping(t *testing.T) {
	env := events.Envelope{ID: "i", Stream: "s", StreamVersion: 2, Type: "t", TypeVersion: 3,
		OccurredAt: time.Date(2026, 11, 2, 15, 4, 5, 6, time.UTC), RecordedAt: time.Date(2026, 11, 2, 15, 4, 6, 0, time.UTC),
		Source: events.SourceHook, Data: json.RawMessage(`{"a":1}`)}
	p := store.InsertParams(env)
	if p.Actor.Valid || p.CausationID.Valid || p.OccurredAt != "2026-11-02T15:04:05.000000006Z" {
		t.Fatalf("params %+v", p)
	}
	back, err := store.EnvelopeFromDB(db.Event{Seq: 7, ID: p.ID, Stream: p.Stream, StreamVersion: p.StreamVersion, Type: p.Type,
		TypeVersion: p.TypeVersion, OccurredAt: p.OccurredAt, RecordedAt: p.RecordedAt, Source: p.Source, Data: p.Data})
	if err != nil {
		t.Fatal(err)
	}
	env.Seq = 7
	a, _ := json.Marshal(env)
	b, _ := json.Marshal(back)
	if string(a) != string(b) {
		t.Fatalf("round trip\n%s\n%s", a, b)
	}
	if _, err := store.EnvelopeFromDB(db.Event{OccurredAt: "yesterday"}); err == nil {
		t.Fatal("bad time accepted")
	}
}

func TestWorktreeMigrationReplaysLinkHistory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tally.db")
	opts := store.Options{Projections: registry(t, repos.New())}
	d := openAt(t, path, opts)
	from := time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)
	until := from.Add(time.Hour)
	for _, payload := range []any{
		events.RepoWorktreeLinkedV1{WorktreeRepoID: "wt", MainRepoID: "repo", CheckoutRoot: "/wt", MainRoot: "/repo", At: from},
		events.RepoWorktreeUnlinkedV1{WorktreeRepoID: "wt", At: until},
	} {
		draft, err := events.NewDraft(events.RepoStream("wt"), payload, events.Meta{OccurredAt: from, Source: events.SourceGit})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = d.Append(ctx, []events.Draft{draft}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", store.DSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, raw, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.DownTo(ctx, 11); err != nil {
		t.Fatal(err)
	}
	var checkpoints int
	if err := raw.QueryRow("SELECT count(*) FROM projection_checkpoints WHERE name='repos'").Scan(&checkpoints); err != nil || checkpoints != 0 {
		t.Fatalf("repos checkpoint after downgrade: %d, %v", checkpoints, err)
	}
	d = openAt(t, path, store.Options{Projections: registry(t, repos.New())})
	links, err := repos.LinksBetween(ctx, d.ReadDB(), from, until)
	if err != nil || len(links) != 1 {
		t.Fatalf("replayed links: %+v, %v", links, err)
	}
	link := links[0]
	if link.MainRepoID != "repo" || link.MainRoot != "/repo" || link.CheckoutRoot != "/wt" || !link.From.Equal(from) || link.Until == nil || !link.Until.Equal(until) {
		t.Fatalf("replayed link: %+v", link)
	}
}

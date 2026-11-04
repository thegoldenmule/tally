package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/migrations"
)

// Options configures [Open].
type Options struct {
	// Projections are applied in every append transaction and synced at
	// open (rebuilt on a schema-version change, caught up when behind).
	// Nil means no projectors.
	Projections *projections.Registry
	// BackupDir receives backups/pre-migrate-<from>-<to>.db whenever
	// migrations are pending on an existing database (PLAN.md §5.5). Empty
	// disables the pre-migrate backup.
	BackupDir string
	// Migrations is the goose directory to apply (default migrations.FS).
	Migrations fs.FS
	// Now is the clock for RecordedAt (default time.Now).
	Now func() time.Time
	// NewID mints event ids (default ulid.Make).
	NewID func() string
	// OnAppend, when set, is called after every commit with the envelopes
	// the commit created (duplicates skipped by idempotency are left out),
	// for example to wake the SSE hub. It runs on the committing goroutine
	// after the writer connection is released, so commits from concurrent
	// writers may be delivered out of seq order (and concurrently); a
	// receiver must not assume each batch's seqs follow the previous one's.
	// It must not block: it delays the committing caller.
	OnAppend func([]events.Envelope)
	// Logger receives operational messages (default slog.Default()).
	Logger *slog.Logger
	// UnsafeFastTestIO is for tests only: it opens a new database with
	// journal_mode MEMORY and synchronous OFF instead of WAL/NORMAL, which
	// is much faster (notably on Windows) but neither crash-safe nor
	// concurrent-reader friendly. Never set it in the daemon or the CLI.
	UnsafeFastTestIO bool
}

// ErrReadOnly is returned by writes on a store opened with [OpenReadOnly].
var ErrReadOnly = errors.New("store: opened read-only")

// ErrSchemaNewer matches every [*SchemaNewerError] with errors.Is.
var ErrSchemaNewer = errors.New("store: database schema is newer than this binary")

// SchemaNewerError is returned by [Open] when the database was migrated by
// a newer binary (its goose version is above every migration this binary
// embeds). Open stops before touching projections; WP G's downgrade guard
// uses it.
type SchemaNewerError struct {
	DB     int64 // the database's schema version
	Binary int64 // the newest migration this binary has
}

// Error names both schema versions.
func (e *SchemaNewerError) Error() string {
	return fmt.Sprintf("store: database schema version %d is newer than this binary's %d", e.DB, e.Binary)
}

// Is makes errors.Is(err, ErrSchemaNewer) true.
func (e *SchemaNewerError) Is(target error) bool { return target == ErrSchemaNewer }

// MigrationResult describes what [Open] did to the schema.
type MigrationResult struct {
	// From and To are the goose versions before and after.
	From, To int64
	// Backup is the pre-migrate backup path, or "" when none was written.
	Backup string
}

// DB is the SQLite store: the real implementation of [Store]. It holds one
// writer connection (every write runs in a BEGIN IMMEDIATE transaction on
// it) and a separate pool of read-only connections for reads (PLAN.md §5.1).
// It is safe for concurrent use.
type DB struct {
	path     string
	w        *sql.DB
	r        *sql.DB
	opts     Options
	readOnly bool
	wc       *stmtCache // prepared statements of the writer (stmtcache.go)
	mig      MigrationResult
	sync     projections.SyncReport

	mu      sync.Mutex
	skipped map[projections.SkipKey]int

	// checkpointPending: the last purge's WAL checkpoint was incomplete,
	// so the next one checkpoints even if it deletes nothing (purge.go).
	checkpointPending atomic.Bool
}

var _ Store = (*DB)(nil)

// readerDSN is [DSN] for the read-only pool: the same file name, opened
// with SQLite's mode=ro and query_only, without the writer pragmas.
func readerDSN(path string) string {
	file, _, _ := strings.Cut(DSN(path), "?")
	return file + "?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)"
}

// Open opens (creating it if needed) the database at path, takes a
// pre-migrate backup when migrations are pending on an existing database,
// applies the migrations, syncs the projectors and, after an upgrade,
// appends system.backup_created and system.migrated.
func Open(ctx context.Context, path string, opts Options) (*DB, error) {
	if opts.Migrations == nil {
		opts.Migrations = migrations.FS
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.NewID == nil {
		opts.NewID = func() string { return ulid.Make().String() }
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Projections == nil {
		opts.Projections = projections.NewRegistry()
	}
	opts.Projections.Freeze()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	if err := privateDBFiles(path); err != nil { // 0600 before SQLite creates anything
		return nil, err
	}
	dsn := DSN(path)
	if opts.UnsafeFastTestIO {
		dsn = strings.NewReplacer("journal_mode(WAL)", "journal_mode(MEMORY)", "synchronous(NORMAL)", "synchronous(OFF)").Replace(dsn)
	}
	w, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	w.SetMaxOpenConns(1)
	w.SetConnMaxIdleTime(0)
	d := &DB{path: path, w: w, wc: newStmtCache(w), opts: opts, skipped: map[projections.SkipKey]int{}}
	if err := d.init(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	if err := privateDBFiles(path); err != nil { // the -wal and -shm exist now
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) init(ctx context.Context) error {
	if err := d.w.PingContext(ctx); err != nil {
		return fmt.Errorf("store: open %s: %w", d.path, err)
	}
	if err := d.migrate(ctx); err != nil {
		return err
	}
	r, err := sql.Open("sqlite", readerDSN(d.path))
	if err != nil {
		return fmt.Errorf("store: open reader %s: %w", d.path, err)
	}
	r.SetMaxOpenConns(8)
	d.r = r
	if err := r.PingContext(ctx); err != nil {
		return fmt.Errorf("store: open reader %s: %w", d.path, err)
	}
	if err := d.syncProjections(ctx); err != nil {
		return err
	}
	if d.mig.From > 0 && d.mig.From != d.mig.To {
		var drafts []events.Draft
		if d.mig.Backup != "" {
			bd, err := events.NewDraft(events.SystemStream, events.SystemBackupCreatedV1{Path: d.mig.Backup, Reason: "pre-migrate"},
				events.Meta{Source: events.SourceSystem, Actor: events.ActorDaemon})
			if err != nil {
				return err
			}
			drafts = append(drafts, bd)
		}
		md, err := events.NewDraft(events.SystemStream, events.SystemMigratedV1{From: d.mig.From, To: d.mig.To},
			events.Meta{Source: events.SourceSystem, Actor: events.ActorDaemon})
		if err != nil {
			return err
		}
		if _, err := d.Append(ctx, append(drafts, md)); err != nil {
			return fmt.Errorf("store: record migration: %w", err)
		}
	}
	return nil
}

func (d *DB) migrate(ctx context.Context) error {
	p, err := goose.NewProvider(goose.DialectSQLite3, d.w, d.opts.Migrations)
	if err != nil {
		return fmt.Errorf("store: migrations: %w", err)
	}
	cur, target, err := p.GetVersions(ctx)
	if err != nil {
		return fmt.Errorf("store: schema version: %w", err)
	}
	if cur > target {
		return &SchemaNewerError{DB: cur, Binary: target}
	}
	backup := ""
	if cur > 0 && cur < target && d.opts.BackupDir != "" {
		backup = uniquePath(filepath.Join(d.opts.BackupDir, fmt.Sprintf("%s%d-%d.db", preMigratePrefix, cur, target)))
		if err := d.Backup(ctx, backup); err != nil {
			return fmt.Errorf("store: pre-migrate backup: %w", err)
		}
		d.opts.Logger.Info("store: pre-migrate backup", "path", backup, "from", cur, "to", target)
		if err := PrunePreMigrateBackups(d.opts.BackupDir, PreMigrateKeep); err != nil {
			d.opts.Logger.Warn("store: prune pre-migrate backups", "err", err)
		}
	}
	from, to, err := Migrate(ctx, d.w, d.opts.Migrations)
	if err != nil {
		return err
	}
	d.mig = MigrationResult{From: from, To: to, Backup: backup}
	return nil
}

// uniquePath returns p, or p with -2, -3, … before the extension when p exists.
func uniquePath(p string) string {
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
		p = fmt.Sprintf("%s-%d%s", base, i, ext)
	}
}

func (d *DB) syncProjections(ctx context.Context) error {
	defer d.wc.flush(ctx)
	tx, err := d.w.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: sync projections: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx, ts := d.cached(ctx, tx)
	q := db.New(ts)
	maxSeq, err := q.MaxSeq(ctx)
	if err != nil {
		return err
	}
	skipped := map[projections.SkipKey]int{}
	rep, err := d.opts.Projections.Sync(ctx, tx, maxSeq, txSource(q), skipped)
	if err != nil {
		return fmt.Errorf("store: sync projections: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: sync projections: %w", err)
	}
	d.addSkipped(skipped)
	d.sync = rep
	if len(rep.Rebuilt)+len(rep.CaughtUp) > 0 {
		d.opts.Logger.Info("store: projections synced", "rebuilt", rep.Rebuilt, "caught_up", rep.CaughtUp)
	}
	return nil
}

// cached returns the statement-caching query handle for tx and ctx
// carrying it for the projectors ([projections.Queries]).
func (d *DB) cached(ctx context.Context, tx *sql.Tx) (context.Context, *txStmts) {
	ts := d.wc.tx(tx)
	return projections.WithQueries(ctx, tx, ts), ts
}

// txSource reads events through q (a transaction) for projection replays.
func txSource(q *db.Queries) projections.EventSource {
	return func(ctx context.Context, after int64, limit int) ([]events.Envelope, error) {
		rows, err := q.ReadAfterSeq(ctx, db.ReadAfterSeqParams{AfterSeq: after, MaxRows: int64(limit)})
		if err != nil {
			return nil, err
		}
		return EnvelopesFromDB(rows)
	}
}

// OpenReadOnly opens an existing database for reading only: no migrations,
// no projector sync, and every write returns [ErrReadOnly]. CLI commands
// that only read (export-events, events tail) use it so they never block
// the daemon.
func OpenReadOnly(ctx context.Context, path string) (*DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("store: %w", err)
	}
	r, err := sql.Open("sqlite", readerDSN(path))
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	r.SetMaxOpenConns(4)
	d := &DB{path: path, r: r, readOnly: true, skipped: map[projections.SkipKey]int{},
		opts: Options{Projections: projections.NewRegistry(), Logger: slog.Default()}}
	if err := r.PingContext(ctx); err != nil {
		_ = r.Close()
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	return d, nil
}

// Close closes both connection pools.
func (d *DB) Close() error {
	var errs []error
	if d.wc != nil {
		d.wc.close()
	}
	if d.r != nil {
		errs = append(errs, d.r.Close())
	}
	if d.w != nil {
		errs = append(errs, d.w.Close())
	}
	return errors.Join(errs...)
}

// Path is the database file.
func (d *DB) Path() string { return d.path }

// Migration reports the schema change [Open] applied.
func (d *DB) Migration() MigrationResult { return d.mig }

// ProjectionSync reports which projectors [Open] rebuilt or caught up.
func (d *DB) ProjectionSync() projections.SyncReport { return d.sync }

// ReadDB is the read-only connection pool, for reading projection tables
// with sqlc (db.New(d.ReadDB())) outside a command.
func (d *DB) ReadDB() *sql.DB { return d.r }

// WriteDB is the single writer connection, for bookkeeping tables that are
// not derived from events and survive rebuilds (calendar_sync_state,
// later backfill_offsets). Never write projection tables or events through
// it, and never use it inside a Command function: the writer connection is
// held there, so it would deadlock. It is nil for [OpenReadOnly] stores.
func (d *DB) WriteDB() *sql.DB {
	if d.readOnly {
		return nil
	}
	return d.w
}

// Skipped returns a copy of the skip counters since open: per projector and
// event type, events a projector skipped (unknown version, undecodable
// data), plus events of types unknown to this binary under
// [projections.UnknownTypeProjector]. `doctor` shows them.
func (d *DB) Skipped() map[projections.SkipKey]int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return maps.Clone(d.skipped)
}

func (d *DB) addSkipped(m map[projections.SkipKey]int) {
	if len(m) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, v := range m {
		d.skipped[k] += v
	}
}

// Append implements [Appender].
func (d *DB) Append(ctx context.Context, drafts []events.Draft) ([]events.Envelope, error) {
	return d.Command(ctx, func(context.Context, Tx) ([]events.Draft, error) { return drafts, nil })
}

// Command implements [Commander]. fn must not call the DB's own write
// methods (Append, Command, PutBlob, PurgeBlobs): the writer connection is
// held by the transaction, so they would wait forever. Use tx instead.
func (d *DB) Command(ctx context.Context, fn func(ctx context.Context, tx Tx) ([]events.Draft, error)) ([]events.Envelope, error) {
	if d.readOnly {
		return nil, ErrReadOnly
	}
	defer d.wc.flush(ctx)               // after the rollback below: the connection is free
	sqlTx, err := d.w.BeginTx(ctx, nil) // BEGIN IMMEDIATE (_txlock=immediate)
	if err != nil {
		return nil, fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = sqlTx.Rollback() }()
	ctx, ts := d.cached(ctx, sqlTx)
	t := &txImpl{d: d, tx: sqlTx, ts: ts, q: db.New(ts)}
	drafts, err := fn(ctx, t)
	if err != nil {
		return nil, err
	}
	skipped := map[projections.SkipKey]int{}
	out, fresh, err := d.appendTx(ctx, sqlTx, t.q, drafts, skipped)
	if err != nil {
		return nil, err
	}
	if err := sqlTx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit: %w", err)
	}
	d.addSkipped(skipped)
	if len(fresh) > 0 && d.opts.OnAppend != nil {
		d.opts.OnAppend(fresh)
	}
	return out, nil
}

// appendTx appends drafts inside tx with the [Appender] semantics and
// applies the projectors to each new event. It returns one envelope per
// draft and, separately, the newly created ones.
func (d *DB) appendTx(ctx context.Context, tx *sql.Tx, q *db.Queries, drafts []events.Draft, skipped map[projections.SkipKey]int) (out, fresh []events.Envelope, err error) {
	now := d.opts.Now().UTC()
	out = make([]events.Envelope, 0, len(drafts))
	for _, dr := range drafts {
		if err := ValidateDraft(dr); err != nil {
			return nil, nil, err
		}
		if dr.ID != "" {
			row, err := q.GetEventByID(ctx, dr.ID)
			switch {
			case err == nil:
				env, err := EnvelopeFromDB(row)
				if err != nil {
					return nil, nil, err
				}
				out = append(out, env)
				continue
			case !errors.Is(err, sql.ErrNoRows):
				return nil, nil, fmt.Errorf("store: lookup %s: %w", dr.ID, err)
			}
		}
		cur, err := q.StreamVersion(ctx, dr.Stream)
		if err != nil {
			return nil, nil, fmt.Errorf("store: stream version %s: %w", dr.Stream, err)
		}
		if err := CheckExpected(dr.Stream, dr.ExpectedVersion, cur); err != nil {
			return nil, nil, err
		}
		if !json.Valid(dr.Data) {
			return nil, nil, fmt.Errorf("%w: %s data is not valid JSON", ErrInvalidDraft, dr.Type)
		}
		env := events.Envelope{
			ID: dr.ID, Stream: dr.Stream, StreamVersion: cur + 1,
			Type: dr.Type, TypeVersion: dr.TypeVersion, OccurredAt: dr.OccurredAt.UTC(), RecordedAt: now,
			Source: dr.Source, Actor: dr.Actor, CausationID: dr.CausationID, CorrelationID: dr.CorrelationID,
			Data: append(json.RawMessage(nil), dr.Data...),
		}
		if env.ID == "" {
			env.ID = d.opts.NewID()
		}
		if dr.OccurredAt.IsZero() {
			env.OccurredAt = now
		}
		// Round-trip the instants through the stored text form so the
		// returned envelope equals what a later read returns.
		env.OccurredAt, _ = ParseTime(FormatTime(env.OccurredAt))
		env.RecordedAt, _ = ParseTime(FormatTime(env.RecordedAt))
		seq, err := q.InsertEvent(ctx, InsertParams(env))
		if err != nil {
			return nil, nil, fmt.Errorf("store: insert %s: %w", env.Type, err)
		}
		env.Seq = seq
		if err := projections.ApplyEvent(ctx, tx, d.opts.Projections, env, skipped); err != nil {
			return nil, nil, err
		}
		out = append(out, env)
		fresh = append(fresh, env)
	}
	if len(fresh) > 0 {
		if err := projections.SaveCheckpoints(ctx, tx, d.opts.Projections.Projectors(), fresh[len(fresh)-1].Seq); err != nil {
			return nil, nil, err
		}
	}
	return out, fresh, nil
}

// Rebuild resets the named projectors (all when names is empty) and replays
// the whole log into them in one write transaction (PLAN.md §5.4, `tally
// rebuild`). It returns the names it rebuilt.
func (d *DB) Rebuild(ctx context.Context, names ...string) ([]string, error) {
	if d.readOnly {
		return nil, ErrReadOnly
	}
	defer d.wc.flush(ctx)
	tx, err := d.w.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx, ts := d.cached(ctx, tx)
	q := db.New(ts)
	maxSeq, err := q.MaxSeq(ctx)
	if err != nil {
		return nil, err
	}
	skipped := map[projections.SkipKey]int{}
	done, err := d.opts.Projections.Rebuild(ctx, tx, names, maxSeq, txSource(q), skipped)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("store: commit: %w", err)
	}
	d.addSkipped(skipped)
	return done, nil
}

// Backup writes a consistent copy of the database to dest with VACUUM INTO
// (dest must not exist; its directory is created). It runs on the writer
// connection, so it waits for, and briefly holds off, other writes.
func (d *DB) Backup(ctx context.Context, dest string) error {
	if d.readOnly {
		return ErrReadOnly
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	// Create the file first so it is 0600 from the start (backups hold
	// prompts); VACUUM INTO accepts an existing empty file.
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: backup: %w", err)
	}
	if _, err := d.w.ExecContext(ctx, "VACUUM INTO ?", dest); err != nil {
		_ = os.Remove(dest)
		return fmt.Errorf("store: backup to %s: %w", dest, err)
	}
	_ = os.Chmod(dest, 0o600)
	return nil
}

// ---------------------------------------------------------------- reads

func (d *DB) rq() *db.Queries { return db.New(d.r) }

// ReadStream implements [Reader].
func (d *DB) ReadStream(ctx context.Context, stream string, afterVersion int64) ([]events.Envelope, error) {
	return readStream(ctx, d.rq(), stream, afterVersion)
}

// ReadAfter implements [Reader].
func (d *DB) ReadAfter(ctx context.Context, afterSeq int64, limit int) ([]events.Envelope, error) {
	return readAfter(ctx, d.rq(), afterSeq, limit)
}

// StreamVersion implements [Reader].
func (d *DB) StreamVersion(ctx context.Context, stream string) (int64, error) {
	return d.rq().StreamVersion(ctx, stream)
}

// EventByID implements [Reader].
func (d *DB) EventByID(ctx context.Context, id string) (events.Envelope, error) {
	return eventByID(ctx, d.rq(), id)
}

// MaxSeq implements [Reader].
func (d *DB) MaxSeq(ctx context.Context) (int64, error) { return d.rq().MaxSeq(ctx) }

func readStream(ctx context.Context, q *db.Queries, stream string, after int64) ([]events.Envelope, error) {
	rows, err := q.ReadStream(ctx, db.ReadStreamParams{Stream: stream, FromVersion: after})
	if err != nil {
		return nil, err
	}
	return EnvelopesFromDB(rows)
}

func readAfter(ctx context.Context, q *db.Queries, after int64, limit int) ([]events.Envelope, error) {
	if limit <= 0 {
		limit = -1 // SQLite: no limit
	}
	rows, err := q.ReadAfterSeq(ctx, db.ReadAfterSeqParams{AfterSeq: after, MaxRows: int64(limit)})
	if err != nil {
		return nil, err
	}
	return EnvelopesFromDB(rows)
}

func eventByID(ctx context.Context, q *db.Queries, id string) (events.Envelope, error) {
	row, err := q.GetEventByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return events.Envelope{}, fmt.Errorf("%w: event %s", ErrNotFound, id)
	}
	if err != nil {
		return events.Envelope{}, err
	}
	return EnvelopeFromDB(row)
}

// ---------------------------------------------------------------- blobs

func (d *DB) newBlobID() string { return d.opts.NewID() }

// PutBlob implements [Blobs]. Inside a command, use Tx.PutBlob.
func (d *DB) PutBlob(ctx context.Context, kind BlobKind, data []byte, createdAt time.Time) (string, error) {
	if d.readOnly {
		return "", ErrReadOnly
	}
	return putBlob(ctx, db.New(d.w), d.newBlobID(), kind, data, createdAt)
}

func putBlob(ctx context.Context, q *db.Queries, id string, kind BlobKind, data []byte, createdAt time.Time) (string, error) {
	if data == nil {
		data = []byte{}
	}
	if err := q.PutBlob(ctx, db.PutBlobParams{ID: id, Kind: string(kind), Bytes: data, CreatedAt: FormatTime(createdAt)}); err != nil {
		return "", fmt.Errorf("store: put blob: %w", err)
	}
	return id, nil
}

// GetBlob implements [Blobs].
func (d *DB) GetBlob(ctx context.Context, id string) (Blob, error) {
	row, err := d.rq().GetBlob(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Blob{}, fmt.Errorf("%w: blob %s", ErrNotFound, id)
	}
	if err != nil {
		return Blob{}, err
	}
	created, err := ParseTime(row.CreatedAt)
	if err != nil {
		return Blob{}, err
	}
	return Blob{ID: row.ID, Kind: BlobKind(row.Kind), Bytes: row.Bytes, CreatedAt: created}, nil
}

// PurgeBlobs implements [Blobs].
func (d *DB) PurgeBlobs(ctx context.Context, kind BlobKind, before time.Time) (int64, error) {
	if d.readOnly {
		return 0, ErrReadOnly
	}
	return db.New(d.w).PurgeBlobs(ctx, db.PurgeBlobsParams{Kind: string(kind), Before: FormatTime(before)})
}

// ---------------------------------------------------------------- Tx

// txImpl is the [Tx] of a [DB.Command].
type txImpl struct {
	d  *DB
	tx *sql.Tx
	ts *txStmts // tx with prepared statements
	q  *db.Queries
}

func (t *txImpl) ReadStream(ctx context.Context, stream string, after int64) ([]events.Envelope, error) {
	return readStream(ctx, t.q, stream, after)
}
func (t *txImpl) ReadAfter(ctx context.Context, after int64, limit int) ([]events.Envelope, error) {
	return readAfter(ctx, t.q, after, limit)
}
func (t *txImpl) StreamVersion(ctx context.Context, stream string) (int64, error) {
	return t.q.StreamVersion(ctx, stream)
}
func (t *txImpl) EventByID(ctx context.Context, id string) (events.Envelope, error) {
	return eventByID(ctx, t.q, id)
}
func (t *txImpl) MaxSeq(ctx context.Context) (int64, error) { return t.q.MaxSeq(ctx) }
func (t *txImpl) PutBlob(ctx context.Context, kind BlobKind, data []byte, createdAt time.Time) (string, error) {
	return putBlob(ctx, t.q, t.d.newBlobID(), kind, data, createdAt)
}
func (t *txImpl) DB() db.DBTX { return t.ts }

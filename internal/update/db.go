package update

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
	"github.com/thegoldenmule/tally/internal/store/migrations"
)

// This file works on the database at the level of the core tables of
// contract C3 (events, blobs) with the generated core queries. It runs while
// no daemon has the database open, possibly under a binary whose
// projections do not match the schema, so it never runs projectors:
// re-appended events get new seqs above every projection checkpoint, and
// store.Open catches the projections up at the next daemon start
// (projectors skip unknown types, PLAN.md §5.2).

// openDB opens the database file at path for writing (store.DSN pragmas).
func openDB(ctx context.Context, path string) (*sql.DB, error) {
	d, err := sql.Open("sqlite", store.DSN(path))
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if err := d.PingContext(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// backupURI is the SQLite URI that opens a backup file read-only and
// immutable: no journal-mode change, no -wal or -shm files, no locks.
func backupURI(path string) string {
	dsn, _, _ := strings.Cut(store.DSN(path), "?")
	return dsn + "?mode=ro&immutable=1"
}

// openReadOnly opens a backup file with [backupURI].
func openReadOnly(ctx context.Context, path string) (*sql.DB, error) {
	d, err := sql.Open("sqlite", backupURI(path))
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if err := d.PingContext(ctx); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

// maxSeqOf returns MAX(seq) of the backup file at path.
func maxSeqOf(ctx context.Context, path string) (int64, error) {
	d, err := openReadOnly(ctx, path)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	return db.New(d).MaxSeq(ctx)
}

// BlobLine is one blob in a rollback export (<export>.blobs.jsonl).
type BlobLine struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Bytes     []byte `json:"bytes"`
	CreatedAt string `json:"created_at"`
}

// Export is what [ExportNewer] saved from the database being replaced.
type Export struct {
	// EventsPath is the JSON-lines file of events.Envelope values: every
	// event the backup does not have (by id), in seq order.
	EventsPath string `json:"events_path"`
	// BlobsPath holds the blobs the backup does not have ([BlobLine] lines).
	BlobsPath string `json:"blobs_path"`
	// PurgedPath lists (one JSON string per line) the ids of blobs that are
	// in the backup but were purged since; they are deleted again after the
	// restore, so purged text does not come back.
	PurgedPath string `json:"purged_path"`
	Events     int    `json:"events"`
	Blobs      int    `json:"blobs"`
	Purged     int    `json:"purged"`
	// AfterSeq is the backup's maximum seq (informational).
	AfterSeq int64 `json:"after_seq"`
}

// ExportNewer saves what the backup at backupPath lacks from the database at
// dbPath (PLAN.md §12.3 step 4.1): every event whose id is not in the
// backup, to outPath as JSON lines of events.Envelope in seq order; every
// blob whose id is not in the backup, to the ".blobs.jsonl" sibling; and the
// ids of backup blobs that were purged since, to the ".purged.jsonl"
// sibling. Comparing ids rather than seqs keeps it correct when the backup
// is not a strict prefix of the database.
func ExportNewer(ctx context.Context, dbPath, backupPath, outPath string) (Export, error) {
	base := strings.TrimSuffix(outPath, ".jsonl")
	ex := Export{EventsPath: outPath, BlobsPath: base + ".blobs.jsonl", PurgedPath: base + ".purged.jsonl"}
	after, err := maxSeqOf(ctx, backupPath)
	if err != nil {
		return ex, fmt.Errorf("update: read backup %s: %w", backupPath, err)
	}
	ex.AfterSeq = after
	cur, err := openDB(ctx, dbPath)
	if err != nil {
		return ex, err
	}
	defer cur.Close()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return ex, err
	}
	conn, err := cur.Conn(ctx)
	if err != nil {
		return ex, err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS bk`, backupURI(backupPath)); err != nil {
		return ex, fmt.Errorf("update: attach backup: %w", err)
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE bk`)

	if ex.Events, err = writeJSONL(ex.EventsPath, func(w *json.Encoder) (int, error) {
		rows, err := conn.QueryContext(ctx, `SELECT seq, id, stream, stream_version, type, type_version, occurred_at, recorded_at,
			source, actor, causation_id, correlation_id, data
			FROM main.events WHERE id NOT IN (SELECT id FROM bk.events) ORDER BY seq`)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var r db.Event
			if err := rows.Scan(&r.Seq, &r.ID, &r.Stream, &r.StreamVersion, &r.Type, &r.TypeVersion, &r.OccurredAt,
				&r.RecordedAt, &r.Source, &r.Actor, &r.CausationID, &r.CorrelationID, &r.Data); err != nil {
				return n, err
			}
			env, err := store.EnvelopeFromDB(r)
			if err != nil {
				return n, err
			}
			if err := w.Encode(env); err != nil {
				return n, err
			}
			n++
		}
		return n, rows.Err()
	}); err != nil {
		return ex, fmt.Errorf("update: export events: %w", err)
	}

	if ex.Blobs, err = writeJSONL(ex.BlobsPath, func(w *json.Encoder) (int, error) {
		rows, err := conn.QueryContext(ctx, `SELECT id, kind, bytes, created_at FROM main.blobs WHERE id NOT IN (SELECT id FROM bk.blobs) ORDER BY id`)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var b BlobLine
			if err := rows.Scan(&b.ID, &b.Kind, &b.Bytes, &b.CreatedAt); err != nil {
				return n, err
			}
			if err := w.Encode(b); err != nil {
				return n, err
			}
			n++
		}
		return n, rows.Err()
	}); err != nil {
		return ex, fmt.Errorf("update: export blobs: %w", err)
	}

	if ex.Purged, err = writeJSONL(ex.PurgedPath, func(w *json.Encoder) (int, error) {
		rows, err := conn.QueryContext(ctx, `SELECT id FROM bk.blobs WHERE id NOT IN (SELECT id FROM main.blobs) ORDER BY id`)
		if err != nil {
			return 0, err
		}
		defer rows.Close()
		n := 0
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return n, err
			}
			if err := w.Encode(id); err != nil {
				return n, err
			}
			n++
		}
		return n, rows.Err()
	}); err != nil {
		return ex, fmt.Errorf("update: export purged blob ids: %w", err)
	}
	return ex, nil
}

func writeJSONL(path string, fill func(*json.Encoder) (int, error)) (int, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriter(f)
	n, err := fill(json.NewEncoder(bw))
	if err == nil {
		err = bw.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}

// Reappend applies an export to the database at dbPath in one transaction:
// the blobs, the events (original order and ids, each with the next version
// of its stream and a new seq; ids already present are skipped), then the
// deletion of the purged blob ids. extra drafts (for example the rollback's
// system.updated, with a fixed id) are appended last, also skipped if their
// id exists. Running it twice changes nothing. It returns how many export
// events were appended.
func Reappend(ctx context.Context, dbPath string, ex *Export, extra ...events.Draft) (int, error) {
	d, err := openDB(ctx, dbPath)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	q := db.New(tx)

	n := 0
	if ex != nil {
		if err := readJSONL(ex.BlobsPath, func(dec *json.Decoder) error {
			var b BlobLine
			if err := dec.Decode(&b); err != nil {
				return err
			}
			if _, err := q.GetBlob(ctx, b.ID); err == nil {
				return nil
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			return q.PutBlob(ctx, db.PutBlobParams{ID: b.ID, Kind: b.Kind, Bytes: b.Bytes, CreatedAt: b.CreatedAt})
		}); err != nil {
			return 0, fmt.Errorf("update: re-append blobs: %w", err)
		}
		if err := readJSONL(ex.EventsPath, func(dec *json.Decoder) error {
			var e events.Envelope
			if err := dec.Decode(&e); err != nil {
				return err
			}
			added, err := insertOnce(ctx, q, e)
			if added {
				n++
			}
			return err
		}); err != nil {
			return 0, fmt.Errorf("update: re-append events: %w", err)
		}
		if err := readJSONL(ex.PurgedPath, func(dec *json.Decoder) error {
			var id string
			if err := dec.Decode(&id); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE id = ?`, id)
			return err
		}); err != nil {
			return 0, fmt.Errorf("update: re-apply blob purges: %w", err)
		}
	}
	for _, dr := range extra {
		now := time.Now().UTC()
		if dr.OccurredAt.IsZero() {
			dr.OccurredAt = now
		}
		e := events.Envelope{
			ID: dr.ID, Stream: dr.Stream, Type: dr.Type, TypeVersion: dr.TypeVersion,
			OccurredAt: dr.OccurredAt, RecordedAt: now, Source: dr.Source, Actor: dr.Actor,
			CausationID: dr.CausationID, CorrelationID: dr.CorrelationID, Data: dr.Data,
		}
		if _, err := insertOnce(ctx, q, e); err != nil {
			return 0, fmt.Errorf("update: append %s: %w", dr.Type, err)
		}
	}
	return n, tx.Commit()
}

// insertOnce inserts e with the next version of its stream unless its id
// exists.
func insertOnce(ctx context.Context, q *db.Queries, e events.Envelope) (bool, error) {
	if _, err := q.GetEventByID(ctx, e.ID); err == nil {
		return false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	v, err := q.StreamVersion(ctx, e.Stream)
	if err != nil {
		return false, err
	}
	e.StreamVersion = v + 1
	if _, err := q.InsertEvent(ctx, store.InsertParams(e)); err != nil {
		return false, fmt.Errorf("event %s: %w", e.ID, err)
	}
	return true, nil
}

func readJSONL(path string, each func(*json.Decoder) error) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	for dec.More() {
		if err := each(dec); err != nil {
			return err
		}
	}
	return nil
}

// --- backups and the downgrade guard ---

// preMigrateRe matches store.Open's pre-migrate backups, including the
// "-2", "-3" suffixes it adds when the name is taken.
var preMigrateRe = regexp.MustCompile(`^pre-migrate-(\d+)-(\d+)(?:-\d+)?\.db$`)

// PreMigrateBackup is a backups/pre-migrate-<from>-<to>[-n].db file
// (PLAN.md §5.5).
type PreMigrateBackup struct {
	Path     string
	From, To int64
	ModTime  time.Time
}

// PreMigrateBackups lists the pre-migrate backups in dir, newest first.
func PreMigrateBackups(dir string) ([]PreMigrateBackup, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []PreMigrateBackup
	for _, e := range ents {
		m := preMigrateRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		from, _ := strconv.ParseInt(m[1], 10, 64)
		to, _ := strconv.ParseInt(m[2], 10, 64)
		out = append(out, PreMigrateBackup{Path: filepath.Join(dir, e.Name()), From: from, To: to, ModTime: info.ModTime()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.After(out[j].ModTime) })
	return out, nil
}

// SchemaTooNewError is the downgrade guard's refusal (PLAN.md §12.3 step
// 5): a database (or a backup) was migrated by a newer binary. It matches
// store.ErrSchemaNewer with errors.Is, like store.Open's
// *store.SchemaNewerError.
type SchemaTooNewError struct {
	DB, Binary int64
	// Backup is the newest pre-migrate backup taken from the binary's
	// schema (pre-migrate-<Binary>-*.db), or "" if there is none. The
	// recovery is a database-only rollback ([RollbackOptions.DBOnly]).
	Backup string
}

// Error describes the version gap and, when there is one, the backup to
// restore.
func (e *SchemaTooNewError) Error() string {
	msg := fmt.Sprintf("update: the database schema (version %d) is newer than this binary supports (version %d)", e.DB, e.Binary)
	if e.Backup != "" {
		msg += fmt.Sprintf("; restore %s with `tally update rollback --db-only --backup %s` (newer events are kept)", filepath.Base(e.Backup), e.Backup)
	}
	return msg
}

// Is makes errors.Is(err, store.ErrSchemaNewer) true.
func (e *SchemaTooNewError) Is(target error) bool { return target == store.ErrSchemaNewer }

// schemaVersion returns the goose version recorded in the database opened
// with dsn, and the highest version in fsys.
func schemaVersion(ctx context.Context, dsn string, fsys fs.FS) (dbVersion, binary int64, err error) {
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return 0, 0, err
	}
	defer d.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, d, fsys)
	if err != nil {
		return 0, 0, fmt.Errorf("update: migrations: %w", err)
	}
	if src := p.ListSources(); len(src) > 0 {
		binary = src[len(src)-1].Version
	}
	dbVersion, err = p.GetDBVersion(ctx)
	if err != nil {
		return 0, binary, fmt.Errorf("update: schema version: %w", err)
	}
	return dbVersion, binary, nil
}

// SchemaVersions returns the goose version of the database at dbPath and
// the highest version in migrations. A missing database is version 0.
func SchemaVersions(ctx context.Context, dbPath string, migrations fs.FS) (dbVersion, binary int64, err error) {
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		_, binary, err := schemaVersion(ctx, "file::memory:", migrations)
		if err != nil && binary == 0 {
			return 0, 0, err
		}
		return 0, binary, nil
	}
	return schemaVersion(ctx, store.DSN(dbPath), migrations)
}

// dbSchemaVersion returns the schema version of the database at path (0
// when there is none yet).
func dbSchemaVersion(ctx context.Context, path string) (int64, error) {
	v, _, err := SchemaVersions(ctx, path, migrations.FS)
	return v, err
}

// CheckSchema is the downgrade guard (PLAN.md §12.3 step 5). The daemon runs
// it before opening the store; on a [*SchemaTooNewError] it logs the error
// (which names the recovery) and exits 0, so the service manager does not
// restart it in a loop, and `tally doctor` reports it.
func CheckSchema(ctx context.Context, dbPath, backupsDir string, migrations fs.FS) error {
	dbv, bin, err := SchemaVersions(ctx, dbPath, migrations)
	if err != nil {
		return err
	}
	if dbv <= bin {
		return nil
	}
	e := &SchemaTooNewError{DB: dbv, Binary: bin}
	bks, err := PreMigrateBackups(backupsDir)
	if err != nil {
		return err
	}
	for _, b := range bks {
		if b.From == bin {
			e.Backup = b.Path
			break
		}
	}
	return e
}

// checkBackupSchema refuses a backup that this binary cannot run on.
func checkBackupSchema(ctx context.Context, backup string) error {
	v, bin, err := schemaVersion(ctx, backupURI(backup), migrations.FS)
	if err != nil {
		return fmt.Errorf("update: backup %s: %w", backup, err)
	}
	if v > bin {
		return &SchemaTooNewError{DB: v, Binary: bin}
	}
	return nil
}

// dbReadable reports whether the database at path opens and its events
// table can be read.
func dbReadable(ctx context.Context, path string) bool {
	if _, err := os.Stat(path); err != nil {
		return false // do not let sql.Open create an empty file
	}
	d, err := openDB(ctx, path)
	if err != nil {
		return false
	}
	defer d.Close()
	_, err = db.New(d).MaxSeq(ctx)
	return err == nil
}

// moveDBAside moves dbPath and its -wal/-shm files to failed. It is
// idempotent: the main file goes first, so once failed exists the move has
// started, and leftovers are moved on a rerun.
func moveDBAside(dbPath, failed string) error {
	if err := os.MkdirAll(filepath.Dir(failed), 0o700); err != nil {
		return err
	}
	if !exists(failed) && exists(dbPath) {
		if err := retry(func() error { return os.Rename(dbPath, failed) }); err != nil {
			return fmt.Errorf("update: move current database aside: %w", err)
		}
	}
	if !exists(failed) {
		return nil // there was no database
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if exists(dbPath+suf) && !exists(failed+suf) {
			if err := retry(func() error { return os.Rename(dbPath+suf, failed+suf) }); err != nil {
				return fmt.Errorf("update: move current database aside: %w", err)
			}
		}
	}
	return nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// stamp formats a time for file names.
func stamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

// copyFile copies src to dst through a temp file and a rename, so dst is
// either absent, the old file, or the whole copy.
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".restore-tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return retry(func() error { return os.Rename(tmp, dst) })
}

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

	"github.com/oklog/ulid/v2"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"tally/internal/events"
	"tally/internal/store"
	"tally/internal/store/db"
)

// This file works on the database at the level of the core tables of
// contract C3 (events, blobs) with the generated core queries. It runs while
// no daemon has the database open, possibly under a binary whose
// projections do not match the schema, so it never runs projectors:
// re-appended events get new seqs above every projection checkpoint, and the
// projection framework catches them up at the next daemon start (projectors
// skip unknown types, PLAN.md §5.2).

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

// maxSeqOf returns MAX(seq) of the database file at path.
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

// Export is the result of [ExportNewer].
type Export struct {
	// EventsPath is the JSON-lines file of events.Envelope values.
	EventsPath string
	// BlobsPath holds the blobs the backup does not have ([BlobLine] lines).
	BlobsPath string
	Events    int
	Blobs     int
	// AfterSeq is the backup's maximum seq; every exported event is newer.
	AfterSeq int64
}

// ExportNewer writes every event of the database at dbPath with seq greater
// than the maximum seq of the backup at backupPath to outPath (JSON lines of
// events.Envelope, PLAN.md §12.3 step 4.1), and every blob the backup lacks
// to outPath's ".blobs.jsonl" sibling, so no prompt text is lost either.
func ExportNewer(ctx context.Context, dbPath, backupPath, outPath string) (Export, error) {
	ex := Export{EventsPath: outPath, BlobsPath: strings.TrimSuffix(outPath, ".jsonl") + ".blobs.jsonl"}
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

	if ex.Events, err = writeJSONL(outPath, func(w *json.Encoder) (int, error) {
		q := db.New(cur)
		n, last := 0, after
		for {
			rows, err := q.ReadAfterSeq(ctx, db.ReadAfterSeqParams{AfterSeq: last, MaxRows: 1000})
			if err != nil {
				return n, err
			}
			for _, r := range rows {
				env, err := envelopeOf(r)
				if err != nil {
					return n, err
				}
				if err := w.Encode(env); err != nil {
					return n, err
				}
				n, last = n+1, r.Seq
			}
			if len(rows) < 1000 {
				return n, nil
			}
		}
	}); err != nil {
		return ex, fmt.Errorf("update: export events: %w", err)
	}

	if ex.Blobs, err = writeJSONL(ex.BlobsPath, func(w *json.Encoder) (int, error) {
		conn, err := cur.Conn(ctx)
		if err != nil {
			return 0, err
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, `ATTACH DATABASE ? AS bk`, backupURI(backupPath)); err != nil {
			return 0, err
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), `DETACH DATABASE bk`)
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

func envelopeOf(r db.Event) (events.Envelope, error) {
	occ, err := time.Parse(time.RFC3339Nano, r.OccurredAt)
	if err != nil {
		return events.Envelope{}, fmt.Errorf("event %s occurred_at: %w", r.ID, err)
	}
	rec, err := time.Parse(time.RFC3339Nano, r.RecordedAt)
	if err != nil {
		return events.Envelope{}, fmt.Errorf("event %s recorded_at: %w", r.ID, err)
	}
	return events.Envelope{
		Seq: r.Seq, ID: r.ID, Stream: r.Stream, StreamVersion: r.StreamVersion,
		Type: r.Type, TypeVersion: int(r.TypeVersion), OccurredAt: occ.UTC(), RecordedAt: rec.UTC(),
		Source: events.Source(r.Source), Actor: events.Actor(r.Actor.String),
		CausationID: r.CausationID.String, CorrelationID: r.CorrelationID.String,
		Data: json.RawMessage(r.Data),
	}, nil
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// Reappend appends the events of an export (and its blobs) to the database
// at dbPath, in their original order and with their original ids: an id
// that is already present is skipped, so re-running it is harmless. Each
// event gets the next version of its stream and a new seq. It returns the
// number of events appended.
func Reappend(ctx context.Context, dbPath string, ex Export) (int, error) {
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

	n := 0
	if err := readJSONL(ex.EventsPath, func(dec *json.Decoder) error {
		var e events.Envelope
		if err := dec.Decode(&e); err != nil {
			return err
		}
		if _, err := q.GetEventByID(ctx, e.ID); err == nil {
			return nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		v, err := q.StreamVersion(ctx, e.Stream)
		if err != nil {
			return err
		}
		if _, err := q.InsertEvent(ctx, db.InsertEventParams{
			ID: e.ID, Stream: e.Stream, StreamVersion: v + 1, Type: e.Type, TypeVersion: int64(e.TypeVersion),
			OccurredAt: e.OccurredAt.UTC().Format(store.TimeLayout), RecordedAt: e.RecordedAt.UTC().Format(store.TimeLayout),
			Source: string(e.Source), Actor: nullStr(string(e.Actor)),
			CausationID: nullStr(e.CausationID), CorrelationID: nullStr(e.CorrelationID), Data: string(e.Data),
		}); err != nil {
			return fmt.Errorf("event %s: %w", e.ID, err)
		}
		n++
		return nil
	}); err != nil {
		return 0, fmt.Errorf("update: re-append events: %w", err)
	}
	return n, tx.Commit()
}

func readJSONL(path string, each func(*json.Decoder) error) error {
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

// appendSystemUpdated appends system.updated to the database at dbPath.
func appendSystemUpdated(ctx context.Context, dbPath string, ev events.SystemUpdatedV1, actor events.Actor, now time.Time) error {
	d, err := openDB(ctx, dbPath)
	if err != nil {
		return err
	}
	defer d.Close()
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	q := db.New(tx)
	v, err := q.StreamVersion(ctx, events.SystemStream)
	if err != nil {
		return err
	}
	ts := now.UTC().Format(store.TimeLayout)
	if _, err := q.InsertEvent(ctx, db.InsertEventParams{
		ID: ulid.Make().String(), Stream: events.SystemStream, StreamVersion: v + 1,
		Type: events.TypeSystemUpdated, TypeVersion: 1, OccurredAt: ts, RecordedAt: ts,
		Source: string(events.SourceSystem), Actor: nullStr(string(actor)), Data: string(data),
	}); err != nil {
		return err
	}
	return tx.Commit()
}

// --- backups and the downgrade guard ---

var preMigrateRe = regexp.MustCompile(`^pre-migrate-(\d+)-(\d+)\.db$`)

// PreMigrateBackup is a backups/pre-migrate-<from>-<to>.db file (PLAN.md §5.5).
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
// 5): the database was migrated by a newer binary.
type SchemaTooNewError struct {
	DB, Binary int64
	// Backup is the newest pre-migrate backup taken from this binary's
	// schema (pre-migrate-<Binary>-*.db), or "" if there is none. Offer
	// [RestoreBackup] with it.
	Backup string
}

func (e *SchemaTooNewError) Error() string {
	msg := fmt.Sprintf("update: the database schema (version %d) is newer than this binary supports (version %d)", e.DB, e.Binary)
	if e.Backup != "" {
		msg += fmt.Sprintf("; restore %s with `tally update rollback --db-only --backup %s` (newer events are kept)", filepath.Base(e.Backup), e.Backup)
	}
	return msg
}

// SchemaVersions returns the goose version of the database at dbPath and
// the highest version in migrations. A missing database is version 0.
func SchemaVersions(ctx context.Context, dbPath string, migrations fs.FS) (dbVersion, binary int64, err error) {
	d, err := sql.Open("sqlite", store.DSN(dbPath))
	if err != nil {
		return 0, 0, err
	}
	defer d.Close()
	p, err := goose.NewProvider(goose.DialectSQLite3, d, migrations)
	if err != nil {
		return 0, 0, fmt.Errorf("update: migrations: %w", err)
	}
	if src := p.ListSources(); len(src) > 0 {
		binary = src[len(src)-1].Version
	}
	if _, err := os.Stat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return 0, binary, nil
	}
	dbVersion, err = p.GetDBVersion(ctx)
	if err != nil {
		return 0, binary, fmt.Errorf("update: schema version: %w", err)
	}
	return dbVersion, binary, nil
}

// CheckSchema is the downgrade guard (PLAN.md §12.3 step 5). The daemon runs
// it before migrating and refuses to start on a [*SchemaTooNewError].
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

// RestoreResult reports a database restore.
type RestoreResult struct {
	Backup string
	// Export is what was saved from the replaced database.
	Export Export
	// Reappended is how many exported events were appended to the restored
	// database (events already present are skipped).
	Reappended int
	// FailedDB is where the replaced database was moved.
	FailedDB string
}

// RestoreBackup replaces the database at dbPath with backup without losing
// data (PLAN.md §12.3 step 4): it exports the events (and blobs) the backup
// does not have to backups/rollback-<ts>.jsonl, moves the current database
// to backups/failed-<ts>.db, copies the backup into place and re-appends the
// export. No process may have the database open. A missing current database
// is simply replaced.
func RestoreBackup(ctx context.Context, dbPath, backup, backupsDir string, now time.Time) (RestoreResult, error) {
	if _, err := os.Stat(backup); err != nil {
		return RestoreResult{Backup: backup}, fmt.Errorf("update: backup: %w", err)
	}
	// Step 4.1 applies "if the current DB opens": a database that cannot
	// be read is only moved aside (kept as failed-<ts>.db). Once it opens,
	// any export error aborts the restore, so nothing is lost.
	var ex *Export
	if dbReadable(ctx, dbPath) {
		e, err := ExportNewer(ctx, dbPath, backup, filepath.Join(backupsDir, "rollback-"+stamp(now)+".jsonl"))
		if err != nil {
			return RestoreResult{Backup: backup}, err
		}
		ex = &e
	}
	return restoreDB(ctx, dbPath, backup, backupsDir, ex, now)
}

// restoreDB moves the database at dbPath (if any) to
// backups/failed-<ts>.db, copies backup into place and re-appends ex.
func restoreDB(ctx context.Context, dbPath, backup, backupsDir string, ex *Export, now time.Time) (RestoreResult, error) {
	res := RestoreResult{Backup: backup}
	if ex != nil {
		res.Export = *ex
	}
	if _, err := os.Stat(dbPath); err == nil {
		res.FailedDB = filepath.Join(backupsDir, "failed-"+stamp(now)+".db")
		if err := os.MkdirAll(backupsDir, 0o700); err != nil {
			return res, err
		}
		for _, suf := range []string{"", "-wal", "-shm"} {
			if err := os.Rename(dbPath+suf, res.FailedDB+suf); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return res, fmt.Errorf("update: move current database aside: %w", err)
			}
		}
	}
	if err := copyFile(backup, dbPath); err != nil {
		return res, fmt.Errorf("update: restore %s: %w", backup, err)
	}
	if ex != nil {
		n, err := Reappend(ctx, dbPath, *ex)
		res.Reappended = n
		if err != nil {
			return res, err
		}
	}
	return res, nil
}

// stamp formats a time for file names.
func stamp(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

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

// copyFile copies src to dst through a temp file and a rename.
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

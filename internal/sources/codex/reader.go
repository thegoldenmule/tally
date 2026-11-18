package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/hook"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/sources/repoidentity"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// ServiceName is the reader's app.Service name.
const ServiceName = "codex-sessions"

// Defaults for [Options].
const (
	// DefaultInterval is how often the whole tree is rescanned. Unchanged
	// files cost one stat each.
	DefaultInterval = 2 * time.Minute
	// DefaultDebounce is how long a watched file must be quiet before it
	// is read: Codex appends a turn's lines in bursts.
	DefaultDebounce = time.Second
	// batchSize is the number of lines per store command.
	batchSize = 256
	// gitInfoTimeout bounds one repo-details lookup for repo.discovered.
	gitInfoTimeout = 5 * time.Second
)

// Options configures a [Reader].
type Options struct {
	// Store receives the events and blobs (one store.Command per batch).
	// Required.
	Store store.Store
	// Read is a read handle (the read pool) for codex_offsets. Required.
	Read db.DBTX
	// Write is the writer connection for codex_offsets, which is
	// bookkeeping, not event-derived (like backfill_offsets). Required.
	Write db.DBTX
	// Enabled reports the codex.enabled setting; while false the reader
	// does nothing. Nil means enabled.
	Enabled func(ctx context.Context) bool
	// Home returns the Codex home to read (see [DefaultHome]). Nil means
	// DefaultHome("").
	Home func(ctx context.Context) string
	// RetentionDays returns prompt_retention_days: 0 stores no text, a
	// negative value keeps it forever, n stores text only for lines from
	// the last n days (docs/CODEX-PLAN.md §3.3). Nil means forever.
	RetentionDays func(ctx context.Context) int
	// GitInfo looks up remote URL and user email for repo.discovered
	// (default [claude.DefaultGitInfo]).
	GitInfo claude.GitInfoFunc
	// FindGit finds the repository of a cwd (default [hook.FindGit]).
	FindGit func(cwd string) *spool.Git
	// Interval between full rescans (default [DefaultInterval]).
	Interval time.Duration
	// Debounce per watched file (default [DefaultDebounce]).
	Debounce time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Logger (default slog.Default()). Session content is never logged.
	Logger *slog.Logger
}

// Stats is what the reader did since start, for status, doctor and the
// Settings → Integrations (docs/CODEX-PLAN.md §3.6). No field holds content.
type Stats struct {
	// Enabled is codex.enabled at the last pass.
	Enabled bool `json:"enabled"`
	// Home is the Codex home of the last pass; HomeFound whether it holds
	// a sessions/ or archived_sessions/ directory.
	Home      string `json:"home"`
	HomeFound bool   `json:"home_found"`
	// Passes is the number of completed full scans.
	Passes int `json:"passes"`
	// Files is the number of session files the last full scan found.
	Files int `json:"files"`
	// FilesRead counts files read because they were new or changed.
	FilesRead int `json:"files_read"`
	// Threads is the number of session files with bookkeeping
	// (codex_offsets rows), one per thread.
	Threads int64 `json:"threads"`
	// Lines counts lines read past the stored cursor.
	Lines int64 `json:"lines"`
	// Events counts codex.rollout_seen events appended (new ids only).
	Events int `json:"events"`
	// Blobs counts text blobs stored; Repos repo.discovered events.
	Blobs int `json:"blobs"`
	Repos int `json:"repos"`
	// Unknown counts lines of a type the reader does not know; Malformed
	// lines that are not JSON; Prefix helper-thread lines skipped as the
	// replayed parent prefix.
	Unknown   int64 `json:"unknown"`
	Malformed int64 `json:"malformed"`
	Prefix    int64 `json:"prefix"`
	// Rewritten counts files read again from the start because they got
	// shorter or their start changed; Duplicates files skipped because
	// another copy of the same thread is current.
	Rewritten  int `json:"rewritten"`
	Duplicates int `json:"duplicates"`
	// Skipped counts files whose read panicked; their unread content was
	// skipped.
	Skipped int `json:"skipped"`
	// Errors counts files that could not be read or committed; LastError
	// is the last one (file name and error, no content).
	Errors    int    `json:"errors"`
	LastError string `json:"last_error,omitempty"`
	// LastPass is when the last full scan finished.
	LastPass *time.Time `json:"last_pass,omitempty"`
	// LastActivity is the newest event time seen in a session file.
	LastActivity *time.Time `json:"last_activity,omitempty"`
	// NewestCLIVersion is the highest session_meta.cli_version seen.
	NewestCLIVersion string `json:"newest_cli_version,omitempty"`
}

// Reader is the Codex session-file reader [app.Service] (docs/CODEX-PLAN.md
// §3.1): it reads <codex home>/sessions and archived_sessions, plain and
// .zst, from where it left off, and appends codex.rollout_seen events (with
// their text in blobs) and repo.discovered for new repositories.
type Reader struct {
	opts Options

	passMu sync.Mutex // one read at a time (pass or watched file)
	// cache is the parse state of plain files at their stored offset, so a
	// live append is read without replaying the file (passMu).
	cache map[string]cachedState
	// known are repo ids with a repo.discovered (passMu).
	known map[string]bool
	// seeded is set once the stats were seeded from the log (passMu).
	seeded bool
	// primed is the home whose first full pass completed (passMu): that
	// pass imports the history; a file first seen after it was written
	// while the reader watched, so its lines are live.
	primed string
	// failed are files whose content could not be read, by path, with the
	// size and mtime they had then (passMu): they are read again only once
	// either changes.
	failed map[string]failedFile

	mu    sync.Mutex
	stats Stats

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// failedFile is the size and mtime of a file that failed to read.
type failedFile struct {
	Size  int64
	MTime time.Time
}

// storeError marks a failure to write the store, which the next pass
// retries; any other error of a file is about its content.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// cachedState is a plain file's parse state at a byte offset.
type cachedState struct {
	Path  string
	State fileState
}

var _ app.Service = (*Reader)(nil)

// New returns a reader; call Start to run it, or Pass directly.
func New(opts Options) *Reader {
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Debounce <= 0 {
		opts.Debounce = DefaultDebounce
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.GitInfo == nil {
		opts.GitInfo = claude.DefaultGitInfo
	}
	if opts.FindGit == nil {
		opts.FindGit = hook.FindGit
	}
	return &Reader{opts: opts, cache: map[string]cachedState{}, known: map[string]bool{}, failed: map[string]failedFile{}}
}

// Name implements [app.Service].
func (r *Reader) Name() string { return ServiceName }

// Start implements [app.Service]: a first pass runs at once, in the
// background, then a rescan every Interval, and fsnotify on today's and
// yesterday's session folders.
func (r *Reader) Start(ctx context.Context) error {
	r.runMu.Lock()
	defer r.runMu.Unlock()
	if r.cancel != nil {
		return errors.New("codex: reader already started")
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.cancel, r.done = cancel, make(chan struct{})
	go r.run(runCtx, r.done)
	return nil
}

// Stop implements [app.Service].
func (r *Reader) Stop(ctx context.Context) error {
	r.runMu.Lock()
	cancel, done := r.cancel, r.done
	r.cancel = nil
	r.runMu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Totals returns the counters since start.
func (r *Reader) Totals() Stats {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stats
}

func (r *Reader) enabled(ctx context.Context) bool {
	return r.opts.Enabled == nil || r.opts.Enabled(ctx)
}

func (r *Reader) home(ctx context.Context) string {
	if r.opts.Home == nil {
		return DefaultHome("")
	}
	return r.opts.Home(ctx)
}

// watcher keeps fsnotify on the recent session folders of one home.
type watcher struct {
	w       *fsnotify.Watcher
	home    string
	watched map[string]bool
}

// syncWatches watches the folders [watchDirs] names that exist under home,
// and drops the others; the fsnotify watcher is created on first use. The
// caller closes the watcher first when the home changed.
func (r *Reader) syncWatches(wt *watcher, home string) {
	if wt.w == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			r.opts.Logger.Warn("codex: fsnotify unavailable; rescanning only", "err", err)
			return
		}
		wt.w, wt.watched = w, map[string]bool{}
	}
	want := map[string]bool{}
	for _, d := range watchDirs(home, r.opts.Now()) {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			want[d] = true
		}
	}
	wt.home = home
	for d := range wt.watched {
		if !want[d] {
			_ = wt.w.Remove(d)
			delete(wt.watched, d)
		}
	}
	for d := range want {
		if !wt.watched[d] && wt.w.Add(d) == nil {
			wt.watched[d] = true
		}
	}
}

func (wt *watcher) close() {
	if wt.w != nil {
		_ = wt.w.Close()
	}
	*wt = watcher{}
}

func (r *Reader) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	var wt watcher
	defer wt.close()
	rescan := time.NewTimer(0)
	defer rescan.Stop()
	debounce := time.NewTimer(time.Hour)
	debounce.Stop()
	defer debounce.Stop()
	pending := map[string]time.Time{} // path → read after
	schedule := func() {
		var next time.Time
		for _, t := range pending {
			if next.IsZero() || t.Before(next) {
				next = t
			}
		}
		if !next.IsZero() {
			debounce.Reset(max(next.Sub(r.opts.Now()), 0))
		}
	}
	for {
		var evs <-chan fsnotify.Event
		var errs <-chan error
		if wt.w != nil {
			evs, errs = wt.w.Events, wt.w.Errors
		}
		select {
		case <-ctx.Done():
			return
		case <-rescan.C:
			if !r.enabled(ctx) {
				wt.close()
				clear(pending)
				// Files written while reading is off are history when it is back on.
				r.passMu.Lock()
				r.primed = ""
				r.passMu.Unlock()
				r.mu.Lock()
				r.stats.Enabled = false
				r.mu.Unlock()
			} else {
				home := r.home(ctx)
				if wt.home != "" && wt.home != home {
					wt.close()
				}
				r.syncWatches(&wt, home)
				// A panic outside a file (listing the tree) is recovered;
				// the loop goes on at the next interval.
				err := safego.DoErr(r.opts.Logger, ServiceName, func() error { _, err := r.Pass(ctx); return err })
				if err != nil && ctx.Err() == nil {
					r.opts.Logger.Warn("codex: pass", "err", err)
				}
			}
			rescan.Reset(r.opts.Interval)
		case ev, ok := <-evs:
			if !ok {
				wt.w = nil
				continue
			}
			if ev.Has(fsnotify.Create) {
				if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() {
					// A new day folder: watch it, and read what was written
					// into it before the watch was added.
					r.syncWatches(&wt, wt.home)
					if ents, err := os.ReadDir(ev.Name); err == nil {
						for _, e := range ents {
							if _, _, ok := parseFileName(e.Name()); ok && e.Type().IsRegular() {
								pending[filepath.Join(ev.Name, e.Name())] = r.opts.Now().Add(r.opts.Debounce)
							}
						}
						schedule()
					}
					continue
				}
			}
			if !ev.Has(fsnotify.Create) && !ev.Has(fsnotify.Write) && !ev.Has(fsnotify.Rename) {
				continue
			}
			if _, _, ok := parseFileName(filepath.Base(ev.Name)); ok {
				pending[ev.Name] = r.opts.Now().Add(r.opts.Debounce)
				schedule()
			}
		case err, ok := <-errs:
			if !ok {
				wt.w = nil
				continue
			}
			r.opts.Logger.Warn("codex: fsnotify", "err", err)
		case <-debounce.C:
			now := r.opts.Now()
			var due []string
			for p, t := range pending {
				if !t.After(now) {
					due = append(due, p)
					delete(pending, p)
				}
			}
			slices.Sort(due)
			if len(due) > 0 && r.enabled(ctx) {
				err := safego.DoErr(r.opts.Logger, ServiceName, func() error { return r.ReadFiles(ctx, due) })
				if err != nil && ctx.Err() == nil {
					r.opts.Logger.Warn("codex: read", "err", err)
				}
			}
			schedule()
		}
	}
}

// passStats are one run's counters, added to the totals at its end.
type passStats struct {
	Stats
	activity time.Time
	version  string
	// live is set when files without bookkeeping are new since the
	// reader's first full pass, not history.
	live bool
}

// Pass scans the whole tree of the Codex home once and reads every new or
// changed session file. It does nothing (and reports Enabled false) while
// codex.enabled is off.
func (r *Reader) Pass(ctx context.Context) (Stats, error) {
	r.passMu.Lock()
	defer r.passMu.Unlock()
	var ps passStats
	ps.Enabled = r.enabled(ctx)
	if !ps.Enabled {
		r.primed = "" // files written meanwhile are history when it is back on
		r.mu.Lock()
		r.stats.Enabled = false
		r.mu.Unlock()
		return ps.Stats, nil
	}
	r.seed(ctx)
	ps.Home = r.home(ctx)
	ps.live = r.primed == ps.Home
	roots := Roots(ps.Home)
	for _, root := range roots {
		if fi, err := os.Stat(root); err == nil && fi.IsDir() {
			ps.HomeFound = true
		}
	}
	rows, err := db.New(r.opts.Read).ListCodexOffsets(ctx)
	if err != nil {
		return ps.Stats, err
	}
	offsets := make(map[string]db.CodexOffset, len(rows))
	for _, row := range rows {
		offsets[row.ThreadID] = row
	}
	files := listFiles(roots)
	ps.Files = len(files)
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		listed[f.Path] = true
	}
	maps.DeleteFunc(r.failed, func(p string, _ failedFile) bool { return !listed[p] })
	memo := map[string]*spool.Git{}
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			r.finish(ctx, &ps, false)
			return ps.Stats, err
		}
		r.readOne(ctx, f, offsets, memo, &ps)
	}
	r.primed = ps.Home
	r.finish(ctx, &ps, true)
	return ps.Stats, nil
}

// ReadFiles reads the given session files (the watcher's debounced paths).
// Paths that are gone or not session files are skipped.
func (r *Reader) ReadFiles(ctx context.Context, paths []string) error {
	r.passMu.Lock()
	defer r.passMu.Unlock()
	var ps passStats
	ps.Enabled = true
	ps.live = r.primed != ""
	r.seed(ctx)
	memo := map[string]*spool.Git{}
	q := db.New(r.opts.Read)
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			r.finish(ctx, &ps, false)
			return err
		}
		f, ok := statFile(p)
		if !ok {
			continue
		}
		offsets := map[string]db.CodexOffset{}
		row, err := q.GetCodexOffset(ctx, f.Key.ID())
		switch {
		case err == nil:
			offsets[row.ThreadID] = row
		case !errors.Is(err, sql.ErrNoRows):
			r.finish(ctx, &ps, false)
			return err
		}
		r.readOne(ctx, f, offsets, memo, &ps)
	}
	r.finish(ctx, &ps, false)
	return nil
}

// readOne reads f with panics recovered and errors counted. A file whose
// content failed to read is skipped until its size or mtime changes.
func (r *Reader) readOne(ctx context.Context, f sessionFile, offsets map[string]db.CodexOffset, memo map[string]*spool.Git, ps *passStats) {
	if ff, ok := r.failed[f.Path]; ok && ff.Size == f.Size && ff.MTime.Equal(f.MTime) {
		return
	}
	delete(r.failed, f.Path)
	err := safego.DoErr(r.opts.Logger, ServiceName, func() error { return r.file(ctx, f, offsets, memo, ps) })
	if safego.IsPanic(err) {
		// The same bytes would panic again on every pass: skip what is
		// unread so far; lines appended later are read.
		ps.Skipped++
		if serr := r.skipFile(ctx, f); serr != nil {
			err = errors.Join(err, serr)
		}
	}
	if err != nil && ctx.Err() == nil {
		if rememberFailure(err) {
			r.failed[f.Path] = failedFile{Size: f.Size, MTime: f.MTime}
		}
		ps.Errors++
		ps.LastError = fmt.Sprintf("%s: %v", filepath.Base(f.Path), err)
		r.opts.Logger.Warn("codex: session file", "file", filepath.Base(f.Path), "err", err)
	}
}

// rememberFailure reports whether err is about the file's content (a bad
// .zst frame, a window over the limit), which the same bytes would hit
// again. Store errors, panics and file system errors (permissions, too
// many open files, I/O) may pass, so the file is retried on every pass.
func rememberFailure(err error) bool {
	return !safego.IsPanic(err) && !errors.As(err, new(storeError)) &&
		!errors.As(err, new(*fs.PathError)) && !errors.As(err, new(syscall.Errno))
}

// finish adds a run's counters to the totals; full marks a full scan.
func (r *Reader) finish(ctx context.Context, ps *passStats, full bool) {
	threads, terr := db.New(r.opts.Read).CountCodexThreads(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &r.stats
	s.Enabled = ps.Enabled
	if full {
		now := r.opts.Now().UTC()
		s.Passes++
		s.Files = ps.Files
		s.Home, s.HomeFound = ps.Home, ps.HomeFound
		s.LastPass = &now
	}
	if terr == nil {
		s.Threads, ps.Threads = threads, threads
	}
	s.FilesRead += ps.FilesRead
	s.Lines += ps.Lines
	s.Events += ps.Events
	s.Blobs += ps.Blobs
	s.Repos += ps.Repos
	s.Unknown += ps.Unknown
	s.Malformed += ps.Malformed
	s.Prefix += ps.Prefix
	s.Rewritten += ps.Rewritten
	s.Duplicates += ps.Duplicates
	s.Skipped += ps.Skipped
	s.Errors += ps.Errors
	if ps.LastError != "" {
		s.LastError = ps.LastError
	}
	r.noteLocked(ps.activity, ps.version)
}

// noteLocked raises LastActivity and NewestCLIVersion (r.mu held).
func (r *Reader) noteLocked(at time.Time, version string) {
	if !at.IsZero() && (r.stats.LastActivity == nil || at.After(*r.stats.LastActivity)) {
		t := at.UTC()
		r.stats.LastActivity = &t
	}
	if version != "" && CompareVersions(version, r.stats.NewestCLIVersion) > 0 {
		r.stats.NewestCLIVersion = version
	}
}

// seed fills LastActivity and NewestCLIVersion from the log once, so a
// restart that reads no file still reports them.
func (r *Reader) seed(ctx context.Context) {
	if r.seeded {
		return
	}
	r.seeded = true
	q := r.opts.Read
	var last sql.NullString
	_ = q.QueryRowContext(ctx, `SELECT MAX(occurred_at) FROM events WHERE type = ?`, events.TypeCodexRolloutSeen).Scan(&last)
	var at time.Time
	if last.Valid {
		at, _ = store.ParseTime(last.String)
	}
	newest := ""
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT json_extract(data, '$.cli_version') FROM events
		WHERE type = ? AND json_extract(data, '$.kind') = ?`, events.TypeCodexRolloutSeen, string(events.CodexKindSession))
	if err == nil {
		for rows.Next() {
			var v sql.NullString
			if rows.Scan(&v) == nil && v.Valid && CompareVersions(v.String, newest) > 0 {
				newest = v.String
			}
		}
		_ = rows.Close()
	}
	r.mu.Lock()
	r.noteLocked(at, newest)
	r.mu.Unlock()
}

// mtimeText is the stored form of a modification time.
func mtimeText(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// file reads one session file from its cursor (docs/CODEX-PLAN.md §3.1).
//
//   - Unchanged (same path, size and mtime, and a plain file read to its
//     end): nothing is read.
//   - Another copy of the thread is current (the stored path still exists
//     and is not older): skipped, so a .jsonl and its .jsonl.zst, or a
//     session and its archived copy, are not read in turn on every pass.
//   - A plain file at its stored path that did not shrink and whose first
//     bytes are unchanged: read from the stored byte offset.
//   - Anything else (a .zst, a renamed or moved file, a rewrite): read from
//     the start, emitting only lines whose ordinal is past last_ordinal;
//     lines without an ordinal are emitted and their deterministic ids
//     make the store skip the ones it has.
func (r *Reader) file(ctx context.Context, f sessionFile, offsets map[string]db.CodexOffset, memo map[string]*spool.Git, ps *passStats) error {
	key := f.Key.ID()
	row, known := offsets[key]
	mtime := mtimeText(f.MTime)
	if known && row.Path == f.Path && row.Size == f.Size && row.Mtime == mtime && (f.Zst || row.Offset == f.Size) {
		return nil
	}
	if known && row.Path != f.Path {
		if other, ok := statFile(row.Path); ok && !f.MTime.After(other.MTime) {
			ps.Duplicates++
			return nil
		}
	}
	fh, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer fh.Close()
	// Re-check after open: the file may have been replaced since the scan.
	if fi, err := fh.Stat(); err != nil || !fi.Mode().IsRegular() {
		return err
	}
	ps.FilesRead++
	// A file's first import is history (backfill), unless it appeared
	// after the reader's first full pass: then it is being written now.
	source := events.SourceBackfill
	if known || ps.live {
		source = events.SourceRollout
	}

	// The cursor: emit lines starting at or after fromOffset; in ordinal
	// mode, lines whose ordinal is past lastOrdinal (or that have none).
	var fromOffset int64
	ordinalMode := false
	lastOrdinal := int64(-1)
	st := newFileState(f.Key)
	var src io.Reader = fh
	switch {
	case !known:
	case !f.Zst && row.Path == f.Path:
		rewritten := f.Size < row.Offset
		if !rewritten && row.HeadHash != "" {
			h, err := headHash(fh, row.Offset)
			if err != nil {
				return err
			}
			rewritten = h != row.HeadHash
		}
		if rewritten {
			ps.Rewritten++
			ordinalMode, lastOrdinal = true, row.LastOrdinal
			delete(r.cache, key)
			break
		}
		fromOffset = row.Offset
		if c, ok := r.cache[key]; ok && c.Path == f.Path && c.State.Offset == row.Offset {
			// Resume with the cached state: no replay.
			s := c.State
			st = &s
			if _, err := fh.Seek(row.Offset, io.SeekStart); err != nil {
				return err
			}
		}
	default:
		ordinalMode, lastOrdinal = true, row.LastOrdinal
	}
	if f.Zst {
		zr, err := OpenZstd(fh)
		if err != nil {
			return err
		}
		defer zr.Close()
		src = zr
	}

	days := -1
	if r.opts.RetentionDays != nil {
		days = r.opts.RetentionDays(ctx)
	}
	catalog, err := repoidentity.Load(ctx, r.opts.Read)
	if err != nil {
		return storeError{err}
	}
	var pending []lineOut
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		err := r.commit(ctx, pending, source, days, ps)
		pending = pending[:0]
		if err != nil {
			return storeError{err}
		}
		return nil
	}
	br := bufio.NewReaderSize(src, 64<<10)
	for {
		raw, rerr := br.ReadBytes('\n')
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return rerr
		}
		complete := rerr == nil
		if !complete && (len(raw) == 0 || !f.Zst) {
			break // EOF; a plain file's unterminated last line may be mid-write
		}
		start := st.Offset
		st.Offset += int64(len(raw))
		line := bytes.TrimRight(raw, "\r\n")
		if len(bytes.TrimSpace(line)) == 0 {
			st.Lines++
			if !complete {
				break
			}
			continue
		}
		out, res := st.line(line, f.Path)
		fresh := start >= fromOffset && (!ordinalMode || out.Ordinal < 0 || out.Ordinal > lastOrdinal)
		if fresh {
			ps.Lines++
			switch res {
			case lineUnknown:
				ps.Unknown++
			case lineMalformed:
				ps.Malformed++
			case linePrefix:
				ps.Prefix++
			case lineEmitted:
				if out.Ev.At.IsZero() {
					out.Ev.At = f.MTime.UTC()
				}
				r.enrich(&out, st, memo, catalog, source != events.SourceBackfill)
				if out.Ev.At.After(ps.activity) {
					ps.activity = out.Ev.At
				}
				pending = append(pending, out)
			}
		}
		if res == lineEmitted && out.Ev.Kind == events.CodexKindSession && CompareVersions(out.Ev.CLIVersion, ps.version) > 0 {
			ps.version = out.Ev.CLIVersion
		}
		if len(pending) >= batchSize {
			if err := flush(); err != nil {
				return err
			}
		}
		if st.Lines%batchSize == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		if !complete {
			break
		}
	}
	if err := flush(); err != nil {
		return err
	}
	var head string
	if f.Zst {
		head, err = headHash(fh, f.Size)
	} else {
		head, err = headHash(fh, st.Offset)
	}
	if err != nil {
		return err
	}
	last := max(lastOrdinal, st.LastOrdinal)
	if known {
		last = max(last, row.LastOrdinal)
	}
	next := db.UpsertCodexOffsetParams{
		ThreadID: key, Path: f.Path, Offset: st.Offset, LastOrdinal: last,
		Size: f.Size, Mtime: mtime, HeadHash: head, OpenTurnID: st.Turn, ScannedAt: store.FormatTime(r.opts.Now()),
	}
	if err := db.New(r.opts.Write).UpsertCodexOffset(ctx, next); err != nil {
		return storeError{err}
	}
	// Later files of the same run see this cursor (a .jsonl and its .zst
	// found by one scan).
	offsets[key] = db.CodexOffset(next)
	if f.Zst {
		delete(r.cache, key)
	} else {
		r.cache[key] = cachedState{Path: f.Path, State: *st}
	}
	return nil
}

// skipFile stores the end of f as its cursor, so a file whose content
// panics the reader is not read again from the same place.
func (r *Reader) skipFile(ctx context.Context, f sessionFile) error {
	fh, err := os.Open(f.Path)
	if err != nil {
		return err
	}
	defer fh.Close()
	head, err := headHash(fh, f.Size)
	if err != nil {
		return err
	}
	key := f.Key.ID()
	delete(r.cache, key)
	last := int64(-1)
	if row, err := db.New(r.opts.Read).GetCodexOffset(ctx, key); err == nil {
		last = row.LastOrdinal
	}
	return db.New(r.opts.Write).UpsertCodexOffset(ctx, db.UpsertCodexOffsetParams{
		ThreadID: key, Path: f.Path, Offset: f.Size, LastOrdinal: last, Size: f.Size, Mtime: mtimeText(f.MTime),
		HeadHash: head, ScannedAt: store.FormatTime(r.opts.Now()),
	})
}

// headBytes is how much of a file's start headHash covers.
const headBytes = 4096

// headHash hashes the first min(n, headBytes) bytes of f, so a rewritten
// file that did not get shorter is still noticed.
func headHash(f *os.File, n int64) (string, error) {
	n = max(min(n, headBytes), 0)
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// enrich fills an event's repo fields from its cwd: the repository root
// from FindGit, the branch from FindGit too, except for history (live
// false) in the session's own cwd, which takes session_meta.git's. A live
// line takes the current branch: session_meta's may be days old (a
// resumed session) or changed by a checkout mid-session.
func (r *Reader) enrich(out *lineOut, st *fileState, memo map[string]*spool.Git, catalog *repoidentity.Catalog, live bool) {
	cwd := out.Ev.Cwd
	if cwd == "" {
		return
	}
	g, ok := memo[cwd]
	if !ok {
		g = r.opts.FindGit(cwd)
		memo[cwd] = g
	}
	if g == nil {
		return
	}
	out.Ev.RepoRoot, out.Ev.CommonRoot = g.RepoRoot, g.CommonRoot
	id := g.RepoID
	if id == "" {
		id = model.RepoIDForRoot(out.Ev.IdentityRoot())
	}
	out.Ev.RepoID, out.Ev.CheckoutID = catalog.IDs(g.RepoRoot, g.CommonRoot, g.ReportedRoot, id, g.CheckoutID)
	out.Ev.Branch = g.Branch
	if !live && st.SessionBranch != "" && filepath.Clean(cwd) == filepath.Clean(st.SessionCwd) {
		out.Ev.Branch = st.SessionBranch
	}
}

type repoInfo struct{ remote, email string }

// commit appends the lines' events in one store command, with their text
// blobs and a repo.discovered for each repository not seen before. Lines
// whose event id exists are skipped, blobs included.
func (r *Reader) commit(ctx context.Context, lines []lineOut, source events.Source, days int, ps *passStats) error {
	// Look up repo details outside the write transaction: it may exec git.
	infos := map[string]repoInfo{}
	for _, l := range lines {
		if l.Ev.RepoID != "" && !r.known[l.Ev.RepoID] {
			infos[l.Ev.IdentityRoot()] = repoInfo{}
		}
	}
	for root := range infos {
		infos[root] = r.gitInfo(ctx, root)
	}
	storeText := days != 0
	cutoff := r.opts.Now().Add(-time.Duration(days) * 24 * time.Hour)
	var nEvents, blobs, repos int
	discovered := map[string]bool{}
	_, err := r.opts.Store.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		nEvents, blobs, repos = 0, 0, 0
		clear(discovered)
		var drafts []events.Draft
		inBatch := map[string]bool{}
		checked := map[string]bool{}
		for _, l := range lines {
			if inBatch[l.ID] {
				continue
			}
			inBatch[l.ID] = true
			if _, err := tx.EventByID(ctx, l.ID); err == nil {
				continue
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			ev := l.Ev
			if id := ev.RepoID; id != "" && !checked[id] && !r.known[id] {
				checked[id] = true
				found, err := hasDiscovered(ctx, tx, id)
				if err != nil {
					return nil, err
				}
				if !found {
					root := ev.IdentityRoot()
					info := infos[root]
					d, err := events.NewDraft(events.RepoStream(id), events.RepoDiscoveredV1{
						Root: root, RemoteURL: info.remote, Name: path.Base(filepath.ToSlash(root)), UserEmail: info.email,
					}, events.Meta{OccurredAt: ev.At, Source: source})
					if err != nil {
						return nil, err
					}
					drafts = append(drafts, d)
					repos++
				}
				discovered[id] = true
			}
			if storeText && (days < 0 || !ev.At.Before(cutoff)) {
				for _, b := range []struct {
					kind store.BlobKind
					text string
					dst  *string
				}{
					{store.BlobPrompt, l.Prompt, &ev.PromptBlob},
					{store.BlobCommand, l.Command, &ev.CommandBlob},
					{store.BlobLastAssistantMessage, l.Assistant, &ev.AssistantBlob},
				} {
					if b.text == "" {
						continue
					}
					id, err := tx.PutBlob(ctx, b.kind, []byte(b.text), ev.At)
					if err != nil {
						return nil, err
					}
					*b.dst = id
					blobs++
				}
			}
			d, err := events.NewDraft(events.CodexStream(ev.RootThreadID), ev, events.Meta{ID: l.ID, OccurredAt: ev.At, Source: source})
			if err != nil {
				return nil, err
			}
			drafts = append(drafts, d)
			nEvents++
		}
		return drafts, nil
	})
	if err != nil {
		return err
	}
	for id := range discovered {
		r.known[id] = true
	}
	ps.Events += nEvents
	ps.Blobs += blobs
	ps.Repos += repos
	return nil
}

// gitInfo runs Options.GitInfo for root under a [gitInfoTimeout] deadline;
// a lookup that overruns or panics yields empty details.
func (r *Reader) gitInfo(ctx context.Context, root string) repoInfo {
	ctx, cancel := context.WithTimeout(ctx, gitInfoTimeout)
	defer cancel()
	ch := make(chan repoInfo, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				ch <- repoInfo{}
			}
		}()
		remote, email := r.opts.GitInfo(ctx, root)
		ch <- repoInfo{remote: remote, email: email}
	}()
	select {
	case info := <-ch:
		return info
	case <-ctx.Done():
		return repoInfo{}
	}
}

// hasDiscovered reports whether the repo stream already has a repo.discovered.
func hasDiscovered(ctx context.Context, tx store.Tx, repoID string) (bool, error) {
	stream := events.RepoStream(repoID)
	if q := tx.DB(); q != nil {
		n, err := db.New(q).StreamHasType(ctx, db.StreamHasTypeParams{Stream: stream, Type: events.TypeRepoDiscovered})
		return n != 0, err
	}
	envs, err := tx.ReadStream(ctx, stream, 0)
	if err != nil {
		return false, err
	}
	for _, e := range envs {
		if e.Type == events.TypeRepoDiscovered {
			return true, nil
		}
	}
	return false, nil
}

// CompareVersions compares versions ("0.169.0", "0.170.0-alpha.3") the
// semver way: the dotted release numerically, part by part (a non-numeric
// part compares as text); then a pre-release ("-alpha.3") sorts before its
// release, and two pre-releases compare identifier by identifier. Build
// metadata ("+…") is ignored. "" is the lowest.
func CompareVersions(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" || b == "" {
		if a == "" {
			return -1
		}
		return 1
	}
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	ra, pa, preA := strings.Cut(a, "-")
	rb, pb, preB := strings.Cut(b, "-")
	if c := compareParts(strings.Split(ra, "."), strings.Split(rb, "."), false); c != 0 {
		return c
	}
	switch {
	case !preA && !preB:
		return 0
	case !preA:
		return 1
	case !preB:
		return -1
	}
	return compareParts(strings.Split(pa, "."), strings.Split(pb, "."), true)
}

// compareParts compares dot-separated identifiers: numbers numerically,
// otherwise as text, with a number below text (semver pre-release order).
// A missing part is "" for a release ("0.169" < "0.169.1"); for a
// pre-release, a shorter list that is a prefix of the other is lower.
func compareParts(pa, pb []string, pre bool) int {
	for i := range max(len(pa), len(pb)) {
		if pre && (i >= len(pa) || i >= len(pb)) {
			if len(pa) < len(pb) {
				return -1
			}
			return 1
		}
		var x, y string
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		nx, ex := strconv.Atoi(x)
		ny, ey := strconv.Atoi(y)
		switch {
		case ex == nil && ey == nil && nx != ny:
			if nx < ny {
				return -1
			}
			return 1
		case pre && (ex == nil) != (ey == nil):
			if ex == nil {
				return -1
			}
			return 1
		case (ex != nil || ey != nil) && x != y:
			return strings.Compare(x, y)
		}
	}
	return 0
}

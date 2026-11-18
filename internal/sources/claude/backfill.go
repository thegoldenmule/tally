package claude

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/hook"
	"github.com/thegoldenmule/tally/internal/sources/repoidentity"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// BackfillServiceName is the transcript backfill's app.Service name.
const BackfillServiceName = "transcript-backfill"

// DefaultBackfillInterval is how often the backfill rescans the transcript
// roots. Unchanged files cost one stat each.
const DefaultBackfillInterval = 2 * time.Minute

// backfillBatch is the number of events per append.
const backfillBatch = 256

// BackfillOptions configures a [Backfill].
type BackfillOptions struct {
	// Appender receives the claude.transcript_seen events. Required.
	Appender store.Appender
	// Read is a read handle on the projections (the read pool): the
	// sessions' transcript paths and the backfill offsets. Required.
	Read db.DBTX
	// Write is the writer connection for backfill_offsets, which is
	// bookkeeping, not event-derived (like calendar_sync_state). Required.
	Write db.DBTX
	// FallbackRoots returns the transcript roots to scan when no hook has
	// reported a transcript_path yet: <CLAUDE_CONFIG_DIR or ~/.claude>/projects
	// (see [DefaultTranscriptRoot]). Nil means none.
	FallbackRoots func() []string
	// AllowedRoots are directories (with their subdirectories) a root
	// learned from a hook's transcript_path is always accepted in: the
	// daemon's <CLAUDE_CONFIG_DIR or ~/.claude>/projects. Nil means
	// FallbackRoots. A learned root is also accepted when it is the
	// projects directory of a session's own CLAUDE_CONFIG_DIR
	// ([Backfill.AllowConfigDir]) or looks like one ([projectsRoot]); any
	// other is ignored and reported in [BackfillStats.IgnoredRoots].
	AllowedRoots func() []string
	// Interval between passes (default [DefaultBackfillInterval]).
	Interval time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Logger (default slog.Default()). Transcript content is never logged.
	Logger *slog.Logger
}

// BackfillStats counts what backfill passes did since start. It is served
// by GET /control/diagnostics for `tally doctor`.
type BackfillStats struct {
	TranscriptStats
	// Passes is the number of completed passes.
	Passes int `json:"passes"`
	// Files is the number of transcript files read in the last pass.
	Files int `json:"files"`
	// Truncated counts files that got shorter and were read again.
	Truncated int `json:"truncated"`
	// Errors counts files that could not be read or committed.
	Errors int `json:"errors"`
	// Roots are the transcript roots of the last pass.
	Roots []string `json:"roots"`
	// LastPass is when the last pass finished.
	LastPass *time.Time `json:"last_pass,omitempty"`
	// LastError is the last file error (no transcript content).
	LastError string `json:"last_error,omitempty"`
	// IgnoredRoots are transcript roots learned from hooks that are not
	// accepted (last pass), limited to those of sessions seen in the last
	// [ignoredWindow], so the doctor warning clears. They are never scanned.
	IgnoredRoots []string `json:"ignored_roots,omitempty"`
	// Skipped counts files whose parse panicked; their unread content was
	// skipped (the offset moved to the end of the file).
	Skipped int `json:"skipped"`
}

// Backfill is the transcript backfill [app.Service] (PLAN.md §7.2): it reads
// Claude Code's transcripts from where it left off and appends their user
// and assistant lines as claude.transcript_seen; the turns projection uses
// them to fill holes the hooks left.
type Backfill struct {
	opts BackfillOptions

	mu    sync.Mutex
	stats BackfillStats
	// learned are <CLAUDE_CONFIG_DIR>/projects of sessions the ingester saw
	// ([Backfill.AllowConfigDir]); lastIgnored is the last logged set.
	learned     []string
	lastIgnored []string

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

var _ app.Service = (*Backfill)(nil)

// NewBackfill returns a backfill service; call Start to run it.
func NewBackfill(opts BackfillOptions) *Backfill {
	if opts.Interval <= 0 {
		opts.Interval = DefaultBackfillInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Backfill{opts: opts, stats: BackfillStats{Roots: []string{}}}
}

// DefaultTranscriptRoot is Claude Code's transcript directory:
// $CLAUDE_CONFIG_DIR/projects, else ~/.claude/projects. configDir, when not
// empty, replaces CLAUDE_CONFIG_DIR (tests and the daemon's scratch config).
func DefaultTranscriptRoot(configDir string) string {
	if configDir == "" {
		configDir = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		configDir = filepath.Join(home, ".claude")
	}
	return filepath.Join(configDir, "projects")
}

// AllowedTranscriptRoots are the directories a learned transcript root may
// be in: [DefaultTranscriptRoot](configDir) and ~/.claude/projects (the
// default for sessions that do not set CLAUDE_CONFIG_DIR).
func AllowedTranscriptRoots(configDir string) []string {
	out := []string{DefaultTranscriptRoot(configDir)}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".claude", "projects"))
	}
	return out
}

// Name implements [app.Service].
func (b *Backfill) Name() string { return BackfillServiceName }

// Start implements [app.Service]: a first pass runs at once, in the
// background.
func (b *Backfill) Start(ctx context.Context) error {
	b.runMu.Lock()
	defer b.runMu.Unlock()
	if b.cancel != nil {
		return errors.New("backfill: already started")
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	b.cancel, b.done = cancel, make(chan struct{})
	go b.run(runCtx, b.done)
	return nil
}

// Stop implements [app.Service].
func (b *Backfill) Stop(ctx context.Context) error {
	b.runMu.Lock()
	cancel, done := b.cancel, b.done
	b.cancel = nil
	b.runMu.Unlock()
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

func (b *Backfill) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// A panic outside a file (listing roots) is recovered; the loop
		// goes on at the next interval.
		err := safego.DoErr(b.opts.Logger, b.Name(), func() error { _, err := b.Pass(ctx); return err })
		if err != nil && ctx.Err() == nil {
			b.opts.Logger.Warn("transcript backfill", "err", err)
		}
		t.Reset(b.opts.Interval)
	}
}

// Totals returns the counters since start.
func (b *Backfill) Totals() BackfillStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.stats
	s.Roots = slices.Clone(s.Roots)
	return s
}

// Roots returns the transcript roots to scan: the directory two levels
// above every transcript_path a hook reported (<root>/<encoded cwd>/<session>.jsonl)
// that lies in an allowed root ([BackfillOptions.AllowedRoots]), or the
// fallback roots when there is none.
func (b *Backfill) Roots(ctx context.Context) ([]string, error) {
	roots, _, err := b.roots(ctx)
	return roots, err
}

// roots is [Backfill.Roots] plus the learned roots it ignored.
func (b *Backfill) roots(ctx context.Context) (roots, ignored []string, err error) {
	rows, err := db.New(b.opts.Read).ListTranscriptPathsSeen(ctx)
	if err != nil {
		return nil, nil, err
	}
	allowedFn := b.opts.AllowedRoots
	if allowedFn == nil {
		allowedFn = b.opts.FallbackRoots
	}
	var allowed []string
	if allowedFn != nil {
		allowed = allowedFn()
	}
	b.mu.Lock()
	allowed = append(allowed, b.learned...)
	b.mu.Unlock()
	home, _ := os.UserHomeDir()
	recent := b.opts.Now().Add(-ignoredWindow)
	for _, row := range rows {
		p := row.TranscriptPath
		if !strings.EqualFold(filepath.Ext(p), ".jsonl") || !filepath.IsAbs(p) || isUNC(p) {
			continue // a network share is never scanned
		}
		root := filepath.Clean(filepath.Dir(filepath.Dir(p)))
		if !within(root, allowed) && !projectsRoot(root, home) {
			if seen, err := store.ParseTime(row.LastSeenAt); err != nil || !seen.Before(recent) {
				ignored = append(ignored, root)
			}
			continue
		}
		roots = append(roots, root)
	}
	if len(roots) == 0 && b.opts.FallbackRoots != nil {
		for _, r := range b.opts.FallbackRoots() {
			if r != "" && !isUNC(r) {
				roots = append(roots, filepath.Clean(r))
			}
		}
	}
	return dedupeRoots(roots), dedupeRoots(ignored), nil
}

// ignoredWindow bounds which ignored roots are reported: only those of
// sessions seen this recently.
const ignoredWindow = 30 * 24 * time.Hour

// AllowConfigDir accepts <dir>/projects as a transcript root: the ingester
// calls it with the CLAUDE_CONFIG_DIR a hook record reported, so a session
// whose config dir differs from the daemon's (a shell that sets
// CLAUDE_CONFIG_DIR, a daemon started by launchd, systemd or the Run key)
// is still backfilled. Relative and UNC paths are ignored. The set lives in
// memory; after a restart it is learned again from the next hook (and
// [projectsRoot] accepts the usual layout anyway).
func (b *Backfill) AllowConfigDir(dir string) {
	if dir == "" || !filepath.IsAbs(dir) || isUNC(dir) {
		return
	}
	root := filepath.Join(filepath.Clean(dir), "projects")
	b.mu.Lock()
	defer b.mu.Unlock()
	if !slices.Contains(b.learned, root) && len(b.learned) < 64 {
		b.learned = append(b.learned, root)
	}
}

// projectsRoot reports whether a learned root looks like a Claude Code
// projects directory wherever its config dir is: its base name is
// "projects" (transcripts sit at <root>/<encoded cwd>/<session>.jsonl, two
// levels below, which is how the root was derived), and it is not shallow:
// at least two path elements below the volume, not the home directory and
// not one of its ancestors.
func projectsRoot(root, home string) bool {
	if !strings.EqualFold(filepath.Base(root), "projects") || isUNC(root) {
		return false
	}
	rest := strings.Trim(filepath.ToSlash(strings.TrimPrefix(root, filepath.VolumeName(root))), "/")
	if strings.Count(rest, "/") < 1 {
		return false
	}
	if home != "" {
		h := filepath.Clean(home)
		if within(h, []string{root}) {
			return false // root is home or an ancestor of it
		}
	}
	return true
}

// within reports whether path is one of roots or inside one (compared
// case-insensitively on Windows and macOS).
func within(path string, roots []string) bool {
	key := func(s string) string {
		if foldCase {
			return strings.ToLower(s)
		}
		return s
	}
	for _, r := range roots {
		if r == "" || isUNC(r) {
			continue
		}
		rel, err := filepath.Rel(key(filepath.Clean(r)), key(path))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

// isUNC reports whether p is a UNC path (\\server\share or //server/share).
func isUNC(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//")
}

// foldCase reports whether paths compare case-insensitively on this OS.
var foldCase = goruntime.GOOS == "windows" || goruntime.GOOS == "darwin"

// dedupeRoots sorts roots and drops duplicates (case-insensitively on
// Windows and macOS).
func dedupeRoots(roots []string) []string {
	key := func(s string) string {
		if foldCase {
			return strings.ToLower(s)
		}
		return s
	}
	slices.SortFunc(roots, func(a, b string) int { return strings.Compare(key(a), key(b)) })
	return slices.CompactFunc(roots, func(a, b string) bool { return key(a) == key(b) })
}

// transcriptFiles lists the session and subagent transcripts under root:
// regular files only (no FIFOs or devices), and nothing whose real path
// leaves the root through a symlink.
func transcriptFiles(root string) []string {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	var files []string
	for _, pat := range []string{
		filepath.Join(root, "*", "*.jsonl"),
		filepath.Join(root, "*", "*", "subagents", "*.jsonl"),
	} {
		m, _ := filepath.Glob(pat)
		for _, f := range m {
			if fi, err := os.Lstat(f); err != nil || !fi.Mode().IsRegular() {
				continue
			}
			real, err := filepath.EvalSymlinks(f)
			if err != nil {
				continue
			}
			if rel, err := filepath.Rel(realRoot, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			files = append(files, f)
		}
	}
	slices.Sort(files)
	return files
}

// headBytes is how much of a file's start headHash covers.
const headBytes = 4096

// headHash hashes the first min(n, headBytes) bytes of f, so a rewritten
// file that did not get shorter is still noticed.
func headHash(f *os.File, n int64) (string, error) {
	n = min(n, headBytes)
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// Pass scans every root once and returns what it did.
func (b *Backfill) Pass(ctx context.Context) (BackfillStats, error) {
	var pass BackfillStats
	roots, ignored, err := b.roots(ctx)
	if err != nil {
		return pass, err
	}
	pass.Roots, pass.IgnoredRoots = roots, ignored
	b.mu.Lock()
	changed := !slices.Equal(ignored, b.lastIgnored)
	b.lastIgnored = ignored
	b.mu.Unlock()
	if changed && len(ignored) > 0 {
		b.opts.Logger.Warn("transcript backfill: ignoring transcript roots outside Claude Code's projects directories", "count", len(ignored))
	}
	for _, root := range roots {
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		for _, f := range transcriptFiles(root) {
			if ctx.Err() != nil {
				return pass, ctx.Err()
			}
			err := safego.DoErr(b.opts.Logger, b.Name(), func() error { return b.file(ctx, f, &pass) })
			if safego.IsPanic(err) {
				// The same bytes would panic again on every pass: skip
				// what is unread so far; lines appended later are read.
				pass.Skipped++
				if serr := b.skipFile(ctx, f); serr != nil {
					err = errors.Join(err, serr)
				}
			}
			if err != nil {
				pass.Errors++
				pass.LastError = fmt.Sprintf("%s: %v", filepath.Base(f), err)
				b.opts.Logger.Warn("transcript backfill: file", "file", filepath.Base(f), "err", err)
			}
		}
	}
	now := b.opts.Now().UTC()
	b.mu.Lock()
	s := &b.stats
	s.TranscriptStats.add(pass.TranscriptStats)
	s.Passes++
	s.Files = pass.Files
	s.Truncated += pass.Truncated
	s.Errors += pass.Errors
	s.Roots = roots
	s.IgnoredRoots = ignored
	s.Skipped += pass.Skipped
	s.LastPass = &now
	if pass.LastError != "" {
		s.LastError = pass.LastError
	}
	b.mu.Unlock()
	return pass, nil
}

// file reads one transcript from its stored offset.
func (b *Backfill) file(ctx context.Context, path string, pass *BackfillStats) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil // listed as regular, replaced since: skip
	}
	mtime := fi.ModTime().UTC().Format(time.RFC3339Nano)
	row, err := db.New(b.opts.Read).GetBackfillOffset(ctx, path)
	known := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if known && row.Size == fi.Size() && row.Mtime == mtime && row.Offset == fi.Size() {
		return nil // unchanged
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var offset int64
	var state TranscriptState
	if known {
		offset, state.PromptID = row.Offset, row.PromptID
		rewritten := fi.Size() < row.Offset
		if !rewritten && row.HeadHash != "" {
			h, err := headHash(f, row.Offset)
			if err != nil {
				return err
			}
			rewritten = h != row.HeadHash
		}
		if rewritten {
			// Shorter than what was read, or its start changed: rewritten
			// or truncated. Read it again from the start; event ids
			// deduplicate what was seen.
			offset, state = 0, TranscriptState{}
			pass.Truncated++
		}
	}
	pass.Files++
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	p := &TranscriptParser{Path: path, State: state}
	n, err := parseTranscript(ctx, p, f)
	if err != nil {
		return err
	}
	pass.TranscriptStats.add(p.Stats)
	if err := b.append(ctx, p.Events()); err != nil {
		return err
	}
	head, err := headHash(f, offset+n)
	if err != nil {
		return err
	}
	return db.New(b.opts.Write).UpsertBackfillOffset(ctx, db.UpsertBackfillOffsetParams{
		Path: path, Offset: offset + n, Size: fi.Size(), Mtime: mtime, HeadHash: head, PromptID: p.State.PromptID,
		ScannedAt: store.FormatTime(b.opts.Now()),
	})
}

// parseTranscript is the transcript parser; tests replace it to inject a
// panic.
var parseTranscript = func(ctx context.Context, p *TranscriptParser, r io.Reader) (int64, error) { return p.Parse(ctx, r) }

// skipFile moves the stored offset of path to its current end, so that a
// file whose content panics the parser is not read again from the same
// place (lines appended later are). The prompt id is reset.
func (b *Backfill) skipFile(ctx context.Context, path string) error {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head, err := headHash(f, fi.Size())
	if err != nil {
		return err
	}
	return db.New(b.opts.Write).UpsertBackfillOffset(ctx, db.UpsertBackfillOffsetParams{
		Path: path, Offset: fi.Size(), Size: fi.Size(), Mtime: fi.ModTime().UTC().Format(time.RFC3339Nano), HeadHash: head,
		ScannedAt: store.FormatTime(b.opts.Now()),
	})
}

// TranscriptEventID is the event id of a transcript line: stable, so a
// re-read (truncation, a crash before the offset was saved) appends nothing.
func TranscriptEventID(sessionID, uuid string) string {
	return "transcript:" + sessionID + ":" + uuid
}

func (b *Backfill) append(ctx context.Context, lines []events.ClaudeTranscriptSeenV1) error {
	catalog, err := repoidentity.Load(ctx, b.opts.Read)
	if err != nil {
		return err
	}
	gitByCwd := make(map[string]*spool.Git)
	for len(lines) > 0 {
		n := min(len(lines), backfillBatch)
		drafts := make([]events.Draft, 0, n)
		for _, l := range lines[:n] {
			g, ok := gitByCwd[l.Cwd]
			if !ok {
				g = hook.FindGit(l.Cwd)
				if g != nil {
					g.RepoID, g.CheckoutID = catalog.IDs(g.RepoRoot, g.CommonRoot, g.ReportedRoot, g.RepoID, g.CheckoutID)
				}
				gitByCwd[l.Cwd] = g
			}
			if g != nil {
				l.RepoID, l.RepoRoot, l.CommonRoot, l.CheckoutID = g.RepoID, g.RepoRoot, g.CommonRoot, g.CheckoutID
				if l.GitBranch == "" {
					l.GitBranch = g.Branch
				}
			}
			d, err := events.NewDraft(events.SessionStream(l.SessionID), l, events.Meta{
				ID: TranscriptEventID(l.SessionID, l.UUID), OccurredAt: l.Timestamp, Source: events.SourceBackfill})
			if err != nil {
				return err
			}
			drafts = append(drafts, d)
		}
		if _, err := b.opts.Appender.Append(ctx, drafts); err != nil {
			return err
		}
		lines = lines[n:]
	}
	return nil
}

package claude

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"tally/internal/app"
	"tally/internal/events"
	"tally/internal/store"
	"tally/internal/store/db"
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
}

// Backfill is the transcript backfill [app.Service] (PLAN.md §7.2): it reads
// Claude Code's transcripts from where it left off and appends their user
// and assistant lines as claude.transcript_seen; the turns projection uses
// them to fill holes the hooks left.
type Backfill struct {
	opts BackfillOptions

	mu    sync.Mutex
	stats BackfillStats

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
		if _, err := b.Pass(ctx); err != nil && ctx.Err() == nil {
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
// above every transcript_path a hook reported (<root>/<encoded cwd>/<session>.jsonl),
// or the fallback roots when there is none.
func (b *Backfill) Roots(ctx context.Context) ([]string, error) {
	paths, err := db.New(b.opts.Read).ListTranscriptPaths(ctx)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, p := range paths {
		if !strings.EqualFold(filepath.Ext(p), ".jsonl") || !filepath.IsAbs(p) {
			continue
		}
		roots = append(roots, filepath.Clean(filepath.Dir(filepath.Dir(p))))
	}
	if len(roots) == 0 && b.opts.FallbackRoots != nil {
		for _, r := range b.opts.FallbackRoots() {
			if r != "" {
				roots = append(roots, filepath.Clean(r))
			}
		}
	}
	slices.Sort(roots)
	return slices.Compact(roots), nil
}

// transcriptFiles lists the session and subagent transcripts under root.
func transcriptFiles(root string) []string {
	var files []string
	for _, pat := range []string{
		filepath.Join(root, "*", "*.jsonl"),
		filepath.Join(root, "*", "*", "subagents", "*.jsonl"),
	} {
		m, _ := filepath.Glob(pat)
		files = append(files, m...)
	}
	slices.Sort(files)
	return files
}

// Pass scans every root once and returns what it did.
func (b *Backfill) Pass(ctx context.Context) (BackfillStats, error) {
	var pass BackfillStats
	roots, err := b.Roots(ctx)
	if err != nil {
		return pass, err
	}
	pass.Roots = roots
	for _, root := range roots {
		if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
			continue
		}
		for _, f := range transcriptFiles(root) {
			if ctx.Err() != nil {
				return pass, ctx.Err()
			}
			if err := b.file(ctx, f, &pass); err != nil {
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
	s.LastPass = &now
	if pass.LastError != "" {
		s.LastError = pass.LastError
	}
	b.mu.Unlock()
	return pass, nil
}

// file reads one transcript from its stored offset.
func (b *Backfill) file(ctx context.Context, path string, pass *BackfillStats) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	mtime := fi.ModTime().UTC().Format(time.RFC3339Nano)
	var offset int64
	var state TranscriptState
	row, err := db.New(b.opts.Read).GetBackfillOffset(ctx, path)
	switch {
	case err == nil:
		if row.Size == fi.Size() && row.Mtime == mtime && row.Offset == fi.Size() {
			return nil // unchanged
		}
		offset, state.PromptID = row.Offset, row.PromptID
		if fi.Size() < row.Offset {
			// Shorter than what was read: rewritten or truncated. Read it
			// again from the start; event ids deduplicate what was seen.
			offset, state = 0, TranscriptState{}
			pass.Truncated++
		}
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	pass.Files++
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	p := &TranscriptParser{Path: path, State: state}
	n, err := p.Parse(f)
	if err != nil {
		return err
	}
	pass.TranscriptStats.add(p.Stats)
	if err := b.append(ctx, p.Events()); err != nil {
		return err
	}
	return db.New(b.opts.Write).UpsertBackfillOffset(ctx, db.UpsertBackfillOffsetParams{
		Path: path, Offset: offset + n, Size: fi.Size(), Mtime: mtime, PromptID: p.State.PromptID,
		ScannedAt: store.FormatTime(b.opts.Now()),
	})
}

// TranscriptEventID is the event id of a transcript line: stable, so a
// re-read (truncation, a crash before the offset was saved) appends nothing.
func TranscriptEventID(sessionID, uuid string) string {
	return "transcript:" + sessionID + ":" + uuid
}

func (b *Backfill) append(ctx context.Context, lines []events.ClaudeTranscriptSeenV1) error {
	for len(lines) > 0 {
		n := min(len(lines), backfillBatch)
		drafts := make([]events.Draft, 0, n)
		for _, l := range lines[:n] {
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

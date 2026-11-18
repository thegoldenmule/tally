package claude

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/sources/repoidentity"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// ServiceName is the ingester's app.Service name.
const ServiceName = "spool-ingester"

// Defaults for [Options].
const (
	DefaultPollInterval = 30 * time.Second
	DefaultBatchSize    = 64
	// DefaultSettle is how old (by received_at) a record must be before it
	// is ingested. Hooks run async and finish out of order; waiting a moment
	// lets a pass see a turn's events together and ingest them in
	// received_at order. (The turns projection is order-independent anyway.)
	DefaultSettle = 2 * time.Second
	// MaxAttempts is how many passes in a row a record may fail to commit
	// before it is quarantined with the error.
	MaxAttempts = 5
	// debounce coalesces bursts of fsnotify events into one pass.
	debounce = 100 * time.Millisecond
)

// Options configures an [Ingester].
type Options struct {
	// Store receives the events. Required.
	Store store.Store
	// Read is the repository catalog. It defaults to Store's SQLite read pool.
	Read db.DBTX
	// Spool is <data>/spool. Required.
	Spool string
	// GitInfo looks up remote URL and user email for repo.discovered
	// (default [DefaultGitInfo]). It is called for several repos at once
	// and must be safe for concurrent use.
	GitInfo GitInfoFunc
	// StoreText reports whether free-text blobs (prompts, commands, …) are
	// stored; prompt_retention_days = 0 means "don't store" (Appendix B).
	// Nil stores them.
	StoreText func(ctx context.Context) bool
	// PollInterval is the safety poll next to fsnotify (default 30 s).
	PollInterval time.Duration
	// BatchSize is the number of records per transaction (default 64).
	BatchSize int
	// Settle defers records younger than this (default [DefaultSettle]; a
	// negative value disables it). Records stamped more than Settle in the
	// future (a skewed clock) are not deferred.
	Settle time.Duration
	// Now is the clock for Settle (default time.Now).
	Now func() time.Time
	// Logger (default slog.Default()).
	Logger *slog.Logger
	// OnConfigDir, if set, receives the CLAUDE_CONFIG_DIR each ingested
	// record's environment reported (the transcript backfill accepts its
	// projects directory, [Backfill.AllowConfigDir]).
	OnConfigDir func(dir string)
	// remove deletes an ingested file; tests replace it to simulate a crash
	// between commit and delete.
	remove func(name string) error
	// gitInfoTimeout overrides [gitInfoTimeout] (tests).
	gitInfoTimeout time.Duration
	// gitInfoBudget overrides [gitInfoBudget] (tests).
	gitInfoBudget time.Duration
}

// Stats counts what ingest passes did.
type Stats struct {
	// Ingested records became new claude.hook events.
	Ingested int `json:"ingested"`
	// Duplicates were already in the store (a re-ingest after a crash
	// between commit and delete); their files are deleted.
	Duplicates int `json:"duplicates"`
	// Quarantined records were malformed and moved to spool/quarantine.
	Quarantined int `json:"quarantined"`
	// Failed records could not be read or committed; their files stay for
	// the next pass (after [MaxAttempts] commit failures in a row a record
	// is quarantined instead).
	Failed int `json:"failed"`
	// Deferred records were younger than the settle window and wait for
	// the next pass.
	Deferred int `json:"deferred"`
	// Repos counts repo.discovered events emitted.
	Repos int `json:"repos"`
}

func (s *Stats) add(o Stats) {
	s.Ingested += o.Ingested
	s.Duplicates += o.Duplicates
	s.Quarantined += o.Quarantined
	s.Failed += o.Failed
	s.Deferred += o.Deferred
	s.Repos += o.Repos
}

// Ingester is the spool ingester (PLAN.md §7.1), an app.Service. It watches
// spool/incoming with fsnotify and also polls, ingests files in ULID order
// as claude.hook events (event id = spool id, so a re-ingest is a no-op),
// puts every non-empty text field and the redacted payload in blobs inside
// the same transaction (only for new event ids), emits repo.discovered the
// first time a repo_root appears, deletes each file after commit and moves
// malformed files to spool/quarantine.
type Ingester struct {
	opts   Options
	reader spool.Reader

	passMu   sync.Mutex      // one pass at a time
	known    map[string]bool // repo ids with a repo.discovered
	failures map[string]int  // consecutive commit failures per file (passMu)
	// lookupDeadline ends the pass's repo-details budget (passMu).
	lookupDeadline time.Time

	mu     sync.Mutex
	totals Stats
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns an ingester; call Start to run it, or IngestOnce directly.
func New(opts Options) *Ingester {
	if opts.Read == nil {
		if s, ok := opts.Store.(interface{ ReadDB() *sql.DB }); ok {
			opts.Read = s.ReadDB()
		}
	}
	if opts.GitInfo == nil {
		opts.GitInfo = DefaultGitInfo
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = DefaultPollInterval
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = DefaultBatchSize
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Settle == 0 {
		opts.Settle = DefaultSettle
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	i := &Ingester{opts: opts, reader: spool.NewReader(opts.Spool), known: map[string]bool{}, failures: map[string]int{}}
	if i.opts.remove == nil {
		i.opts.remove = i.reader.Remove
	}
	return i
}

// Name implements app.Service.
func (i *Ingester) Name() string { return ServiceName }

// Start implements app.Service: it creates the spool directories, starts
// watching and runs a first pass in the background.
func (i *Ingester) Start(ctx context.Context) error {
	if err := i.reader.Ensure(); err != nil {
		return err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.cancel != nil {
		return errors.New("claude: ingester already started")
	}
	w, err := fsnotify.NewWatcher()
	if err == nil {
		if err = w.Add(i.reader.Incoming); err != nil {
			_ = w.Close()
			w = nil
		}
	}
	if err != nil {
		i.opts.Logger.Warn("claude: fsnotify unavailable; polling only", "err", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	i.cancel, i.done = cancel, make(chan struct{})
	go i.run(runCtx, w, i.done)
	return nil
}

// Stop implements app.Service.
func (i *Ingester) Stop(ctx context.Context) error {
	i.mu.Lock()
	cancel, done := i.cancel, i.done
	i.cancel, i.done = nil, nil
	i.mu.Unlock()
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

func (i *Ingester) run(ctx context.Context, w *fsnotify.Watcher, done chan struct{}) {
	defer close(done)
	var evs <-chan fsnotify.Event
	var errs <-chan error
	if w != nil {
		defer w.Close()
		evs, errs = w.Events, w.Errors
	}
	tick := time.NewTicker(i.opts.PollInterval)
	defer tick.Stop()
	timer := time.NewTimer(0) // first pass right away
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if i.pass(ctx) {
				timer.Reset(i.opts.Settle)
			}
		case <-timer.C:
			if i.pass(ctx) {
				timer.Reset(i.opts.Settle)
			}
		case ev, ok := <-evs:
			if !ok {
				evs = nil
				continue
			}
			if ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename) || ev.Has(fsnotify.Write) {
				timer.Reset(debounce)
			}
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			i.opts.Logger.Warn("claude: fsnotify", "err", err)
		}
	}
}

// pass runs IngestOnce and reports whether records were deferred (the
// caller then schedules another pass after the settle window).
// A panic outside a commit (listing or parsing the spool) is recovered and
// logged; the loop goes on with the next pass.
func (i *Ingester) pass(ctx context.Context) bool {
	var st Stats
	err := safego.DoErr(i.opts.Logger, ServiceName, func() (err error) {
		st, err = i.IngestOnce(ctx)
		return err
	})
	if err != nil && ctx.Err() == nil {
		i.opts.Logger.Error("claude: ingest", "err", err)
	}
	return st.Deferred > 0 && i.opts.Settle > 0
}

// Totals returns the counts of every pass since New (for `doctor`).
func (i *Ingester) Totals() Stats {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.totals
}

// QuarantineCount returns how many records sit in spool/quarantine.
func (i *Ingester) QuarantineCount() (int, error) { return i.reader.QuarantineCount() }

// IngestOnce runs one pass over spool/incoming and returns its counts.
// Records younger than the settle window are deferred. Files that cannot
// be read stay in place. A batch that fails to commit is retried record by
// record; a record that still fails keeps its file for the next pass and
// is counted as Failed, and after [MaxAttempts] such passes in a row it is
// quarantined with the error.
func (i *Ingester) IngestOnce(ctx context.Context) (Stats, error) {
	i.passMu.Lock()
	defer i.passMu.Unlock()
	var st Stats
	defer func() {
		i.mu.Lock()
		i.totals.add(st)
		i.mu.Unlock()
	}()
	names, err := i.reader.Pending()
	if err != nil {
		return st, err
	}
	if len(names) == 0 {
		return st, nil
	}
	budget := gitInfoBudget
	if i.opts.gitInfoBudget > 0 {
		budget = i.opts.gitInfoBudget
	}
	i.lookupDeadline = time.Now().Add(budget)
	items, bad, unreadable := i.reader.Read(names)
	for _, u := range unreadable {
		i.opts.Logger.Warn("claude: spool record unreadable; retrying next pass", "file", u.Name, "err", u.Err)
		st.Failed++
	}
	if i.opts.OnConfigDir != nil {
		seen := map[string]bool{}
		for _, it := range items {
			if d := it.Record.Env["CLAUDE_CONFIG_DIR"]; d != "" && !seen[d] {
				seen[d] = true
				i.opts.OnConfigDir(d)
			}
		}
	}
	if i.opts.Settle > 0 {
		now := i.opts.Now()
		ready := items[:0:0]
		for _, it := range items {
			age := now.Sub(it.Record.ReceivedAt)
			if age < i.opts.Settle && age > -i.opts.Settle {
				st.Deferred++
				continue
			}
			ready = append(ready, it)
		}
		items = ready
	}
	for _, b := range bad {
		dst, err := i.reader.QuarantineFile(b.Name, b.Err)
		if err != nil {
			i.opts.Logger.Error("claude: quarantine", "file", b.Name, "err", err)
			st.Failed++
			continue
		}
		i.opts.Logger.Warn("claude: quarantined malformed spool record", "file", dst, "err", b.Err)
		st.Quarantined++
	}
	for start := 0; start < len(items); start += i.opts.BatchSize {
		if err := ctx.Err(); err != nil {
			return st, err
		}
		chunk := items[start:min(start+i.opts.BatchSize, len(items))]
		got, err := i.safeCommit(ctx, chunk)
		if err == nil {
			st.add(got)
			i.finish(chunk)
			continue
		}
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		for _, it := range chunk {
			if len(chunk) > 1 {
				got, err = i.safeCommit(ctx, []spool.Item{it})
				if err == nil {
					st.add(got)
					i.finish([]spool.Item{it})
					continue
				}
				if ctx.Err() != nil {
					return st, ctx.Err()
				}
			}
			st.add(i.failed(it, err))
		}
	}
	return st, nil
}

// finish deletes committed files and clears their failure counts.
func (i *Ingester) finish(items []spool.Item) {
	for _, it := range items {
		delete(i.failures, it.Name)
	}
	i.removeAll(items)
}

// safeCommit is commit with a panic (a record that trips a bug in
// normalization or a projector) recovered as a *safego.PanicError. The
// store rolls the transaction back on the way out.
func (i *Ingester) safeCommit(ctx context.Context, items []spool.Item) (st Stats, err error) {
	err = safego.DoErr(i.opts.Logger, ServiceName, func() error {
		st, err = i.commit(ctx, items)
		return err
	})
	return st, err
}

// failed counts a commit failure of it; the MaxAttempts-th in a row
// quarantines the file with the error. A panic quarantines it at once: it
// would panic again on every pass.
func (i *Ingester) failed(it spool.Item, err error) Stats {
	i.failures[it.Name]++
	n := i.failures[it.Name]
	i.opts.Logger.Error("claude: ingest record", "file", it.Name, "attempt", n, "err", err)
	if n < MaxAttempts && !safego.IsPanic(err) {
		return Stats{Failed: 1}
	}
	reason := fmt.Errorf("failed to commit %d times in a row: %w", n, err)
	if safego.IsPanic(err) {
		reason = fmt.Errorf("ingesting it panicked: %w", err)
	}
	dst, qerr := i.reader.QuarantineFile(it.Name, reason)
	if qerr != nil {
		i.opts.Logger.Error("claude: quarantine", "file", it.Name, "err", qerr)
		return Stats{Failed: 1}
	}
	delete(i.failures, it.Name)
	i.opts.Logger.Warn("claude: quarantined spool record that keeps failing", "file", dst, "err", err)
	return Stats{Quarantined: 1}
}

func (i *Ingester) removeAll(items []spool.Item) {
	for _, it := range items {
		if err := i.opts.remove(it.Name); err != nil {
			// The next pass re-ingests the file and the id dedupes it.
			i.opts.Logger.Warn("claude: delete ingested spool file", "file", it.Name, "err", err)
		}
	}
}

type repoInfo struct{ remote, email string }

// isKnown reports whether repo id already has a repo.discovered.
func (i *Ingester) isKnown(id string) bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.known[id]
}

// gitInfo runs Options.GitInfo for root under a [gitInfoTimeout] deadline.
// A lookup that overruns, or panics, yields empty details, so a crafted
// repository can delay a pass by at most the timeout and never blocks or
// crashes ingestion: the records still ingest, without remote and email.
// An overrunning lookup is abandoned (its goroutine finishes on its own).
func (i *Ingester) gitInfo(ctx context.Context, root string) repoInfo {
	d := gitInfoTimeout
	if i.opts.gitInfoTimeout > 0 {
		d = i.opts.gitInfoTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	ch := make(chan repoInfo, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				i.opts.Logger.Warn("claude: repo details lookup panicked", "panic", fmt.Sprintf("%T", r))
				ch <- repoInfo{}
			}
		}()
		r, e := i.opts.GitInfo(ctx, root)
		ch <- repoInfo{remote: r, email: e}
	}()
	select {
	case info := <-ch:
		return info
	case <-ctx.Done():
		i.opts.Logger.Warn("claude: repo details lookup timed out; ingesting without them")
		return repoInfo{}
	}
}

// gitInfoBudget bounds all repo-details lookups of one pass, and
// gitInfoWorkers is how many run at once: N crafted repositories cost a
// pass at most the budget, not N × [gitInfoTimeout].
const (
	gitInfoBudget  = 10 * time.Second
	gitInfoWorkers = 4
)

// lookupAll fills infos (root → details) with [Ingester.gitInfo], at most
// gitInfoWorkers at a time, until the pass's lookup deadline. Roots not
// looked up by then (or whose lookup the deadline cut short) are returned
// as deferred: their repo.discovered waits for a later pass.
func (i *Ingester) lookupAll(ctx context.Context, infos map[string]repoInfo) map[string]bool {
	deferred := map[string]bool{}
	if len(infos) == 0 {
		return deferred
	}
	ctx, cancel := context.WithDeadline(ctx, i.lookupDeadline)
	defer cancel()
	roots := make([]string, 0, len(infos))
	for root := range infos {
		roots = append(roots, root)
	}
	slices.Sort(roots)
	var mu sync.Mutex // guards infos and deferred while workers run
	var wg sync.WaitGroup
	sem := make(chan struct{}, gitInfoWorkers)
	for _, root := range roots {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			mu.Lock()
			deferred[root] = true
			mu.Unlock()
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			info := i.gitInfo(ctx, root)
			mu.Lock()
			defer mu.Unlock()
			if ctx.Err() != nil {
				deferred[root] = true
				return
			}
			infos[root] = info
		}()
	}
	wg.Wait()
	if len(deferred) > 0 {
		i.opts.Logger.Warn("claude: repo details lookup budget used up; discovering the remaining repos later", "deferred", len(deferred))
	}
	return deferred
}

// commit appends the claude.hook events (and repo.discovered for new
// repos) of items in one store command.
func (i *Ingester) commit(ctx context.Context, items []spool.Item) (Stats, error) {
	// Look up git details outside the write transaction: it may exec git.
	infos := map[string]repoInfo{}
	normalized := make([]events.ClaudeHookV1, len(items))
	var catalog *repoidentity.Catalog
	for n, it := range items {
		h := Normalize(it.Record)
		if g := it.Record.Git; g != nil && g.RepoID != "" {
			if catalog == nil {
				var err error
				catalog, err = repoidentity.Load(ctx, i.opts.Read)
				if err != nil {
					return Stats{}, err
				}
			}
			h.RepoID, h.CheckoutID = catalog.IDs(h.RepoRoot, h.CommonRoot, g.ReportedRoot, h.RepoID, h.CheckoutID)
		}
		normalized[n] = h
		if h.RepoID != "" && !i.isKnown(h.RepoID) {
			infos[h.IdentityRoot()] = repoInfo{}
		}
	}
	deferred := i.lookupAll(ctx, infos)
	storeText := i.opts.StoreText == nil || i.opts.StoreText(ctx)

	var st Stats
	discovered := map[string]bool{}
	_, err := i.opts.Store.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
		st, discovered = Stats{}, map[string]bool{}
		var drafts []events.Draft
		inBatch := map[string]bool{}
		checked := map[string]bool{}
		for n, it := range items {
			rec := it.Record
			if inBatch[rec.ID] {
				st.Duplicates++
				continue
			}
			inBatch[rec.ID] = true
			if _, err := tx.EventByID(ctx, rec.ID); err == nil {
				st.Duplicates++
				continue
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
			h := normalized[n]
			root := h.IdentityRoot()
			if h.RepoID != "" && !checked[h.RepoID] {
				checked[h.RepoID] = true
				if !i.isKnown(h.RepoID) {
					found, err := hasDiscovered(ctx, tx, h.RepoID)
					if err != nil {
						return nil, err
					}
					switch {
					case !found && deferred[root]:
						// The pass's lookup budget ran out before this repo:
						// it is discovered with a later record (not marked
						// known); its events still ingest now.
					case !found:
						info := infos[root]
						d, err := events.NewDraft(events.RepoStream(h.RepoID), events.RepoDiscoveredV1{
							Root: root, RemoteURL: info.remote, Name: repoName(root), UserEmail: info.email,
						}, events.Meta{OccurredAt: rec.ReceivedAt, Source: events.SourceHook})
						if err != nil {
							return nil, err
						}
						drafts = append(drafts, d)
						st.Repos++
						discovered[h.RepoID] = true
					default:
						discovered[h.RepoID] = true
					}
				}
			}
			for _, f := range spool.TextFields {
				v := rec.Text.Get(f)
				if v == "" || !storeText {
					continue
				}
				id, err := tx.PutBlob(ctx, store.BlobKind(f), []byte(v), rec.ReceivedAt)
				if err != nil {
					return nil, err
				}
				setBlob(&h, f, id)
			}
			raw, err := tx.PutBlob(ctx, store.BlobHookPayload, rec.Payload, rec.ReceivedAt)
			if err != nil {
				return nil, err
			}
			h.RawBlob = raw
			d, err := events.NewDraft(events.SessionStream(h.SessionID), h, events.Meta{
				ID: rec.ID, OccurredAt: rec.ReceivedAt, Source: events.SourceHook,
			})
			if err != nil {
				return nil, fmt.Errorf("claude: %s: %w", it.Name, err)
			}
			drafts = append(drafts, d)
			st.Ingested++
		}
		return drafts, nil
	})
	if err != nil {
		return Stats{}, err
	}
	i.mu.Lock()
	for id := range discovered {
		i.known[id] = true
	}
	i.mu.Unlock()
	return st, nil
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

// repoName is the display name of a repo: the last element of its root.
func repoName(root string) string { return path.Base(filepath.ToSlash(root)) }

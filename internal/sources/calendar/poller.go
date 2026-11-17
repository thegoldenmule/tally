package calendar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
	"github.com/thegoldenmule/tally/internal/store"
)

// SecretReader resolves a source's secret; *[SecretStore] implements it.
type SecretReader interface {
	Get(ref string) (string, error)
}

// Config wires a [Poller].
type Config struct {
	// Appender receives calendar.event_* events.
	Appender store.Appender
	// Repo reads sources and known occurrences (read pool).
	Repo Repo
	// SyncState records sync outcomes (writer connection).
	SyncState SyncStateStore
	// SyncTimeout bounds one source sync, fetch and body read included
	// (default 60s), so a stalled host cannot block the other sources.
	SyncTimeout time.Duration
	// Secrets resolves source secrets.
	Secrets SecretReader
	// Emails returns identity.emails for RSVP and organizer matching.
	Emails func() []string
	// Interval returns the calendar_poll setting (default 10m).
	Interval func() time.Duration
	// Location returns the zone for floating times and all-day dates
	// (default time.Local).
	Location func() *time.Location
	// Now is the clock (default time.Now).
	Now func() time.Time
	// NewClient builds the HTTP client for a source's allow rules
	// (default egress.New).
	NewClient func([]egress.AllowRule) *http.Client
	// Logger defaults to slog.Default(). Secrets are never logged.
	Logger *slog.Logger
}

// Poller is the calendar [app.Service]: it syncs every source at the
// calendar_poll interval and, for local .ics files, whenever the file changes.
type Poller struct {
	cfg Config

	syncMu   sync.Mutex // serializes syncs
	fetchers map[string]fetcherEntry

	runMu  sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{}
}

type fetcherEntry struct {
	secret string
	key    string
	f      Fetcher
}

var _ app.Service = (*Poller)(nil)

// NewPoller returns a poller; call Start to run it.
func NewPoller(cfg Config) *Poller {
	if cfg.Emails == nil {
		cfg.Emails = func() []string { return nil }
	}
	if cfg.Interval == nil {
		cfg.Interval = func() time.Duration { return 10 * time.Minute }
	}
	if cfg.Location == nil {
		cfg.Location = func() *time.Location { return time.Local }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.SyncTimeout <= 0 {
		cfg.SyncTimeout = 60 * time.Second
	}
	if cfg.NewClient == nil {
		timeout := cfg.SyncTimeout
		cfg.NewClient = func(rules []egress.AllowRule) *http.Client {
			// Cap every response (CalDAV multistatus bodies are read whole
			// by go-webdav) at the ICS limit.
			c := egress.Limit(egress.New(rules), maxICSBytes+1<<20)
			c.Timeout = timeout // whole exchange, body read included
			return c
		}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Poller{cfg: cfg, fetchers: map[string]fetcherEntry{}, wake: make(chan struct{}, 1)}
}

// Name implements [app.Service].
func (p *Poller) Name() string { return "calendar-poller" }

// Start implements [app.Service]: it launches the polling loop and returns.
func (p *Poller) Start(ctx context.Context) error {
	p.runMu.Lock()
	defer p.runMu.Unlock()
	if p.cancel != nil {
		return errors.New("calendar: poller already started")
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("calendar: file watcher: %w", err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	p.cancel, p.done = cancel, make(chan struct{})
	go p.run(runCtx, w, p.done)
	return nil
}

// Stop implements [app.Service].
func (p *Poller) Stop(ctx context.Context) error {
	p.runMu.Lock()
	cancel, done := p.cancel, p.done
	p.cancel = nil
	p.runMu.Unlock()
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

// Refresh asks the running poller to sync all sources soon (after a source was
// added or changed).
func (p *Poller) Refresh() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *Poller) run(ctx context.Context, w *fsnotify.Watcher, done chan struct{}) {
	defer close(done)
	defer w.Close()
	watched := map[string]string{} // source id -> watched file path
	dirs := map[string]bool{}      // directories added to the watcher
	fileCh := make(chan string, 16)
	var timers sync.Map // source id -> *time.Timer (debounce)

	// Each iteration runs under safego.Do: a panic (a source whose feed
	// trips a parser bug is already recorded by syncSource) never ends the
	// loop.
	syncAll := func() {
		_ = safego.Do(p.cfg.Logger, p.Name(), func() {
			p.SyncAll(ctx)
			p.reconcileWatches(ctx, w, watched, dirs)
		})
	}
	syncAll()
	timer := time.NewTimer(p.cfg.Interval())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			syncAll()
			timer.Reset(p.cfg.Interval())
		case <-p.wake:
			syncAll()
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			for id, path := range watched {
				if !samePath(ev.Name, path) {
					continue
				}
				id := id
				if t, ok := timers.Load(id); ok {
					t.(*time.Timer).Stop()
				}
				timers.Store(id, time.AfterFunc(300*time.Millisecond, func() {
					select {
					case fileCh <- id:
					case <-ctx.Done():
					}
				}))
			}
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			p.cfg.Logger.Warn("calendar file watcher error", "err", err)
		case id := <-fileCh:
			err := safego.DoErr(p.cfg.Logger, p.Name(), func() error { return p.SyncSource(ctx, id) })
			if err != nil && ctx.Err() == nil {
				p.cfg.Logger.Warn("calendar file sync failed", "source", id, "err", scrub(err))
			}
		}
	}
}

// samePath compares watcher event paths with configured ones; Windows and
// macOS file systems are case-insensitive by default.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// reconcileWatches makes the fsnotify watches match the ics_file sources. The
// parent directory is watched so atomic replace (editors, sync clients) is
// seen. Directories are shared between sources in the same folder: a directory
// is added once and removed only when no source needs it any more.
func (p *Poller) reconcileWatches(ctx context.Context, w *fsnotify.Watcher, watched map[string]string, dirs map[string]bool) {
	srcs, err := p.cfg.Repo.Sources(ctx)
	if err != nil {
		return
	}
	want := map[string]string{}
	for _, s := range srcs {
		if s.Kind != model.CalendarICSFile {
			continue
		}
		path, err := p.cfg.Secrets.Get(s.SecretRef)
		if err != nil {
			continue
		}
		want[s.ID] = path
	}
	wantDirs := map[string]bool{}
	for _, path := range want {
		wantDirs[filepath.Dir(path)] = true
	}
	for d := range dirs {
		if !wantDirs[d] {
			_ = w.Remove(d)
			delete(dirs, d)
		}
	}
	for d := range wantDirs {
		if dirs[d] {
			continue
		}
		if err := w.Add(d); err != nil {
			p.cfg.Logger.Warn("cannot watch calendar file directory", "err", scrub(err))
			continue
		}
		dirs[d] = true
	}
	clear(watched)
	for id, path := range want {
		if dirs[filepath.Dir(path)] {
			watched[id] = path
		}
	}
}

// SyncAll syncs every source once; failures are recorded per source and logged.
func (p *Poller) SyncAll(ctx context.Context) {
	srcs, err := p.cfg.Repo.Sources(ctx)
	if err != nil {
		if ctx.Err() == nil {
			p.cfg.Logger.Error("calendar: listing sources failed", "err", err)
		}
		return
	}
	p.dropRemoved(srcs)
	for _, s := range srcs {
		if ctx.Err() != nil {
			return
		}
		if err := p.syncSource(ctx, s); err != nil && ctx.Err() == nil {
			p.cfg.Logger.Warn("calendar sync failed", "source", s.ID, "kind", s.Kind, "err", err)
		}
	}
}

// dropRemoved forgets the fetchers (and their caches) of sources that no longer exist.
func (p *Poller) dropRemoved(srcs []Source) {
	p.syncMu.Lock()
	defer p.syncMu.Unlock()
	live := make(map[string]bool, len(srcs))
	for _, s := range srcs {
		live[s.ID] = true
	}
	for id := range p.fetchers {
		if !live[id] {
			delete(p.fetchers, id)
		}
	}
}

// SyncSource syncs one source now (the "sync" button in Settings → Sources).
func (p *Poller) SyncSource(ctx context.Context, id string) error {
	srcs, err := p.cfg.Repo.Sources(ctx)
	if err != nil {
		return err
	}
	for _, s := range srcs {
		if s.ID == id {
			return p.syncSource(ctx, s)
		}
	}
	return fmt.Errorf("calendar: unknown source %q", id)
}

func (p *Poller) syncSource(ctx context.Context, src Source) error {
	p.syncMu.Lock()
	defer p.syncMu.Unlock()
	now := p.cfg.Now()
	syncCtx, cancel := context.WithTimeout(ctx, p.cfg.SyncTimeout)
	defer cancel()
	// A panic while fetching, expanding or diffing this source (a feed that
	// trips a parser bug) is recovered and recorded as the source's sync
	// error, so the other sources and the next interval still run.
	err := safego.DoErr(p.cfg.Logger, p.Name(), func() error { return p.sync(syncCtx, src, now) })
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if serr := p.cfg.SyncState.SaveSyncState(ctx, src.ID, now, msg); serr != nil && err == nil {
		err = serr
	}
	return err
}

func (p *Poller) fetcher(src Source) (Fetcher, error) {
	secret, err := p.cfg.Secrets.Get(src.SecretRef)
	if err != nil {
		return nil, fmt.Errorf("calendar: secret for source %s: %w", src.ID, err)
	}
	key := fmt.Sprint(src.Kind, src.ApprovedHosts, src.AllowPrivate)
	if e, ok := p.fetchers[src.ID]; ok && e.secret == secret && e.key == key {
		return e.f, nil
	}
	f, _, err := newFetcher(src, secret, p.cfg.NewClient)
	if err != nil {
		return nil, err
	}
	p.fetchers[src.ID] = fetcherEntry{secret: secret, key: key, f: f}
	return f, nil
}

func (p *Poller) sync(ctx context.Context, src Source, now time.Time) error {
	f, err := p.fetcher(src)
	if err != nil {
		return err
	}
	w := WindowAt(now)
	feed, err := f.Fetch(ctx, w)
	if err != nil {
		return err
	}
	opt := ExpandOptions{SourceID: src.ID, Emails: p.cfg.Emails(), Location: p.cfg.Location(), Window: w}
	var res Result
	for _, doc := range feed.Docs {
		r, err := Expand(doc, opt)
		if err != nil {
			return err
		}
		res.Merge(r)
	}
	res = dedupe(res)
	known, err := p.cfg.Repo.Known(ctx, src.ID)
	if err != nil {
		return err
	}
	upserts, removed := Diff(w, res, known)
	if len(upserts) == 0 && len(removed) == 0 {
		return nil
	}
	drafts, err := Drafts(src.ID, upserts, removed)
	if err != nil {
		return err
	}
	_, err = p.cfg.Appender.Append(ctx, drafts)
	return err
}

// dedupe keeps the last occurrence per key (the same UID can appear in more
// than one CalDAV calendar of a source).
func dedupe(r Result) Result {
	uniq := func(in []model.CalendarOccurrence) []model.CalendarOccurrence {
		idx := map[string]int{}
		var out []model.CalendarOccurrence
		for _, o := range in {
			if i, ok := idx[o.OccurrenceKey]; ok {
				out[i] = o
				continue
			}
			idx[o.OccurrenceKey] = len(out)
			out = append(out, o)
		}
		return out
	}
	return Result{Occurrences: uniq(r.Occurrences), Outside: uniq(r.Outside)}
}

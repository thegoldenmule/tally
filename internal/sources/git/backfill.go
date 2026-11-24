package git

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// MainRootBackfill resolves legacy checkouts once per daemon start.
type MainRootBackfill struct {
	db      *store.DB
	at      time.Time
	log     *slog.Logger
	lookup  func(string) string
	timeout time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func NewMainRootBackfill(d *store.DB, at time.Time, log *slog.Logger) *MainRootBackfill {
	return &MainRootBackfill{db: d, at: at, log: log, lookup: MainRoot, timeout: 5 * time.Second}
}

func (b *MainRootBackfill) Name() string { return "git-main-root-backfill" }

func (b *MainRootBackfill) Start(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel != nil {
		return errors.New("git: main root backfill already started")
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	b.cancel, b.done = cancel, done
	safego.Go(b.log, b.Name(), func() {
		defer close(done)
		if err := b.RunOnce(ctx); err != nil && ctx.Err() == nil {
			b.log.Warn("git: backfill main checkout roots", "err", err)
		}
	})
	return nil
}

func (b *MainRootBackfill) Stop(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cancel == nil {
		return nil
	}
	b.cancel()
	select {
	case <-b.done:
		b.cancel, b.done = nil, nil
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// RunOnce leaves unavailable checkouts for the next startup.
func (b *MainRootBackfill) RunOnce(ctx context.Context) error {
	repos, err := db.New(b.db.ReadDB()).ReposWithoutMainRoot(ctx)
	if err != nil {
		return err
	}
	meta := events.Meta{Source: events.SourceGit, Actor: events.ActorDaemon, OccurredAt: b.at}
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return err
		}
		root := b.boundedLookup(ctx, repo.Root)
		if root == "" {
			continue
		}
		_, err := b.db.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			// A source may have discovered the main root during the lookup.
			current, err := db.New(tx.DB()).GetRepo(ctx, repo.ID)
			if err != nil || current.MainRoot != "" || current.Root != repo.Root {
				return nil, err
			}
			draft, err := events.NewDraft(events.RepoStream(repo.ID), events.RepoMainRootResolvedV1{MainRoot: root}, meta)
			return []events.Draft{draft}, err
		})
		if err != nil && ctx.Err() == nil {
			b.log.Warn("git: record main checkout root", "repo", repo.ID, "err", err)
		}
	}
	return ctx.Err()
}

// A filesystem call can stall past its deadline. Only the lookup is abandoned;
// the service goroutine owns all writes and Stop waits for it.
func (b *MainRootBackfill) boundedLookup(ctx context.Context, root string) string {
	lookupCtx, cancel := context.WithTimeout(ctx, b.timeout)
	defer cancel()
	result := make(chan string, 1)
	safego.Go(b.log, b.Name(), func() {
		defer close(result)
		result <- b.lookup(root)
	})
	select {
	case main := <-result:
		return main
	case <-lookupCtx.Done():
		if ctx.Err() == nil {
			b.log.Warn("git: main checkout lookup timed out", "root", root)
		}
		return ""
	}
}

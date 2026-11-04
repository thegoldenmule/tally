package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
)

// loop runs fn now and then every interval until stopped; it is the shared
// body of the store's app.Service implementations.
type loop struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// start runs fn at once and then every interval until stop. Each run is
// under safego.Do: a panic (logged by type and frames, counted for doctor)
// ends that run, not the loop.
func (l *loop) start(ctx context.Context, name string, log *slog.Logger, interval time.Duration, body func(context.Context)) error {
	fn := func(ctx context.Context) { _ = safego.Do(log, name, func() { body(ctx) }) }
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		return errors.New("store: service already started")
	}
	runCtx, cancel := context.WithCancel(ctx)
	l.cancel, l.done = cancel, make(chan struct{})
	go func(done chan struct{}) {
		defer close(done)
		fn(runCtx)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				fn(runCtx)
			}
		}
	}(l.done)
	return nil
}

func (l *loop) stop(ctx context.Context) error {
	l.mu.Lock()
	cancel, done := l.cancel, l.done
	l.cancel, l.done = nil, nil
	l.mu.Unlock()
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

// BackupService writes the daily backup (PLAN.md §5.5): once per local day,
// VACUUM INTO <dir>/daily-YYYY-MM-DD.db, then system.backup_created, then
// it deletes the oldest daily backups beyond Keep. It is an app.Service.
type BackupService struct {
	// DB is the store to back up.
	DB *DB
	// Dir is <data>/backups.
	Dir string
	// Keep returns backups.daily_keep (default 7 when nil or < 1).
	Keep func(ctx context.Context) int
	// Now is the clock (default time.Now); the day is Now's local date.
	Now func() time.Time
	// Interval is how often it checks whether today's backup exists (default 1h).
	Interval time.Duration
	// Logger (default slog.Default()).
	Logger *slog.Logger

	l loop
}

// Name implements app.Service.
func (b *BackupService) Name() string { return "daily-backup" }

// Start implements app.Service.
func (b *BackupService) Start(ctx context.Context) error {
	iv := b.Interval
	if iv <= 0 {
		iv = time.Hour
	}
	return b.l.start(ctx, b.Name(), b.Logger, iv, func(ctx context.Context) {
		if _, err := b.RunOnce(ctx); err != nil && ctx.Err() == nil {
			b.logger().Error("store: daily backup", "err", err)
		}
	})
}

// Stop implements app.Service.
func (b *BackupService) Stop(ctx context.Context) error { return b.l.stop(ctx) }

func (b *BackupService) logger() *slog.Logger {
	if b.Logger != nil {
		return b.Logger
	}
	return slog.Default()
}

// dailyPrefix and dailyExt frame daily backup names: daily-YYYY-MM-DD.db.
const (
	dailyPrefix = "daily-"
	dailyExt    = ".db"
)

// RunOnce writes today's backup if it does not exist yet and prunes old
// ones. It returns the path it wrote, or "" when today's already existed.
func (b *BackupService) RunOnce(ctx context.Context) (string, error) {
	now := time.Now
	if b.Now != nil {
		now = b.Now
	}
	day := now().Format("2006-01-02")
	dest := filepath.Join(b.Dir, dailyPrefix+day+dailyExt)
	wrote := ""
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		tmp := filepath.Join(b.Dir, "."+dailyPrefix+day+dailyExt+".tmp")
		_ = os.Remove(tmp)
		if err := b.DB.Backup(ctx, tmp); err != nil {
			return "", err
		}
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("store: daily backup: %w", err)
		}
		d, err := events.NewDraft(events.SystemStream, events.SystemBackupCreatedV1{Path: dest, Reason: "daily"},
			events.Meta{Source: events.SourceSystem, Actor: events.ActorDaemon})
		if err != nil {
			return "", err
		}
		if _, err := b.DB.Append(ctx, []events.Draft{d}); err != nil {
			return "", err
		}
		wrote = dest
		b.logger().Info("store: daily backup written", "path", dest)
	} else if err != nil {
		return "", fmt.Errorf("store: daily backup: %w", err)
	}
	keep := 7
	if b.Keep != nil {
		if k := b.Keep(ctx); k >= 1 {
			keep = k
		}
	}
	return wrote, PruneDailyBackups(b.Dir, keep)
}

// PruneDailyBackups deletes daily-YYYY-MM-DD.db files in dir beyond the
// newest keep. Other files (pre-migrate backups) are left alone.
func PruneDailyBackups(dir string, keep int) error {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: prune backups: %w", err)
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() && strings.HasPrefix(n, dailyPrefix) && strings.HasSuffix(n, dailyExt) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var errs []error
	for len(names) > keep {
		if err := os.Remove(filepath.Join(dir, names[0])); err != nil {
			errs = append(errs, err)
		}
		names = names[1:]
	}
	return errors.Join(errs...)
}

// Pre-migrate backups: pre-migrate-<from>-<to>.db, of which [Open] keeps
// the newest PreMigrateKeep.
const (
	preMigratePrefix = "pre-migrate-"
	// PreMigrateKeep is how many pre-migrate backups are kept.
	PreMigrateKeep = 3
)

// PrunePreMigrateBackups deletes pre-migrate-*.db files in dir beyond the
// newest keep (by modification time, then name).
func PrunePreMigrateBackups(dir string, keep int) error {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("store: prune backups: %w", err)
	}
	type file struct {
		name string
		mod  time.Time
	}
	var files []file
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, preMigratePrefix) || !strings.HasSuffix(n, ".db") {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, file{n, fi.ModTime()})
	}
	slices.SortFunc(files, func(a, b file) int {
		if c := a.mod.Compare(b.mod); c != 0 {
			return c
		}
		return strings.Compare(a.name, b.name)
	})
	var errs []error
	for len(files) > keep {
		if err := os.Remove(filepath.Join(dir, files[0].name)); err != nil {
			errs = append(errs, err)
		}
		files = files[1:]
	}
	return errors.Join(errs...)
}

// RetentionService purges free-text blobs older than prompt_retention_days
// (PLAN.md §5.5, Appendix B): every kind in [TextBlobKinds], by created_at
// (the referencing event's occurred_at), and the rollback artifacts older
// than the same cutoff ([PruneRollbackArtifacts]). Days < 0 keeps
// everything; 0 purges all of them. It is an app.Service.
type RetentionService struct {
	// Blobs is the store.
	Blobs Blobs
	// Days returns prompt_retention_days. Required.
	Days func(ctx context.Context) int
	// Now is the clock (default time.Now).
	Now func() time.Time
	// Interval between purges (default 6h).
	Interval time.Duration
	// Logger (default slog.Default()).
	Logger *slog.Logger

	l loop
}

// Name implements app.Service.
func (r *RetentionService) Name() string { return "blob-retention" }

// Start implements app.Service.
func (r *RetentionService) Start(ctx context.Context) error {
	iv := r.Interval
	if iv <= 0 {
		iv = 6 * time.Hour
	}
	return r.l.start(ctx, r.Name(), r.Logger, iv, func(ctx context.Context) {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			lg := r.Logger
			if lg == nil {
				lg = slog.Default()
			}
			lg.Error("store: blob retention", "err", err)
		}
	})
}

// Stop implements app.Service.
func (r *RetentionService) Stop(ctx context.Context) error { return r.l.stop(ctx) }

// RunOnce purges once and returns how many blobs it deleted. With the real
// [DB] as Blobs the pass is a full [Purge]: the WAL is truncated after
// deletes, and rollback artifacts older than the cutoff go too.
func (r *RetentionService) RunOnce(ctx context.Context) (int64, error) {
	days := r.Days(ctx)
	if days < 0 {
		return 0, nil
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	rec, err := Purge(ctx, r.Blobs, TextBlobKinds, now().Add(-time.Duration(days)*24*time.Hour), PurgeRetention)
	return rec.Deleted, err
}

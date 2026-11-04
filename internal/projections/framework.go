package projections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// EventSource reads up to limit events with Seq > afterSeq, in Seq order,
// inside the caller's transaction. The store passes its own reader; it is a
// function so this package does not import the store.
type EventSource func(ctx context.Context, afterSeq int64, limit int) ([]events.Envelope, error)

// Checkpoint is one row of projection_checkpoints: the projector has applied
// every event up to and including LastSeq with schema SchemaVersion.
type Checkpoint struct {
	Name          string
	LastSeq       int64
	SchemaVersion int
}

// UnknownTypeProjector is the SkipKey.Projector under which the store counts
// events whose type no registration in events.Default knows (written by a
// newer binary, PLAN.md §5.2 forward compatibility).
const UnknownTypeProjector = "*"

// ErrFrozen is returned by Register on a registry the store has frozen:
// the projector set is fixed when the store opens.
var ErrFrozen = errors.New("projections: registry is frozen")

// Freeze makes every later Register fail with [ErrFrozen]. store.Open
// freezes the registry it is given, so checkpoints and the set of
// projectors applied in append transactions cannot drift apart.
func (r *Registry) Freeze() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frozen = true
}

// StreamVersioner is implemented by projectors whose rows carry their
// stream's version (entries, days, catalog, rules): the version commands
// send back as expected_version. [ApplyEvent] calls SetStreamVersion for
// every event on a stream whose prefix the projector owns, including
// types it does not handle (undo/redo markers, types or versions from a
// newer binary), so the row version always equals the stream version.
type StreamVersioner interface {
	// StreamPrefixes are the stream prefixes the projector owns, e.g. "entry:".
	StreamPrefixes() []string
	// SetStreamVersion records env.StreamVersion on the row of env.Stream.
	// It runs after Apply and must be idempotent.
	SetStreamVersion(ctx context.Context, tx *sql.Tx, env events.Envelope) error
}

// ApplyEvent is the framework's per-event step, used by the store's append
// transaction and by every replay: it runs r.Apply, bumps the row versions
// of [StreamVersioner]s owning env.Stream, and counts events whose type no
// registration in events.Default knows under [UnknownTypeProjector].
func ApplyEvent(ctx context.Context, tx *sql.Tx, r *Registry, env events.Envelope, skipped map[SkipKey]int) error {
	if _, known := events.Default.Latest(env.Type); !known && skipped != nil {
		skipped[SkipKey{Projector: UnknownTypeProjector, Type: env.Type}]++
	}
	if err := r.Apply(ctx, tx, env, skipped); err != nil {
		return err
	}
	for _, p := range r.Projectors() {
		sv, ok := p.(StreamVersioner)
		if !ok {
			continue
		}
		for _, pre := range sv.StreamPrefixes() {
			if strings.HasPrefix(env.Stream, pre) {
				if err := sv.SetStreamVersion(ctx, tx, env); err != nil {
					return fmt.Errorf("projections: %s version of %s: %w", p.Name(), env.Stream, err)
				}
				break
			}
		}
	}
	return nil
}

// queriesKey is the context key of [WithQueries].
type queriesKey struct{}

type txQueries struct {
	tx *sql.Tx
	q  db.DBTX
}

// WithQueries returns ctx carrying q as the query handle for tx: the
// store passes its statement-caching view of the append or replay
// transaction this way, and projectors read it back with [Queries].
func WithQueries(ctx context.Context, tx *sql.Tx, q db.DBTX) context.Context {
	return context.WithValue(ctx, queriesKey{}, txQueries{tx: tx, q: q})
}

// Queries returns the sqlc queries a projector should run inside tx: on
// the handle [WithQueries] put in ctx for this very tx (prepared
// statements reused across events), else on tx itself. Both see the same
// transaction, so the results are identical.
func Queries(ctx context.Context, tx *sql.Tx) *db.Queries {
	if v, ok := ctx.Value(queriesKey{}).(txQueries); ok && v.tx == tx {
		return db.New(v.q)
	}
	return db.New(tx)
}

// replayBatch is how many events Replay reads per query.
const replayBatch = 1000

// LoadCheckpoints returns every stored checkpoint by projector name.
func LoadCheckpoints(ctx context.Context, q db.DBTX) (map[string]Checkpoint, error) {
	rows, err := db.New(q).ListCheckpoints(ctx)
	if err != nil {
		return nil, fmt.Errorf("projections: checkpoints: %w", err)
	}
	out := make(map[string]Checkpoint, len(rows))
	for _, r := range rows {
		out[r.Name] = Checkpoint{Name: r.Name, LastSeq: r.LastSeq, SchemaVersion: int(r.SchemaVersion)}
	}
	return out, nil
}

// SaveCheckpoints records lastSeq and each projector's schema version for ps.
func SaveCheckpoints(ctx context.Context, q db.DBTX, ps []Projector, lastSeq int64) error {
	qs := db.New(q)
	for _, p := range ps {
		if err := qs.UpsertCheckpoint(ctx, db.UpsertCheckpointParams{
			Name: p.Name(), LastSeq: lastSeq, SchemaVersion: int64(p.SchemaVersion()),
		}); err != nil {
			return fmt.Errorf("projections: checkpoint %s: %w", p.Name(), err)
		}
	}
	return nil
}

// Reset deletes every row of p's tables, in reverse order (for foreign keys).
// Tables are never dropped: they belong to the migrations.
func Reset(ctx context.Context, tx *sql.Tx, p Projector) error {
	tables := slices.Clone(p.Tables())
	slices.Reverse(tables)
	for _, t := range tables {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %q", t)); err != nil {
			return fmt.Errorf("projections: reset %s table %s: %w", p.Name(), t, err)
		}
	}
	return nil
}

// Replay applies every event with Seq > afterSeq from src to ps (in
// registration order per event), counting skips in skipped (may be nil), and
// returns the last Seq it read (afterSeq when there were none).
func Replay(ctx context.Context, tx *sql.Tx, ps []Projector, afterSeq int64, src EventSource, skipped map[SkipKey]int) (int64, error) {
	sub := NewRegistry()
	for _, p := range ps {
		if err := sub.Register(p); err != nil {
			return afterSeq, err
		}
	}
	last := afterSeq
	for {
		envs, err := src(ctx, last, replayBatch)
		if err != nil {
			return last, fmt.Errorf("projections: replay read after %d: %w", last, err)
		}
		for _, env := range envs {
			if err := ApplyEvent(ctx, tx, sub, env, skipped); err != nil {
				return last, err
			}
			last = env.Seq
		}
		if len(envs) < replayBatch {
			return last, nil
		}
	}
}

// SyncReport says what [Registry.Sync] did.
type SyncReport struct {
	// Rebuilt lists projectors whose tables were reset and replayed from seq
	// 0 (no checkpoint yet, or a schema version change).
	Rebuilt []string
	// CaughtUp lists projectors that replayed events appended while they were
	// not registered (checkpoint behind the log).
	CaughtUp []string
}

// Sync brings every projector of r up to maxSeq inside tx, as the store
// does at open (PLAN.md §5.4): a projector without a checkpoint, with a
// different schema version, or with a checkpoint past maxSeq is reset and
// replayed from seq 0; one whose checkpoint is behind replays the rest.
// Checkpoints are saved at maxSeq.
func (r *Registry) Sync(ctx context.Context, tx *sql.Tx, maxSeq int64, src EventSource, skipped map[SkipKey]int) (SyncReport, error) {
	var rep SyncReport
	cps, err := LoadCheckpoints(ctx, tx)
	if err != nil {
		return rep, err
	}
	byStart := map[int64][]Projector{}
	var starts []int64
	for _, p := range r.Projectors() {
		cp, ok := cps[p.Name()]
		start := cp.LastSeq
		switch {
		case !ok || cp.SchemaVersion != p.SchemaVersion() || cp.LastSeq > maxSeq:
			if err := Reset(ctx, tx, p); err != nil {
				return rep, err
			}
			start = 0
			rep.Rebuilt = append(rep.Rebuilt, p.Name())
		case cp.LastSeq < maxSeq:
			rep.CaughtUp = append(rep.CaughtUp, p.Name())
		default:
			continue
		}
		if _, seen := byStart[start]; !seen {
			starts = append(starts, start)
		}
		byStart[start] = append(byStart[start], p)
	}
	slices.Sort(starts)
	for _, s := range starts {
		ps := byStart[s]
		if _, err := Replay(ctx, tx, ps, s, src, skipped); err != nil {
			return rep, err
		}
		if err := SaveCheckpoints(ctx, tx, ps, maxSeq); err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// ErrUnknownProjector is returned by [Registry.Rebuild] for a name that is
// not registered.
var ErrUnknownProjector = errors.New("projections: unknown projector")

// Rebuild resets the named projectors (every projector when names is
// empty), replays the whole log into them inside tx and saves their
// checkpoints at maxSeq. It is `tally rebuild [--projection x]`.
func (r *Registry) Rebuild(ctx context.Context, tx *sql.Tx, names []string, maxSeq int64, src EventSource, skipped map[SkipKey]int) ([]string, error) {
	var ps []Projector
	if len(names) == 0 {
		ps = r.Projectors()
	} else {
		seen := map[string]bool{}
		for _, n := range names {
			p, ok := r.Get(n)
			if !ok {
				return nil, fmt.Errorf("%w: %q", ErrUnknownProjector, n)
			}
			if !seen[n] {
				seen[n] = true
				ps = append(ps, p)
			}
		}
	}
	done := make([]string, 0, len(ps))
	for _, p := range ps {
		if err := Reset(ctx, tx, p); err != nil {
			return nil, err
		}
		done = append(done, p.Name())
	}
	if _, err := Replay(ctx, tx, ps, 0, src, skipped); err != nil {
		return nil, err
	}
	if err := SaveCheckpoints(ctx, tx, ps, maxSeq); err != nil {
		return nil, err
	}
	return done, nil
}

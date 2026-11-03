package projections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"tally/internal/events"
	"tally/internal/store/db"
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
			if err := sub.Apply(ctx, tx, env, skipped); err != nil {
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

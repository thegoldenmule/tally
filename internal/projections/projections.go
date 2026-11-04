// Package projections is the projection framework contract (C6, PLAN.md
// §5.4). WP B owns the framework (checkpoints, rebuild on schema change,
// applying projectors inside the append transaction); projector code lives in
// its owner's package and registers here.
//
// A projector turns events into rows of tables it owns. Its tables are
// created only by goose migrations (internal/store/migrations), never by the
// projector, and a rebuild deletes their rows and replays every event from
// seq 0. Projectors must therefore be deterministic functions of the event
// sequence, and must skip unknown types and versions instead of failing
// (return [ErrSkip]), so an older binary can run on a newer log.
//
// Use projtest to test a projector against real SQLite.
package projections

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/thegoldenmule/tally/internal/events"
)

// Projector maintains one projection.
type Projector interface {
	// Name is unique and stable; it keys projection_checkpoints.
	Name() string
	// SchemaVersion changes whenever the projector's output for the same
	// events changes; a change triggers a rebuild at startup.
	SchemaVersion() int
	// Handles lists the event types Apply wants. Apply is called only for these.
	Handles() []string
	// Tables lists the tables the projector owns; a rebuild runs DELETE FROM
	// on each (in reverse order, for foreign keys) before replaying.
	Tables() []string
	// Apply applies one event inside tx. Return an error wrapping [ErrSkip]
	// for events it cannot interpret (for example events.ErrUnknownVersion);
	// any other error aborts the transaction.
	Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error
}

// ErrSkip marks an event a projector skipped on purpose. The framework counts
// skips per projector and type and shows them in `doctor`.
var ErrSkip = errors.New("projections: event skipped")

// Skip wraps err (typically from events.Decode) as a skip.
func Skip(err error) error { return fmt.Errorf("%w: %w", ErrSkip, err) }

// Registry holds the projectors of one daemon, in registration order.
type Registry struct {
	mu     sync.RWMutex
	list   []Projector
	frozen bool // set by Freeze (store.Open); Register then fails
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Register adds p. Names must be unique.
func (r *Registry) Register(p Projector) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return fmt.Errorf("%w: cannot register %q", ErrFrozen, p.Name())
	}
	for _, q := range r.list {
		if q.Name() == p.Name() {
			return fmt.Errorf("projections: %q registered twice", p.Name())
		}
	}
	r.list = append(r.list, p)
	return nil
}

// Projectors returns the projectors in registration order.
func (r *Registry) Projectors() []Projector {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.list)
}

// Get returns the projector named name.
func (r *Registry) Get(name string) (Projector, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.list {
		if p.Name() == name {
			return p, true
		}
	}
	return nil, false
}

// For returns the projectors whose Handles include eventType, in registration order.
func (r *Registry) For(eventType string) []Projector {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Projector
	for _, p := range r.list {
		if slices.Contains(p.Handles(), eventType) {
			out = append(out, p)
		}
	}
	return out
}

// SkipKey identifies a skip counter.
type SkipKey struct {
	Projector string
	Type      string
}

// Apply runs every projector that handles env.Type inside tx and records
// skips in skipped (which may be nil). It is the per-event step the real
// framework and projtest share; checkpoints are the caller's job.
func (r *Registry) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope, skipped map[SkipKey]int) error {
	for _, p := range r.For(env.Type) {
		err := p.Apply(ctx, tx, env)
		switch {
		case err == nil:
		case errors.Is(err, ErrSkip):
			if skipped != nil {
				skipped[SkipKey{p.Name(), env.Type}]++
			}
		default:
			return fmt.Errorf("projections: %s applying %s seq %d: %w", p.Name(), env.Type, env.Seq, err)
		}
	}
	return nil
}

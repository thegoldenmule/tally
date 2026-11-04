// Package projtest is a test harness for projectors (C6, PLAN.md §5.4): it
// opens a private in-memory SQLite database with the given goose migrations,
// turns drafts into envelopes with the in-memory store fake, replays them
// through the projectors in one transaction per event, and can rebuild
// (delete the projectors' rows, replay everything) so tests can assert that
// replay equals incremental application.
package projtest

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"slices"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/migrations"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// Harness replays events into SQLite through a set of projectors.
type Harness struct {
	t testing.TB
	// DB is the migrated in-memory database the projectors write to.
	DB *sql.DB
	// Registry holds the projectors under test.
	Registry *projections.Registry
	// Store turns drafts into envelopes (seq, stream versions, ids).
	Store *storetest.Memory
	// Skipped counts ErrSkip results per projector and event type.
	Skipped map[projections.SkipKey]int

	replayed []events.Envelope
}

// New returns a harness using every migration in migrations.FS.
func New(t testing.TB, ps ...projections.Projector) *Harness {
	t.Helper()
	return NewWith(t, migrations.FS, ps...)
}

// NewWith returns a harness using the migrations in fsys (a goose directory).
func NewWith(t testing.TB, fsys fs.FS, ps ...projections.Projector) *Harness {
	t.Helper()
	h := &Harness{
		t: t, DB: storetest.OpenSQLiteWith(t, fsys), Registry: projections.NewRegistry(),
		Store: storetest.NewMemory(), Skipped: map[projections.SkipKey]int{},
	}
	for _, p := range ps {
		if err := h.Registry.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// Append appends drafts to the in-memory store and replays the resulting
// envelopes. It returns the envelopes.
func (h *Harness) Append(drafts ...events.Draft) []events.Envelope {
	h.t.Helper()
	envs, err := h.Store.Append(context.Background(), drafts)
	if err != nil {
		h.t.Fatal(err)
	}
	h.Replay(envs...)
	return envs
}

// Replay applies envelopes in the given order, one transaction per envelope,
// failing the test on any non-skip error.
func (h *Harness) Replay(envs ...events.Envelope) {
	h.t.Helper()
	if err := h.replay(envs); err != nil {
		h.t.Fatal(err)
	}
	h.replayed = append(h.replayed, envs...)
}

func (h *Harness) replay(envs []events.Envelope) error {
	ctx := context.Background()
	for _, env := range envs {
		tx, err := h.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if err := h.Registry.Apply(ctx, tx, env, h.Skipped); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Rebuild deletes every row of every projector's tables (tables in reverse
// order) and replays everything replayed so far, as the framework does after
// a schema-version change.
func (h *Harness) Rebuild() {
	h.t.Helper()
	ctx := context.Background()
	tx, err := h.DB.BeginTx(ctx, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, p := range h.Registry.Projectors() {
		tables := slices.Clone(p.Tables())
		slices.Reverse(tables)
		for _, tbl := range tables {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("DELETE FROM %q", tbl)); err != nil {
				_ = tx.Rollback()
				h.t.Fatalf("rebuild %s: %v", p.Name(), err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		h.t.Fatal(err)
	}
	clear(h.Skipped)
	if err := h.replay(h.replayed); err != nil {
		h.t.Fatal(err)
	}
}

// Dump returns every row of table as strings, ordered by all columns, for
// comparing a rebuilt projection with an incremental one.
func (h *Harness) Dump(table string) [][]string {
	h.t.Helper()
	rows, err := h.DB.Query(fmt.Sprintf("SELECT * FROM %q", table))
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out [][]string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			h.t.Fatal(err)
		}
		row := make([]string, len(cols))
		for i, v := range vals {
			if v.Valid {
				row[i] = v.String
			} else {
				row[i] = "NULL"
			}
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		h.t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b []string) int { return slices.Compare(a, b) })
	return out
}

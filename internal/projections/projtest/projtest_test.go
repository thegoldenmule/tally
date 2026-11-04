package projtest

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"reflect"
	"testing"
	"testing/fstest"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/migrations"
)

// gapsProjector is a toy projector over gap.marked / gap.unmarked.
type gapsProjector struct{}

func (gapsProjector) Name() string       { return "test_gaps" }
func (gapsProjector) SchemaVersion() int { return 1 }
func (gapsProjector) Handles() []string {
	return []string{events.TypeGapMarked, events.TypeGapUnmarked}
}
func (gapsProjector) Tables() []string { return []string{"test_gaps"} }
func (gapsProjector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, _, err := events.Decode(env)
	if err != nil {
		return projections.Skip(err)
	}
	switch p := v.(type) {
	case events.GapMarkedV1:
		_, err = tx.ExecContext(ctx, `INSERT INTO test_gaps (gap_id, kind, seq) VALUES (?, ?, ?)`, p.GapID, string(p.Kind), env.Seq)
	case events.GapUnmarkedV1:
		_, err = tx.ExecContext(ctx, `DELETE FROM test_gaps WHERE gap_id = ?`, p.GapID)
	}
	return err
}

// testMigrations is migrations.FS plus a test-only table.
func testMigrations(t *testing.T) fs.FS {
	core, err := fs.ReadFile(migrations.FS, "00001_init.sql")
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{
		"00001_init.sql": {Data: core},
		"00002_test_gaps.sql": {Data: []byte(`-- +goose Up
CREATE TABLE test_gaps (gap_id TEXT PRIMARY KEY, kind TEXT NOT NULL, seq INTEGER NOT NULL);
-- +goose Down
DROP TABLE test_gaps;
`)},
	}
}

func gapDraft(t *testing.T, id string, kind model.GapKind) events.Draft {
	d, err := events.NewDraft(events.DayStream(model.MustParseLocalDate("2026-11-02")),
		events.GapMarkedV1{GapID: id, Start: time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC), End: time.Date(2026, 11, 2, 18, 30, 0, 0, time.UTC), Kind: kind},
		events.Meta{Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestHarnessReplayAndRebuild(t *testing.T) {
	h := NewWith(t, testMigrations(t), gapsProjector{})
	unmark, err := events.NewDraft("day:2026-11-02", events.GapUnmarkedV1{GapID: "g1"}, events.Meta{Source: events.SourceUser})
	if err != nil {
		t.Fatal(err)
	}
	future := events.Draft{Stream: "day:2026-11-02", Type: events.TypeGapMarked, TypeVersion: 9, Source: events.SourceUser, Data: []byte(`{}`)}
	h.Append(gapDraft(t, "g1", model.GapBreak), gapDraft(t, "g2", model.GapPersonal), unmark, future)

	incremental := h.Dump("test_gaps")
	if len(incremental) != 1 || incremental[0][0] != "g2" {
		t.Fatalf("rows %v", incremental)
	}
	if h.Skipped[projections.SkipKey{Projector: "test_gaps", Type: events.TypeGapMarked}] != 1 {
		t.Fatalf("skips %v", h.Skipped)
	}
	h.Rebuild()
	if got := h.Dump("test_gaps"); !reflect.DeepEqual(got, incremental) {
		t.Fatalf("replay %v != incremental %v", got, incremental)
	}
}

type failing struct{ gapsProjector }

func (failing) Name() string { return "failing" }
func (failing) Apply(context.Context, *sql.Tx, events.Envelope) error {
	return errors.New("boom")
}

func TestRegistry(t *testing.T) {
	r := projections.NewRegistry()
	if err := r.Register(gapsProjector{}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(gapsProjector{}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if err := r.Register(failing{}); err != nil {
		t.Fatal(err)
	}
	if got := len(r.For(events.TypeGapMarked)); got != 2 {
		t.Fatalf("For = %d", got)
	}
	if len(r.For(events.TypeEntryCreated)) != 0 {
		t.Fatal("unexpected handler")
	}
	if p, ok := r.Get("failing"); !ok || p.Name() != "failing" {
		t.Fatal("Get")
	}
	db := New(t).DB
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	err = r.Apply(context.Background(), tx, events.Envelope{Type: events.TypeGapMarked, TypeVersion: 9}, nil)
	if err == nil || errors.Is(err, projections.ErrSkip) {
		t.Fatalf("non-skip error not returned: %v", err)
	}
}

package store

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// The writer's statement cache: texts first seen in a command are
// prepared on the pool afterwards and bound into later commands; a text
// that does not prepare fails its own call only; reads inside a command
// see the command's own writes.
func TestStatementCache(t *testing.T) {
	ctx := context.Background()
	d, err := Open(ctx, filepath.Join(t.TempDir(), "tally.db"), Options{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	appendOne := func(id string) {
		t.Helper()
		dr, err := events.NewDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: id}, events.Meta{ID: id, Source: events.SourceSystem})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
			t.Fatal(err)
		}
	}
	appendOne("01JBQ0000000000000000000A1")
	d.wc.mu.Lock()
	n := len(d.wc.stmts)
	d.wc.mu.Unlock()
	if n == 0 {
		t.Fatal("no statements cached after a command")
	}
	appendOne("01JBQ0000000000000000000A2")
	appendOne("01JBQ0000000000000000000A1") // idempotent: GetEventByID through the cache
	if got, _ := d.MaxSeq(ctx); got != 2 {
		t.Fatalf("max seq %d, want 2", got)
	}

	_, err = d.Command(ctx, func(ctx context.Context, tx Tx) ([]events.Draft, error) {
		if _, err := tx.DB().ExecContext(ctx, "NOT SQL"); err == nil {
			t.Error("bad SQL ran")
		}
		if err := tx.DB().QueryRowContext(ctx, "SELECT nope FROM nowhere").Scan(new(int)); err == nil {
			t.Error("bad query ran")
		}
		dr, err := events.NewDraft(events.SystemStream, events.SystemDaemonStartedV1{Version: "x"}, events.Meta{ID: "01JBQ0000000000000000000A3", Source: events.SourceSystem})
		return []events.Draft{dr}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Command(ctx, func(ctx context.Context, tx Tx) ([]events.Draft, error) {
		v, err := db.New(tx.DB()).StreamVersion(ctx, events.SystemStream)
		if err != nil || v != 3 {
			t.Errorf("stream version in command: %d %v", v, err)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if done, err := d.Rebuild(ctx); err != nil || len(done) != 0 {
		t.Fatalf("rebuild with no projectors: %v %v", done, err)
	}
}

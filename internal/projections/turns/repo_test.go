package turns

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// Use captured identity even when the catalog has a different repo for the cwd.
func TestTranscriptUsesRecordedRepo(t *testing.T) {
	ctx := context.Background()
	conn := storetest.OpenSQLite(t)
	for _, r := range []struct{ id, root string }{{"outer", "/src/mono"}, {"inner", "/src/mono/svc"}, {"other", "/src/monolith"}} {
		if _, err := conn.Exec(`INSERT INTO repos (id, root, first_seen, last_seen) VALUES (?, ?, '', '')`, r.id, r.root); err != nil {
			t.Fatal(err)
		}
	}
	reg := projections.NewRegistry()
	if err := reg.Register(New()); err != nil {
		t.Fatal(err)
	}
	mem := storetest.NewMemory()
	apply := func(uuid, cwd, repoID string, at time.Duration) {
		tr := events.ClaudeTranscriptSeenV1{SessionID: "s", UUID: uuid, Timestamp: tt0.Add(at), LineType: "user", PromptID: "p-" + uuid,
			PromptSource: "typed", Cwd: cwd, RepoID: repoID}
		d, err := events.NewDraft(events.SessionStream("s"), tr, events.Meta{Source: events.SourceBackfill, OccurredAt: tt0.Add(at)})
		if err != nil {
			t.Fatal(err)
		}
		envs, err := mem.Append(ctx, []events.Draft{d})
		if err != nil {
			t.Fatal(err)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := reg.Apply(ctx, tx, envs[0], nil); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	apply("u1", "/src/mono/svc/api", "captured", 0)
	apply("u2", "/src/mono/docs", "", time.Minute)
	apply("u3", "/src/monolith-x", "", 2*time.Minute)
	ts, err := List(ctx, conn, tt0.Add(-time.Hour), tt0.Add(time.Hour))
	if err != nil || len(ts) != 3 {
		t.Fatalf("turns %+v %v", ts, err)
	}
	if ts[0].Segments[0].RepoID != "captured" || ts[1].Segments[0].RepoID != "" || ts[2].Segments[0].RepoID != "" {
		t.Fatalf("repos %q %q %q", ts[0].Segments[0].RepoID, ts[1].Segments[0].RepoID, ts[2].Segments[0].RepoID)
	}
}

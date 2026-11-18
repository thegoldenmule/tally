package daymodel_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/hook"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/turns"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/store"
)

func TestTranscriptWorktreeAttributionSurvivesLaterHookAndReplay(t *testing.T) {
	ctx := context.Background()
	tmp := gitmeta.CanonicalRoot(t.TempDir())
	main, checkout := filepath.Join(tmp, "repo"), filepath.Join(tmp, "external")
	entry := filepath.Join(main, ".git", "worktrees", "external")
	transcripts := filepath.Join(tmp, "projects")
	transcript := filepath.Join(transcripts, "external", "old.jsonl")
	at := time.Date(2026, 11, 18, 12, 0, 0, 0, time.Local).UTC()
	line, err := json.Marshal(map[string]any{"type": "user", "sessionId": "old", "uuid": "u1", "promptSource": "typed",
		"timestamp": at, "cwd": checkout, "gitBranch": "historical"})
	if err != nil {
		t.Fatal(err)
	}
	for p, data := range map[string]string{
		filepath.Join(entry, "commondir"): "../..\n",
		filepath.Join(entry, "gitdir"):    filepath.Join(checkout, ".git") + "\n",
		filepath.Join(entry, "HEAD"):      "ref: refs/heads/current\n",
		filepath.Join(checkout, ".git"):   "gitdir: " + entry + "\n",
		transcript:                        string(line) + "\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.Open(ctx, filepath.Join(tmp, "tally.db"), store.Options{Projections: reg, UnsafeFastTestIO: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })

	bf := claude.NewBackfill(claude.BackfillOptions{Appender: d, Read: d.ReadDB(), Write: d.WriteDB(),
		FallbackRoots: func() []string { return []string{transcripts} }})
	if _, err := bf.Pass(ctx); err != nil {
		t.Fatal(err)
	}
	b := daymodel.Builder{DB: d.ReadDB()}
	date := model.MustParseLocalDate("2026-11-18")
	before, err := b.Snapshot(ctx, date)
	if err != nil || len(before.Inputs.Turns) != 1 {
		t.Fatalf("backfilled turns: %+v, %v", before.Inputs.Turns, err)
	}
	want := model.TurnSegment{At: at, Cwd: checkout, RepoRoot: checkout, RepoID: model.RepoIDForRoot(main),
		CommonRoot: main, CheckoutID: model.RepoIDForRoot(checkout), Branch: "historical"}
	if got := before.Inputs.Turns[0].Segments; !reflect.DeepEqual(got, []model.TurnSegment{want}) {
		t.Fatalf("backfill before any hook: %+v, want %+v", got, want)
	}
	g := hook.FindGit(checkout)
	if g == nil {
		t.Fatal("hook did not find the checkout")
	}
	h := events.ClaudeHookV1{HookEvent: "UserPromptSubmit", SessionID: "new", PromptID: "p2", Cwd: checkout,
		RepoRoot: g.RepoRoot, RepoID: g.RepoID, CommonRoot: g.CommonRoot, CheckoutID: g.CheckoutID, Branch: g.Branch}
	draft, err := events.NewDraft(events.SessionStream(h.SessionID), h, events.Meta{OccurredAt: at.Add(time.Minute), Source: events.SourceHook})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Append(ctx, []events.Draft{draft}); err != nil {
		t.Fatal(err)
	}
	incremental, err := b.Snapshot(ctx, date)
	if err != nil || len(incremental.Inputs.Turns) != 2 {
		t.Fatalf("incremental turns: %+v, %v", incremental.Inputs.Turns, err)
	}
	if err := os.RemoveAll(checkout); err != nil {
		t.Fatal(err)
	}
	for _, names := range [][]string{{turns.Name}, nil} {
		if _, err := d.Rebuild(ctx, names...); err != nil {
			t.Fatal(err)
		}
		rebuilt, err := b.Snapshot(ctx, date)
		if err != nil || rebuilt.Hash != incremental.Hash || !reflect.DeepEqual(rebuilt.Inputs, incremental.Inputs) {
			t.Fatalf("rebuild %v hash %q, want %q: %v", names, rebuilt.Hash, incremental.Hash, err)
		}
	}
}

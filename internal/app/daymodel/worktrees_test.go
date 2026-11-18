package daymodel_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/store"
)

func TestLegacyWorktreesKeepTheirRulesAfterRebuild(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	main := filepath.Join(tmp, "repo")
	nested := filepath.Join(main, ".claude", "worktrees", "agent")
	external := filepath.Join(tmp, "external")
	for name, checkout := range map[string]string{"agent": nested, "external": external} {
		gitDir := filepath.Join(main, ".git", "worktrees", name)
		for p, text := range map[string]string{
			filepath.Join(gitDir, "commondir"): "../..\n",
			filepath.Join(checkout, ".git"):    "gitdir: " + gitDir + "\n",
		} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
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
	date := model.MustParseLocalDate("2026-11-18")
	start := time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC)
	var drafts []events.Draft
	add := func(stream string, payload any, at time.Time) {
		t.Helper()
		d, err := events.NewDraft(stream, payload, events.Meta{OccurredAt: at, Source: events.SourceHook})
		if err != nil {
			t.Fatal(err)
		}
		drafts = append(drafts, d)
	}
	mainID := model.RepoIDForRoot(main)
	addRule := func(id string, kind model.RuleMatchKind, value string) {
		add(events.RuleStream(id), events.RuleCreatedV1{Rule: model.Rule{ID: id, Enabled: true, Priority: 100,
			Match: model.RuleMatch{Kind: kind, Value: value}, Then: model.RuleThen{ProjectID: id}}}, start)
	}
	addRule("main", model.MatchRepo, mainID)
	addRule("directory", model.MatchDir, nested)
	addRule("legacy", model.MatchRepo, model.RepoIDForRoot(external))
	checkouts := []struct{ root, branch, rule string }{
		{nested, "ui/block-popovers", "directory"},
		{external, "release/1", "legacy"},
		{main, "main", "main"},
	}
	for n, c := range checkouts {
		id := model.RepoIDForRoot(c.root)
		at := start.Add(time.Duration(n) * 15 * time.Minute)
		add(events.RepoStream(id), events.RepoDiscoveredV1{Root: c.root}, at)
		h := events.ClaudeHookV1{HookEvent: "UserPromptSubmit", SessionID: c.rule, PromptID: c.rule,
			Cwd: c.root, RepoRoot: c.root, RepoID: id, Branch: c.branch}
		add(events.SessionStream(h.SessionID), h, at)
		h.HookEvent = "Stop"
		add(events.SessionStream(h.SessionID), h, at.Add(12*time.Minute))
		commit := model.Commit{RepoID: id, SHA: "shared", AuthorTime: start.Add(time.Minute), CommitterTime: start.Add(time.Minute)}
		if n == 0 {
			commit.FilesChanged = []string{"popover.tsx"}
		}
		add(events.RepoStream(id), events.GitCommitSeenV1{Commit: commit}, commit.AuthorTime)
	}
	if _, err := d.Append(ctx, drafts); err != nil {
		t.Fatal(err)
	}
	b := daymodel.Builder{DB: d.ReadDB()}
	before, err := b.Day(ctx, date)
	if err != nil || len(before.Lanes.Agents) != 3 {
		t.Fatalf("before upgrade: lanes %+v: %v", before.Lanes.Agents, err)
	}
	if err := repos.RecordWorktrees(ctx, d.ReadDB(), d); err != nil {
		t.Fatal(err)
	}
	after, err := b.Day(ctx, date)
	if err != nil || after.InputsHash == before.InputsHash || len(after.Lanes.Agents) != 1 {
		t.Fatalf("after upgrade: lanes %+v: %v", after.Lanes.Agents, err)
	}
	lane := after.Lanes.Agents[0]
	if lane.Key != mainID || lane.RepoRoot != main || lane.Label != "repo" {
		t.Fatalf("canonical lane %+v", lane)
	}
	var got []string
	for _, block := range lane.Blocks {
		if block.Kind == model.ActivityTurn {
			got = append(got, block.Branch, block.CheckoutRoot, block.RuleID)
		}
	}
	want := []string{"ui/block-popovers", nested, "directory", "release/1", external, "legacy", "main", "", "main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("turn evidence and rules %v, want %v", got, want)
	}
	snap, err := b.Snapshot(ctx, date)
	if err != nil || len(snap.Inputs.Commits) != 1 || snap.Inputs.Commits[0].RepoID != mainID ||
		!reflect.DeepEqual(snap.Inputs.Commits[0].FilesChanged, []string{"popover.tsx"}) {
		t.Fatalf("historical commits %+v: %v", snap.Inputs.Commits, err)
	}
	for _, checkout := range []string{nested, external} {
		if err := os.Remove(filepath.Join(checkout, ".git")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Rebuild(ctx); err != nil {
		t.Fatal(err)
	}
	rebuilt, err := b.Snapshot(ctx, date)
	if err != nil || rebuilt.Hash != snap.Hash {
		t.Fatalf("rebuilt hash %q, want %q: %v", rebuilt.Hash, snap.Hash, err)
	}
}

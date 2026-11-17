package repos

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
)

func TestRepos(t *testing.T) {
	h := projtest.New(t, New())
	root := "/Users/me/src/acme-api"
	id := model.RepoIDForRoot(root)
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	hook := func(at time.Time) events.Draft {
		d, err := events.NewDraft(events.SessionStream("s"), events.ClaudeHookV1{HookEvent: "PostToolUse", SessionID: "s",
			RepoRoot: root, RepoID: id}, events.Meta{Source: events.SourceHook, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	repo := func(v any, at time.Time) events.Draft {
		d, err := events.NewDraft(events.RepoStream(id), v, events.Meta{Source: events.SourceHook, OccurredAt: at})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	// A hook event before repo.discovered, then one earlier than both.
	h.Append(hook(t0.Add(time.Hour)),
		repo(events.RepoDiscoveredV1{Root: root, Name: "acme-api", RemoteURL: "https://example.com/a.git", UserEmail: "me@example.com"}, t0),
		hook(t0.Add(2*time.Hour)),
		repo(events.RepoUpdatedV1{Ignored: true}, t0.Add(5*time.Hour)),
	)
	got, err := List(context.Background(), h.DB)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("repos %+v", got)
	}
	r := got[0]
	if r.ID != id || r.Name != "acme-api" || r.RemoteURL == "" || r.UserEmail != "me@example.com" || !r.Ignored ||
		!r.FirstSeen.Equal(t0) || !r.LastSeen.Equal(t0.Add(2*time.Hour)) {
		t.Fatalf("repo %+v", r)
	}
	// Hook events outside git are ignored.
	d, _ := events.NewDraft(events.SessionStream("s"), events.ClaudeHookV1{HookEvent: "Stop", SessionID: "s"}, events.Meta{Source: events.SourceHook})
	h.Append(d)
	if got, _ := List(context.Background(), h.DB); len(got) != 1 {
		t.Fatal("non-git hook created a repo")
	}
}

// A Codex line in a repo widens first/last seen at the line's own time.
func TestCodexTouchesRepo(t *testing.T) {
	h := projtest.New(t, New())
	root := "/Users/me/src/acme-web"
	t0 := time.Date(2026, 11, 2, 15, 0, 0, 0, time.UTC)
	line := func(at time.Time, root string) events.Draft {
		d, err := events.NewDraft(events.CodexStream("r"), events.CodexRolloutSeenV1{Kind: events.CodexKindActivity, ThreadID: "r",
			RootThreadID: "r", At: at, Cwd: root, RepoRoot: root}, events.Meta{Source: events.SourceRollout, OccurredAt: t0.Add(48 * time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	h.Append(line(t0.Add(time.Hour), root), line(t0, root), line(t0.Add(30*time.Minute), ""))
	got, err := List(context.Background(), h.DB)
	if err != nil || len(got) != 1 {
		t.Fatalf("repos %+v %v", got, err)
	}
	if r := got[0]; r.ID != model.RepoIDForRoot(root) || r.Name != "acme-web" || !r.FirstSeen.Equal(t0) || !r.LastSeen.Equal(t0.Add(time.Hour)) {
		t.Fatalf("repo %+v", r)
	}
}

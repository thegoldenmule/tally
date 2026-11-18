package repos

import (
	"context"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Index is the repository catalog and its links from legacy checkout IDs.
type Index struct {
	Repos   []model.Repo
	Aliases map[string]string
}

// ID maps a legacy checkout repo ID to the shared repo ID.
func (i Index) ID(id string) string {
	if shared := i.Aliases[id]; shared != "" {
		return shared
	}
	return id
}

// List returns one row per repository, even when only linked checkouts
// have been observed.
func List(ctx context.Context, q db.DBTX) ([]model.Repo, error) {
	i, err := Load(ctx, q)
	return i.Repos, err
}

// Load joins original repo rows with the links recorded in the event log.
// This leaves existing repo streams, commit events, and rules intact.
func Load(ctx context.Context, q db.DBTX) (Index, error) {
	rows, err := listCheckouts(ctx, q)
	if err != nil {
		return Index{}, err
	}
	links, err := db.New(q).ListRepoWorktrees(ctx)
	if err != nil {
		return Index{}, err
	}
	i := Index{Repos: make([]model.Repo, 0, len(rows)), Aliases: make(map[string]string, len(links))}
	byRoot := make(map[string]string, len(links))
	for _, link := range links {
		byRoot[link.CheckoutRoot] = link.CommonRoot
		i.Aliases[model.RepoIDForRoot(link.CheckoutRoot)] = model.RepoIDForRoot(link.CommonRoot)
	}
	byID := make(map[string]model.Repo, len(rows))
	for _, r := range rows {
		if byRoot[r.Root] == "" {
			byID[r.ID] = r
		}
	}
	for _, r := range rows {
		root := byRoot[r.Root]
		if root == "" {
			continue
		}
		id := model.RepoIDForRoot(root)
		i.Aliases[r.ID] = id
		main := byID[id]
		main.ID = id
		if main.Root == "" {
			main.Root, main.Name = root, baseName(root)
		}
		if main.RemoteURL == "" {
			main.RemoteURL = r.RemoteURL
		}
		if main.UserEmail == "" {
			main.UserEmail = r.UserEmail
		}
		if main.FirstSeen.IsZero() || (!r.FirstSeen.IsZero() && r.FirstSeen.Before(main.FirstSeen)) {
			main.FirstSeen = r.FirstSeen
		}
		if r.LastSeen.After(main.LastSeen) {
			main.LastSeen = r.LastSeen
		}
		byID[id] = main
	}
	for _, r := range byID {
		i.Repos = append(i.Repos, r)
	}
	slices.SortFunc(i.Repos, func(a, b model.Repo) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return i, nil
}

// RecordWorktrees upgrades pre-link observations while their Git metadata
// is available. The event makes the link survive checkout removal, import
// and projection rebuilds. A checkout without metadata remains as recorded.
func RecordWorktrees(ctx context.Context, q db.DBTX, appender store.Appender) error {
	rows, err := listCheckouts(ctx, q)
	if err != nil {
		return err
	}
	links, err := db.New(q).ListRepoWorktrees(ctx)
	if err != nil {
		return err
	}
	known := make(map[string]bool, len(links))
	for _, link := range links {
		known[link.CheckoutRoot] = true
	}
	var drafts []events.Draft
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if known[r.Root] {
			continue
		}
		root := gitmeta.MainRoot(r.Root)
		if root == "" {
			continue
		}
		seen := r.FirstSeen
		if seen.IsZero() {
			seen = r.LastSeen
		}
		d, err := events.NewDraft(events.RepoStream(r.ID), events.RepoDiscoveredV1{
			Root: r.Root, CommonRoot: root, Name: r.Name, RemoteURL: r.RemoteURL, UserEmail: r.UserEmail,
		}, events.Meta{ID: "repo-worktree:" + r.ID + ":" + model.RepoIDForRoot(root), OccurredAt: seen, Source: events.SourceGit})
		if err != nil {
			return err
		}
		drafts = append(drafts, d)
	}
	if len(drafts) == 0 {
		return nil
	}
	_, err = appender.Append(ctx, drafts)
	return err
}

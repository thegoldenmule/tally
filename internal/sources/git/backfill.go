package git

import (
	"context"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// BackfillMainRoots runs after projection replay and before the daemon starts
// its sources. Unavailable checkouts are left for the next startup.
func BackfillMainRoots(ctx context.Context, d *store.DB, at time.Time) error {
	repos, err := db.New(d.ReadDB()).ReposWithoutMainRoot(ctx)
	if err != nil {
		return err
	}
	meta := events.Meta{Source: events.SourceGit, Actor: events.ActorDaemon, OccurredAt: at}
	var drafts []events.Draft
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			return err
		}
		root := MainRoot(repo.Root)
		if root == "" {
			continue
		}
		draft, err := events.NewDraft(events.RepoStream(repo.ID), events.RepoMainRootResolvedV1{MainRoot: root}, meta)
		if err != nil {
			return err
		}
		drafts = append(drafts, draft)
	}
	if len(drafts) == 0 {
		return nil
	}
	_, err = d.Append(ctx, drafts)
	return err
}

package git

import (
	"context"
	"path/filepath"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// reconcileWorktree records layout changes independently of the checkout's commit scan.
func (s *Scanner) reconcileWorktree(ctx context.Context, r model.Repo, previous db.CurrentWorktreeLinksRow) error {
	root := gitmeta.WorktreeCommon(r.Root)
	if filepath.Base(root) == ".git" {
		root = filepath.Dir(root)
	}
	mainID := ""
	if root != "" {
		mainID = model.RepoIDForRoot(root)
	}
	if previous.MainRepoID == mainID && (mainID == "" || previous.CheckoutRoot == r.Root) {
		return nil
	}

	at := s.opts.Now().UTC()
	meta := events.Meta{OccurredAt: at, Source: events.SourceGit}
	var drafts []events.Draft
	if previous.MainRepoID != "" {
		d, err := events.NewDraft(events.RepoStream(r.ID), events.RepoWorktreeUnlinkedV1{WorktreeRepoID: r.ID, At: at}, meta)
		if err != nil {
			return err
		}
		drafts = append(drafts, d)
	}
	if mainID != "" {
		d, err := events.NewDraft(events.RepoStream(r.ID), events.RepoWorktreeLinkedV1{WorktreeRepoID: r.ID, MainRepoID: mainID, MainRoot: root, CheckoutRoot: r.Root, At: at}, meta)
		if err != nil {
			return err
		}
		drafts = append(drafts, d)
	}
	_, err := s.opts.Appender.Append(ctx, drafts)
	return err
}

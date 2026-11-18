// Package repos is the repos projector (PLAN.md §5.4): one row per git
// repository, from repo.discovered (root, remote, name, user email),
// repo.updated (the user's ignore toggle), and claude.hook and
// codex.rollout_seen (first and last activity).
package repos

import (
	"context"
	"database/sql"
	"path"
	"path/filepath"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name.
const Name = "repos"

// Projector maintains the repos table.
type Projector struct{}

// New returns the repos projector.
func New() Projector { return Projector{} }

// Name implements projections.Projector.
func (Projector) Name() string { return Name }

// SchemaVersion implements projections.Projector. Version 3 records worktree links.
func (Projector) SchemaVersion() int { return 3 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeRepoDiscovered, events.TypeRepoUpdated, events.TypeClaudeHook, events.TypeCodexRolloutSeen}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"repos", "repo_worktrees"} }

// Apply implements projections.Projector. Events may arrive in any order
// (a hook event before its repo.discovered): each one upserts only the
// fields it owns, and first_seen/last_seen widen to cover every event.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	v, err := pjutil.Decode(env)
	if err != nil {
		return err
	}
	q := projections.Queries(ctx, tx)
	switch p := v.(type) {
	case events.ClaudeHookV1:
		return touch(ctx, q, p.RepoID, p.RepoRoot, p.CommonRoot, env.OccurredAt)
	case events.CodexRolloutSeenV1:
		at := p.At
		if at.IsZero() {
			at = env.OccurredAt
		}
		return touch(ctx, q, p.RepoID, p.RepoRoot, p.CommonRoot, at)
	case events.RepoDiscoveredV1:
		id, err := pjutil.StreamID(env, "repo")
		if err != nil {
			return err
		}
		if err := recordLink(ctx, q, p.Root, p.CommonRoot); err != nil {
			return err
		}
		return upsert(ctx, q, id, env.OccurredAt, func(r *db.Repo) {
			r.Root, r.RemoteUrl, r.UserEmail = p.Root, p.RemoteURL, p.UserEmail
			r.Name = p.Name
			if r.Name == "" {
				r.Name = baseName(p.Root)
			}
		})
	case events.RepoUpdatedV1:
		id, err := pjutil.StreamID(env, "repo")
		if err != nil {
			return err
		}
		return upsert(ctx, q, id, time.Time{}, func(r *db.Repo) { r.Ignored = pjutil.Int(p.Ignored) })
	}
	return nil
}

func touch(ctx context.Context, q *db.Queries, id, root, commonRoot string, at time.Time) error {
	if root == "" {
		return nil
	}
	if commonRoot != "" {
		if err := recordLink(ctx, q, root, commonRoot); err != nil {
			return err
		}
		root, id = commonRoot, model.RepoIDForRoot(commonRoot)
	} else if id == "" {
		id = model.RepoIDForRoot(root)
	}
	return q.TouchRepo(ctx, db.TouchRepoParams{ID: id, Root: root, Name: baseName(root), Seen: pjutil.Time(at)})
}

func recordLink(ctx context.Context, q *db.Queries, checkout, common string) error {
	if checkout == "" || common == "" || checkout == common {
		return nil
	}
	return q.UpsertRepoWorktree(ctx, db.UpsertRepoWorktreeParams{CheckoutRoot: checkout, CommonRoot: common})
}

// baseName is the last element of a slash- or OS-separated root.
func baseName(root string) string {
	return path.Base(filepath.ToSlash(root))
}

// upsert loads (or starts) the row, widens first/last seen to at (unless at
// is zero), applies set and saves it.
func upsert(ctx context.Context, q *db.Queries, id string, at time.Time, set func(*db.Repo)) error {
	r, err := q.GetRepo(ctx, id)
	switch {
	case pjutil.NotFound(err):
		r = db.Repo{ID: id}
	case err != nil:
		return err
	}
	if !at.IsZero() {
		ts := pjutil.Time(at)
		if r.FirstSeen == "" || ts < r.FirstSeen {
			r.FirstSeen = ts
		}
		if r.LastSeen == "" || ts > r.LastSeen {
			r.LastSeen = ts
		}
	}
	set(&r)
	return q.UpsertRepo(ctx, db.UpsertRepoParams(r))
}

// listCheckouts returns the original repo rows, including legacy checkout IDs.
func listCheckouts(ctx context.Context, q db.DBTX) ([]model.Repo, error) {
	rows, err := db.New(q).ListRepos(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Repo, 0, len(rows))
	for _, r := range rows {
		m := model.Repo{ID: r.ID, Root: r.Root, RemoteURL: r.RemoteUrl, Name: r.Name, UserEmail: r.UserEmail, Ignored: pjutil.Bool(r.Ignored)}
		if m.FirstSeen, err = pjutil.ParseTime(r.FirstSeen); err != nil {
			return nil, err
		}
		if m.LastSeen, err = pjutil.ParseTime(r.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

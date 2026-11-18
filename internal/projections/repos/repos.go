// Package repos is the repos projector (PLAN.md §5.4): one row per git
// repository, from repo.discovered (root, remote, name, user email),
// repo.updated (the user's ignore toggle), and claude.hook and
// codex.rollout_seen (first and last activity).
package repos

import (
	"cmp"
	"context"
	"database/sql"
	"path"
	"path/filepath"
	"slices"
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

// SchemaVersion implements projections.Projector. Version 2
// (wp/codex-projections) adds codex.rollout_seen.
func (Projector) SchemaVersion() int { return 2 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeRepoDiscovered, events.TypeRepoUpdated, events.TypeClaudeHook, events.TypeCodexRolloutSeen}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"repos"} }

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
		if p.RepoRoot == "" {
			return nil
		}
		id := p.RepoID
		if id == "" {
			id = model.RepoIDForRoot(p.RepoRoot)
		}
		// upsert's rules for a hook event in one statement (WP P5-perf).
		return q.TouchRepo(ctx, db.TouchRepoParams{ID: id, Root: p.RepoRoot, Name: baseName(p.RepoRoot), Seen: pjutil.Time(env.OccurredAt)})
	case events.CodexRolloutSeenV1:
		// A Codex line in a repo widens its first/last seen like a hook
		// event, at the line's exact time.
		if p.RepoRoot == "" {
			return nil
		}
		id := p.RepoID
		if id == "" {
			id = model.RepoIDForRoot(p.RepoRoot)
		}
		at := p.At
		if at.IsZero() {
			at = env.OccurredAt
		}
		return q.TouchRepo(ctx, db.TouchRepoParams{ID: id, Root: p.RepoRoot, Name: baseName(p.RepoRoot), Seen: pjutil.Time(at)})
	case events.RepoDiscoveredV1:
		id, err := pjutil.StreamID(env, "repo")
		if err != nil {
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

// List returns the owning repos for Settings, rule targets and commit scans.
func List(ctx context.Context, q db.DBTX) ([]model.Repo, error) {
	recorded, err := Recorded(ctx, q)
	if err != nil {
		return nil, err
	}
	owners := make(map[string]model.Repo, len(recorded))
	for _, r := range recorded {
		owners[r.ID] = r
	}
	for _, checkout := range recorded {
		id, root := model.OwningRepo(checkout.ID, checkout.Root, "")
		if id == checkout.ID {
			continue
		}
		delete(owners, checkout.ID)
		r := owners[id]
		if r.Root == "" {
			// A worktree can be discovered before anyone uses the parent.
			// Only the parent's own ignore toggle applies.
			r.ID, r.Root, r.Name = id, root, path.Base(root)
			r.RemoteURL, r.UserEmail = checkout.RemoteURL, checkout.UserEmail
		}
		if r.FirstSeen.IsZero() || (!checkout.FirstSeen.IsZero() && checkout.FirstSeen.Before(r.FirstSeen)) {
			r.FirstSeen = checkout.FirstSeen
		}
		if checkout.LastSeen.After(r.LastSeen) {
			r.LastSeen = checkout.LastSeen
		}
		owners[id] = r
	}
	out := make([]model.Repo, 0, len(owners))
	for _, r := range owners {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b model.Repo) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Recorded returns the original checkout rows. Day snapshots retain them for
// stable inputs hashes and to identify historical commits by checkout id.
func Recorded(ctx context.Context, q db.DBTX) ([]model.Repo, error) {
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

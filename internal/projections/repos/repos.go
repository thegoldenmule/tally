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

// SchemaVersion implements projections.Projector. Version 3 replays recorded worktree links.
func (Projector) SchemaVersion() int { return 3 }

// Handles implements projections.Projector.
func (Projector) Handles() []string {
	return []string{events.TypeRepoDiscovered, events.TypeRepoUpdated, events.TypeRepoWorktreeLinked, events.TypeRepoWorktreeUnlinked, events.TypeClaudeHook, events.TypeCodexRolloutSeen}
}

// Tables implements projections.Projector.
func (Projector) Tables() []string { return []string{"repos", "worktree_links"} }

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
	case events.RepoWorktreeLinkedV1:
		// A new observation supersedes any open interval, including on replay
		// of repeated discoveries.
		if err := q.EndWorktreeLink(ctx, db.EndWorktreeLinkParams{WorktreeRepoID: p.WorktreeRepoID, ValidUntil: pjutil.Time(p.At)}); err != nil {
			return err
		}
		return q.StartWorktreeLink(ctx, db.StartWorktreeLinkParams{Seq: env.Seq, WorktreeRepoID: p.WorktreeRepoID, MainRepoID: p.MainRepoID, CheckoutRoot: p.CheckoutRoot, ValidFrom: pjutil.Time(p.At)})
	case events.RepoWorktreeUnlinkedV1:
		return q.EndWorktreeLink(ctx, db.EndWorktreeLinkParams{WorktreeRepoID: p.WorktreeRepoID, ValidUntil: pjutil.Time(p.At)})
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

// List returns every repo as model.Repo.
func List(ctx context.Context, q db.DBTX) ([]model.Repo, error) {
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

// LinksBetween returns the recorded intervals intersecting the engine's input window.
func LinksBetween(ctx context.Context, read db.DBTX, from, to time.Time) ([]model.WorktreeLink, error) {
	rows, err := db.New(read).WorktreeLinksBetween(ctx, db.WorktreeLinksBetweenParams{FromAt: pjutil.Time(from), ToAt: pjutil.Time(to)})
	if err != nil {
		return nil, err
	}
	var links []model.WorktreeLink
	for _, row := range rows {
		start, err := pjutil.ParseTime(row.ValidFrom)
		if err != nil {
			return nil, err
		}
		end, err := pjutil.ParseNullTime(sql.NullString{String: row.ValidUntil, Valid: row.ValidUntil != ""})
		if err != nil {
			return nil, err
		}
		links = append(links, model.WorktreeLink{WorktreeRepoID: row.WorktreeRepoID, MainRepoID: row.MainRepoID, MainRoot: row.MainRoot, CheckoutRoot: row.CheckoutRoot, From: start, Until: end})
	}
	return links, nil
}

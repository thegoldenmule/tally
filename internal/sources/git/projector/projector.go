// Package projector is the commits projection (WP K, PLAN.md §5.4): one row
// per git.commit_seen in the commits table (created by the k_sources
// migration). Commits are point evidence for the engine (descriptions,
// confidence and the commits lane, §6.1/§6.5); [List] reads them back as
// engine inputs.
package projector

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Name is the projector name (projection_checkpoints key).
const Name = "commits"

// SchemaVersion changes when the projection's output for the same events
// changes, so existing databases rebuild it.
const SchemaVersion = 1

// Projector implements [projections.Projector] for commits.
type Projector struct{}

var _ projections.Projector = Projector{}

// New returns the commits projector.
func New() Projector { return Projector{} }

// Name implements [projections.Projector].
func (Projector) Name() string { return Name }

// SchemaVersion implements [projections.Projector].
func (Projector) SchemaVersion() int { return SchemaVersion }

// Handles implements [projections.Projector].
func (Projector) Handles() []string { return []string{events.TypeGitCommitSeen} }

// Tables implements [projections.Projector].
func (Projector) Tables() []string { return []string{"commits"} }

// Apply implements [projections.Projector]. The repo id is the stream's
// ("repo:<id>"); a commit seen twice (rescans, several identities) keeps one
// row, the latest observation winning.
func (Projector) Apply(ctx context.Context, tx *sql.Tx, env events.Envelope) error {
	repoID, ok := strings.CutPrefix(env.Stream, "repo:")
	if !ok || repoID == "" {
		return projections.Skip(fmt.Errorf("commits: stream %q is not a repo stream", env.Stream))
	}
	p, err := events.DecodeAs[events.GitCommitSeenV1](events.Default, env)
	if err != nil {
		return projections.Skip(err)
	}
	if p.SHA == "" {
		return projections.Skip(fmt.Errorf("commits: event %s has no sha", env.ID))
	}
	files := p.FilesChanged
	if files == nil {
		files = []string{}
	}
	return db.New(tx).UpsertCommit(ctx, db.UpsertCommitParams{
		RepoID: repoID, Sha: p.SHA, AuthorTime: pjutil.Time(p.AuthorTime), CommitterTime: pjutil.Time(p.CommitterTime),
		Subject: p.Subject, FilesChangedJson: pjutil.JSON(files, "[]"), AuthorEmail: p.AuthorEmail,
	})
}

// List returns the commits authored in [from, to), ordered by author time,
// as engine inputs. FilesChanged is never nil.
func List(ctx context.Context, q db.DBTX, from, to time.Time) ([]model.Commit, error) {
	index, err := repos.Load(ctx, q)
	if err != nil {
		return nil, err
	}
	return ListForRepos(ctx, q, from, to, index)
}

// ListForRepos is List with the repository index already loaded by the caller.
func ListForRepos(ctx context.Context, q db.DBTX, from, to time.Time, index repos.Index) ([]model.Commit, error) {
	rows, err := db.New(q).ListCommitsAuthoredBetween(ctx, db.ListCommitsAuthoredBetweenParams{FromAt: pjutil.Time(from), ToAt: pjutil.Time(to)})
	if err != nil {
		return nil, err
	}
	out := make([]model.Commit, 0, len(rows))
	type key struct{ repoID, sha string }
	seen := map[key]int{}
	for _, r := range rows {
		c, err := toModel(r)
		if err != nil {
			return nil, err
		}
		c.RepoID = index.ID(r.RepoID)
		k := key{c.RepoID, c.SHA}
		if pos, ok := seen[k]; ok {
			// Preserve changed-file evidence from a copy with more detail.
			// With equal detail prefer the canonical observation.
			n, prev := len(c.FilesChanged), len(out[pos].FilesChanged)
			if n > prev || (n == prev && r.RepoID == c.RepoID) {
				out[pos] = c
			}
		} else {
			seen[k] = len(out)
			out = append(out, c)
		}
	}
	if len(index.Aliases) != 0 {
		slices.SortFunc(out, func(a, b model.Commit) int {
			return cmp.Or(a.AuthorTime.Compare(b.AuthorTime), cmp.Compare(a.RepoID, b.RepoID), cmp.Compare(a.SHA, b.SHA))
		})
	}
	return out, nil
}

// LatestCommitterTime returns the newest committer time stored for repoID,
// or the zero time when the repo has no commits (the git scanner's resume
// point after a restart).
func LatestCommitterTime(ctx context.Context, q db.DBTX, repoID string) (time.Time, error) {
	s, err := db.New(q).LatestCommitTime(ctx, repoID)
	if err != nil || s == "" {
		return time.Time{}, err
	}
	return pjutil.ParseTime(s)
}

func toModel(r db.Commit) (model.Commit, error) {
	at, err := pjutil.ParseTime(r.AuthorTime)
	if err != nil {
		return model.Commit{}, err
	}
	ct, err := pjutil.ParseTime(r.CommitterTime)
	if err != nil {
		return model.Commit{}, err
	}
	c := model.Commit{RepoID: r.RepoID, SHA: r.Sha, AuthorTime: at, CommitterTime: ct, Subject: r.Subject,
		AuthorEmail: r.AuthorEmail, FilesChanged: []string{}}
	if err := json.Unmarshal([]byte(r.FilesChangedJson), &c.FilesChanged); err != nil {
		return model.Commit{}, fmt.Errorf("commits: files_changed_json: %w", err)
	}
	if c.FilesChanged == nil {
		c.FilesChanged = []string{}
	}
	return c, nil
}

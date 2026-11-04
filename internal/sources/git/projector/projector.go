// Package projector is the commits projection (WP K, PLAN.md §5.4): one row
// per git.commit_seen in the commits table (created by the k_sources
// migration). Commits are point evidence for the engine (descriptions,
// confidence and the commits lane, §6.1/§6.5); [List] reads them back as
// engine inputs.
package projector

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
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
	rows, err := db.New(q).ListCommitsAuthoredBetween(ctx, db.ListCommitsAuthoredBetweenParams{FromAt: pjutil.Time(from), ToAt: pjutil.Time(to)})
	if err != nil {
		return nil, err
	}
	out := make([]model.Commit, 0, len(rows))
	for _, r := range rows {
		c, err := toModel(r)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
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

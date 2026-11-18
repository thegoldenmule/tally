package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/runtime/safefile"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// mainRoot uses Git's boolean config parser on the already bounded, verified
// config bytes. In particular a bare repository named ".git" owns itself.
func (s *Scanner) mainRoot(ctx context.Context, checkout string) (string, error) {
	common, configs := gitmeta.WorktreeCommon(checkout)
	if common == "" {
		return "", nil
	}
	binary, err := s.gitBinary()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Git parses only the supplied bytes. Includes and core.worktree can
	// redirect the main checkout beyond the layout we verified.
	const keys = `^(core\.(bare|worktree)|extensions\.worktreeconfig|include\.path|includeif\..*\.path)$`
	bare := ""
	perWorktree := false
	for i, cfg := range configs {
		if i > 0 && !perWorktree {
			break
		}
		cmd := exec.CommandContext(ctx, binary, "config", "--no-includes", "--file", "-", "--type=bool", "--get-regexp", keys)
		cmd.Env = Env()
		cmd.Stdin = bytes.NewReader(cfg)
		hideWindow(cmd)
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err != nil {
			var status *exec.ExitError
			if !errors.As(err, &status) {
				return "", err
			}
			if status.ExitCode() == 1 && len(out) == 0 {
				continue
			} // no matching keys
			return "", nil
		}
		for line := range strings.Lines(string(out)) {
			key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
			switch key {
			case "core.bare":
				bare = value
			case "extensions.worktreeconfig":
				perWorktree = value == "true"
			default:
				return "", nil
			}
		}
	}
	switch bare {
	case "true":
		return common, nil
	case "false":
		if filepath.Base(common) == ".git" {
			return filepath.Dir(common), nil
		}
	}
	return "", nil
}

// reconcileWorktree runs before ignore, existence and author filters so those
// filters cannot leave an obsolete relationship open. Discovery and transitions
// commit together; the next scan reads the projection, including after restart.
func (s *Scanner) reconcileWorktree(ctx context.Context, r model.Repo, previous db.WorktreeLink, known map[string]model.Repo) (model.Repo, bool, error) {
	if !safefile.LocalAbs(r.Root) {
		return r, false, nil
	}
	root, err := s.mainRoot(ctx, r.Root)
	if err != nil {
		return r, false, err
	}
	var main model.Repo
	if root != "" {
		id := model.RepoIDForRoot(root)
		main = known[id]
		if main.Root == "" {
			main = model.Repo{ID: id, Root: root, Name: filepath.Base(root), Ignored: main.Ignored}
		}
	}
	target := r
	if main.ID != "" && main.ID != r.ID {
		target = main
		target.Ignored = main.Ignored || r.Ignored
	} else {
		main = model.Repo{}
	}
	if previous.MainRepoID == main.ID && (main.ID == "" || previous.CheckoutRoot == r.Root) {
		return target, false, nil
	}
	at := s.opts.Now().UTC()
	meta := events.Meta{OccurredAt: at, Source: events.SourceGit}
	var drafts []events.Draft
	add := func(id string, payload any) error {
		d, err := events.NewDraft(events.RepoStream(id), payload, meta)
		if err == nil {
			drafts = append(drafts, d)
		}
		return err
	}
	if previous.MainRepoID != "" {
		if err := add(r.ID, events.RepoWorktreeUnlinkedV1{WorktreeRepoID: r.ID, At: at}); err != nil {
			return r, false, err
		}
	}
	if main.ID != "" {
		if known[main.ID].Root == "" {
			main.UserEmail = s.opts.RepoEmail(ctx, root)
			if err := add(main.ID, events.RepoDiscoveredV1{Root: root, Name: main.Name, UserEmail: main.UserEmail}); err != nil {
				return r, false, err
			}
		}
		if err := add(r.ID, events.RepoWorktreeLinkedV1{WorktreeRepoID: r.ID, MainRepoID: main.ID, CheckoutRoot: r.Root, At: at}); err != nil {
			return r, false, err
		}
	}
	if _, err := s.opts.Appender.Append(ctx, drafts); err != nil {
		return r, false, err
	}
	if main.ID != "" {
		known[main.ID] = main
	}
	return target, true, nil
}

// scanRootExists prevents Git discovering an enclosing repository when a
// checkout is removed but its directory remains.
func scanRootExists(root string) bool {
	dot, err := os.Lstat(filepath.Join(root, ".git"))
	if err == nil {
		return dot.IsDir() || (dot.Mode().IsRegular() && gitmeta.StandaloneGitFile(root))
	}
	if !os.IsNotExist(err) {
		return false
	}
	return bareLayout(root)
}

func bareLayout(root string) bool {
	objects, err := os.Lstat(filepath.Join(root, "objects"))
	if err != nil || !objects.IsDir() {
		return false
	}
	head, err := os.Lstat(filepath.Join(root, "HEAD"))
	return err == nil && head.Mode().IsRegular()
}

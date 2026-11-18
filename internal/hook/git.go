package hook

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/runtime/safefile"
	"github.com/thegoldenmule/tally/internal/spool"
)

// MaxGitDepth is how many directories FindGit walks up from cwd.
const MaxGitDepth = 64

const (
	worktreeTTL       = time.Second
	worktreeCacheSize = 256
)

type cachedWorktree struct {
	dotGit  os.FileInfo
	expires time.Time
	meta    gitmeta.Metadata
}

var worktreeCache = struct {
	sync.Mutex
	entries map[string]cachedWorktree
}{entries: make(map[string]cachedWorktree)}

// FindGit walks to the nearest .git entry and records the physical checkout
// identity. It returns nil for non-local paths or unsupported .git file types.
func FindGit(cwd string) *spool.Git {
	if !safefile.LocalAbs(cwd) {
		return nil
	}
	dir := gitmeta.CanonicalRoot(cwd)
	physical := dir != ""
	reported := filepath.Clean(cwd)
	aliased := physical && reported != dir
	if !physical {
		dir = filepath.Clean(cwd)
	}
	for range MaxGitDepth {
		if fi, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			root := dir
			if !physical {
				root = gitmeta.CanonicalRoot(dir)
				if root == "" {
					return nil
				}
			}
			if root != dir {
				fi, err = os.Lstat(filepath.Join(root, ".git"))
				if err != nil {
					return nil
				}
			}
			if !fi.IsDir() && !fi.Mode().IsRegular() {
				return nil
			}
			meta := checkoutMetadata(root, fi, time.Now())
			g := &spool.Git{RepoRoot: root, RepoID: gitmeta.RepoIDForRoot(root),
				CommonRoot: meta.CommonRoot, Branch: meta.Branch, Detached: meta.Detached}
			if meta.CommonRoot != "" {
				g.CheckoutID, g.RepoID = g.RepoID, gitmeta.RepoIDForRoot(meta.CommonRoot)
			}
			if aliased || root != dir {
				g.ReportedRoot = reportedRoot(reported, root)
			}
			return g
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return nil
}

// Walk the spelling the old hook walked. A symlink into a subdirectory
// can have an unrelated repository above it in the reported path.
func reportedRoot(dir, physical string) string {
	for range MaxGitDepth {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			if dir != physical && gitmeta.CanonicalRoot(dir) == physical {
				return dir
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func checkoutMetadata(root string, fi os.FileInfo, now time.Time) gitmeta.Metadata {
	if !fi.Mode().IsRegular() {
		return gitmeta.ReadCheckout(root, fi)
	}
	worktreeCache.Lock()
	entry := worktreeCache.entries[root]
	worktreeCache.Unlock()
	if now.Before(entry.expires) && os.SameFile(fi, entry.dotGit) &&
		fi.ModTime().Equal(entry.dotGit.ModTime()) && fi.Size() == entry.dotGit.Size() {
		return entry.meta
	}
	meta := gitmeta.ReadCheckout(root, fi)
	if meta.CommonRoot != "" {
		worktreeCache.Lock()
		if len(worktreeCache.entries) >= worktreeCacheSize {
			clear(worktreeCache.entries)
		}
		worktreeCache.entries[root] = cachedWorktree{fi, now.Add(worktreeTTL), meta}
		worktreeCache.Unlock()
	}
	return meta
}

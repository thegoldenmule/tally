package hook

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
	"github.com/thegoldenmule/tally/internal/spool"
)

// MaxGitDepth is how many directories FindGit walks up from cwd.
const MaxGitDepth = 64

// headLimit bounds how much of a HEAD or gitdir file is read.
const headLimit = 4096

// FindGit is the hook's git enrichment (PLAN.md §4.3 step 4). It walks up
// from cwd, at most [MaxGitDepth] levels, to the first directory containing
// .git, which is either a directory or a file "gitdir: <path>" (worktrees
// and submodules; a relative path is relative to that directory). It reads
// HEAD from the git directory: "ref: refs/heads/<branch>" gives the branch,
// anything else (a commit id, another ref) is detached. It never spawns git.
//
// It returns nil when cwd is not absolute, no .git is found, or the first
// .git found is neither a directory nor a regular file (a FIFO, a device,
// a symlink to one): such a directory is not a repository, and the daemon
// must not go on to read its git files. When HEAD or a ".git" file cannot
// be read (or is not a regular file), the repo root is still returned, with
// no branch and detached false.
func FindGit(cwd string) *spool.Git {
	if cwd == "" || !filepath.IsAbs(cwd) {
		return nil
	}
	dir := filepath.Clean(cwd)
	for range MaxGitDepth {
		dotgit := filepath.Join(dir, ".git")
		if fi, err := os.Stat(dotgit); err == nil {
			gitDir := ""
			switch {
			case fi.IsDir():
				gitDir = dotgit
			case fi.Mode().IsRegular():
				gitDir = readGitdirFile(dotgit, dir)
			default:
				return nil
			}
			g := &spool.Git{RepoRoot: dir}
			if gitDir != "" {
				g.Branch, g.Detached = readHead(filepath.Join(gitDir, "HEAD"))
			}
			return g
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
	return nil
}

// readGitdirFile parses a ".git" file ("gitdir: <path>") and returns the
// absolute git directory, or "" when the file is malformed or points at a
// UNC path.
func readGitdirFile(path, base string) string {
	b, err := readLimited(path)
	if err != nil {
		return ""
	}
	line, _, _ := bytes.Cut(b, []byte("\n"))
	rest, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("gitdir:"))
	if !ok {
		return ""
	}
	p := strings.TrimSpace(string(rest))
	if p == "" || safefile.IsUNC(p) {
		// A network gitdir is never followed: reading it can block on the
		// network or send the user's credentials to the server.
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// readHead returns the branch named by a HEAD file, or detached=true when
// HEAD is not a refs/heads/ symref. Unreadable HEAD yields ("", false).
func readHead(path string) (branch string, detached bool) {
	b, err := readLimited(path)
	if err != nil {
		return "", false
	}
	line, _, _ := bytes.Cut(b, []byte("\n"))
	s := strings.TrimSpace(string(line))
	if s == "" {
		return "", false
	}
	if ref, ok := strings.CutPrefix(s, "ref:"); ok {
		if br, ok := strings.CutPrefix(strings.TrimSpace(ref), "refs/heads/"); ok && br != "" {
			return br, false
		}
	}
	return "", true
}

// readLimited reads the start of a regular file ([safefile.ReadHead]).
// Anything else (a FIFO, a device, a symlink) is refused before it is
// opened, because opening or reading it could block the hook forever.
func readLimited(path string) ([]byte, error) {
	b, _, err := safefile.ReadHead(path, headLimit)
	return b, err
}

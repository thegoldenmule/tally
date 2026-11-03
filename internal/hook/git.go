package hook

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tally/internal/spool"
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
// It returns nil when cwd is not absolute or no .git is found. When .git is
// found but HEAD cannot be read (or .git or HEAD is not a regular file or
// directory, e.g. a FIFO that would block), the repo root is still
// returned, with no branch and detached false.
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
// absolute git directory, or "" when the file is malformed.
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
	if p == "" {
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

// readLimited reads the start of a regular file. Anything else (a FIFO, a
// device) is refused before it is opened, because opening or reading it
// could block the hook forever.
func readLimited(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, headLimit)
	n, err := f.Read(buf)
	if n == 0 && err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// Package gitmeta reads local Git pointers without running Git.
package gitmeta

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

const pointerLimit = 4 << 10

// CheckoutGitDir reads a checkout's .git file. An unreadable or invalid
// pointer yields an empty path.
func CheckoutGitDir(root string) string {
	return readPath(filepath.Join(root, ".git"), root, "gitdir:")
}

// CommonGitDir reads the linked checkout's commondir pointer.
func CommonGitDir(gitDir string) string {
	return readPath(filepath.Join(gitDir, "commondir"), gitDir, "")
}

// MainRoot resolves a linked checkout to its main checkout. A gitdir
// pointer alone (as used by submodules) is insufficient: the shared
// directory must be the .git containing this checkout's worktrees entry.
func MainRoot(root string) string {
	return MainRootFromGitDir(root, CheckoutGitDir(root))
}

// MainRootFromGitDir uses a checkout gitdir already read by the caller.
func MainRootFromGitDir(root, gitDir string) string {
	if gitDir == "" {
		return ""
	}
	common := CommonGitDir(gitDir)
	if filepath.Base(common) != ".git" || filepath.Dir(gitDir) != filepath.Join(common, "worktrees") {
		return ""
	}
	info, err := os.Stat(common)
	if err != nil || !info.IsDir() {
		return ""
	}
	main := filepath.Dir(common)
	if main == filepath.Clean(root) {
		return ""
	}
	return main
}

func readPath(file, base, prefix string) string {
	if !safefile.LocalAbs(base) {
		return ""
	}
	b, err := safefile.ReadFile(file, pointerLimit)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	p, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
	if !ok {
		return ""
	}
	p = filepath.FromSlash(strings.TrimSpace(p))
	if p == "" || safefile.IsUNC(p) {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

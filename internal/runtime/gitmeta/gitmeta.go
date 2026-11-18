// Package gitmeta reads local Git metadata without running Git.
package gitmeta

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

const pointerLimit = 4 << 10

// RepoIDForRoot hashes a local root. Capture callers canonicalize it first.
func RepoIDForRoot(root string) string {
	return hashRoot(filepath.ToSlash(filepath.Clean(root)))
}

// RepoIDForRecordedRoot handles legacy root-only events on any replay host.
func RepoIDForRecordedRoot(root string) string {
	if len(root) >= 3 && root[1] == ':' && (root[2] == '\\' || root[2] == '/') {
		clean := path.Clean(strings.ReplaceAll(root[2:], "\\", "/"))
		return hashRoot(root[:2] + clean)
	}
	return hashRoot(path.Clean(root))
}

func hashRoot(root string) string {
	sum := sha256.Sum256([]byte(root))
	return hex.EncodeToString(sum[:8])
}

// CanonicalRoot returns the physical path of a local checkout root.
func CanonicalRoot(root string) string {
	if safefile.LocalAbs(root) {
		if p, err := filepath.EvalSymlinks(root); err == nil && safefile.LocalAbs(p) {
			return p
		}
	}
	return ""
}

// Metadata describes the metadata safely located for a canonical checkout root.
type Metadata struct {
	GitDir     string // shared config directory
	CommonRoot string // repository identity if this is a verified linked checkout
	Branch     string
	Detached   bool
}

// ReadRepository resolves an exact repository root, including a bare repo.
// A missing or unverified Git directory yields empty metadata.
func ReadRepository(root string) (string, Metadata) {
	canonical := CanonicalRoot(root)
	if canonical == "" {
		return "", Metadata{}
	}
	fi, err := os.Lstat(filepath.Join(canonical, ".git"))
	if err == nil {
		return canonical, ReadCheckout(canonical, fi)
	}
	if os.IsNotExist(err) && isBareDir(canonical) {
		return canonical, Metadata{GitDir: canonical}
	}
	return canonical, Metadata{}
}

// ReadCheckout reads the .git entry of a canonical checkout. For linked
// checkouts it verifies both pointers before reading HEAD. Standard submodule
// gitdirs supply branch evidence and keep their checkout identity.
func ReadCheckout(root string, dotGit os.FileInfo) Metadata {
	dot := filepath.Join(root, ".git")
	if dotGit.IsDir() {
		b, _ := safefile.ReadFile(filepath.Join(dot, "HEAD"), pointerLimit)
		branch, detached := parseHead(b)
		return Metadata{GitDir: dot, Branch: branch, Detached: detached}
	}
	if !dotGit.Mode().IsRegular() {
		return Metadata{}
	}
	b, _ := safefile.ReadFile(dot, pointerLimit)
	gitDir := parsePath(b, root, "gitdir:")
	if gitDir == "" {
		return Metadata{}
	}
	worktrees := filepath.Dir(gitDir)
	common := filepath.Dir(worktrees)
	if !inSubmoduleGitDir(gitDir) && filepath.Base(worktrees) == "worktrees" {
		return readWorktree(root, gitDir, common)
	}
	for parent := filepath.Dir(root); parent != root; parent = filepath.Dir(parent) {
		modules := filepath.Join(parent, ".git", "modules")
		if strings.HasPrefix(gitDir, modules+string(filepath.Separator)) {
			dir, err := openPhysicalDir(gitDir)
			if err != nil {
				return Metadata{}
			}
			defer dir.Close()
			b, _ := safefile.ReadRootFile(dir, "HEAD", pointerLimit)
			branch, detached := parseHead(b)
			// A submodule can report its own HEAD. Git commands may use
			// its directory only when it has no additional pointer.
			if _, err := dir.Lstat("commondir"); !os.IsNotExist(err) {
				gitDir = ""
			}
			return Metadata{GitDir: gitDir, Branch: branch, Detached: detached}
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	return Metadata{}
}

func readWorktree(root, gitDir, common string) Metadata {
	main := common
	if filepath.Base(common) == ".git" {
		main = filepath.Dir(common)
	}
	if main == root {
		return Metadata{}
	}
	dir, err := openPhysicalDir(gitDir)
	if err != nil {
		return Metadata{}
	}
	defer dir.Close()
	// Also recognize common directories that are repositories themselves,
	// such as a bare repo.git. Validate their layout before reading pointers.
	if main == common && !isBareDir(common) {
		return Metadata{}
	}
	back, _ := safefile.ReadRootFile(dir, "gitdir", pointerLimit)
	if parsePath(back, gitDir, "") != filepath.Join(root, ".git") {
		return Metadata{}
	}
	shared, _ := safefile.ReadRootFile(dir, "commondir", pointerLimit)
	if parsePath(shared, gitDir, "") != common {
		return Metadata{}
	}
	b, err := safefile.ReadRootFile(dir, "HEAD", pointerLimit)
	branch, detached := parseHead(b)
	if err != nil || (branch == "" && !detached) {
		return Metadata{}
	}
	return Metadata{GitDir: common, CommonRoot: main, Branch: branch, Detached: detached}
}

// isBareDir reports whether a canonical directory has a bare Git layout.
func isBareDir(dir string) bool {
	root, err := openPhysicalDir(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	if fi, err := root.Lstat("objects"); err != nil || !fi.IsDir() {
		return false
	}
	b, err := safefile.ReadRootFile(root, "HEAD", pointerLimit)
	return err == nil && strings.TrimSpace(string(b)) != ""
}

func inSubmoduleGitDir(p string) bool {
	sep := string(filepath.Separator)
	return strings.Contains(strings.ToLower(p), sep+".git"+sep+"modules"+sep)
}

// openPhysicalDir checks each component before descending. Relative opens
// stay anchored to the parent handle even if directories are replaced.
func openPhysicalDir(p string) (*os.Root, error) {
	parent := filepath.Dir(p)
	if parent == p {
		return os.OpenRoot(p)
	}
	base, err := openPhysicalDir(parent)
	if err != nil {
		return nil, err
	}
	defer base.Close()
	name := filepath.Base(p)
	fi, err := base.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, os.ErrInvalid
	}
	child, err := base.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := child.Stat("."); err != nil || !os.SameFile(fi, opened) {
		_ = child.Close()
		return nil, os.ErrInvalid
	}
	return child, nil
}

func parsePath(b []byte, base, prefix string) string {
	p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), prefix)
	p = filepath.FromSlash(strings.TrimSpace(p))
	if !ok || p == "" || strings.ContainsAny(p, "\r\n\x00") || safefile.IsUNC(p) {
		return ""
	}
	if !filepath.IsAbs(p) {
		if filepath.VolumeName(p) != "" {
			return ""
		}
		p = filepath.Join(base, p)
	}
	if !safefile.LocalAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

func parseHead(b []byte) (branch string, detached bool) {
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimSpace(line)
	if ref, ok := strings.CutPrefix(line, "ref:"); ok {
		if br, ok := strings.CutPrefix(strings.TrimSpace(ref), "refs/heads/"); ok && br != "" {
			return br, false
		}
	}
	return "", line != ""
}

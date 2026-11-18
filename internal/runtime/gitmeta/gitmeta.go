// Package gitmeta verifies reciprocal Git worktree pointers for the daemon.
package gitmeta

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

const pointerLimit = 4 << 10

// WorktreeCommon returns the physical common Git directory.
// A directory is opened component by component, including components before "..".
func WorktreeCommon(checkout string) string {
	root, err := openDir("", checkout)
	if err != nil {
		return ""
	}
	defer root.Close()
	forward := pointer(root, ".git", "gitdir: ")
	entry, err := openDir(root.Name(), forward)
	if err != nil {
		return ""
	}
	defer entry.Close()
	entryPath := filepath.Clean(entry.Name()) // all components have now been checked
	worktrees := filepath.Dir(entryPath)
	common := filepath.Dir(worktrees)
	if filepath.Base(worktrees) != "worktrees" || inModules(entryPath) {
		return ""
	}

	back := pointer(entry, "gitdir", "")
	// Split preserves unverified components. Dir and Join would clean them.
	parent, name := filepath.Split(back)
	if name != ".git" {
		return ""
	}
	if parent == "" {
		parent = "."
	}
	backRoot, err := openDir(entry.Name(), parent)
	if err != nil {
		return ""
	}
	defer backRoot.Close()
	a, err := root.Stat(".")
	b, e := backRoot.Stat(".")
	if err != nil || e != nil || !os.SameFile(a, b) {
		return ""
	}

	shared, err := openDir(entry.Name(), pointer(entry, "commondir", ""))
	if err != nil {
		return ""
	}
	defer shared.Close()
	if filepath.Clean(shared.Name()) != common {
		return ""
	}
	for _, name := range []string{"objects", "refs"} {
		fi, err := shared.Lstat(name)
		if err != nil || !fi.IsDir() {
			return ""
		}
	}
	if !validHEAD(shared) || !validHEAD(entry) {
		return ""
	}
	return common
}

func validHEAD(dir *os.Root) bool {
	b, err := safefile.ReadRootFile(dir, "HEAD", pointerLimit)
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(line, "ref: refs/"); ok {
		return ref != "" && !strings.ContainsAny(ref, " \t\r\n\x00")
	}
	return (len(line) == 40 || len(line) == 64) && strings.Trim(line, "0123456789abcdefABCDEF") == ""
}

func pointer(dir *os.Root, name, prefix string) string {
	b, err := safefile.ReadRootFile(dir, name, pointerLimit)
	if err != nil {
		return ""
	}
	b = bytes.TrimSuffix(b, []byte("\n"))
	b = bytes.TrimSuffix(b, []byte("\r"))
	p, ok := bytes.CutPrefix(b, []byte(prefix))
	if !ok || bytes.ContainsAny(p, "\r\n\x00") {
		return ""
	}
	return filepath.FromSlash(string(p))
}

func inModules(p string) bool {
	return strings.Contains(strings.ToLower(filepath.ToSlash(p))+"/", "/.git/modules/")
}

// openDir retains checked parent handles so ".." pops a real directory. Each
// child must still be the directory observed by Lstat when its handle opens.
func openDir(base, p string) (*os.Root, error) {
	if p == "" || safefile.IsUNC(p) {
		return nil, os.ErrInvalid
	}
	if !filepath.IsAbs(p) {
		if base == "" || filepath.VolumeName(p) != "" || os.IsPathSeparator(p[0]) {
			return nil, os.ErrInvalid
		}
		p = base + string(filepath.Separator) + p
	}
	volume := filepath.VolumeName(p)
	root, err := os.OpenRoot(volume + string(filepath.Separator))
	if err != nil {
		return nil, err
	}
	stack := []*os.Root{root}
	defer func() {
		for _, d := range stack {
			_ = d.Close()
		}
	}()
	for _, name := range strings.Split(filepath.ToSlash(p[len(volume):]), "/") {
		switch name {
		case "", ".":
			continue
		case "..":
			if len(stack) > 1 {
				_ = stack[len(stack)-1].Close()
				stack = stack[:len(stack)-1]
			}
		default:
			parent := stack[len(stack)-1]
			fi, err := parent.Lstat(name)
			if err != nil || !fi.IsDir() {
				return nil, os.ErrInvalid
			}
			// The trailing dot forces name to be opened as a directory, even
			// if it is replaced with a FIFO between Lstat and OpenRoot.
			child, err := parent.OpenRoot(name + string(filepath.Separator) + ".")
			if err != nil {
				return nil, err
			}
			stack = append(stack, child)
			opened, err := child.Stat(".")
			if err != nil || !os.SameFile(fi, opened) {
				return nil, os.ErrInvalid
			}
		}
	}
	dir := stack[len(stack)-1]
	stack = stack[:len(stack)-1]
	return dir, nil
}

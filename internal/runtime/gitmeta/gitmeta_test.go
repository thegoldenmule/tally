package gitmeta

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeRequiresReciprocalPhysicalLayout(t *testing.T) {
	for _, mode := range []string{"valid", "relative", "copy", "arbitrary target", "symlinked parent", "symlinked HEAD",
		"missing backlink", "redirected commondir", "missing HEAD", "oversized backlink", "forward symlink dotdot", "backlink symlink dotdot", "commondir symlink dotdot", "ordinary file dotdot", "missing common objects", "trailing space in pointer", "submodule", "submodule worktree"} {
		t.Run(mode, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			main := filepath.Join(base, "main")
			root := filepath.Join(base, "wt")
			entry := filepath.Join(main, ".git", "worktrees", "wt")
			switch mode {
			case "arbitrary target":
				entry = filepath.Join(base, "other", "metadata")
			case "submodule":
				root = filepath.Join(main, "lib")
				entry = filepath.Join(main, ".git", "modules", "lib")
			case "submodule worktree":
				entry = filepath.Join(main, ".git", "modules", "lib", ".git", "worktrees", "wt")
			}
			common := filepath.Dir(filepath.Dir(entry))
			put(t, filepath.Join(common, "HEAD"), "ref: refs/heads/main")
			put(t, filepath.Join(common, "refs", "heads", "main"), "123")
			put(t, filepath.Join(common, "config"), "[core]\n bare = false\n")
			if mode != "missing common objects" {
				put(t, filepath.Join(common, "objects", "info", "keep"), "")
			}
			dot := filepath.Join(root, ".git")
			commondir := "../..\n"
			back := dot + "\n"
			forward := entry
			if mode == "relative" {
				var err error
				if forward, err = filepath.Rel(root, entry); err != nil {
					t.Fatal(err)
				}
				if back, err = filepath.Rel(entry, dot); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "copy" {
				dot = filepath.Join(base, "copy", ".git")
			}
			if mode == "redirected commondir" {
				commondir = filepath.Join(base, "outside") + "\n"
			}
			if mode == "oversized backlink" {
				back += strings.Repeat(" ", pointerLimit)
			}
			if strings.Contains(mode, "dotdot") {
				alias := filepath.Join(base, "alias")
				if mode == "ordinary file dotdot" {
					put(t, alias, "")
				} else if err := os.Symlink(common, alias); err != nil {
					t.Skip(err)
				}
				dirty := func(p string) string {
					rel, err := filepath.Rel(base, p)
					if err != nil {
						t.Fatal(err)
					}
					return alias + string(filepath.Separator) + ".." + string(filepath.Separator) + rel
				}
				switch mode {
				case "forward symlink dotdot", "ordinary file dotdot":
					forward = dirty(entry)
				case "backlink symlink dotdot":
					back = dirty(dot)
				case "commondir symlink dotdot":
					commondir = dirty(common)
				}
			}
			if mode != "missing backlink" {
				put(t, filepath.Join(entry, "gitdir"), back)
			}
			if mode != "submodule" {
				put(t, filepath.Join(entry, "commondir"), commondir)
			}
			head := filepath.Join(entry, "HEAD")
			if mode != "missing HEAD" && mode != "symlinked HEAD" {
				put(t, head, "ref: refs/heads/branch\n")
			}
			if mode == "symlinked HEAD" {
				outside := filepath.Join(base, "outside")
				put(t, outside, "ref: refs/heads/branch\n")
				if err := os.Symlink(outside, head); err != nil {
					t.Skipf("symlinks: %v", err)
				}
			}
			if mode == "symlinked parent" {
				alias := filepath.Join(base, "alias")
				if err := os.Symlink(main, alias); err != nil {
					t.Skipf("symlinks: %v", err)
				}
				forward = filepath.Join(alias, ".git", "worktrees", "wt")
			}
			if mode == "trailing space in pointer" {
				forward += " "
			}
			put(t, dot, "gitdir: "+forward+"\n")
			got := WorktreeCommon(filepath.Dir(dot))
			want := ""
			if mode == "valid" || mode == "relative" {
				want = common
			}
			if got != want {
				t.Fatalf("common %q, want %q", got, want)
			}
		})
	}
}

func TestPlainGitDirectoryIsNotAWorktree(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main")
	if common := WorktreeCommon(root); common != "" {
		t.Fatalf("plain repository linked to %q", common)
	}
}

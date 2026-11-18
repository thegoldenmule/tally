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
		"missing backlink", "redirected commondir", "missing HEAD", "oversized backlink", "submodule", "submodule worktree"} {
		t.Run(mode, func(t *testing.T) {
			base := CanonicalRoot(t.TempDir())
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
			put(t, dot, "gitdir: "+forward+"\n")
			fi, err := os.Lstat(dot)
			if err != nil {
				t.Fatal(err)
			}
			got := ReadCheckout(filepath.Dir(dot), fi)
			switch mode {
			case "valid", "relative":
				if got.CommonRoot != main || got.Branch != "branch" {
					t.Fatalf("verified worktree: %+v", got)
				}
			case "submodule":
				if got.CommonRoot != "" || got.Branch != "branch" || got.GitDir != entry {
					t.Fatalf("submodule identity or branch: %+v", got)
				}
			default:
				if got != (Metadata{}) {
					t.Fatalf("invalid pointer yielded metadata: %+v", got)
				}
			}
		})
	}
}

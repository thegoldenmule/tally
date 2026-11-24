package git_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thegoldenmule/tally/internal/sources/git"
)

func writePointer(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMainRoot(t *testing.T) {
	base := t.TempDir()
	main := filepath.Join(base, "main")
	common := filepath.Join(main, ".git")
	gitdir := filepath.Join(common, "worktrees", "feature")
	writePointer(t, filepath.Join(gitdir, "commondir"), "../..\n")

	writePointer(t, filepath.Join(common, "modules", "sub", "config"), "")
	writePointer(t, filepath.Join(base, "bare.git", "worktrees", "w", "commondir"), "../..")
	writePointer(t, filepath.Join(base, "broken", "commondir"), "../missing/.git")
	writePointer(t, filepath.Join(base, "empty", ".git", "commondir"), "\n")
	writePointer(t, filepath.Join(base, "oversized-common", "commondir"), common+strings.Repeat(" ", 4096))
	writePointer(t, filepath.Join(base, "network", "commondir"), `\\server\share\.git`)

	for _, tc := range []struct{ name, pointer, want string }{
		{"absolute", "gitdir: " + gitdir, main},
		{"relative", "gitdir: ../main/.git/worktrees/feature\n", main},
		{"submodule", "gitdir: ../main/.git/modules/sub", ""},
		{"bare", "gitdir: ../bare.git/worktrees/w", ""},
		{"missing-common", "gitdir: ../broken", ""},
		{"empty-common", "gitdir: ../empty/.git", ""},
		{"network-gitdir", "gitdir: //server/share/worktrees/w", ""},
		{"network-common", "gitdir: ../network", ""},
		{"malformed", "not a gitdir", ""},
		{"oversized-commondir", "gitdir: ../oversized-common", ""},
		{"oversized", "gitdir: " + gitdir + strings.Repeat(" ", 4096), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(base, tc.name)
			writePointer(t, filepath.Join(root, ".git"), tc.pointer)
			if got := git.MainRoot(root); got != tc.want {
				t.Errorf("MainRoot(%q) = %q, want %q", root, got, tc.want)
			}
		})
	}
	if got := git.MainRoot(main); got != main {
		t.Errorf("MainRoot(%q) = %q", main, got)
	}
	for _, root := range []string{base, "", "relative", "//server/share/repo", `\\server\share\repo`} {
		if got := git.MainRoot(root); got != "" {
			t.Errorf("MainRoot(%q) = %q, want unknown", root, got)
		}
	}
}

func TestMainRootRefusesSymlinkPointers(t *testing.T) {
	base := t.TempDir()
	common := filepath.Join(base, "main", ".git")
	gd := filepath.Join(common, "worktrees", "feature")
	writePointer(t, filepath.Join(gd, "target"), "../..")
	if err := os.Symlink("target", filepath.Join(gd, "commondir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root := t.TempDir()
	writePointer(t, filepath.Join(root, ".git"), "gitdir: "+gd)
	if got := git.MainRoot(root); got != "" {
		t.Errorf("symlink commondir gave %q", got)
	}
	alias := t.TempDir()
	if err := os.Symlink(common, filepath.Join(alias, ".git")); err != nil {
		t.Fatal(err)
	}
	if got := git.MainRoot(alias); got != "" {
		t.Errorf("symlink .git gave %q", got)
	}
}

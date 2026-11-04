package git_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/sources/git"
)

// TestScannerSkipsNonLocalRoots (review of L7): a repo root that is not an
// absolute local path on this OS (relative, or a UNC share) is skipped
// without running git there.
func TestScannerSkipsNonLocalRoots(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	rel := discover(t, d, filepath.Join("rel", "repo"), "me@example.com", false)
	unc := discover(t, d, `\\server\share\repo`, "me@example.com", false)
	s := git.New(git.Options{Appender: d, Read: d.ReadDB()})
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Report().Repos {
		if (r.RepoID == rel || r.RepoID == unc) && r.Skipped != git.SkipNotLocal {
			t.Errorf("%s: %+v", r.Root, r)
		}
	}
}

// TestGitDirRefusesUNC: the daemon's GitDir never follows a gitdir or
// commondir pointer to a network path.
func TestGitDirRefusesUNC(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: //server/share/x.git\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := git.GitDir(root); got != filepath.Join(root, ".git") {
		t.Fatalf("GitDir followed a UNC gitdir: %q", got)
	}
	gd := filepath.Join(t.TempDir(), "wt")
	if err := os.MkdirAll(gd, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gd, "commondir"), []byte(`\\server\share\common`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+gd+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := git.GitDir(wt); got != gd {
		t.Fatalf("GitDir followed a UNC commondir: %q", got)
	}
}

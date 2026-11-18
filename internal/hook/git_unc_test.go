package hook

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
)

// TestFindGitRefusesUNCGitdir (review of L7): a ".git" file pointing at a
// network path is never followed; the root is kept without a branch.
func TestFindGitRefusesUNCGitdir(t *testing.T) {
	for _, target := range []string{`\\server\share\repo.git`, "//server/share/repo.git"} {
		root := t.TempDir()
		if err := os.WriteFile(filepath.Join(root, ".git"), []byte("gitdir: "+target+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := gitmeta.CheckoutGitDir(root); got != "" {
			t.Errorf("CheckoutGitDir followed %s: %q", target, got)
		}
		if g := FindGit(root); g == nil || g.RepoRoot != root || g.Branch != "" || g.Detached {
			t.Errorf("FindGit with gitdir %s = %+v", target, g)
		}
	}
}

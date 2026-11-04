package git_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/git"
)

// TestScannerRecoversPoisonRepo (M2): a repo whose log output panics the
// parser gets an error status (no panic text) and the other repos are
// still scanned; the scanner keeps working.
func TestScannerRecoversPoisonRepo(t *testing.T) {
	isolateGit(t)
	d := openStore(t)
	now := time.Now().Truncate(time.Second)
	bad := newRepo(t, "me@example.com")
	bad.commit("me@example.com", "a.go", "in the poison repo", now.Add(-time.Hour))
	good := newRepo(t, "me@example.com")
	good.commit("me@example.com", "b.go", "in the good repo", now.Add(-time.Hour))
	badID := discover(t, d, bad.root, "me@example.com", false)
	discover(t, d, good.root, "me@example.com", false)
	defer git.SetParseLog(func(repoID string, out []byte) ([]model.Commit, int) {
		if repoID == badID {
			panic("subject: secret project")
		}
		return git.ParseLog(repoID, out)
	})()
	s := git.New(git.Options{Appender: d, Read: d.ReadDB()})
	if err := s.ScanAll(ctx); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("ScanAll = %v", err)
	}
	if got := subjects(commits(t, d)); !slices.Equal(got, []string{"in the good repo"}) {
		t.Fatalf("commits %v", got)
	}
	for _, r := range s.Report().Repos {
		if r.RepoID == badID && (!strings.Contains(r.Error, "panic") || strings.Contains(r.Error, "secret")) {
			t.Fatalf("poison repo status %+v", r)
		}
	}
}

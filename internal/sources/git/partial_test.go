package git_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/sources/git"
)

// TestScannerNeverFetchesInTreelessClone (P-M1): in a --filter=tree:0
// clone, `git log --name-only` would lazily fetch the missing trees from
// the promisor remote. The scanner must not: the remote is pointed at a
// path that does not exist and GIT_TRACE records every git process, so a
// fetch shows up as a fetch/upload-pack line or as an error.
func TestScannerNeverFetchesInTreelessClone(t *testing.T) {
	isolateGit(t)
	if os.PathSeparator != '/' {
		t.Skip("uses a shell wrapper around git: unix only (the config detection is covered by TestTreesMayBeMissing)")
	}
	now := time.Now().Truncate(time.Second)
	src := newRepo(t, "me@example.com")
	src.commit("me@example.com", "a/one.go", "first", now.Add(-3*time.Hour))
	src.commit("me@example.com", "b/two.go", "second", now.Add(-2*time.Hour))
	src.git(nil, "config", "uploadpack.allowFilter", "true")
	bare := filepath.Join(t.TempDir(), "bare.git")
	runGit(t, "", "clone", "-q", "--bare", src.root, bare)
	runGit(t, "", "-C", bare, "config", "uploadpack.allowFilter", "true")
	clone := filepath.Join(t.TempDir(), "clone")
	runGit(t, "", "clone", "-q", "--no-checkout", "--filter=tree:0", "file://"+filepath.ToSlash(bare), clone)
	// Any fetch from now on fails loudly.
	runGit(t, "", "-C", clone, "remote", "set-url", "origin", "file://"+filepath.ToSlash(filepath.Join(t.TempDir(), "gone.git")))

	if !git.NoFileNames(clone) {
		cfg, _ := os.ReadFile(filepath.Join(clone, ".git", "config"))
		t.Fatalf("treeless clone not detected; config:\n%s", cfg)
	}
	if git.NoFileNames(src.root) {
		t.Fatal("a full clone is not partial")
	}
	// The trap is real: a plain `git log --name-only` here needs the
	// missing trees and tries to fetch them (and fails: the remote is gone).
	ctl := exec.Command("git", "-C", clone, "log", "--all", "--name-only")
	ctl.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=0")
	if out, err := ctl.CombinedOutput(); err == nil {
		t.Fatalf("control: git log --name-only succeeded without trees:\n%s", out)
	}

	trace := filepath.Join(t.TempDir(), "trace.log")
	d := openStore(t)
	id := discover(t, d, clone, "me@example.com", false)
	s := git.New(git.Options{Appender: d, Read: d.ReadDB(), Git: tracingGit(t, trace)})
	if err := s.ScanAll(ctx); err != nil {
		t.Fatal(err)
	}
	got := subjects(commits(t, d))
	if !slices.Equal(got, []string{"first", "second"}) {
		t.Fatalf("commits %v", got)
	}
	for _, c := range commits(t, d) {
		if len(c.FilesChanged) != 0 {
			t.Fatalf("files listed in a treeless clone: %+v", c)
		}
	}
	for _, r := range s.Report().Repos {
		if r.RepoID == id && !r.NoFileNames {
			t.Fatalf("status %+v", r)
		}
	}
	b, _ := os.ReadFile(trace)
	for _, bad := range []string{"built-in: git fetch", "upload-pack", "run_command:", "git remote-"} {
		if strings.Contains(string(b), bad) {
			t.Fatalf("git ran %q during the scan:\n%s", bad, b)
		}
	}
	if !strings.Contains(string(b), "log") {
		t.Fatalf("trace did not record the scan; wrapper broken?\n%s", b)
	}
}

func TestTreesMayBeMissing(t *testing.T) {
	for cfg, want := range map[string]bool{
		"[core]\n\tbare = false\n": false,
		"[remote \"origin\"]\n\turl = x\n\tpromisor = true\n\tpartialclonefilter = tree:0\n":                 true,
		"[remote \"origin\"]\n\turl = x\n\tpromisor = true\n\tpartialclonefilter = blob:none\n":              false,
		"[remote \"origin\"]\n\tpromisor = true\n":                                                           true,
		"[extensions]\n\tpartialClone = origin\n[remote \"origin\"]\n\tpartialclonefilter = blob:limit=1k\n": false,
		"[extensions]\n\tpartialClone = origin\n":                                                            true,
		"[remote \"origin\"]\n\tpromisor = false\n\tpartialclonefilter = tree:0\n":                           false,
	} {
		if got := git.TreesMayBeMissing([]byte(cfg)); got != want {
			t.Errorf("TreesMayBeMissing(%q) = %v, want %v", cfg, got, want)
		}
	}
}

func TestEnvDropsGitVariables(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.pager=evil'")
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_SSH_COMMAND", "evil")
	t.Setenv("GIT_CONFIG_GLOBAL", "/keep/me")
	env := git.Env()
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_SSH_COMMAND":
			t.Errorf("Env keeps %s", kv)
		}
	}
	for _, want := range []string{"GIT_CONFIG_GLOBAL=/keep/me", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"} {
		if !slices.Contains(env, want) {
			t.Errorf("Env lacks %s", want)
		}
	}
}

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// tracingGit returns a git wrapper script that re-enables GIT_TRACE (which
// [git.Env] strips) for the scanner's git and its children.
func tracingGit(t *testing.T, trace string) string {
	t.Helper()
	if os.PathSeparator != '/' {
		t.Skip("shell wrapper test: unix only")
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	p := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\nGIT_TRACE='" + trace + "' exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(p, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

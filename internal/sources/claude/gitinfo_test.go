package claude

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/gitmeta"
	"github.com/thegoldenmule/tally/internal/spool"
)

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

const cfg = `[core]
	bare = false
[remote "upstream"]
	url = https://example.com/up/x.git
	fetch = +refs/heads/*:refs/remotes/upstream/*
[remote "origin"]
	url = https://me:s3cret@example.com/acme/x.git
`

func TestRemoteURL(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ".git", "config"), cfg)
	if got := RemoteURL(root); got != "https://example.com/acme/x.git" {
		t.Fatalf("origin, without credentials: %q", got)
	}
	// A linked worktree: .git is a file, the config lives in the common dir.
	main := gitmeta.CanonicalRoot(t.TempDir())
	write(t, filepath.Join(main, ".git", "config"), "[remote \"fork\"]\n\turl = git@example.com:acme/y.git\n")
	wt := gitmeta.CanonicalRoot(t.TempDir())
	gd := filepath.Join(main, ".git", "worktrees", "wt")
	write(t, filepath.Join(gd, "commondir"), "../..\n")
	write(t, filepath.Join(gd, "gitdir"), filepath.Join(wt, ".git")+"\n")
	write(t, filepath.Join(gd, "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.ToSlash(gd)+"\n")
	if got := RemoteURL(wt); got != "git@example.com:acme/y.git" {
		t.Fatalf("worktree: %q", got)
	}
	if got := RemoteURL(t.TempDir()); got != "" {
		t.Fatalf("no repo: %q", got)
	}
}

func TestStripCredentials(t *testing.T) {
	for in, want := range map[string]string{
		"https://tok@example.com/a.git":      "https://example.com/a.git",
		"ssh://git:pw@example.com/a.git":     "ssh://example.com/a.git",
		"ssh://git@example.com/a.git":        "ssh://git@example.com/a.git",
		"git@example.com:a/b.git":            "git@example.com:a/b.git",
		"https://example.com/plain.git":      "https://example.com/plain.git",
		"/srv/git/local.git":                 "/srv/git/local.git",
		"https://u:p@example.com:8443/x.git": "https://example.com:8443/x.git",
	} {
		if got := stripCredentials(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}

func TestUserEmailFromGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", root, "config", "user.email", "me@example.com").CombinedOutput(); err != nil {
		t.Fatalf("git config: %v %s", err, out)
	}
	if got := UserEmail(ctx, root); got != "me@example.com" {
		t.Fatalf("email %q", got)
	}
	remote, email := DefaultGitInfo(ctx, root)
	if remote != "" || email != "me@example.com" {
		t.Fatalf("default git info %q %q", remote, email)
	}
	copy := t.TempDir()
	write(t, filepath.Join(copy, ".git"), "gitdir: "+filepath.Join(root, ".git")+"\n")
	if got := UserEmail(ctx, copy); got != "" {
		t.Fatalf("read email through unverified gitfile: %q", got)
	}
}

// Every C0 reference record normalizes; spot-check the fields that come
// from nested or event-specific payload keys.
func TestNormalizeC0Records(t *testing.T) {
	files, err := filepath.Glob("../../../testdata/fixtures/hooks/spool/*.json")
	if err != nil || len(files) < 40 {
		t.Fatalf("fixtures: %d %v", len(files), err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := spool.Parse(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		h := Normalize(rec)
		if h.HookEvent == "" || h.SessionID == "" || h.Cwd == "" || !h.ReceivedAt.Equal(rec.ReceivedAt) {
			t.Fatalf("%s: header %+v", f, h)
		}
		if rec.Git != nil && h.RepoID != model.RepoIDForRoot(rec.Git.RepoRoot) {
			t.Fatalf("%s: repo id", f)
		}
		if h.Effort != "" {
			seen["effort"] = true
		}
		if h.StopError != "" {
			seen["stop_error"] = true
		}
		if len(h.FilePaths) > 0 {
			seen["file_paths"] = true
		}
		if h.DurationMS != nil {
			seen["duration_ms"] = true
		}
		if h.Attended != nil {
			seen["attended"] = true
		}
		if h.NotificationType != "" {
			seen["notification_type"] = true
		}
		if h.HookEvent != spool.ErrorEnumEvent && h.StopError != "" {
			t.Fatalf("%s: stop_error outside StopFailure", f)
		}
	}
	for _, k := range []string{"effort", "stop_error", "file_paths", "duration_ms", "attended", "notification_type"} {
		if !seen[k] {
			t.Errorf("no fixture produced %s", k)
		}
	}
}

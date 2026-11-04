package release_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/update"
)

// The tests in this file run release/local.sh (task release:local) only in
// throwaway repositories whose origin is a local bare repository, with a
// stub gh on PATH that fails the test if `gh release create` (or any other
// write) is ever called, and HOME set to a temp dir so the default key path
// is never the owner's.

// stubGH is a gh that answers the read-only calls local.sh makes and records
// any other call in $STUB_GH_WRITES.
const stubGH = `#!/bin/sh
case "$1 $2" in
"auth status") echo "stub gh: logged in"; exit 0 ;;
"release view")
  if [ -n "$STUB_GH_RELEASE_EXISTS" ]; then echo '{"tagName":"'"$3"'","isDraft":true}'; exit 0; fi
  echo "release not found" >&2; exit 1 ;;
esac
echo "stub gh: refusing: gh $*" >&2
echo "gh $*" >> "$STUB_GH_WRITES"
exit 97
`

// stubGoreleaser reports the pinned version and fails any build.
const stubGoreleaser = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "GitVersion:    v2.19.0"; exit 0; fi
echo "stub goreleaser: refusing: $*" >&2
echo "goreleaser $*" >> "$STUB_GH_WRITES"
exit 97
`

type sandbox struct {
	t        *testing.T
	dir      string // temp root
	repo     string // the checkout local.sh runs in
	bin      string // stub tools, first on PATH
	writes   string // file that records forbidden calls
	home     string
	extraEnv []string
}

// cacheEnv keeps the real Go and pnpm caches under the temp HOME, so the
// sandbox neither downloads a toolchain nor every UI dependency again.
var cacheEnv = sync.OnceValue(func() []string {
	var env []string
	for _, v := range []string{"GOPATH", "GOMODCACHE", "GOCACHE"} {
		if out, err := exec.Command("go", "env", v).Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
			env = append(env, v+"="+string(bytes.TrimSpace(out)))
		}
	}
	if out, err := exec.Command("pnpm", "store", "path").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		env = append(env, "npm_config_store_dir="+string(bytes.TrimSpace(out)))
	}
	return env
})

func needTools(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("release/local.sh is a bash script for the owner's macOS or Linux machine")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (s *sandbox) git(args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = s.repo
	cmd.Env = s.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *sandbox) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "PATH", "TALLY_RELEASE_KEY", "TALLY_EXTRA_TRUSTED_KEYS", "MINISIGN_PASSWORD",
			"GH_TOKEN", "GITHUB_TOKEN", "TALLY_DEFAULT_UPDATE_SOURCE", "GIT_DIR", "GIT_WORK_TREE":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, cacheEnv()...)
	return append(env,
		"HOME="+s.home,
		"PATH="+s.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_GH_WRITES="+s.writes,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
}

// newSandbox makes a temp dir with a bare origin and stub tools. With
// clone == "", the checkout is a fresh minimal repository whose main is
// pushed to origin; otherwise it is a clone of that repository's HEAD.
func newSandbox(t *testing.T, clone string) *sandbox {
	t.Helper()
	dir := t.TempDir()
	s := &sandbox{t: t, dir: dir, repo: filepath.Join(dir, "repo"), bin: filepath.Join(dir, "bin"),
		writes: filepath.Join(dir, "forbidden-calls.txt"), home: filepath.Join(dir, "home")}
	for _, d := range []string{s.bin, s.home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(s.bin, "gh"), stubGH)
	origin := filepath.Join(dir, "origin.git")
	run := func(d string, args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = d
		cmd.Env = s.env()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run(dir, "init", "--quiet", "--bare", origin)
	if clone == "" {
		writeExec(t, filepath.Join(s.bin, "goreleaser"), stubGoreleaser)
		writeExec(t, filepath.Join(s.bin, "pnpm"), "#!/bin/sh\necho stub pnpm >&2\nexit 97\n")
		if err := os.MkdirAll(s.repo, 0o755); err != nil {
			t.Fatal(err)
		}
		run(s.repo, "init", "--quiet", "-b", "main")
		goVersion := strings.TrimPrefix(runtime.Version(), "go")
		files := map[string]string{
			"go.mod":       "module example.com/releasetest\n\ngo " + goVersion + "\n",
			"Taskfile.yml": "tasks:\n  setup:\n    cmds:\n      - go install github.com/goreleaser/goreleaser/v2@v2.19.0\n",
			"README.md":    "test\n",
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(s.repo, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		run(s.repo, "add", ".")
		run(s.repo, "commit", "--quiet", "-m", "init")
	} else {
		run(dir, "clone", "--quiet", "--no-local", clone, s.repo)
		run(s.repo, "checkout", "--quiet", "-B", "main")
	}
	if clone == "" {
		run(s.repo, "remote", "add", "origin", origin)
	} else {
		run(s.repo, "remote", "set-url", "origin", origin)
	}
	run(s.repo, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	return s
}

// tag creates and pushes an annotated tag at HEAD.
func (s *sandbox) tag(name string) {
	s.t.Helper()
	s.git("tag", "-a", name, "-m", "tally "+name)
	s.git("push", "--quiet", "origin", "refs/tags/"+name)
}

func scriptPath(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs("local.sh")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// run runs local.sh in the sandbox checkout and returns its output and
// exit code.
func (s *sandbox) run(timeout time.Duration, args ...string) (string, int) {
	s.t.Helper()
	cmd := exec.Command("bash", append([]string{scriptPath(s.t)}, args...)...)
	cmd.Dir = s.repo
	cmd.Env = append(s.env(), s.extraEnv...)
	cmd.Stdin = nil // no terminal: never prompts
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	timer := time.AfterFunc(timeout, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	timer.Stop()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		s.t.Fatal(err)
	}
	return out.String(), code
}

func (s *sandbox) assertNoWrites() {
	s.t.Helper()
	if b, err := os.ReadFile(s.writes); err == nil {
		s.t.Fatalf("forbidden calls:\n%s", b)
	}
}

// TestLocalReleasePreconditions checks that a real (not dry) run stops before
// building, with a distinct exit code naming the step, when a precondition
// does not hold.
func TestLocalReleasePreconditions(t *testing.T) {
	needTools(t, "bash", "git", "go", "jq")
	cases := []struct {
		name   string
		setup  func(s *sandbox)
		args   []string
		code   int
		step   string
		reason string
	}{
		{name: "no tag", setup: func(s *sandbox) {}, code: 14, step: "4/19 (tag at HEAD)", reason: "no v* tag at HEAD"},
		{name: "tag not at HEAD", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.git("commit", "--quiet", "--allow-empty", "-m", "later")
			s.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
		}, args: []string{"--tag", "v1.2.3"}, code: 14, step: "4/19 (tag at HEAD)", reason: "not at HEAD"},
		{name: "lightweight tag", setup: func(s *sandbox) {
			s.git("tag", "v1.2.3")
		}, code: 14, step: "4/19 (tag at HEAD)", reason: "lightweight"},
		{name: "dirty tree", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			if err := os.WriteFile(filepath.Join(s.repo, "untracked.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, code: 15, step: "5/19 (clean tree)", reason: "untracked files"},
		{name: "HEAD not on origin/main", setup: func(s *sandbox) {
			s.git("commit", "--quiet", "--allow-empty", "-m", "unpushed")
			s.tag("v1.2.3")
		}, code: 16, step: "6/19 (HEAD on origin/main)", reason: "not origin/main"},
		{name: "tag not pushed", setup: func(s *sandbox) {
			s.git("tag", "-a", "v1.2.3", "-m", "x")
		}, code: 17, step: "7/19 (tag pushed)", reason: "not on origin"},
		{name: "release exists", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.extraEnv = append(s.extraEnv, "STUB_GH_RELEASE_EXISTS=1")
		}, code: 19, step: "9/19 (no release for the tag yet)", reason: "already has a release"},
		{name: "missing key file", setup: func(s *sandbox) {
			s.tag("v1.2.3")
		}, code: 20, step: "10/19 (release key file)", reason: "no release key file at " + "HOME/.config/tally-release/minisign.key"},
		{name: "bad update source", setup: func(s *sandbox) {
			s.tag("v1.2.3")
		}, args: []string{"--update-source", "github://owner"}, code: 12, step: "2/19 (update source)", reason: "is not off"},
		{name: "unknown argument", setup: func(s *sandbox) {}, args: []string{"--publish-now"}, code: 2, reason: "unknown argument"},
		{name: "key passed to a dry run", setup: func(s *sandbox) {}, args: []string{"--dry-run", "--key", "k"}, code: 2, reason: "never reads the release key"},
		// Every precondition holds: the run gets past the key check and
		// fails building the signer (this repository has no release/sign).
		{name: "all preconditions hold", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			key := filepath.Join(s.dir, "test.key")
			if err := os.WriteFile(key, []byte("untrusted comment: test\nRWQAAtest\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.extraEnv = append(s.extraEnv, "TALLY_RELEASE_KEY="+key)
		}, code: 21, step: "11/19 (build the signer and the verifier)", reason: "building"},
		// An encrypted key (minisign -G without -W) is recognised up front;
		// its password is asked for at the sign step.
		{name: "encrypted key", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			key := filepath.Join(s.dir, "test.key")
			if err := os.WriteFile(key, []byte("untrusted comment: minisign encrypted secret key\nRWRTY0Iytest\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			s.extraEnv = append(s.extraEnv, "TALLY_RELEASE_KEY="+key)
		}, code: 21, step: "11/19 (build the signer and the verifier)", reason: "(encrypted; step 16 asks for its password)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "")
			tc.setup(s)
			args := append([]string{"--repo", "thegoldenmule/tally"}, tc.args...)
			out, code := s.run(time.Minute, args...)
			if testing.Verbose() {
				t.Log(out)
			}
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			if tc.step != "" && !strings.Contains(out, "FAILED at step "+tc.step) {
				t.Errorf("step %q not named\n%s", tc.step, out)
			}
			reason := strings.ReplaceAll(tc.reason, "HOME/", s.home+"/")
			if !strings.Contains(out, reason) {
				t.Errorf("reason %q missing\n%s", reason, out)
			}
			s.assertNoWrites()
		})
	}
}

// TestLocalReleaseDryRun runs the whole dry run (task release:local:test):
// a real GoReleaser build of a tagged clone of this repository's HEAD,
// signed with a throwaway key, verified, publish-checked and not published.
// It takes several minutes, so it runs only with TALLY_RELEASE_LOCAL_E2E=1.
func TestLocalReleaseDryRun(t *testing.T) {
	if os.Getenv("TALLY_RELEASE_LOCAL_E2E") == "" {
		t.Skip("set TALLY_RELEASE_LOCAL_E2E=1 (task release:local:test)")
	}
	needTools(t, "bash", "git", "go", "jq", "goreleaser", "pnpm", "task", "sqlc")
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	s := newSandbox(t, strings.TrimSpace(string(root)))
	s.tag("v9.9.9")
	out := filepath.Join(s.dir, "out")
	// The dry run must never look at a release key; point the default at a
	// file that does not exist anyway.
	s.extraEnv = append(s.extraEnv, "TALLY_RELEASE_KEY="+filepath.Join(s.dir, "no-such.key"))
	src := "github://example/tally-e2e"
	log, code := s.run(25*time.Minute, "--dry-run", "--repo", "thegoldenmule/tally", "--update-source", src, "--out", out)
	if testing.Verbose() {
		t.Log(log)
	}
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, log)
	}
	s.assertNoWrites()
	for _, want := range []string{
		"release build of v9.9.9, update source " + src,
		"reports default: the build's default (" + src + ")",
		"verify: tally 9.9.9: 6 archives match checksums.txt",
		"gh release create v9.9.9 --draft --verify-tag --title v9.9.9 --generate-notes --repo thegoldenmule/tally",
		"Nothing was published.",
		"READY: every precondition holds",
		"skipped: a dry run signs with a throwaway key and never reads the release key",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("output lacks %q", want)
		}
	}

	// The signature verifies independently, with the throwaway key only.
	m := regexp.MustCompile(`throwaway public key (\S+)`).FindStringSubmatch(log)
	if m == nil {
		t.Fatal("no throwaway public key in the output")
	}
	keys, err := update.ParsePublicKeys(m[1])
	if err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile(filepath.Join(out, "checksums.txt"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := os.ReadFile(filepath.Join(out, "checksums.txt.minisig"))
	if err != nil {
		t.Fatal(err)
	}
	if err := update.VerifyReleaseSignature(keys, "9.9.9", sums, sig); err != nil {
		t.Fatalf("signature: %v", err)
	}
	trusted, err := update.TrustedPublicKeys()
	if err != nil {
		t.Fatal(err)
	}
	if err := update.VerifyReleaseSignature(trusted, "9.9.9", sums, sig); err == nil {
		t.Fatal("the throwaway signature verifies with the shipped keys")
	}
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 8 {
		t.Fatalf("%d files in the release directory, want 8", len(entries))
	}
}

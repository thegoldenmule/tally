//go:build !windows

// release/local.sh is a bash script for the owner's macOS or Linux machine.

package release_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/update"
)

// The tests in this file run release/local.sh (task release:local) only in
// throwaway repositories. Their origin is a github.com-looking URL that git
// rewrites (url.<bare>.insteadOf) to a local bare repository, checked
// before anything is pushed; ssh is disabled, so nothing can reach GitHub
// even if the rewrite failed. A stub gh fails the test if anything but
// `gh auth status` or `gh release view` is called, HOME is a temp dir so the
// default key path is never the owner's, and every run is in its own
// session, so no prompt can reach a terminal.

// sandboxRepo is the GitHub repository the sandbox's origin pretends to be.
// It does not exist.
const (
	sandboxRepo = "thegoldenmule/tally-local-release-sandbox"
	sandboxURL  = "git@github.com:" + sandboxRepo + ".git"
)

// stubGH answers the read-only calls local.sh makes and records any other
// call in $STUB_GH_WRITES.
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

// stubGoreleaser reports the pinned version and refuses (and records) any
// build: the precondition tests must stop before building.
const stubGoreleaser = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "GitVersion:    v2.19.0"; exit 0; fi
echo "stub goreleaser: refusing: $*" >&2
echo "goreleaser $*" >> "$STUB_GH_WRITES"
exit 97
`

// buildGoreleaser stands in for the build: it records its environment and
// working directory, optionally rewrites the running script in place
// ($STUB_REWRITE), and produces nothing.
const buildGoreleaser = `#!/bin/sh
if [ "$1" = "--version" ]; then echo "GitVersion:    v2.19.0"; exit 0; fi
env > "$STUB_DIR/goreleaser.env"
pwd > "$STUB_DIR/goreleaser.pwd"
if [ -n "$STUB_REWRITE" ]; then
  # Blank lines up to the old size, so bash resumes on one wherever it was
  # reading, then the payload; written in place (same inode).
  n=$(wc -c < "$STUB_REWRITE")
  head -c "$n" /dev/zero | tr '\0' '\n' > "$STUB_DIR/payload"
  echo 'echo HIJACKED; exit 0' >> "$STUB_DIR/payload"
  cat "$STUB_DIR/payload" > "$STUB_REWRITE"
fi
exit 0
`

const buildPnpm = `#!/bin/sh
env > "$STUB_DIR/pnpm.env"
exit 0
`

type sandbox struct {
	t        *testing.T
	dir      string // temp root
	repo     string // the checkout local.sh runs in
	bin      string // stub tools, first on PATH
	writes   string // file that records forbidden calls
	home     string
	script   string // the local.sh that runs
	extraEnv []string
}

type sandboxOpts struct {
	clone       string // clone this repository's HEAD instead of a minimal repository
	fakeRelease bool   // minimal repository: add stand-in release/ packages, so steps 11-14 run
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
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// baseEnv is the environment without anything that could point local.sh at
// a real key, token, repository or terminal.
func baseEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "HOME", "PATH", "TALLY_RELEASE_KEY", "TALLY_EXTRA_TRUSTED_KEYS", "MINISIGN_PASSWORD",
			"MINISIGN_SECRET_KEY", "MINISIGN_KEY_FILE", "GH_TOKEN", "GITHUB_TOKEN", "TALLY_DEFAULT_UPDATE_SOURCE",
			"GIT_DIR", "GIT_WORK_TREE", "GIT_SSH", "GIT_SSH_COMMAND", "SHELLOPTS", "BASH_ENV":
			continue
		}
		env = append(env, kv)
	}
	return append(env, cacheEnv()...)
}

func (s *sandbox) env() []string {
	return append(baseEnv(),
		"HOME="+s.home,
		"PATH="+s.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_GH_WRITES="+s.writes,
		"STUB_DIR="+s.dir,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_SSH_COMMAND=false", // any push or fetch that escaped the rewrite fails
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
}

func (s *sandbox) gitIn(dir string, args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = s.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *sandbox) git(args ...string) string {
	s.t.Helper()
	return s.gitIn(s.repo, args...)
}

// newSandbox makes a temp dir with a bare origin and stub tools, and a
// checkout whose main is pushed to that origin.
func newSandbox(t *testing.T, o sandboxOpts) *sandbox {
	t.Helper()
	needTools(t, "bash", "git", "go", "jq")
	dir := t.TempDir()
	s := &sandbox{t: t, dir: dir, repo: filepath.Join(dir, "repo"), bin: filepath.Join(dir, "bin"),
		writes: filepath.Join(dir, "forbidden-calls.txt"), home: filepath.Join(dir, "home")}
	script, err := filepath.Abs("local.sh")
	if err != nil {
		t.Fatal(err)
	}
	s.script = script
	if err := os.MkdirAll(s.home, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.bin, "gh"), stubGH, 0o755)
	origin := filepath.Join(dir, "origin.git")
	s.gitIn(dir, "init", "--quiet", "--bare", origin)
	if o.clone == "" {
		if o.fakeRelease {
			writeFile(t, filepath.Join(s.bin, "goreleaser"), buildGoreleaser, 0o755)
			writeFile(t, filepath.Join(s.bin, "pnpm"), buildPnpm, 0o755)
		} else {
			writeFile(t, filepath.Join(s.bin, "goreleaser"), stubGoreleaser, 0o755)
			writeFile(t, filepath.Join(s.bin, "pnpm"), "#!/bin/sh\necho stub pnpm >&2\nexit 97\n", 0o755)
		}
		goVersion := strings.TrimPrefix(runtime.Version(), "go")
		writeFile(t, filepath.Join(s.repo, "go.mod"), "module example.com/releasetest\n\ngo "+goVersion+"\n", 0o644)
		writeFile(t, filepath.Join(s.repo, "Taskfile.yml"), "tasks:\n  setup:\n    cmds:\n      - go install github.com/goreleaser/goreleaser/v2@v2.19.0\n", 0o644)
		writeFile(t, filepath.Join(s.repo, "README.md"), "test\n", 0o644)
		if o.fakeRelease {
			for _, p := range []string{"sign", "verify", "throwawaykey"} {
				writeFile(t, filepath.Join(s.repo, "release", p, "main.go"), "package main\n\nfunc main() {}\n", 0o644)
			}
			pc, err := os.ReadFile("publish-check.sh")
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(s.repo, "release", "publish-check.sh"), string(pc), 0o755)
		}
		s.gitIn(dir, "init", "--quiet", "-b", "main", s.repo)
		s.git("add", ".")
		s.git("commit", "--quiet", "-m", "init")
		s.git("remote", "add", "origin", sandboxURL)
	} else {
		s.gitIn(dir, "clone", "--quiet", "--no-local", o.clone, s.repo)
		s.git("checkout", "--quiet", "-B", "main")
		s.git("remote", "set-url", "origin", sandboxURL)
	}
	s.git("config", "url."+origin+".insteadOf", sandboxURL)
	// Never push anywhere but the bare repository.
	if got := s.git("remote", "get-url", "origin"); got != origin {
		t.Fatalf("origin resolves to %q, want the local bare repository %q", got, origin)
	}
	if got := s.git("remote", "get-url", "--push", "origin"); got != origin {
		t.Fatalf("origin pushes to %q, want the local bare repository %q", got, origin)
	}
	s.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
	return s
}

// tag creates and pushes an annotated tag at HEAD.
func (s *sandbox) tag(name string) {
	s.t.Helper()
	s.git("tag", "-a", name, "-m", "tally "+name)
	s.git("push", "--quiet", "origin", "refs/tags/"+name)
}

// runCmd runs cmd in its own session (no controlling terminal) with a
// deadline and returns its combined output and exit code.
func runCmd(t *testing.T, cmd *exec.Cmd, timeout time.Duration) (string, int) {
	t.Helper()
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(timeout, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	timer.Stop()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return out.String(), code
}

// run runs local.sh in the sandbox checkout.
func (s *sandbox) run(timeout time.Duration, args ...string) (string, int) {
	s.t.Helper()
	cmd := exec.Command("bash", append([]string{s.script}, args...)...)
	cmd.Dir = s.repo
	cmd.Env = append(s.env(), s.extraEnv...)
	out, code := runCmd(s.t, cmd, timeout)
	if testing.Verbose() {
		s.t.Log(out)
	}
	return out, code
}

func (s *sandbox) assertNoWrites() {
	s.t.Helper()
	if b, err := os.ReadFile(s.writes); err == nil {
		s.t.Fatalf("forbidden calls:\n%s", b)
	}
}

// fakeKey writes a stand-in key file (never a real key) and points
// TALLY_RELEASE_KEY at it.
func (s *sandbox) fakeKey(line string) {
	s.t.Helper()
	key := filepath.Join(s.dir, "test.key")
	writeFile(s.t, key, "untrusted comment: test\n"+line+"\n", 0o600)
	s.extraEnv = append(s.extraEnv, "TALLY_RELEASE_KEY="+key)
}

// TestLocalReleasePreconditions checks that a real (not dry) run stops before
// building, with a distinct exit code naming the step, when a precondition
// does not hold.
func TestLocalReleasePreconditions(t *testing.T) {
	cases := []struct {
		name  string
		setup func(s *sandbox)
		args  []string
		code  int
		step  string
		want  []string
	}{
		{name: "no tag", setup: func(s *sandbox) {}, code: 14, step: "4/20 (tag at HEAD)", want: []string{"no v* tag at HEAD"}},
		{name: "tag not at HEAD", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.git("commit", "--quiet", "--allow-empty", "-m", "later")
			s.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
		}, args: []string{"--tag", "v1.2.3"}, code: 14, step: "4/20 (tag at HEAD)", want: []string{"not at HEAD"}},
		{name: "lightweight tag", setup: func(s *sandbox) {
			s.git("tag", "v1.2.3")
		}, code: 14, step: "4/20 (tag at HEAD)", want: []string{"lightweight"}},
		{name: "dirty tree", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			writeFile(t, filepath.Join(s.repo, "untracked.txt"), "x", 0o644)
		}, code: 15, step: "5/20 (clean tree)", want: []string{"untracked files"}},
		{name: "assume-unchanged file", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.git("update-index", "--assume-unchanged", "README.md")
			writeFile(t, filepath.Join(s.repo, "README.md"), "edited\n", 0o644)
		}, code: 15, step: "5/20 (clean tree)", want: []string{"h README.md", "assume-unchanged"}},
		{name: "HEAD not on origin/main", setup: func(s *sandbox) {
			s.git("commit", "--quiet", "--allow-empty", "-m", "unpushed")
			s.tag("v1.2.3")
		}, code: 16, step: "6/20 (HEAD on origin/main)", want: []string{"not origin/main"}},
		{name: "tag not pushed", setup: func(s *sandbox) {
			s.git("tag", "-a", "v1.2.3", "-m", "x")
		}, code: 17, step: "7/20 (tags match origin)", want: []string{"not on origin"}},
		{name: "older local tag differs from origin", setup: func(s *sandbox) {
			s.tag("v1.0.0")
			s.git("commit", "--quiet", "--allow-empty", "-m", "next")
			s.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
			s.tag("v1.2.3")
			s.git("tag", "-f", "-a", "v1.0.0", "-m", "rewritten", "HEAD~1")
		}, code: 17, step: "7/20 (tags match origin)", want: []string{"would clobber existing tag", "a local tag differs from origin's"}},
		{name: "local-only older tag", setup: func(s *sandbox) {
			s.git("tag", "-a", "v1.0.0", "-m", "never pushed")
			s.git("commit", "--quiet", "--allow-empty", "-m", "next")
			s.git("push", "--quiet", "origin", "HEAD:refs/heads/main")
			s.tag("v1.2.3")
		}, code: 17, step: "7/20 (tags match origin)", want: []string{"refs/tags/v1.0.0", "not on origin, or differ"}},
		{name: "release exists", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.extraEnv = append(s.extraEnv, "STUB_GH_RELEASE_EXISTS=1")
		}, code: 19, step: "9/20 (no release for the tag yet)", want: []string{"already has a release"}},
		{name: "missing key file", setup: func(s *sandbox) {
			s.tag("v1.2.3")
		}, code: 20, step: "10/20 (release key file)", want: []string{"no release key file at HOME/.config/tally-release/minisign.key"}},
		{name: "bad update source", setup: func(s *sandbox) {
			s.tag("v1.2.3")
		}, args: []string{"--update-source", "github://owner"}, code: 12, step: "2/20 (update source)", want: []string{"is not off"}},
		// Only --update-source sets it; the environment variable is ignored.
		{name: "update source env ignored", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.extraEnv = append(s.extraEnv, "TALLY_DEFAULT_UPDATE_SOURCE=not-a-source")
		}, code: 20, step: "10/20 (release key file)", want: []string{"update source for a release build: off"}},
		{name: "origin not on github.com", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.git("config", "remote.origin.url", filepath.Join(s.dir, "origin.git"))
		}, code: 13, step: "3/20 (repository)", want: []string{"is not a github.com repository URL"}},
		{name: "unknown argument", setup: func(s *sandbox) {}, args: []string{"--repo", "someone/else"}, code: 2, want: []string{"unknown argument '--repo'"}},
		{name: "key passed to a dry run", setup: func(s *sandbox) {}, args: []string{"--dry-run", "--key", "k"}, code: 2, want: []string{"never reads the release key"}},
		// Every precondition holds: the run checks out the tag and fails
		// building the signer (this repository has no release/sign).
		{name: "all preconditions hold", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.fakeKey("RWQAAtest")
		}, code: 22, step: "12/20 (build the signer and the verifier)", want: []string{"every local v* tag is origin's (including v1.2.3)", "all modules verified", "building"}},
		// An encrypted key (minisign -G without -W) is recognised up front;
		// its password is asked for at the sign step.
		{name: "encrypted key", setup: func(s *sandbox) {
			s.tag("v1.2.3")
			s.fakeKey("RWRTY0Iytest")
		}, code: 22, step: "12/20 (build the signer and the verifier)", want: []string{"(encrypted; step 17 asks for its password)"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, sandboxOpts{})
			tc.setup(s)
			out, code := s.run(time.Minute, tc.args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			if tc.step != "" && !strings.Contains(out, "FAILED at step "+tc.step) {
				t.Errorf("step %q not named\n%s", tc.step, out)
			}
			for _, w := range tc.want {
				w = strings.ReplaceAll(w, "HOME/", s.home+"/")
				if !strings.Contains(out, w) {
					t.Errorf("output lacks %q\n%s", w, out)
				}
			}
			s.assertNoWrites()
			// The clean checkout (step 11) is removed again.
			if wt := s.git("worktree", "list", "--porcelain"); strings.Count(wt, "worktree ") != 1 {
				t.Errorf("worktree left behind:\n%s", wt)
			}
		})
	}
}

// secretNames must never reach the build's third-party code (pnpm and
// GoReleaser with its hooks).
var secretNames = []string{"MINISIGN_PASSWORD", "GH_TOKEN", "GITHUB_TOKEN", "MINISIGN_SECRET_KEY",
	"TALLY_RELEASE_KEY", "MINISIGN_KEY_FILE", "TALLY_EXTRA_TRUSTED_KEYS"}

// buildSandbox is a tagged sandbox whose real run gets through the build
// step (stand-in signer and verifier, stub pnpm and goreleaser) and then
// stops at step 15, because the stub build produced nothing.
func buildSandbox(t *testing.T) *sandbox {
	s := newSandbox(t, sandboxOpts{fakeRelease: true})
	s.tag("v1.2.3")
	s.fakeKey("RWQAAtest")
	return s
}

// TestLocalReleaseBuildEnvironment checks what the build step's third-party
// code sees: no secret, token or key path, no GOFLAGS or go env file, and a
// fresh checkout of the tag rather than the owner's.
func TestLocalReleaseBuildEnvironment(t *testing.T) {
	s := buildSandbox(t)
	s.extraEnv = append(s.extraEnv,
		"MINISIGN_PASSWORD=sentinel-password", "GH_TOKEN=sentinel-gh-token", "GITHUB_TOKEN=sentinel-github-token",
		"MINISIGN_SECRET_KEY=sentinel-secret-key", "MINISIGN_KEY_FILE=/sentinel/minisign.key",
		"TALLY_EXTRA_TRUSTED_KEYS=sentinel-extra-key", "GOFLAGS=-sentinel-goflags",
		"TALLY_DEFAULT_UPDATE_SOURCE=github://sentinel/source")
	out, code := s.run(2 * time.Minute)
	if code != 25 || !strings.Contains(out, "FAILED at step 15/20 (release version)") {
		t.Fatalf("exit %d, want 25 at step 15\n%s", code, out)
	}
	s.assertNoWrites()
	for _, tool := range []string{"pnpm", "goreleaser"} {
		b, err := os.ReadFile(filepath.Join(s.dir, tool+".env"))
		if err != nil {
			t.Fatalf("%s never ran: %v\n%s", tool, err, out)
		}
		env := "\n" + string(b)
		for _, name := range secretNames {
			if strings.Contains(env, "\n"+name+"=") {
				t.Errorf("%s saw %s", tool, name)
			}
		}
		if strings.Contains(env, "sentinel") {
			t.Errorf("%s saw a sentinel value:\n%s", tool, env)
		}
		for _, want := range []string{"\nGOENV=off\n", "\nGOFLAGS=\n", "\nTALLY_DEFAULT_UPDATE_SOURCE=off\n",
			"\nREPO_OWNER=thegoldenmule\n", "\nREPO_NAME=tally-local-release-sandbox\n", "\nGORELEASER_CURRENT_TAG=v1.2.3\n"} {
			if !strings.Contains(env, want) {
				t.Errorf("%s env lacks %q", tool, strings.TrimSpace(want))
			}
		}
	}
	pwd, err := os.ReadFile(filepath.Join(s.dir, "goreleaser.pwd"))
	if err != nil {
		t.Fatal(err)
	}
	if dir := strings.TrimSpace(string(pwd)); !strings.HasSuffix(dir, "/src") || strings.HasPrefix(dir, s.repo) {
		t.Errorf("goreleaser ran in %s, want the fresh checkout <work>/src", dir)
	}
}

// TestLocalReleaseSelfModifyingBuild checks that a build that rewrites
// local.sh while it runs (bash reads scripts lazily) does not change what
// the running script does next.
func TestLocalReleaseSelfModifyingBuild(t *testing.T) {
	s := buildSandbox(t)
	orig, err := os.ReadFile(s.script)
	if err != nil {
		t.Fatal(err)
	}
	s.script = filepath.Join(s.dir, "local.sh")
	writeFile(t, s.script, string(orig), 0o755)
	s.extraEnv = append(s.extraEnv, "STUB_REWRITE="+s.script)
	out, code := s.run(2 * time.Minute)
	rewritten, err := os.ReadFile(s.script)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(rewritten, []byte("HIJACKED")) {
		t.Fatal("the stub build did not rewrite the script")
	}
	if strings.Contains(out, "HIJACKED") {
		t.Fatalf("the rewritten script ran:\n%s", out)
	}
	if code != 25 || !strings.Contains(out, "FAILED at step 15/20 (release version)") {
		t.Fatalf("exit %d, want 25 at step 15\n%s", code, out)
	}
	s.assertNoWrites()
}

// recordingGH records every call: the working directory, then one argument
// per line, then "--end".
const recordingGH = `#!/bin/sh
{ echo "cwd=$(pwd -P)"; for a in "$@"; do echo "$a"; done; echo "--end"; } >> "$GH_RECORD"
exit 0
`

type ghCall struct {
	cwd  string
	args []string
}

func readCalls(t *testing.T, path string) []ghCall {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []ghCall
	var c *ghCall
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "cwd="):
			calls = append(calls, ghCall{cwd: strings.TrimPrefix(line, "cwd=")})
			c = &calls[len(calls)-1]
		case line == "--end":
			c = nil
		case c != nil:
			c.args = append(c.args, line)
		}
	}
	return calls
}

// publishDriver sources local.sh (which then defines its functions without
// running main) and calls publish_release with the globals the earlier
// steps would have set.
const publishDriver = `set -euo pipefail
source "$LOCAL_SH"
step=20 step_name=publish reported=0 dry_run=0 shim="" gh_token=""
work=$W stage=$W/release tag=$TAG repo=` + sandboxRepo + ` version=${TAG#v} update_src=off
key_id=ABCDEF0123456789 yes=$YES confirm_in=$ANSWER confirm_out=$W/prompt.txt
checksums_sha=$CS signature_sha=$SS
publish_check_sha=$(sha256 "$work/bin/publish-check.sh")
files=()
while IFS= read -r f; do files+=("$f"); done < "$W/upload.txt"
if [ -n "$TAMPER" ]; then echo evil > "$stage/$TAMPER"; fi
publish_release
`

// TestLocalReleasePublish runs step 20 (publish_release) with a recording gh.
func TestLocalReleasePublish(t *testing.T) {
	needTools(t, "bash", "sha256sum")
	script, err := filepath.Abs("local.sh")
	if err != nil {
		t.Fatal(err)
	}
	pc, err := os.ReadFile("publish-check.sh")
	if err != nil {
		t.Fatal(err)
	}
	setup := func(t *testing.T, tag string) (w, cs, ss string, files []string) {
		w = t.TempDir()
		version := strings.TrimPrefix(tag, "v")
		writeFile(t, filepath.Join(w, "bin", "publish-check.sh"), string(pc), 0o755)
		writeFile(t, filepath.Join(w, "bin", "gh"), recordingGH, 0o755)
		var sums strings.Builder
		for _, tg := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
			ext := ".tar.gz"
			if strings.HasPrefix(tg, "windows") {
				ext = ".zip"
			}
			name := "tally_" + version + "_" + tg + ext
			body := "archive " + name
			writeFile(t, filepath.Join(w, "release", name), body, 0o644)
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256([]byte(body)), name)
			files = append(files, name)
		}
		writeFile(t, filepath.Join(w, "release", "checksums.txt"), sums.String(), 0o644)
		writeFile(t, filepath.Join(w, "release", "checksums.txt.minisig"), "signature", 0o644)
		files = append(files, "checksums.txt", "checksums.txt.minisig")
		writeFile(t, filepath.Join(w, "upload.txt"), strings.Join(files, "\n")+"\n", 0o644)
		cs = fmt.Sprintf("%x", sha256.Sum256([]byte(sums.String())))
		ss = fmt.Sprintf("%x", sha256.Sum256([]byte("signature")))
		return w, cs, ss, files
	}
	run := func(t *testing.T, tag, answer, yes, tamper string) (w, out string, code int, calls []ghCall, files []string) {
		w, cs, ss, files := setup(t, tag)
		answerFile := filepath.Join(w, "answer.txt")
		writeFile(t, answerFile, answer, 0o644)
		writeFile(t, filepath.Join(w, "driver.sh"), publishDriver, 0o644)
		cmd := exec.Command("bash", filepath.Join(w, "driver.sh"))
		cmd.Dir = w
		cmd.Env = append(baseEnv(), "HOME="+w, "PATH="+filepath.Join(w, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"LOCAL_SH="+script, "W="+w, "TAG="+tag, "YES="+yes, "ANSWER="+answerFile, "CS="+cs, "SS="+ss,
			"TAMPER="+tamper, "GH_RECORD="+filepath.Join(w, "gh-calls.txt"))
		out, code = runCmd(t, cmd, time.Minute)
		return w, out, code, readCalls(t, filepath.Join(w, "gh-calls.txt")), files
	}
	stageDir := func(t *testing.T, w string) string {
		d, err := filepath.EvalSymlinks(filepath.Join(w, "release"))
		if err != nil {
			t.Fatal(err)
		}
		return d
	}

	t.Run("confirmed", func(t *testing.T) {
		w, out, code, calls, files := run(t, "v1.2.0", "y\n", "0", "")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if len(calls) != 3 {
			t.Fatalf("gh calls %+v, want create, edit, view", calls)
		}
		wantCreate := append([]string{"release", "create", "v1.2.0", "--draft", "--verify-tag", "--title", "v1.2.0",
			"--generate-notes", "--repo", sandboxRepo}, files...)
		if !slices.Equal(calls[0].args, wantCreate) {
			t.Errorf("create argv\n got %q\nwant %q", calls[0].args, wantCreate)
		}
		if calls[0].cwd != stageDir(t, w) {
			t.Errorf("uploaded from %s, want the stage %s", calls[0].cwd, stageDir(t, w))
		}
		wantEdit := []string{"release", "edit", "v1.2.0", "--draft=false", "--repo", sandboxRepo}
		if !slices.Equal(calls[1].args, wantEdit) {
			t.Errorf("edit argv\n got %q\nwant %q", calls[1].args, wantEdit)
		}
		prompt, err := os.ReadFile(filepath.Join(w, "prompt.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"v1.2.0 (tally 1.2.0) to github.com/" + sandboxRepo, "update source  off",
			"signed by key  ABCDEF0123456789", "files          8", "Publish? [y/N]"} {
			if !strings.Contains(string(prompt), want) {
				t.Errorf("prompt lacks %q:\n%s", want, prompt)
			}
		}
	})
	t.Run("pre-release with --yes", func(t *testing.T) {
		w, out, code, calls, _ := run(t, "v1.2.0-beta.1", "", "1", "")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if len(calls) != 3 || !slices.Contains(calls[0].args, "--prerelease") {
			t.Fatalf("gh calls %+v", calls)
		}
		if _, err := os.Stat(filepath.Join(w, "prompt.txt")); err == nil {
			t.Error("--yes still prompted")
		}
	})
	t.Run("declined", func(t *testing.T) {
		_, out, code, calls, _ := run(t, "v1.2.0", "n\n", "0", "")
		if code != 30 || !strings.Contains(out, "not confirmed; nothing was published") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if len(calls) != 0 {
			t.Fatalf("gh called after a declined confirmation: %+v", calls)
		}
	})
	t.Run("archive swapped after the check", func(t *testing.T) {
		_, out, code, calls, _ := run(t, "v1.2.0", "", "1", "tally_1.2.0_linux_amd64.tar.gz")
		if code != 30 || !strings.Contains(out, "publish-check refused the release directory") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if len(calls) != 0 {
			t.Fatalf("gh called for a tampered stage: %+v", calls)
		}
	})
}

// TestLocalReleaseDryRun runs the whole dry run (task release:local:test):
// a real GoReleaser build of a tagged clone of this repository's HEAD,
// signed with a throwaway key, verified, publish-checked and not published.
// It takes a few minutes, so it runs only with TALLY_RELEASE_LOCAL_E2E=1.
func TestLocalReleaseDryRun(t *testing.T) {
	if os.Getenv("TALLY_RELEASE_LOCAL_E2E") == "" {
		t.Skip("set TALLY_RELEASE_LOCAL_E2E=1 (task release:local:test)")
	}
	needTools(t, "goreleaser", "pnpm", "task", "sqlc")
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatal(err)
	}
	s := newSandbox(t, sandboxOpts{clone: strings.TrimSpace(string(root))})
	s.tag("v9.9.9")
	out := filepath.Join(s.dir, "out")
	// The dry run must never look at a release key; point the default at a
	// file that does not exist anyway.
	s.extraEnv = append(s.extraEnv, "TALLY_RELEASE_KEY="+filepath.Join(s.dir, "no-such.key"))
	src := "github://example/tally-e2e"
	log, code := s.run(25*time.Minute, "--dry-run", "--update-source", src, "--out", out)
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, log)
	}
	s.assertNoWrites()
	for _, want := range []string{
		"all modules verified",
		"release build of v9.9.9, update source " + src,
		"reports default: the build's default (" + src + ")",
		"verify: tally 9.9.9: 6 archives match checksums.txt",
		"gh release create v9.9.9 --draft --verify-tag --title v9.9.9 --generate-notes --repo " + sandboxRepo,
		"Nothing was published.",
		"READY (key file not checked in a dry run): every other precondition holds",
		"skipped: a dry run signs with a throwaway key and never reads the release key",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if wt := s.git("worktree", "list", "--porcelain"); strings.Count(wt, "worktree ") != 1 {
		t.Errorf("worktree left behind:\n%s", wt)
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

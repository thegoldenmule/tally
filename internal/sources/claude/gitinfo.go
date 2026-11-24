package claude

import (
	"bufio"
	"bytes"
	"context"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
	gitsrc "github.com/thegoldenmule/tally/internal/sources/git"
)

// GitInfo contains the metadata looked up for repo.discovered. Empty fields are unknown.
type GitInfo struct {
	RemoteURL string
	UserEmail string
	MainRoot  string
}

// GitInfoFunc looks up a checkout's metadata before the ingest transaction.
type GitInfoFunc func(ctx context.Context, root string) GitInfo

// DefaultGitInfo reads the remote URL from the repository's config file
// ([RemoteURL]) and the email with `git -C <root> config user.email`
// ([UserEmail]), which includes the global config. It resolves the main checkout
// from local git metadata with [gitsrc.MainRoot].
//
// A root that is not absolute on the running OS (relative, or a record
// written on another OS) or is a UNC share yields empty details: nothing is read
// and git never runs there (the spool record's string check accepts every
// OS's absolute forms, for fixtures).
func DefaultGitInfo(ctx context.Context, root string) GitInfo {
	if !safefile.LocalAbs(root) {
		return GitInfo{}
	}
	return GitInfo{RemoteURL: RemoteURL(root), UserEmail: UserEmail(ctx, root), MainRoot: gitsrc.MainRoot(root)}
}

// gitTimeout bounds the `git config` call.
const gitTimeout = 3 * time.Second

// gitInfoTimeout bounds one [Ingester] lookup of a repository's details,
// whatever the GitInfoFunc does: a lookup that has not returned by then
// counts as unknown and the records ingest without git metadata.
const gitInfoTimeout = 5 * time.Second

// UserEmail runs `git -C <root> config user.email` and returns its output,
// or "" when git is missing, fails or times out. It resolves git and builds
// its environment as the git source does ([gitsrc.ResolveBinary],
// [gitsrc.Env]): a .cmd/.bat shim is refused on Windows and GIT_* variables
// that could redirect or reconfigure git are dropped.
func UserEmail(ctx context.Context, root string) string {
	bin, err := gitsrc.ResolveBinary("git")
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-C", root, "config", "user.email")
	cmd.Env = gitsrc.Env()
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// RemoteURL returns the url of remote "origin" in the repository's git
// config, else of the first remote, else "". It follows a .git file
// (worktrees and submodules: "gitdir: <path>") and the worktree's
// commondir. Credentials in the URL (https://user:token@host/…) are removed.
// The config is read with [gitsrc.ReadConfig]: only regular files, each
// with a size cap, so a crafted repository (a FIFO .git, a config
// symlinked to /dev/zero) yields "" at once instead of blocking or
// exhausting memory.
func RemoteURL(root string) string {
	cfg, err := gitsrc.ReadConfig(root)
	if err != nil {
		return ""
	}
	return stripCredentials(parseRemote(cfg))
}

// parseRemote extracts the remote URL from git config text.
func parseRemote(cfg []byte) string {
	var first, origin, section string
	sc := bufio.NewScanner(bytes.NewReader(cfg))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		name, ok := strings.CutPrefix(section, "remote ")
		if !ok {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "url") {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		if first == "" {
			first = v
		}
		if strings.Trim(strings.TrimSpace(name), `"`) == "origin" && origin == "" {
			origin = v
		}
	}
	if origin != "" {
		return origin
	}
	return first
}

// stripCredentials removes a password or token from a URL's userinfo. A
// bare user name (git@ in ssh URLs) is kept; scp-style addresses are
// returned unchanged.
func stripCredentials(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.User == nil {
		return raw
	}
	if _, hasPass := u.User.Password(); hasPass || u.Scheme == "http" || u.Scheme == "https" {
		u.User = nil
	}
	return u.String()
}

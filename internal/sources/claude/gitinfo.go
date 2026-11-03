package claude

import (
	"bufio"
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// GitInfoFunc returns what repo.discovered records about the repository at
// root: the remote URL and the user's git email. Empty strings mean unknown.
type GitInfoFunc func(ctx context.Context, root string) (remoteURL, userEmail string)

// DefaultGitInfo reads the remote URL from the repository's config file
// ([RemoteURL]) and the email with `git -C <root> config user.email`
// ([UserEmail]), which includes the global config.
func DefaultGitInfo(ctx context.Context, root string) (string, string) {
	return RemoteURL(root), UserEmail(ctx, root)
}

// gitTimeout bounds the `git config` call.
const gitTimeout = 3 * time.Second

// UserEmail runs `git -C <root> config user.email` and returns its output,
// or "" when git is missing, fails or times out.
func UserEmail(ctx context.Context, root string) string {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "config", "user.email")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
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
func RemoteURL(root string) string {
	cfg, err := os.ReadFile(filepath.Join(gitDir(root), "config"))
	if err != nil {
		return ""
	}
	return stripCredentials(parseRemote(cfg))
}

// gitDir resolves the directory holding the shared config of the
// repository at root.
func gitDir(root string) string {
	dot := filepath.Join(root, ".git")
	fi, err := os.Stat(dot)
	if err != nil || fi.IsDir() {
		return dot
	}
	b, err := os.ReadFile(dot)
	if err != nil {
		return dot
	}
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return dot
	}
	gd = filepath.FromSlash(strings.TrimSpace(gd))
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(root, gd)
	}
	if c, err := os.ReadFile(filepath.Join(gd, "commondir")); err == nil {
		cd := filepath.FromSlash(strings.TrimSpace(string(c)))
		if !filepath.IsAbs(cd) {
			cd = filepath.Join(gd, cd)
		}
		return filepath.Clean(cd)
	}
	return gd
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

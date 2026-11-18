package git

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

// Size caps for the git files read without running git (all through
// [safefile], which also refuses FIFOs, devices and symlinks, so a crafted
// repository cannot block or exhaust the daemon).
const (
	// ConfigLimit caps how much of a repository's config is read; a longer
	// config is read up to its last complete line within the limit.
	ConfigLimit  = 64 << 10
	pointerLimit = 4 << 10 // a ".git" file or commondir: one path
)

// ReadConfig returns the shared config file of the repository at root
// (following a ".git" file, "gitdir: <path>", and a worktree's commondir),
// at most [ConfigLimit] bytes of it cut back to a whole line. Only regular
// files are read.
func ReadConfig(root string) ([]byte, error) {
	cfg, cut, err := safefile.ReadHead(filepath.Join(GitDir(root), "config"), ConfigLimit)
	if err != nil {
		return nil, err
	}
	if cut {
		if i := bytes.LastIndexByte(cfg, '\n'); i >= 0 {
			cfg = cfg[:i]
		} else {
			cfg = nil
		}
	}
	return cfg, nil
}

// GitDir resolves the directory holding the shared config of the
// repository at root: <root>/.git, or what a ".git" file points at (then
// that directory's commondir, for a linked worktree). It never runs git,
// reads only small regular files and never follows a pointer to a UNC
// path.
func GitDir(root string) string {
	dot := filepath.Join(root, ".git")
	fi, err := os.Lstat(dot)
	if err != nil || !fi.Mode().IsRegular() {
		return dot
	}
	b, err := safefile.ReadFile(dot, pointerLimit)
	if err != nil {
		return dot
	}
	gd, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
	if !ok {
		return dot
	}
	gd = filepath.FromSlash(strings.TrimSpace(gd))
	if safefile.IsUNC(gd) {
		return dot // a network gitdir is never followed
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(root, gd)
	}
	if c, err := safefile.ReadFile(filepath.Join(gd, "commondir"), pointerLimit); err == nil {
		cd := filepath.FromSlash(strings.TrimSpace(string(c)))
		if safefile.IsUNC(cd) {
			return gd
		}
		if !filepath.IsAbs(cd) {
			cd = filepath.Join(gd, cd)
		}
		return filepath.Clean(cd)
	}
	return gd
}

// WalkConfig calls fn for every key = value line of git config text, with
// the section header as written ("core", `remote "origin"`), the key
// lower-cased and the value unquoted. It is a small reader for the few
// keys tally needs, not a full git config parser (no includes, no
// continuation lines).
func WalkConfig(cfg []byte, fn func(section, key, value string)) {
	var section string
	sc := bufio.NewScanner(bytes.NewReader(cfg))
	sc.Buffer(make([]byte, 0, 4096), ConfigLimit)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			// A bare key ("promisor") means true.
			k, v = line, "true"
		}
		fn(section, strings.ToLower(strings.TrimSpace(k)), strings.Trim(strings.TrimSpace(v), `"`))
	}
}

// TreesMayBeMissing reports whether the config is that of a partial clone
// whose filter may leave trees out (`git clone --filter=tree:0`, or a
// filter tally does not recognize). There, `git log --name-only` would
// need trees the clone lacks: git fetches them from the promisor remote
// (git before 2.44 ignores GIT_NO_LAZY_FETCH), or fails without network.
// A blob-only filter (blob:none, blob:limit=…) keeps every tree, so names
// stay available.
func TreesMayBeMissing(cfg []byte) bool {
	partial := false
	filters := map[string]string{} // remote -> partialclonefilter
	promisors := map[string]bool{}
	WalkConfig(cfg, func(section, key, value string) {
		low := strings.ToLower(section)
		switch {
		case low == "extensions" && key == "partialclone" && value != "":
			partial = true
			promisors[value] = true
		case strings.HasPrefix(low, "remote "):
			name := strings.Trim(strings.TrimSpace(section[len("remote "):]), `"`)
			switch key {
			case "promisor":
				if isTrue(value) {
					partial = true
					promisors[name] = true
				}
			case "partialclonefilter":
				filters[name] = strings.ToLower(value)
			}
		}
	})
	if !partial {
		return false
	}
	for name := range promisors {
		if !strings.HasPrefix(filters[name], "blob:") {
			return true
		}
	}
	return false
}

// NoFileNames reports whether the repository at root is scanned without
// --name-only: its config ([ReadConfig]) says trees may be missing
// ([TreesMayBeMissing]). An unreadable config does not count.
func NoFileNames(root string) bool {
	cfg, err := ReadConfig(root)
	if os.IsNotExist(err) && bareLayout(root) {
		// A verified worktree can introduce a bare common to the scanner.
		cfg, _, err = safefile.ReadHead(filepath.Join(root, "config"), ConfigLimit)
	}
	return err == nil && TreesMayBeMissing(cfg)
}

func isTrue(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

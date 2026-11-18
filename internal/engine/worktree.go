package engine

import (
	"path"
	"strings"

	"github.com/thegoldenmule/tally/internal/model"
)

// windowsRoot identifies absolute drive and UNC paths without consulting the host OS.
func windowsRoot(p string) bool {
	return strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") ||
		(len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) &&
			p[1] == ':' && (p[2] == '/' || p[2] == '\\'))
}

// rootKey compares recorded absolute checkout roots independently of the replay
// host. Validate components before normalization so traversal cannot invent a
// relationship. Preserve the spelling of every component and drive letter.
func rootKey(root string) string {
	p := root
	var components string
	if windowsRoot(p) {
		p = strings.ReplaceAll(p, `\`, "/")
		if tail, unc := strings.CutPrefix(p, "//"); unc {
			if !strings.Contains(tail, "/") { // a UNC volume requires server and share
				return ""
			}
			components = tail
		} else {
			components = p[3:] // absolute drive and separator
		}
	} else {
		var absolute bool
		components, absolute = strings.CutPrefix(p, "/")
		if !absolute {
			return ""
		}
	}
	if components != "" {
		for part := range strings.SplitSeq(components, "/") {
			if part == "" || part == "." || part == ".." {
				return ""
			}
		}
	}
	return p
}

// agentWorktreeParent takes a validated root key and strips one checkout suffix.
func agentWorktreeParent(p string) string {
	dir, name := path.Split(p)
	base, ok := strings.CutSuffix(dir, "/.claude/worktrees/")
	if !ok || name == "" || strings.HasPrefix(name, "~") {
		return ""
	}
	if base == "" || (windowsRoot(p) && len(base) == 2 && base[1] == ':') {
		return base + "/"
	}
	return base
}

// worktreeParents maps recorded checkout roots to their catalogued parents.
// The catalog supplies the actual repo id, including on cross-platform replay.
func worktreeParents(in model.Inputs) map[string]model.Repo {
	rows := make(map[string]model.Repo, len(in.Repos))
	for _, repo := range in.Repos { // canonical order by id
		if key := rootKey(repo.Root); key != "" && repo.ID != "" {
			rows[key] = repo
		}
	}
	parents := map[string]model.Repo{}
	add := func(root string) {
		base := agentWorktreeParent(rootKey(root))
		if parent, ok := rows[base]; ok && agentWorktreeParent(base) == "" {
			parents[root] = parent
		}
	}
	for _, turn := range in.Turns {
		for _, seg := range turn.Segments {
			add(seg.RepoRoot)
		}
	}
	return parents
}

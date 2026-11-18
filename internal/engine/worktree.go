package engine

import (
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
// relationship. Windows drive and UNC paths are case-insensitive.
func rootKey(root string) string {
	p := root
	var components string
	if windowsRoot(p) {
		p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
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
		p := rootKey(root)
		i := strings.LastIndexByte(p, '/')
		const marker = "/.claude/worktrees"
		if i < 0 || i+1 == len(p) || !strings.HasSuffix(p[:i], marker) {
			return
		}
		base := strings.TrimSuffix(p[:i], marker)
		if base == "" || (windowsRoot(p) && len(base) == 2 && base[1] == ':') {
			base += "/"
		}
		if parent, ok := rows[base]; ok {
			parents[root] = parent
		}
	}
	for _, repo := range in.Repos {
		add(repo.Root)
	}
	for _, turn := range in.Turns {
		for _, seg := range turn.Segments {
			add(seg.RepoRoot)
		}
	}
	return parents
}

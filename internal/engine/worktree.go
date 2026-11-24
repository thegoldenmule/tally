package engine

import (
	"net/url"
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

// remoteKey identifies the repository a remote URL names, so that clones and
// worktrees of one repository share a key: scp-style, ssh and https forms of
// the same host and path agree, case, a trailing ".git", ports and user names
// aside. An absolute local path (or file:// URL) keys by its cleaned path. A
// relative path or anything unparseable has no key.
func remoteKey(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var host, p string
	if windowsRoot(s) {
		k := rootKey(strings.TrimRight(s, `/\`))
		if k == "" {
			return ""
		}
		k = strings.TrimRight(strings.TrimSuffix(k, ".git"), "/")
		return "file:" + strings.ToLower(k)
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		if u.Scheme == "file" {
			s = u.Path
		} else {
			host, p = u.Hostname(), u.Path
		}
	} else if i := strings.Index(s, ":"); i > 0 && !strings.Contains(s[:i], "/") {
		host, p = s[:i], s[i+1:] // scp-style [user@]host:path
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
	}
	if host == "" {
		k := rootKey(strings.TrimRight(s, "/"))
		if k == "" {
			return ""
		}
		return "file:" + strings.TrimRight(strings.TrimSuffix(k, ".git"), "/")
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	if p == "" {
		return ""
	}
	return strings.ToLower(host + "/" + p)
}

// agentCheckout reports a root inside a coding agent's worktree folder.
func agentCheckout(key string) bool {
	return strings.Contains(key, "/.claude/worktrees/") || strings.Contains(key, "/.codex/worktrees/")
}

// homeRepo reports whether a should be the home of a group of checkouts
// in preference to b. It prefers a non-ignored repo, then a known main checkout,
// then one outside an agent's worktree folder, then the earliest known first-seen time.
// Ties go to the shortest root, then the lowest root, then the lowest id.
func homeRepo(a, b model.Repo, recordedMains map[string]bool) bool {
	if a.Ignored != b.Ignored {
		return !a.Ignored
	}
	ka, kb := rootKey(a.Root), rootKey(b.Root)
	mainA := ka != "" && ka == checkoutMainKey(a, ka, recordedMains)
	mainB := kb != "" && kb == checkoutMainKey(b, kb, recordedMains)
	if mainA != mainB {
		return mainA
	}
	if wa, wb := agentCheckout(ka), agentCheckout(kb); wa != wb {
		return !wa
	}
	if fa, fb := a.FirstSeen.IsZero(), b.FirstSeen.IsZero(); fa != fb {
		return !fa
	}
	if !a.FirstSeen.Equal(b.FirstSeen) {
		return a.FirstSeen.Before(b.FirstSeen)
	}
	if len(ka) != len(kb) {
		return len(ka) < len(kb)
	}
	if ka != kb {
		return ka < kb
	}
	return a.ID < b.ID
}

// A legacy row can be identified as a main checkout by another row.
func checkoutMainKey(repo model.Repo, root string, recordedMains map[string]bool) string {
	if repo.MainRoot == "" && recordedMains[root] {
		return root
	}
	return rootKey(repo.MainRoot)
}

// checkoutGroups indexes the preferred home of each catalogued checkout.
type checkoutGroups struct {
	byRoot, byID  map[string]*model.Repo
	recordedMains map[string]bool
}

func groupCheckouts(repos []model.Repo) checkoutGroups {
	recordedMains := map[string]bool{}
	for _, repo := range repos {
		if main := rootKey(repo.MainRoot); main != "" && repo.ID != "" && rootKey(repo.Root) != "" {
			recordedMains[main] = true
		}
	}

	// Each component's representative is its preferred home. Joining two
	// keys therefore preserves the best home across both groups.
	parent := make([]int, len(repos))
	find := func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	members := map[string]int{}
	join := func(i int, key string) {
		j, ok := members[key]
		if !ok {
			members[key] = i
			return
		}
		a, b := find(i), find(j)
		if homeRepo(repos[a], repos[b], recordedMains) {
			parent[b] = a
		} else {
			parent[a] = b
		}
	}
	for i, repo := range repos { // canonical order by id
		parent[i] = i
		if repo.ID == "" {
			continue
		}
		root := rootKey(repo.Root)
		if root == "" {
			continue
		}
		if main := checkoutMainKey(repo, root, recordedMains); main != "" {
			join(i, "main:"+main)
		}
		if remote := remoteKey(repo.RemoteURL); remote != "" {
			join(i, "remote:"+remote)
		}
	}
	g := checkoutGroups{byRoot: map[string]*model.Repo{}, byID: map[string]*model.Repo{}, recordedMains: recordedMains}
	for i, repo := range repos {
		if repo.ID == "" {
			continue
		}
		home := &repos[find(i)]
		g.byID[repo.ID] = home
		if root := rootKey(repo.Root); root != "" {
			g.byRoot[root] = home
		}
	}
	return g
}

// home applies the recorded .claude/worktrees parent relationship before
// looking up the checkout's own group. Return the recorded segment when it
// already represents its lane.
func (g checkoutGroups) home(seg *model.TurnSegment) *model.TurnSegment {
	if seg.RepoRoot == "" {
		return seg
	}
	base := agentWorktreeParent(rootKey(seg.RepoRoot))
	repo := g.byRoot[base]
	if repo == nil || agentWorktreeParent(base) != "" {
		repo = g.byID[seg.RepoID]
	}
	if repo == nil || repo.ID == seg.RepoID {
		return seg
	}
	return &model.TurnSegment{RepoID: repo.ID, RepoRoot: repo.Root}
}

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

// homeRepo reports whether a should be the home of a remote's checkouts
// in preference to b. It prefers a non-ignored repo, then one outside an
// agent's worktree folder, then the earliest known first-seen time.
// Ties go to the shortest root, then the lowest root, then the lowest id.
func homeRepo(a, b model.Repo) bool {
	if a.Ignored != b.Ignored {
		return !a.Ignored
	}
	ka, kb := rootKey(a.Root), rootKey(b.Root)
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

// worktreeParents maps recorded checkout roots to the catalogued repo whose
// lane they share. An agent worktree (<parent>/.claude/worktrees/<name>)
// belongs to its catalogued parent, and every checkout of one remote (git
// worktrees, Codex worktrees, separate clones) to that remote's home repo
// ([homeRepo]). The catalog supplies the actual repo id, including on
// cross-platform replay.
func worktreeParents(in model.Inputs) map[string]model.Repo {
	rows := make(map[string]model.Repo, len(in.Repos))
	byID := make(map[string]model.Repo, len(in.Repos))
	homes := map[string]model.Repo{}
	for _, repo := range in.Repos { // canonical order by id
		if repo.ID == "" {
			continue
		}
		byID[repo.ID] = repo
		key := rootKey(repo.Root)
		if key == "" {
			continue
		}
		rows[key] = repo
		if rk := remoteKey(repo.RemoteURL); rk != "" {
			if cur, ok := homes[rk]; !ok || homeRepo(repo, cur) {
				homes[rk] = repo
			}
		}
	}
	home := func(repo model.Repo) model.Repo {
		if h, ok := homes[remoteKey(repo.RemoteURL)]; ok && rootKey(repo.Root) != "" {
			return h
		}
		return repo
	}
	parents := map[string]model.Repo{}
	add := func(seg model.TurnSegment) {
		if seg.RepoRoot == "" {
			return
		}
		base := agentWorktreeParent(rootKey(seg.RepoRoot))
		target, ok := rows[base]
		if !ok || agentWorktreeParent(base) != "" {
			if target, ok = byID[seg.RepoID]; !ok {
				return
			}
		}
		if target = home(target); target.ID != seg.RepoID {
			parents[seg.RepoRoot] = target
		}
	}
	for _, turn := range in.Turns {
		for _, seg := range turn.Segments {
			add(seg)
		}
	}
	return parents
}

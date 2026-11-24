package engine

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
)

type scratchPath struct{ slug, session string }

var scratchLayout = regexp.MustCompile(`/claude-[0-9]+/(-[A-Za-z0-9-]*)/([[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12})(/|$)`)

func parseScratchPath(p string) (scratchPath, bool) {
	if !strings.Contains(p, "claude-") {
		return scratchPath{}, false
	}
	key := rootKey(p)
	if windowsRoot(key) {
		key = strings.TrimPrefix(key, windowsVolume.FindString(key))
	}
	m := scratchLayout.FindStringSubmatch(key)
	if m == nil {
		return scratchPath{}, false
	}
	return scratchPath{slug: m[1], session: strings.ToLower(m[2])}, true
}

func projectSlug(root string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, rootKey(root))
}

// Index folds against the canonical segments shared by timing, rules and hashing.
// Two segments at the same recorded path can belong to different owner lanes.
func segmentParents(in model.Inputs) map[*model.TurnSegment]*model.TurnSegment {
	groups := groupCheckouts(in.Repos)
	parents := map[*model.TurnSegment]*model.TurnSegment{}
	scratch := map[*model.TurnSegment]scratchPath{}
	for _, turn := range in.Turns {
		for j := range turn.Segments {
			seg := &turn.Segments[j]
			if home := groups.home(seg); home != seg {
				parents[seg] = home
			}
			ref, ok := parseScratchPath(seg.RepoRoot)
			if !ok && seg.Cwd != seg.RepoRoot {
				ref, ok = parseScratchPath(seg.Cwd)
			}
			if ok {
				scratch[seg] = ref
			}
		}
	}
	if len(scratch) == 0 {
		return parents
	}

	history := scratchHistories(in.Turns, scratch)
	bySlug := groups.reposBySlug(in.Repos)
	for seg, ref := range scratch {
		if h, present := history[ref.session]; present {
			if owner := h.at(seg.At); owner != nil {
				parents[seg] = groups.home(owner)
			}
		} else if repo := bySlug[ref.slug]; repo != nil {
			parents[seg] = groups.home(&model.TurnSegment{RepoID: repo.ID, RepoRoot: repo.Root})
		}
	}
	return parents
}

type ownerHistory []*model.TurnSegment

// at prefers the last location at or before the scratch activity. If the
// owner was first seen later, use its latest location.
func (h ownerHistory) at(t time.Time) *model.TurnSegment {
	if len(h) == 0 {
		return nil
	}
	i := sort.Search(len(h), func(i int) bool { return h[i].At.After(t) })
	if i == 0 {
		i = len(h)
	}
	return h[i-1]
}

func scratchHistories(turns []model.Turn, scratch map[*model.TurnSegment]scratchPath) map[string]ownerHistory {
	// Only the owning Claude session supplies history, even if a Codex
	// turn has the same session ID. A present but scratch-only session
	// has an empty history and cannot supply its own parent.
	wanted := map[string]bool{}
	for _, ref := range scratch {
		wanted[ref.session] = true
	}
	history := map[string]ownerHistory{}
	for _, turn := range turns {
		id := strings.ToLower(turn.SessionID)
		if !wanted[id] || turn.Agent.OrClaude() != model.AgentClaude {
			continue
		}
		segs := history[id]
		for j := range turn.Segments {
			seg := &turn.Segments[j]
			if _, isScratch := scratch[seg]; !isScratch && (seg.RepoID != "" || seg.Cwd != "") {
				segs = append(segs, seg)
			}
		}
		history[id] = segs
	}
	for id, segs := range history {
		// Use directory owners only if the session worked entirely outside git.
		if slices.ContainsFunc(segs, func(s *model.TurnSegment) bool { return s.RepoID != "" }) {
			segs = slices.DeleteFunc(segs, func(s *model.TurnSegment) bool { return s.RepoID == "" })
		}
		slices.SortStableFunc(segs, func(a, b *model.TurnSegment) int { return a.At.Compare(b.At) })
		history[id] = segs
	}
	return history
}

func (g checkoutGroups) reposBySlug(repos []model.Repo) map[string]*model.Repo {
	bySlug := map[string]*model.Repo{}
	for i := range repos {
		repo := &repos[i]
		slug := projectSlug(repo.Root)
		if repo.ID != "" && slug != "" && (bySlug[slug] == nil || homeRepo(*repo, *bySlug[slug], g.recordedMains)) {
			bySlug[slug] = repo
		}
	}
	return bySlug
}

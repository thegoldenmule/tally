package engine

import (
	"iter"
	"maps"
	"slices"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

// Only links that intersect a visible turn or attention block can affect the day.
// Clip their validity to the day so a later unlink does not invalidate old days.
func (r *run) selectWorktreeLinks(lanes map[string]*model.ActivityLane) {
	var relevant []model.WorktreeLink
	for _, link := range r.in.WorktreeLinks {
		lane := lanes[link.WorktreeRepoID]
		if lane == nil {
			continue
		}
		iv := r.bounds
		if link.From.After(iv.Start) {
			iv.Start = link.From
		}
		if link.Until != nil && link.Until.Before(iv.End) {
			iv.End = link.Until.UTC()
		}
		if intervals.Empty(iv) || !slices.ContainsFunc(lane.Blocks, func(b model.ActivityBlock) bool {
			return b.Start.Before(iv.End) && iv.Start.Before(b.End)
		}) {
			continue
		}
		link.From, link.Until = iv.Start.UTC(), &iv.End
		relevant = append(relevant, link)
		if r.links == nil {
			r.links = make(map[string][]model.WorktreeLink)
		}
		r.links[link.WorktreeRepoID] = append(r.links[link.WorktreeRepoID], link)
	}
	r.in.WorktreeLinks = relevant
}

// displaySpans cuts an already attributed interval for display. Links are
// chronological and half-open, with at most one active link per checkout.
func (r *run) displaySpans(repo string, iv intervals.Interval) iter.Seq2[intervals.Interval, *model.WorktreeLink] {
	return func(yield func(intervals.Interval, *model.WorktreeLink) bool) {
		for i := range r.links[repo] {
			l := &r.links[repo][i]
			overlap := intervals.Clip(iv, intervals.New(l.From, *l.Until))
			if intervals.Empty(overlap) {
				continue
			}
			if iv.Start.Before(overlap.Start) && !yield(intervals.New(iv.Start, overlap.Start), nil) {
				return
			}
			if !yield(overlap, l) {
				return
			}
			iv.Start = overlap.End
		}
		if !intervals.Empty(iv) {
			yield(iv, nil)
		}
	}
}

func (r *run) parentLane(l *model.WorktreeLink) model.ActivityLane {
	root := l.MainRoot
	if root == "" {
		root = r.repos[l.MainRepoID].Root
	}
	seg := model.TurnSegment{RepoID: l.MainRepoID, RepoRoot: root}
	return model.ActivityLane{Key: l.MainRepoID, Label: r.laneLabel(l.MainRepoID, &seg), RepoRoot: root}
}

func (r *run) foldLanes(lanes map[string]*model.ActivityLane) map[string]*model.ActivityLane {
	if len(r.links) == 0 {
		return lanes
	}
	folded := make(map[string]*model.ActivityLane)
	for _, id := range slices.Sorted(maps.Keys(lanes)) {
		source := lanes[id]
		for _, b := range source.Blocks {
			for iv, link := range r.displaySpans(id, intervals.New(b.Start, b.End)) {
				lane := *source
				block := b
				if link != nil {
					lane = r.parentLane(link)
					block.CheckoutRoot, block.CheckoutRepoID = link.CheckoutRoot, id
				}
				if folded[lane.Key] == nil {
					lane.Blocks = nil
					folded[lane.Key] = &lane
				}
				block.Start, block.End = iv.Start, iv.End
				dest := folded[lane.Key]
				dest.Blocks = append(dest.Blocks, block)
			}
		}
	}
	return folded
}

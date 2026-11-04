package calendar

import (
	"sort"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
)

// Diff compares a freshly expanded window with what the projection knows and
// returns the occurrences to upsert (new, or with a changed content hash) and
// the keys to remove.
//
// The diff is window-scoped (PLAN.md §7.3): only known occurrences whose
// start is inside w can be removed. Occurrences that aged out of the window
// keep their last known state forever, so past meetings never disappear from
// approved days. A known occurrence that is missing from the window but still
// exists outside it (moved away) is upserted with its new times, not removed.
func Diff(w Window, fetched Result, known []Known) (upserts []model.CalendarOccurrence, removed []string) {
	have := make(map[string]string, len(known))
	for _, k := range known {
		have[k.Key] = k.Hash
	}
	inWindow := make(map[string]bool, len(fetched.Occurrences))
	for _, o := range fetched.Occurrences {
		inWindow[o.OccurrenceKey] = true
		if h, ok := have[o.OccurrenceKey]; !ok || h != o.Hash {
			upserts = append(upserts, o)
		}
	}
	outside := make(map[string]model.CalendarOccurrence, len(fetched.Outside))
	for _, o := range fetched.Outside {
		outside[o.OccurrenceKey] = o
	}
	for _, k := range known {
		if !w.Contains(k.Start) || inWindow[k.Key] {
			continue
		}
		if o, ok := outside[k.Key]; ok {
			if o.Hash != k.Hash {
				upserts = append(upserts, o)
			}
			continue
		}
		removed = append(removed, k.Key)
	}
	sort.Strings(removed)
	return upserts, removed
}

// Drafts turns a diff into events for stream calendar:<source>: removals first,
// then upserts.
func Drafts(sourceID string, upserts []model.CalendarOccurrence, removed []string) ([]events.Draft, error) {
	meta := events.Meta{Source: events.SourceCalendar}
	stream := events.CalendarStream(sourceID)
	drafts := make([]events.Draft, 0, len(upserts)+len(removed))
	for _, k := range removed {
		d, err := events.NewDraft(stream, events.CalendarEventRemovedV1{OccurrenceKey: k}, meta)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	for _, o := range upserts {
		d, err := events.NewDraft(stream, events.CalendarEventUpsertedV1{CalendarOccurrence: o}, meta)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, nil
}

// Package daymodel builds engine inputs from the projections and computes
// DayModels and the live view (PLAN.md §6, §9; Phase 3 H0). It is the read
// side shared by GET /api/days/{date}, GET /api/live and the SSE bridge;
// Phase 4 slices (H's accept, I's weeks) reuse [Builder.Snapshot] and
// [Builder.Day].
//
// Engine proposals are never stored: [Builder.Day] keys an in-memory cache
// by engine.InputsHash, so a day is recomputed only when its inputs change.
package daymodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/engine"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/catalog"
	"github.com/thegoldenmule/tally/internal/projections/days"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/projections/rules"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/projections/turns"
	commitsprojector "github.com/thegoldenmule/tally/internal/sources/git/projector"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// ErrZoneUnknown is returned when settings.timezone is "system" and the
// system zone has no IANA name (typically Windows without TZ). The API maps
// it to a problem response asking the user to set the timezone setting.
var ErrZoneUnknown = engine.ErrSystemZoneUnknown

// DefaultCacheSize is the number of DayModels [Builder] keeps.
const DefaultCacheSize = 64

// Builder reads the projections and runs the engine. It is safe for
// concurrent use. The zero value is not usable; set DB.
type Builder struct {
	// DB is a read handle on the database (the store's read pool).
	DB db.DBTX
	// UpdateSource is the build's default update.source, used for the
	// settings defaults (model.DefaultSettings).
	UpdateSource string
	// Now is the clock for ReadyForReview and the live view (default time.Now).
	Now func() time.Time
	// CacheSize bounds the DayModel cache (default DefaultCacheSize).
	CacheSize int

	mu     sync.Mutex
	cache  map[string]model.DayModel
	order  []string          // cache keys, oldest first
	served []model.LocalDate // dates most recently served, newest last
}

func (b *Builder) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Snapshot is everything [Builder.Day] feeds the engine for one day.
type Snapshot struct {
	Date     model.LocalDate
	Zone     *time.Location
	Settings model.Settings
	Inputs   model.Inputs
	// Hash is engine.InputsHash of the snapshot.
	Hash string
	// Bounds are the local day's bounds; Window is Bounds padded by
	// idle_threshold on each side (the items the inputs cover).
	Bounds, Window intervals.Interval
}

// Settings loads the effective settings.
func (b *Builder) Settings(ctx context.Context) (model.Settings, error) {
	return settings.Load(ctx, b.DB, b.UpdateSource)
}

// Zone resolves settings.timezone (see engine.ResolveZone).
func Zone(s model.Settings) (*time.Location, error) {
	return engine.ResolveZone(s.Timezone)
}

// Snapshot reads the inputs of date from the projections. Every slice in
// the result is non-nil. Items are selected per the model.Inputs contract:
// everything overlapping the day padded by idle_threshold, plus the turns
// and interactions that can close or bridge into it.
func (b *Builder) Snapshot(ctx context.Context, date model.LocalDate) (Snapshot, error) {
	s, err := b.Settings(ctx)
	if err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: settings: %w", err)
	}
	loc, err := Zone(s)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Date: date, Zone: loc, Settings: s, Bounds: intervals.DayBounds(date, loc)}
	pad := s.IdleThreshold.Std()
	snap.Window = intervals.Interval{Start: snap.Bounds.Start.Add(-pad), End: snap.Bounds.End.Add(pad)}
	w := snap.Window
	// A turn prompted before the window can still reach into it: by its
	// cap plus the tail after Stop. Its closing interactions can come up to
	// a cap after a prompt inside the window.
	reach := s.MaxUnattendedTurn.Std() + s.TailAfterStop.Std()
	in := model.Inputs{Commits: []model.Commit{}}

	if in.Turns, err = turns.List(ctx, b.DB, w.Start.Add(-reach), w.End); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: turns: %w", err)
	}
	if in.Interactions, err = turns.Interactions(ctx, b.DB, w.Start.Add(-reach), w.End.Add(reach)); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: interactions: %w", err)
	}
	if in.Meetings, err = meetings(ctx, b.DB, w); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: meetings: %w", err)
	}
	if in.Suspended, err = suspended(ctx, b.DB, w); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: suspended: %w", err)
	}
	in.Entries, in.GapMarks = []model.Entry{}, []model.GapMark{}
	// Entries and gap marks keep the date they were placed on. After the
	// timezone setting changes, one dated two days away can lie on this day
	// (UTC−11 to UTC+14 moves local dates by two), so two neighbours on each
	// side are read; only those overlapping the window are kept.
	for d := date.AddDays(-neighbourDays); !date.AddDays(neighbourDays).Before(d); d = d.AddDays(1) {
		es, err := entries.ForDate(ctx, b.DB, d)
		if err != nil {
			return Snapshot{}, fmt.Errorf("daymodel: entries: %w", err)
		}
		for _, e := range es {
			if d == date || overlaps(w, e.Start, e.End) {
				in.Entries = append(in.Entries, e)
			}
		}
		st, err := days.Load(ctx, b.DB, d)
		if err != nil {
			return Snapshot{}, fmt.Errorf("daymodel: day %s: %w", d, err)
		}
		for _, g := range st.GapMarks {
			if d == date || overlaps(w, g.Start, g.End) {
				in.GapMarks = append(in.GapMarks, g)
			}
		}
		if d == date {
			in.Status, in.ApprovedAt, in.EntriesHash = st.Status, st.ApprovedAt, st.EntriesHash
			in.DismissedProposalIDs, in.IgnoredConflictIDs = st.DismissedProposalIDs, st.IgnoredConflictIDs
		}
	}
	if in.Rules, err = rules.List(ctx, b.DB); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: rules: %w", err)
	}
	if in.Catalog, err = catalog.Load(ctx, b.DB); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: catalog: %w", err)
	}
	index, err := repos.Load(ctx, b.DB)
	if err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: repos: %w", err)
	}
	in.Repos = index.Repos
	for i := range in.Turns {
		for j := range in.Turns[i].Segments {
			seg := &in.Turns[i].Segments[j]
			seg.RepoID = index.ID(seg.RepoID)
		}
	}
	for i := range in.Interactions {
		in.Interactions[i].RepoID = index.ID(in.Interactions[i].RepoID)
	}
	// Commits are points: those authored inside the padded day (WP K).
	if in.Commits, err = commitsprojector.ListForRepos(ctx, b.DB, w.Start, w.End, index); err != nil {
		return Snapshot{}, fmt.Errorf("daymodel: commits: %w", err)
	}
	nonNil(&in)
	snap.Inputs = in
	snap.Hash = engine.InputsHash(date, loc, in, s)
	return snap, nil
}

// neighbourDays is how many dates on each side of a day [Builder.Snapshot]
// reads entries and gap marks from: zone offsets span 26 hours (UTC−12 to
// UTC+14), so a stored date is at most two days from the local date of its
// instants in any other zone.
const neighbourDays = 2

// Day returns the DayModel of date, from the cache when its inputs are
// unchanged. ReadyForReview is set from the clock (review_time on that day).
func (b *Builder) Day(ctx context.Context, date model.LocalDate) (model.DayModel, error) {
	snap, err := b.Snapshot(ctx, date)
	if err != nil {
		return model.DayModel{}, err
	}
	dm, ok := b.cached(snap.Hash)
	if !ok {
		dm = engine.Propose(date, snap.Zone, snap.Inputs, snap.Settings)
		b.store(snap.Hash, dm)
	}
	b.markServed(date)
	// The hash covers every entry dated date, as approve computes it, from
	// the snapshot: dm.Entries holds only those overlapping the day's bounds,
	// which after a timezone change can leave out an entry still dated date
	// (approve would then answer 409 for ever).
	dm.EntriesHash = EntriesHash(date, snap.Inputs.Entries)
	dm.ReadyForReview = ReadyForReview(date, snap.Zone, snap.Settings, b.now())
	return dm, nil
}

// EntriesHash is the DayModel entries_hash: a digest of the entries whose
// Date is date (id and stream version each, so any edit changes it; entries
// of neighbouring days that overlap the day's window are ignored), or "" when
// there are none. Builder.Day and approve both use this one function. Approve compares the hash the client reviewed with the
// current one and answers 409 when they differ (PLAN.md section 9). The
// Builder sets it on every DayModel; it is not part of the engine output.
func EntriesHash(date model.LocalDate, entries []model.Entry) string {
	var keys []string
	for _, e := range entries {
		if e.Date == date {
			keys = append(keys, e.ID+":"+strconv.FormatInt(e.Version, 10))
		}
	}
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	sum := sha256.Sum256([]byte("tally/entries/v1\n" + strings.Join(keys, "\n")))
	return hex.EncodeToString(sum[:16])
}

// Unresolved counts what the user still has to settle on a day before
// approving it (PLAN.md §8.3 review mode): its gaps, its conflicts (ignored
// ones are already left out, needs_project included), its own entries that
// have no project, and its low-confidence proposals. The week view's
// per-day count and the UI's review filter (ui/src/timeline/review.ts)
// use this one definition.
func Unresolved(dm model.DayModel) int {
	n := len(dm.Gaps) + len(dm.Conflicts)
	for _, e := range dm.Entries {
		if e.Date == dm.Date && e.ProjectID == "" {
			n++
		}
	}
	for _, p := range dm.Proposals {
		if p.Confidence == model.ConfidenceLow {
			n++
		}
	}
	return n
}

// ReadyForReview reports whether review_time on date has passed at now.
func ReadyForReview(date model.LocalDate, loc *time.Location, s model.Settings, now time.Time) bool {
	m, err := s.ReviewTime.Minutes()
	if err != nil {
		return false
	}
	return !now.Before(intervals.WallTime(date, loc, m))
}

// Served returns the dates most recently returned by [Builder.Day], newest
// last. The SSE bridge sends day.changed for them when a change affects
// every day (settings, rules, catalog) or an unknown day.
func (b *Builder) Served() []model.LocalDate {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.served)
}

func (b *Builder) size() int {
	if b.CacheSize > 0 {
		return b.CacheSize
	}
	return DefaultCacheSize
}

func (b *Builder) cached(hash string) (model.DayModel, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	dm, ok := b.cache[hash]
	return dm, ok
}

func (b *Builder) store(hash string, dm model.DayModel) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.cache == nil {
		b.cache = map[string]model.DayModel{}
	}
	if _, ok := b.cache[hash]; ok {
		return
	}
	b.cache[hash] = dm
	b.order = append(b.order, hash)
	for len(b.order) > b.size() {
		delete(b.cache, b.order[0])
		b.order = b.order[1:]
	}
}

func (b *Builder) markServed(d model.LocalDate) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.served = slices.DeleteFunc(b.served, func(x model.LocalDate) bool { return x == d })
	b.served = append(b.served, d)
	if over := len(b.served) - b.size(); over > 0 {
		b.served = b.served[over:]
	}
}

func overlaps(w intervals.Interval, start, end time.Time) bool {
	return start.Before(w.End) && end.After(w.Start)
}

// meetings returns the calendar occurrences overlapping w.
func meetings(ctx context.Context, q db.DBTX, w intervals.Interval) ([]model.CalendarOccurrence, error) {
	rows, err := db.New(q).ListCalendarEventsOverlapping(ctx, db.ListCalendarEventsOverlappingParams{
		FromAt: pjutil.Time(w.Start), ToAt: pjutil.Time(w.End)})
	if err != nil {
		return nil, err
	}
	out := make([]model.CalendarOccurrence, 0, len(rows))
	for _, r := range rows {
		o := model.CalendarOccurrence{
			OccurrenceKey: r.OccurrenceKey, SourceID: r.SourceID, AllDay: pjutil.Bool(r.AllDay), Title: r.Title,
			Status: model.MeetingStatus(r.Status), MyRSVP: model.RSVP(r.MyRsvp), Transparency: model.Transparency(r.Transparency),
			OrganizerIsMe: pjutil.Bool(r.OrganizerIsMe), Organizer: r.Organizer, AttendeeCount: int(r.AttendeeCount),
			MeetingURL: r.MeetingUrl, Hash: r.Hash,
		}
		if o.Start, err = pjutil.ParseTime(r.Start); err != nil {
			return nil, err
		}
		if o.End, err = pjutil.ParseTime(r.End); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

// suspended returns the system.suspended intervals overlapping w.
func suspended(ctx context.Context, q db.DBTX, w intervals.Interval) ([]model.Interval, error) {
	rows, err := db.New(q).ListSuspendedSince(ctx, pjutil.Time(w.Start))
	if err != nil {
		return nil, err
	}
	out := []model.Interval{}
	for _, data := range rows {
		var s events.SystemSuspendedV1
		if err := json.Unmarshal([]byte(data), &s); err != nil {
			continue // an undecodable event is skipped, like a projector would
		}
		if overlaps(w, s.Start, s.End) {
			out = append(out, model.Interval{Start: s.Start.UTC(), End: s.End.UTC()})
		}
	}
	return out, nil
}

// nonNil makes every slice of in non-nil (arrays are never null in the API).
func nonNil(in *model.Inputs) {
	for _, p := range []*[]string{&in.DismissedProposalIDs, &in.IgnoredConflictIDs} {
		if *p == nil {
			*p = []string{}
		}
	}
	if in.Turns == nil {
		in.Turns = []model.Turn{}
	}
	if in.Interactions == nil {
		in.Interactions = []model.Interaction{}
	}
	if in.Meetings == nil {
		in.Meetings = []model.CalendarOccurrence{}
	}
	if in.Suspended == nil {
		in.Suspended = []model.Interval{}
	}
	if in.Rules == nil {
		in.Rules = []model.Rule{}
	}
	if in.Repos == nil {
		in.Repos = []model.Repo{}
	}
}

// IsZoneUnknown reports whether err means the timezone setting must be set.
func IsZoneUnknown(err error) bool { return errors.Is(err, ErrZoneUnknown) }

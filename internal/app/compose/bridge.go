package compose

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"tally/internal/api/apitypes"
	"tally/internal/api/live"
	"tally/internal/app/daymodel"
	"tally/internal/events"
	"tally/internal/model"
	"tally/internal/projections/entries"
	"tally/internal/store/db"
)

// Bridge turns committed store events into SSE messages on the hub
// (PLAN.md §9): day.changed {date} for every local date an event affects,
// live.changed for session and turn activity, integration.changed for
// integration.* events. Install [Bridge.OnAppend] as store.Options.OnAppend
// and run [Bridge.Run] until shutdown.
//
// Dates are computed in the settings time zone with each day padded by
// idle_threshold, the same window the day-model builder reads, so a change
// near midnight also refreshes the neighbouring day. Changes that affect
// every day (settings, rules, catalog, repo ignore toggles) and changes
// whose date is unknown (a removed calendar occurrence) refresh the days
// the API served recently ([daymodel.Builder.Served]).
type Bridge struct {
	Hub     *live.Hub
	Builder *daymodel.Builder
	// DB is a read handle (entry dates after a patch, integration health).
	DB     db.DBTX
	Logger *slog.Logger
	// Now stamps live.changed (default time.Now).
	Now func() time.Time

	once sync.Once
	ch   chan []events.Envelope
	done chan struct{}

	mu    sync.Mutex
	loc   *time.Location
	pad   time.Duration
	reach time.Duration
}

const bridgeBuffer = 256

func (b *Bridge) init() {
	b.once.Do(func() {
		b.ch = make(chan []events.Envelope, bridgeBuffer)
		b.done = make(chan struct{})
	})
}

func (b *Bridge) log() *slog.Logger {
	if b.Logger != nil {
		return b.Logger
	}
	return slog.Default()
}

// OnAppend queues a commit's envelopes. It blocks only when the queue is
// full and the bridge is still running.
func (b *Bridge) OnAppend(envs []events.Envelope) {
	b.init()
	if len(envs) == 0 {
		return
	}
	select {
	case b.ch <- envs:
	case <-b.done:
	}
}

// Run publishes queued commits until ctx ends.
func (b *Bridge) Run(ctx context.Context) {
	b.init()
	defer close(b.done)
	b.reload(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case envs := <-b.ch:
			// Coalesce whatever else is already queued (an ingest burst
			// commits batch after batch): one day.changed per date.
		drain:
			for len(envs) < 4096 {
				select {
				case more := <-b.ch:
					envs = append(slices.Clip(envs), more...) // never write into the store's slice
				default:
					break drain
				}
			}
			b.Handle(ctx, envs)
		}
	}
}

// reload re-reads the zone and paddings from the settings.
func (b *Bridge) reload(ctx context.Context) {
	s, err := b.Builder.Settings(ctx)
	if err != nil {
		b.log().Warn("sse bridge: settings", "err", err)
		return
	}
	loc, err := daymodel.Zone(s)
	if err != nil {
		loc = nil // unknown zone: day views fail anyway; fall back to served dates
	}
	b.mu.Lock()
	b.loc, b.pad = loc, s.IdleThreshold.Std()
	b.reach = s.MaxUnattendedTurn.Std() + s.TailAfterStop.Std()
	b.mu.Unlock()
}

// Handle publishes the messages for one commit (exported for tests).
func (b *Bridge) Handle(ctx context.Context, envs []events.Envelope) {
	var (
		seq       int64
		dates     []model.LocalDate
		all       bool
		every     bool // the change affects every day: one days.changed
		liveMsg   bool
		integ     bool
		integSeen string
	)
	for _, e := range envs {
		if e.Type == events.TypeSettingsChanged {
			b.reload(ctx)
		}
	}
	b.mu.Lock()
	loc, pad, reach := b.loc, b.pad, b.reach
	b.mu.Unlock()
	addRange := func(start, end time.Time) {
		if loc == nil {
			all = true
			return
		}
		dates = append(dates, datesFor(start, end, loc, pad)...)
	}
	for _, e := range envs {
		seq = max(seq, e.Seq)
		switch {
		case e.Type == events.TypeClaudeHook:
			liveMsg = true
			// A hook event can extend a turn that started up to `reach`
			// earlier, or bridge to the day after within idle_threshold.
			addRange(e.OccurredAt.Add(-reach), e.OccurredAt)
		case e.Type == events.TypeClaudeTranscriptSeen:
			// Backfilled lines fill turns like hook events (WP K), but say
			// nothing about what is live now.
			addRange(e.OccurredAt.Add(-reach), e.OccurredAt)
		case strings.HasPrefix(e.Type, "integration."):
			integ = true
			if e.Type == events.TypeClaudeStatusChanged {
				if p, err := events.DecodeAs[events.ClaudeStatusChangedV1](events.Default, e); err == nil {
					integSeen = p.Health
				}
			}
		case e.Type == events.TypeCalendarEventUpserted:
			if p, err := events.DecodeAs[events.CalendarEventUpsertedV1](events.Default, e); err == nil {
				addRange(p.Start, p.End)
			} else {
				all = true
			}
		case e.Type == events.TypeSystemSuspended:
			if p, err := events.DecodeAs[events.SystemSuspendedV1](events.Default, e); err == nil {
				addRange(p.Start, p.End)
			}
		case e.Type == events.TypeGitCommitSeen:
			if p, err := events.DecodeAs[events.GitCommitSeenV1](events.Default, e); err == nil {
				addRange(p.AuthorTime, p.AuthorTime)
			}
		case strings.HasPrefix(e.Stream, "day:"):
			if d, err := model.ParseLocalDate(strings.TrimPrefix(e.Stream, "day:")); err == nil {
				dates = append(dates, d)
			}
		case strings.HasPrefix(e.Stream, "entry:"):
			if e.Type == events.TypeEntryCreated {
				if p, err := events.DecodeAs[events.EntryCreatedV1](events.Default, e); err == nil {
					dates = append(dates, p.Date)
					addRange(p.Start, p.End)
					continue
				}
			}
			// Patches, splits, merges, deletes: the projection has the row.
			row, ok, err := entries.Get(ctx, b.DB, strings.TrimPrefix(e.Stream, "entry:"))
			if err == nil && ok {
				dates = append(dates, row.Date)
				addRange(row.Start, row.End)
			} else {
				all = true
			}
		case e.Type == events.TypeCalendarEventRemoved,
			e.Type == events.TypeCalendarSourceRemoved,
			e.Type == events.TypeSettingsChanged,
			e.Type == events.TypeRepoUpdated,
			strings.HasPrefix(e.Stream, "rule:"),
			strings.HasPrefix(e.Stream, "catalog:"):
			all = true
			every = every || e.Type == events.TypeSettingsChanged || e.Type == events.TypeRepoUpdated ||
				strings.HasPrefix(e.Stream, "rule:") || strings.HasPrefix(e.Stream, "catalog:")
		}
	}
	if all {
		dates = append(dates, b.Builder.Served()...)
	}
	slices.SortFunc(dates, func(a, c model.LocalDate) int { return strings.Compare(a.String(), c.String()) })
	dates = slices.Compact(dates)
	for _, d := range dates {
		b.publish(seq, apitypes.DayChangedEvent{Date: d})
	}
	if every {
		// Settings, rules, the catalog and repo toggles change every day and
		// every week: one event tells the UI to refetch them all.
		b.publish(seq, apitypes.DaysChangedEvent{At: b.clock().UTC()})
	}
	if liveMsg {
		b.publish(0, apitypes.LiveChangedEvent{At: b.clock().UTC()})
	}
	if integ {
		h := integSeen
		if h == "" {
			h = b.integrationHealth(ctx)
		}
		b.publish(seq, apitypes.IntegrationChangedEvent{Health: h})
	}
}

func (b *Bridge) clock() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Bridge) integrationHealth(ctx context.Context) string {
	row, err := db.New(b.DB).GetClaudeIntegration(ctx)
	if err == nil && row.Health != "" {
		return row.Health
	}
	return "broken" // no status snapshot yet
}

func (b *Bridge) publish(seq int64, data any) {
	if err := b.Hub.Publish(seq, data); err != nil {
		b.log().Warn("sse bridge: publish", "err", err)
	}
}

// datesFor returns the local dates whose day, padded by pad on each side,
// overlaps [start, end] (a point when start == end). It is capped at 31
// days so a bogus range cannot flood the stream.
func datesFor(start, end time.Time, loc *time.Location, pad time.Duration) []model.LocalDate {
	if end.Before(start) {
		start, end = end, start
	}
	first := model.DateOf(start.Add(-pad).In(loc))
	last := model.DateOf(end.Add(pad).In(loc))
	var out []model.LocalDate
	for d := first; !last.Before(d) && len(out) < 31; d = d.AddDays(1) {
		out = append(out, d)
	}
	return out
}

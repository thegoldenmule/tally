package compose

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/entries"
	"github.com/thegoldenmule/tally/internal/projections/pjutil"
	"github.com/thegoldenmule/tally/internal/store/db"
)

// Bridge turns committed store events into SSE messages on the hub
// (PLAN.md §9): day.changed {date} for every local date an event affects,
// days.changed when a change affects every day and week (settings, rules,
// catalog, repo toggles), live.changed for session and turn activity,
// integration.changed for integration.* events. Install [Bridge.OnAppend] as store.Options.OnAppend
// and run [Bridge.Run] until shutdown.
//
// Dates are computed in the settings time zone with each day padded by
// idle_threshold, the same window the day-model builder reads, so a change
// near midnight also refreshes the neighbouring day. An event on an entry
// refreshes the dates the entry covered before it as well as after, so an
// entry moved to another day leaves its old day too. Changes that affect
// every day (settings, rules, catalog, repo ignore toggles) and changes
// whose date is unknown (a removed calendar occurrence, an entry the
// bridge has not seen since it started) refresh the days the API served
// recently ([daymodel.Builder.Served]).
//
// No change is ever dropped: commits may arrive out of seq order (the hub
// publishes them anyway), and [Bridge.OnAppend] never blocks the
// committing writer.
type Bridge struct {
	Hub     *live.Hub
	Builder *daymodel.Builder
	// DB is a read handle (entry dates after a patch, integration health).
	DB     db.DBTX
	Logger *slog.Logger
	// Now stamps live.changed (default time.Now).
	Now func() time.Time

	once sync.Once
	wake chan struct{} // capacity 1: "pending has something"
	done chan struct{}

	// The queue between OnAppend and Run. OnAppend never blocks: past
	// queueLimit envelopes it drops them and sets overflow, which Run turns
	// into "everything changed" (see [Bridge.handleOverflow]).
	qmu      sync.Mutex
	pending  []events.Envelope
	overflow bool
	lostSeq  int64 // newest seq dropped by the overflow

	mu    sync.Mutex
	loc   *time.Location
	pad   time.Duration
	reach time.Duration

	// entryDates remembers, per entry id, the dates the entry covered when
	// the bridge last saw it, so an event that moves an entry also
	// refreshes the date it left. It is filled from the projection after
	// each entry event; an entry the bridge has not seen since it started
	// (or since the cache was reset) falls back to the served dates.
	emu        sync.Mutex
	entryDates map[string][]model.LocalDate
}

const (
	// queueLimit bounds the envelopes waiting for Run. An ingest burst far
	// past it costs one "everything changed" refresh, not memory.
	queueLimit = 16384
	// entryCacheLimit bounds entryDates; past it the cache starts over.
	entryCacheLimit = 8192
)

func (b *Bridge) init() {
	b.once.Do(func() {
		b.wake = make(chan struct{}, 1)
		b.done = make(chan struct{})
	})
}

func (b *Bridge) log() *slog.Logger {
	if b.Logger != nil {
		return b.Logger
	}
	return slog.Default()
}

// OnAppend queues a commit's envelopes for [Bridge.Run]. It never blocks
// and never loses a change: commits queue up (whatever their seq order,
// store.Options.OnAppend), and past the queue limit they collapse into one
// "everything changed" refresh. Commits after Run has returned are ignored.
func (b *Bridge) OnAppend(envs []events.Envelope) {
	b.init()
	if len(envs) == 0 {
		return
	}
	select {
	case <-b.done:
		return
	default:
	}
	b.qmu.Lock()
	switch {
	case b.overflow || len(b.pending)+len(envs) > queueLimit:
		for _, e := range slices.Concat(b.pending, envs) {
			b.lostSeq = max(b.lostSeq, e.Seq)
		}
		b.overflow, b.pending = true, nil
	default:
		b.pending = append(b.pending, envs...) // copies: never write into the store's slice
	}
	b.qmu.Unlock()
	select {
	case b.wake <- struct{}{}:
	default: // Run is already due to look
	}
}

// take empties the queue.
func (b *Bridge) take() (envs []events.Envelope, overflow bool, lostSeq int64) {
	b.qmu.Lock()
	defer b.qmu.Unlock()
	envs, overflow, lostSeq = b.pending, b.overflow, b.lostSeq
	b.pending, b.overflow, b.lostSeq = nil, false, 0
	return envs, overflow, lostSeq
}

// Run publishes queued commits until ctx ends. Whatever queued up while it
// was busy is handled as one batch (an ingest burst commits batch after
// batch): one day.changed per date.
func (b *Bridge) Run(ctx context.Context) {
	b.init()
	defer close(b.done)
	b.reload(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.wake:
		}
		envs, overflow, lostSeq := b.take()
		if overflow {
			b.handleOverflow(ctx, lostSeq)
		}
		if len(envs) > 0 {
			b.Handle(ctx, envs)
		}
	}
}

// handleOverflow stands in for commits OnAppend had to drop: any of them
// may have changed anything, so reload the settings, forget the entry
// dates and refresh every served day, every day and week (days.changed),
// the live view and the integration status.
func (b *Bridge) handleOverflow(ctx context.Context, seq int64) {
	b.log().Warn("sse bridge: queue overflow; refreshing every served day", "seq", seq)
	b.reload(ctx)
	b.resetEntryDates()
	b.publishDays(seq, b.Builder.Served())
	b.publish(seq, apitypes.DaysChangedEvent{At: b.clock().UTC()})
	b.publish(0, apitypes.LiveChangedEvent{At: b.clock().UTC()})
	b.publish(seq, apitypes.IntegrationChangedEvent{Health: b.integrationHealth(ctx)})
}

func (b *Bridge) clock() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Bridge) resetEntryDates() {
	b.emu.Lock()
	b.entryDates = nil
	b.emu.Unlock()
}

// swapEntryDates records the dates entry id covers now and returns the ones
// recorded before (known is false when there were none).
func (b *Bridge) swapEntryDates(id string, now []model.LocalDate) (prev []model.LocalDate, known bool) {
	b.emu.Lock()
	defer b.emu.Unlock()
	prev, known = b.entryDates[id]
	if b.entryDates == nil || len(b.entryDates) >= entryCacheLimit {
		b.entryDates = map[string][]model.LocalDate{}
	}
	b.entryDates[id] = now
	return prev, known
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
			// A new zone or idle_threshold changes every date the bridge
			// computed, including the cached entry dates.
			b.reload(ctx)
			b.resetEntryDates()
			break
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
	// Completion and out-of-order activity can lift the cap on an entire
	// turn, including a day outside the event's usual lookback.
	capture := map[string]model.Interval{}
	addCapture := func(session string, at time.Time) {
		span, ok := capture[session]
		if !ok || at.Before(span.Start) {
			span.Start = at
		}
		if !ok || at.After(span.End) {
			span.End = at
		}
		capture[session] = span
	}
	lastSeen := map[string]time.Time{} // Codex sessions' last_seen_at, read once per commit
	for _, e := range envs {
		seq = max(seq, e.Seq)
		switch {
		case e.Type == events.TypeClaudeHook:
			liveMsg = true
			addCapture(strings.TrimPrefix(e.Stream, "session:"), e.OccurredAt)
			addRange(e.OccurredAt.Add(-reach), e.OccurredAt)
		case e.Type == events.TypeCodexRolloutSeen:
			// A Codex line fills turns like a hook event, at its exact
			// time; some lines reach the session's later turns too
			// (codexReach). Lines the reader reads live (source rollout)
			// are a live signal; the first import of a file (backfill) is
			// not.
			at := e.OccurredAt
			end := at
			if p, err := events.DecodeAs[events.CodexRolloutSeenV1](events.Default, e); err == nil {
				if !p.At.IsZero() {
					at, end = p.At, p.At
				}
				if t := b.codexReach(ctx, p, lastSeen); t.After(end) {
					end = t
				}
			}
			liveMsg = liveMsg || e.Source != events.SourceBackfill
			addCapture(strings.TrimPrefix(e.Stream, "codex:"), at)
			addRange(at.Add(-reach), end)
		case e.Type == events.TypeClaudeTranscriptSeen:
			// Backfilled lines fill turns like hook events (WP K), but say
			// nothing about what is live now.
			addCapture(strings.TrimPrefix(e.Stream, "session:"), e.OccurredAt)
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
			ed, unknown := b.entryEventDates(ctx, e, loc, pad)
			dates = append(dates, ed...)
			all = all || unknown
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
	if b.DB != nil {
		for sid, span := range capture {
			rows, err := db.New(b.DB).AttendedTurnSpans(ctx, db.AttendedTurnSpansParams{
				SessionID: sid, FirstAt: pjutil.NullTime(&span.Start), LastAt: pjutil.Time(span.End),
			})
			if err != nil {
				all = true
				break
			}
			for _, row := range rows {
				start, errStart := pjutil.ParseTime(row.StartedAt)
				end, errEnd := pjutil.ParseTime(row.EndedAt.String)
				if errStart != nil || errEnd != nil {
					all = true
					continue
				}
				addRange(start, end)
			}
		}
	}
	if all {
		dates = append(dates, b.Builder.Served()...)
	}
	b.publishDays(seq, dates)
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

// entryEventDates returns the dates an event on an entry stream affects:
// the dates the entry covered before it (remembered from the last event the
// bridge saw on that entry), the dates its payload names (an entry.updated
// or entry.merged that a later commit already superseded in the
// projection) and the dates it covers now (the projection row, read after
// the commit). Dates are the entry's own date plus its padded time range.
// unknown is true when the dates before cannot be known (an entry not seen
// since the bridge started, an unreadable row, an unknown zone); the caller
// then refreshes every served day.
func (b *Bridge) entryEventDates(ctx context.Context, e events.Envelope, loc *time.Location, pad time.Duration) (out []model.LocalDate, unknown bool) {
	span := func(date model.LocalDate, start, end time.Time) []model.LocalDate {
		ds := []model.LocalDate{}
		if !date.IsZero() {
			ds = append(ds, date)
		}
		if loc == nil {
			unknown = true
			return ds
		}
		return append(ds, datesFor(start, end, loc, pad)...)
	}
	created := e.Type == events.TypeEntryCreated
	var payload []model.LocalDate
	if v, _, err := events.Default.Decode(e); err == nil {
		switch p := v.(type) {
		case events.EntryCreatedV1:
			payload = span(p.Date, p.Start, p.End)
		case events.EntryUpdatedV1:
			if p.Date != nil {
				payload = append(payload, *p.Date)
			}
			for _, t := range []*time.Time{p.Start, p.End} {
				if t != nil {
					payload = append(payload, span(model.LocalDate{}, *t, *t)...)
				}
			}
		case events.EntryMergedV1:
			payload = span(model.LocalDate{}, p.Start, p.End)
		case events.EntrySplitV1:
			payload = span(model.LocalDate{}, p.At, p.At)
		}
	} else if created {
		unknown = true
	}
	id := strings.TrimPrefix(e.Stream, "entry:")
	var now []model.LocalDate
	row, ok, err := entries.Get(ctx, b.DB, id)
	switch {
	case err == nil && ok:
		now = span(row.Date, row.Start, row.End)
	case created && payload != nil:
		now = payload
	default:
		// No row to remember: refresh where it was, and forget it, since
		// the next event on this entry cannot tell where it was either.
		b.emu.Lock()
		prev := b.entryDates[id]
		delete(b.entryDates, id)
		b.emu.Unlock()
		return append(slices.Clone(prev), payload...), true
	}
	prev, known := b.swapEntryDates(id, now)
	if !known && !created {
		unknown = true
	}
	out = append(out, prev...)
	out = append(out, payload...)
	out = append(out, now...)
	return out, unknown
}

// codexReach is how far a Codex line's change to the turns reaches past
// its own time: a root session line recomputes every turn of its session,
// a cwd line every later turn (they inherit the cwd), and a root
// turn_started no user triggered moves its turn's lines, all bounded by
// the session's last line (sessions.last_seen_at, read once per session
// and commit through seen). Other lines reach only their own time (the
// zero time).
func (b *Bridge) codexReach(ctx context.Context, p events.CodexRolloutSeenV1, seen map[string]time.Time) time.Time {
	switch {
	case p.Kind == events.CodexKindCwd,
		p.Kind == events.CodexKindSession && !p.IsHelper(),
		p.Kind == events.CodexKindTurnStarted && !p.IsHelper() && p.Trigger != "" && p.Trigger != "user":
	default:
		return time.Time{}
	}
	if t, ok := seen[p.RootThreadID]; ok || b.DB == nil {
		return t
	}
	var t time.Time
	if s, err := db.New(b.DB).GetSession(ctx, p.RootThreadID); err == nil {
		t, _ = pjutil.ParseTime(s.LastSeenAt)
	}
	seen[p.RootThreadID] = t
	return t
}

// publishDays publishes one day.changed per distinct date.
func (b *Bridge) publishDays(seq int64, dates []model.LocalDate) {
	dates = slices.Clone(dates)
	slices.SortFunc(dates, func(a, c model.LocalDate) int { return strings.Compare(a.String(), c.String()) })
	for _, d := range slices.Compact(dates) {
		b.publish(seq, apitypes.DayChangedEvent{Date: d})
	}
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

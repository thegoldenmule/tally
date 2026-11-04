// Package perf generates a synthetic year of tally events and measures the
// PLAN.md §15.3 Phase 5 item 5 performance targets against it (WP P5-perf).
//
// [Generator] is deterministic: the same [Options] always produce the same
// events, ids and blob ids. It writes through the real store APIs
// (store.Commander, the way the daemon's sensors and commands do, never raw
// SQL): hook events are built as spool records and normalized by the real
// spool normalizer ([claude.Normalize]) with their free text and redacted
// payload in blobs, exactly as the ingester stores them; calendar
// occurrences, git commits, user edits, approvals, catalog, rules, settings
// and suspended intervals are ordinary drafts. [Generator.SpoolRecords]
// produces further hook records past the generated range for an ingest
// throughput run through the real ingester.
//
// The year: Mon–Fri about 8 h of Claude work a day across 4 repositories
// (1–3 sessions in parallel, 15–25 hook events per turn), a few holidays
// and two weeks off, an occasional light weekend session, one crunch day
// (4 sessions from 07:00 to 21:30), 3–6 meetings a workday from one
// calendar, commits, entries accepted and adjusted at the end of most days,
// approvals the next morning, a nightly suspend, and a handful of settings,
// catalog and rule changes. About 600k events with the defaults.
//
// The measurements live in perf_test.go behind TALLY_PERF=1 (`task perf`),
// so `go test ./...` and CI stay fast.
package perf

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/sources/claude"
	"github.com/thegoldenmule/tally/internal/spool"
	"github.com/thegoldenmule/tally/internal/store"
)

// Defaults of [Options].
const (
	DefaultSeed      = 1
	DefaultDays      = 365
	DefaultZone      = "America/New_York"
	DefaultBatchSize = 500
)

// ReportFile is the generator's marker next to the database it filled
// (`tally dev gen-year` and `task perf` both write it): the [Report] as
// JSON. A tally.db without it was not generated and is never touched.
const ReportFile = "gen-year.json"

// DefaultFrom is the first generated day.
var DefaultFrom = model.MustParseLocalDate("2026-01-01")

// Options configures a [Generator]. The zero value means the defaults.
type Options struct {
	// Seed selects the data set (default DefaultSeed).
	Seed uint64
	// From is the first local day (default DefaultFrom).
	From model.LocalDate
	// Days is the number of days generated (default DefaultDays).
	Days int
	// Zone is the IANA zone of the user (default DefaultZone); it is also
	// written as the timezone setting.
	Zone string
	// BatchSize is the number of events per store command (default
	// DefaultBatchSize).
	BatchSize int
	// Progress, when set, is called after each generated day.
	Progress func(day model.LocalDate, total int)
}

func (o Options) withDefaults() Options {
	if o.Seed == 0 {
		o.Seed = DefaultSeed
	}
	if o.From == (model.LocalDate{}) {
		o.From = DefaultFrom
	}
	if o.Days <= 0 {
		o.Days = DefaultDays
	}
	if o.Zone == "" {
		o.Zone = DefaultZone
	}
	if o.BatchSize <= 0 {
		o.BatchSize = DefaultBatchSize
	}
	return o
}

// Report summarizes a generated data set.
type Report struct {
	Seed   uint64          `json:"seed"`
	From   model.LocalDate `json:"from"`
	Days   int             `json:"days"`
	Zone   string          `json:"zone"`
	Events int             `json:"events"`
	// ByType counts the appended events per type.
	ByType map[string]int `json:"by_type"`
	// HookEvents counts claude.hook events per local day.
	HookEvents map[model.LocalDate]int `json:"hook_events"`
	Sessions   int                     `json:"sessions"`
	Turns      int                     `json:"turns"`
	// Busiest is the day with the most hook events; Mid a regular
	// workday in the middle of the range.
	Busiest model.LocalDate `json:"busiest"`
	Mid     model.LocalDate `json:"mid"`
	// End is the instant after the last generated event.
	End time.Time `json:"end"`
}

// Generator produces the synthetic data set. Use [Generator.StoreOptions]
// when opening the store so the store-minted ids and recorded_at times are
// deterministic too. A Generator is single-use and not safe for concurrent
// use (its NewID and Now are, for the store).
type Generator struct {
	opts Options
	loc  *time.Location

	idMu  sync.Mutex
	idRNG *rand.Rand
	now   time.Time // the store clock: the end of the batch being written

	repos []*repo
	state yearState
	rep   Report
}

// New returns a generator for opts.
func New(opts Options) (*Generator, error) {
	opts = opts.withDefaults()
	loc, err := time.LoadLocation(opts.Zone)
	if err != nil {
		return nil, fmt.Errorf("perf: zone: %w", err)
	}
	g := &Generator{
		opts:  opts,
		loc:   loc,
		idRNG: rand.New(rand.NewPCG(opts.Seed, 0x1d5)),
		now:   opts.From.Start(loc).UTC(),
		rep: Report{Seed: opts.Seed, From: opts.From, Days: opts.Days, Zone: opts.Zone,
			ByType: map[string]int{}, HookEvents: map[model.LocalDate]int{}},
	}
	g.repos = defaultRepos()
	return g, nil
}

// Options returns the effective options.
func (g *Generator) Options() Options { return g.opts }

// NewID mints ULIDs for the store (blob ids, event ids of drafts without
// one) from the generator's clock and a seeded source.
func (g *Generator) NewID() string {
	g.idMu.Lock()
	defer g.idMu.Unlock()
	return mintULID(g.now, g.idRNG)
}

// Now is the store clock (recorded_at): the end of the batch being written.
func (g *Generator) Now() time.Time {
	g.idMu.Lock()
	defer g.idMu.Unlock()
	return g.now
}

// StoreOptions sets the deterministic clock and id source on o.
func (g *Generator) StoreOptions(o store.Options) store.Options {
	o.NewID, o.Now = g.NewID, g.Now
	return o
}

// item is one event to append: a hook record (normalized and stored with
// its blobs like the ingester does) or a ready draft.
type item struct {
	at    time.Time
	rec   *spool.Record
	draft events.Draft
}

// Run generates the whole range into s and returns the report. s should be
// opened with [Generator.StoreOptions] for a deterministic database.
func (g *Generator) Run(ctx context.Context, s store.Commander) (Report, error) {
	if g.rep.Events > 0 {
		return g.rep, errors.New("perf: generator already ran")
	}
	var pending []item
	bootstrap, err := g.bootstrap()
	if err != nil {
		return g.rep, err
	}
	pending = append(pending, bootstrap...)
	for i := 0; i < g.opts.Days; i++ {
		day := g.opts.From.AddDays(i)
		items, err := g.day(i, day)
		if err != nil {
			return g.rep, err
		}
		pending = append(pending, items...)
		// Everything before the next day's start is final: later days only
		// add items at or after their own start (calendar syncs for later
		// days happen on their sync day, approvals on the next morning).
		cut := day.AddDays(1).Start(g.loc).UTC()
		sort.SliceStable(pending, func(a, b int) bool { return pending[a].at.Before(pending[b].at) })
		n := sort.Search(len(pending), func(k int) bool { return !pending[k].at.Before(cut) })
		if err := g.flush(ctx, s, pending[:n]); err != nil {
			return g.rep, err
		}
		pending = append(pending[:0:0], pending[n:]...)
		if g.opts.Progress != nil {
			g.opts.Progress(day, g.rep.Events)
		}
	}
	sort.SliceStable(pending, func(a, b int) bool { return pending[a].at.Before(pending[b].at) })
	if err := g.flush(ctx, s, pending); err != nil {
		return g.rep, err
	}
	g.finishReport()
	return g.rep, nil
}

func (g *Generator) finishReport() {
	best := -1
	for d, n := range g.rep.HookEvents {
		if n > best || (n == best && d.Before(g.rep.Busiest)) {
			best, g.rep.Busiest = n, d
		}
	}
	g.rep.Mid = g.midDay()
	g.rep.End = g.Now()
}

// midDay picks a regular day near the middle of the range: the nearest
// Wednesday with hook events other than the busiest day (later first),
// else the nearest other day with hook events, else the busiest day (a
// range with one active day), else the middle day.
func (g *Generator) midDay() model.LocalDate {
	mid := g.opts.From.AddDays(g.opts.Days / 2)
	inRange := func(d model.LocalDate) bool {
		return !d.Before(g.opts.From) && d.Before(g.opts.From.AddDays(g.opts.Days))
	}
	for _, wednesday := range []bool{true, false} {
		for k := 0; k < g.opts.Days; k++ {
			for _, d := range []model.LocalDate{mid.AddDays(k), mid.AddDays(-k)} {
				if inRange(d) && d != g.rep.Busiest && g.rep.HookEvents[d] > 0 && (!wednesday || d.Weekday() == time.Wednesday) {
					return d
				}
			}
		}
	}
	if g.rep.HookEvents[g.rep.Busiest] > 0 {
		return g.rep.Busiest
	}
	return mid
}

// flush appends items in order, BatchSize per store command.
func (g *Generator) flush(ctx context.Context, s store.Commander, items []item) error {
	for start := 0; start < len(items); start += g.opts.BatchSize {
		batch := items[start:min(start+g.opts.BatchSize, len(items))]
		g.idMu.Lock()
		if last := batch[len(batch)-1].at.Add(time.Second); last.After(g.now) {
			g.now = last
		}
		g.idMu.Unlock()
		envs, err := s.Command(ctx, func(ctx context.Context, tx store.Tx) ([]events.Draft, error) {
			drafts := make([]events.Draft, 0, len(batch))
			for _, it := range batch {
				if it.rec == nil {
					drafts = append(drafts, it.draft)
					continue
				}
				d, err := HookDraft(ctx, tx, it.rec)
				if err != nil {
					return nil, err
				}
				drafts = append(drafts, d)
			}
			return drafts, nil
		})
		if err != nil {
			return fmt.Errorf("perf: append batch at %s: %w", batch[0].at.Format(time.RFC3339), err)
		}
		for _, e := range envs {
			g.rep.Events++
			g.rep.ByType[e.Type]++
			if e.Type == events.TypeClaudeHook {
				g.rep.HookEvents[model.DateOf(e.OccurredAt.In(g.loc))]++
			}
		}
	}
	return nil
}

// HookDraft stores rec's text fields and redacted payload as blobs in tx
// and returns its claude.hook draft, as the spool ingester's commit does
// (internal/sources/claude): event id = spool id, occurred_at = received_at.
func HookDraft(ctx context.Context, tx store.Tx, rec *spool.Record) (events.Draft, error) {
	h := claude.Normalize(rec)
	for _, f := range spool.TextFields {
		v := rec.Text.Get(f)
		if v == "" {
			continue
		}
		id, err := tx.PutBlob(ctx, store.BlobKind(f), []byte(v), rec.ReceivedAt)
		if err != nil {
			return events.Draft{}, err
		}
		setBlob(&h, f, id)
	}
	raw, err := tx.PutBlob(ctx, store.BlobHookPayload, rec.Payload, rec.ReceivedAt)
	if err != nil {
		return events.Draft{}, err
	}
	h.RawBlob = raw
	return events.NewDraft(events.SessionStream(h.SessionID), h, events.Meta{
		ID: rec.ID, OccurredAt: rec.ReceivedAt, Source: events.SourceHook,
	})
}

func setBlob(h *events.ClaudeHookV1, f spool.TextField, id string) {
	switch f {
	case spool.TextPrompt:
		h.PromptBlob = id
	case spool.TextCommand:
		h.CommandBlob = id
	case spool.TextLastAssistantMessage:
		h.AssistantBlob = id
	case spool.TextError:
		h.ErrorBlob = id
	case spool.TextErrorDetails:
		h.ErrorDetailsBlob = id
	case spool.TextCompactSummary:
		h.CompactSummaryBlob = id
	case spool.TextCustomInstructions:
		h.CustomInstructionsBlob = id
	}
}

// draft builds a non-hook item.
func draft(stream string, data any, at time.Time, src events.Source, actor events.Actor) (item, error) {
	d, err := events.NewDraft(stream, data, events.Meta{OccurredAt: at.UTC(), Source: src, Actor: actor})
	if err != nil {
		return item{}, fmt.Errorf("perf: %s: %w", stream, err)
	}
	return item{at: at.UTC(), draft: d}, nil
}

// rngReader adapts a *rand.Rand to io.Reader for ULID entropy.
type rngReader struct{ r *rand.Rand }

func (r rngReader) Read(p []byte) (int, error) {
	var b [8]byte
	for i := 0; i < len(p); i += 8 {
		binary.LittleEndian.PutUint64(b[:], r.r.Uint64())
		copy(p[i:], b[:])
	}
	return len(p), nil
}

func mintULID(at time.Time, r *rand.Rand) string {
	return ulid.MustNew(ulid.Timestamp(at), rngReader{r}).String()
}

// uuid formats 16 random bytes from r as a version-4 UUID.
func uuid(r *rand.Rand) string {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[:8], r.Uint64())
	binary.LittleEndian.PutUint64(b[8:], r.Uint64())
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/live"
	"github.com/thegoldenmule/tally/internal/app/daymodel"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/store"
)

var bctx = context.Background()

type bridgeRig struct {
	t      *testing.T
	b      *Bridge
	d      *store.DB
	hub    *live.Hub
	ch     <-chan live.Event
	cancel func()
}

// newBridgeRig opens a store in the UTC zone with a bridge on its read
// handle. With wired, the store's OnAppend feeds the bridge (start Run);
// otherwise tests call Handle with Append's envelopes.
func newBridgeRig(t *testing.T, wired bool) *bridgeRig {
	return newBridgeRigHook(t, wired, nil)
}

// newBridgeRigHook is newBridgeRig with a hook run in OnAppend, before the
// bridge gets the commit.
func newBridgeRigHook(t *testing.T, wired bool, hook func([]events.Envelope)) *bridgeRig {
	t.Helper()
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	hub := live.NewHub(0)
	builder := &daymodel.Builder{UpdateSource: "off"}
	r := &bridgeRig{t: t, hub: hub, b: &Bridge{Hub: hub, Builder: builder, Logger: slog.New(slog.DiscardHandler)}}
	opts := store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)}
	if wired {
		opts.OnAppend = func(envs []events.Envelope) {
			if hook != nil {
				hook(envs)
			}
			r.b.OnAppend(envs)
		}
	}
	d, err := store.Open(bctx, filepath.Join(t.TempDir(), "tally.db"), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	r.d = d
	builder.DB, r.b.DB = d.ReadDB(), d.ReadDB()
	raw, _ := json.Marshal("UTC")
	r.append(events.SettingsStream, events.SettingsChangedV1{Key: "timezone", Value: raw})
	r.b.reload(bctx)
	_, r.ch, r.cancel = hub.Subscribe(0)
	t.Cleanup(r.cancel)
	return r
}

func (r *bridgeRig) append(stream string, v any) []events.Envelope {
	r.t.Helper()
	dr, err := events.NewDraft(stream, v, events.Meta{Source: events.SourceUser, Actor: events.ActorUser})
	if err != nil {
		r.t.Fatal(err)
	}
	envs, err := r.d.Append(bctx, []events.Draft{dr})
	if err != nil {
		r.t.Fatal(err)
	}
	return envs
}

// days drains the published messages and returns the day.changed dates.
func (r *bridgeRig) days() []string {
	var out []string
	for {
		select {
		case e := <-r.ch:
			if dc, ok := e.Data.(apitypes.DayChangedEvent); ok {
				out = append(out, dc.Date.String())
			}
		default:
			slices.Sort(out)
			return slices.Compact(out)
		}
	}
}

func at(date string, h int) time.Time {
	d := model.MustParseLocalDate(date)
	return d.Start(time.UTC).Add(time.Duration(h) * time.Hour)
}

func ptr[T any](v T) *T { return &v }

// Codex lines refresh the days around their exact time (At, not
// OccurredAt); only lines read live (source rollout) send live.changed.
func TestBridgeCodexLines(t *testing.T) {
	r := newBridgeRig(t, false)
	line := func(seq int64, src events.Source, at time.Time) []events.Envelope {
		dr, err := events.NewDraft(events.CodexStream("root"), events.CodexRolloutSeenV1{Kind: events.CodexKindActivity,
			ThreadID: "root", RootThreadID: "root", At: at, RolloutPath: "/x.jsonl"}, events.Meta{Source: src})
		if err != nil {
			t.Fatal(err)
		}
		return []events.Envelope{{Seq: seq, Stream: dr.Stream, Type: dr.Type, TypeVersion: dr.TypeVersion, Source: src,
			OccurredAt: at.Add(72 * time.Hour), Data: dr.Data}}
	}
	drain := func() (days []string, liveMsg bool) {
		for {
			select {
			case e := <-r.ch:
				switch d := e.Data.(type) {
				case apitypes.DayChangedEvent:
					days = append(days, d.Date.String())
				case apitypes.LiveChangedEvent:
					liveMsg = true
				}
			default:
				slices.Sort(days)
				return slices.Compact(days), liveMsg
			}
		}
	}
	r.b.Handle(bctx, line(10, events.SourceRollout, at("2026-11-05", 12)))
	if days, liveMsg := drain(); !slices.Equal(days, []string{"2026-11-05"}) || !liveMsg {
		t.Fatalf("rollout: day.changed %v, live.changed %v", days, liveMsg)
	}
	r.b.Handle(bctx, line(11, events.SourceBackfill, at("2026-11-03", 12)))
	if days, liveMsg := drain(); !slices.Equal(days, []string{"2026-11-03"}) || liveMsg {
		t.Fatalf("backfill: day.changed %v, live.changed %v", days, liveMsg)
	}

	// A cwd line, a root session line and a root turn no user started
	// change the session's later turns: their days up to its last line
	// are refreshed. A helper's session line reaches only its own time.
	codex := func(c events.CodexRolloutSeenV1) []events.Envelope {
		c.RootThreadID, c.RolloutPath = "s2", "/y.jsonl"
		if c.ThreadID == "" {
			c.ThreadID = "s2"
		}
		dr, err := events.NewDraft(events.CodexStream("s2"), c, events.Meta{Source: events.SourceRollout, OccurredAt: c.At})
		if err != nil {
			t.Fatal(err)
		}
		envs, err := r.d.Append(bctx, []events.Draft{dr})
		if err != nil {
			t.Fatal(err)
		}
		return envs
	}
	codex(events.CodexRolloutSeenV1{Kind: events.CodexKindActivity, At: at("2026-11-12", 12)})
	drain()
	for _, c := range []events.CodexRolloutSeenV1{
		{Kind: events.CodexKindCwd, Cwd: "/w", At: at("2026-11-10", 12)},
		{Kind: events.CodexKindSession, At: at("2026-11-10", 12)},
		{Kind: events.CodexKindTurnStarted, Trigger: "auto", At: at("2026-11-10", 12)},
	} {
		r.b.Handle(bctx, codex(c))
		if days, _ := drain(); !slices.Equal(days, []string{"2026-11-10", "2026-11-11", "2026-11-12"}) {
			t.Fatalf("%s: day.changed %v", c.Kind, days)
		}
	}
	r.b.Handle(bctx, codex(events.CodexRolloutSeenV1{Kind: events.CodexKindSession, ThreadID: "h", ParentThreadID: "s2", At: at("2026-11-10", 12)}))
	if days, _ := drain(); !slices.Equal(days, []string{"2026-11-10"}) {
		t.Fatalf("helper session: day.changed %v", days)
	}
}

// V1-1: the store reports concurrent commits in any order; the older one's
// day.changed must still go out.
func TestBridgeOutOfOrderCommits(t *testing.T) {
	r := newBridgeRig(t, false)
	env := func(seq int64, date string) []events.Envelope {
		return []events.Envelope{{Seq: seq, Stream: "day:" + date, Type: events.TypeGapMarked}}
	}
	r.b.Handle(bctx, env(5, "2026-11-05"))
	r.b.Handle(bctx, env(4, "2026-11-04"))
	if got := r.days(); !slices.Equal(got, []string{"2026-11-04", "2026-11-05"}) {
		t.Fatalf("day.changed for %v", got)
	}
}

// V1-6: an entry moved to another date refreshes the date it left, for
// every kind of entry event, including delete and restore.
func TestBridgeEntryMoveRefreshesOldDate(t *testing.T) {
	r := newBridgeRig(t, false)
	stream := events.EntryStream("e1")
	step := func(name string, v any, want ...string) {
		t.Helper()
		r.b.Handle(bctx, r.append(stream, v))
		if got := r.days(); !slices.Equal(got, want) {
			t.Fatalf("%s: day.changed for %v, want %v", name, got, want)
		}
	}
	step("create", events.EntryCreatedV1{Date: model.MustParseLocalDate("2026-11-02"), Start: at("2026-11-02", 10), End: at("2026-11-02", 11),
		Description: "work", Origin: model.OriginUser}, "2026-11-02")
	step("move", events.EntryUpdatedV1{Date: ptr(model.MustParseLocalDate("2026-11-04")), Start: ptr(at("2026-11-04", 10)), End: ptr(at("2026-11-04", 11))},
		"2026-11-02", "2026-11-04")
	step("resize", events.EntryUpdatedV1{End: ptr(at("2026-11-04", 12))}, "2026-11-04")
	step("delete", events.EntryDeletedV1{Reason: "user"}, "2026-11-04")
	step("restore", events.EntryRestoredV1{Reason: "undo"}, "2026-11-04")
	// A marker the bridge cannot read dates from (undo.applied) still
	// refreshes where the entry is.
	step("undo marker", events.UndoAppliedV1{TargetCorrelationID: "c"}, "2026-11-04")
	step("move back", events.EntryUpdatedV1{Date: ptr(model.MustParseLocalDate("2026-11-02")), Start: ptr(at("2026-11-02", 10)), End: ptr(at("2026-11-02", 11))},
		"2026-11-02", "2026-11-04")
}

// Two moves whose commits reach the bridge in reverse order (and after both
// committed): the projection already shows the last date, so the transient
// one comes from the payload.
func TestBridgeEntryMovesOutOfOrder(t *testing.T) {
	r := newBridgeRig(t, false)
	stream := events.EntryStream("e1")
	r.b.Handle(bctx, r.append(stream, events.EntryCreatedV1{Date: model.MustParseLocalDate("2026-11-04"),
		Start: at("2026-11-04", 10), End: at("2026-11-04", 11), Description: "w", Origin: model.OriginUser}))
	_ = r.days()
	move := func(date string) events.EntryUpdatedV1 {
		return events.EntryUpdatedV1{Date: ptr(model.MustParseLocalDate(date)), Start: ptr(at(date, 10)), End: ptr(at(date, 11))}
	}
	first := r.append(stream, move("2026-11-05"))
	second := r.append(stream, move("2026-11-07"))
	r.b.Handle(bctx, second)
	r.b.Handle(bctx, first)
	if got := r.days(); !slices.Equal(got, []string{"2026-11-04", "2026-11-05", "2026-11-07"}) {
		t.Fatalf("day.changed for %v", got)
	}
}

// An entry the bridge has not seen since it started: where it was is
// unknown, so every served day is refreshed with the new one.
func TestBridgeUnseenEntryRefreshesServedDays(t *testing.T) {
	r := newBridgeRig(t, false)
	stream := events.EntryStream("e1")
	r.append(stream, events.EntryCreatedV1{Date: model.MustParseLocalDate("2026-11-02"),
		Start: at("2026-11-02", 10), End: at("2026-11-02", 11), Description: "w", Origin: model.OriginUser})
	for _, d := range []string{"2026-11-02", "2026-11-09"} {
		if _, err := r.b.Builder.Day(bctx, model.MustParseLocalDate(d)); err != nil {
			t.Fatal(err)
		}
	}
	envs := r.append(stream, events.EntryUpdatedV1{Date: ptr(model.MustParseLocalDate("2026-11-06")), Start: ptr(at("2026-11-06", 10)), End: ptr(at("2026-11-06", 11))})
	r.b.Handle(bctx, envs)
	if got := r.days(); !slices.Equal(got, []string{"2026-11-02", "2026-11-06", "2026-11-09"}) {
		t.Fatalf("day.changed for %v", got)
	}
}

// Concurrent writers through the real store and Run: every committed date
// gets its day.changed, whatever order the commits are reported in. Every
// third writer is held up between its commit and OnAppend (as the
// scheduler may do), so later commits overtake it.
func TestBridgeConcurrentWritersLoseNothing(t *testing.T) {
	var late atomic.Int64
	r := newBridgeRigHook(t, true, func(envs []events.Envelope) {
		if envs[0].Seq%3 == 0 {
			late.Add(1)
			time.Sleep(2 * time.Millisecond)
		}
	})
	ctx, stop := context.WithCancel(bctx)
	ran := make(chan struct{})
	go func() { defer close(ran); r.b.Run(ctx) }()
	defer func() { stop(); <-ran }()

	const writers, each = 8, 20
	want := map[string]bool{}
	base := model.MustParseLocalDate("2026-01-01")
	for i := 0; i < writers*each; i++ {
		want[base.AddDays(i).String()] = true
	}
	// Drain continuously: a subscriber that falls 64 messages behind is
	// dropped by the hub.
	seen := map[string]bool{}
	all := make(chan struct{})
	go func() {
		for e := range r.ch {
			if dc, ok := e.Data.(apitypes.DayChangedEvent); ok && want[dc.Date.String()] {
				seen[dc.Date.String()] = true
				if len(seen) == len(want) {
					close(all)
					return
				}
			}
		}
	}()
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < each; i++ {
				d := base.AddDays(w*each + i)
				dr, err := events.NewDraft(events.DayStream(d), events.GapMarkedV1{GapID: fmt.Sprintf("g%d", w*each+i),
					Start: d.Start(time.UTC).Add(9 * time.Hour), End: d.Start(time.UTC).Add(10 * time.Hour), Kind: model.GapBreak},
					events.Meta{Source: events.SourceUser, Actor: events.ActorUser})
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := r.d.Append(bctx, []events.Draft{dr}); err != nil {
					t.Error(err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	select {
	case <-all:
	case <-time.After(20 * time.Second):
		t.Fatalf("day.changed for %d of %d dates (subscribers %d)", len(seen), len(want), r.hub.Subscribers())
	}
	if late.Load() == 0 {
		t.Fatal("no commit was held up")
	}
}

// OnAppend never blocks; past the queue limit the dropped commits become
// one refresh of everything the UI may show.
func TestBridgeOverflowRefreshesEverything(t *testing.T) {
	r := newBridgeRig(t, false)
	if _, err := r.b.Builder.Day(bctx, model.MustParseLocalDate("2026-11-02")); err != nil {
		t.Fatal(err)
	}
	burst := make([]events.Envelope, 1000)
	for i := range burst {
		burst[i] = events.Envelope{Seq: int64(100 + i), Stream: "day:2026-12-25", Type: events.TypeGapMarked}
	}
	for i := 0; i <= queueLimit/len(burst); i++ { // no Run yet: nothing drains
		r.b.OnAppend(burst)
	}
	ctx, stop := context.WithCancel(bctx)
	ran := make(chan struct{})
	go func() { defer close(ran); r.b.Run(ctx) }()
	got := map[string]bool{}
	deadline := time.After(10 * time.Second)
	for !(got["day.changed:2026-11-02"] && got["days.changed"] && got["live.changed"] && got["integration.changed"]) {
		select {
		case e := <-r.ch:
			switch v := e.Data.(type) {
			case apitypes.DayChangedEvent:
				got["day.changed:"+v.Date.String()] = true
			case apitypes.DaysChangedEvent:
				got["days.changed"] = true
			case apitypes.LiveChangedEvent:
				got["live.changed"] = true
			case apitypes.IntegrationChangedEvent:
				got["integration.changed"] = true
			}
		case <-deadline:
			t.Fatalf("after overflow: %v", got)
		}
	}
	stop()
	<-ran
	r.b.OnAppend(burst) // after Run: ignored, never blocks
}

// Completion beyond the old lookback changes yesterday's reviewed coverage
// and today's. The connecting evidence can come from a Codex helper.
func TestOvernightActiveTurn(t *testing.T) {
	r := newBridgeRig(t, false)
	start := at("2026-11-05", 23)
	line := func(kind events.CodexRolloutKind, offset time.Duration, helper bool) []events.Envelope {
		c := events.CodexRolloutSeenV1{RootThreadID: "root", ThreadID: "root", TurnID: "turn",
			RolloutPath: "/root.jsonl", At: start.Add(offset), Kind: kind}
		if helper {
			c.ThreadID, c.ParentThreadID, c.ThreadSource, c.TurnID = "h", "root", "subagent", "helper-turn"
		}
		return r.append(events.CodexStream("root"), c)
	}
	line(events.CodexKindTurnStarted, 0, false)
	for d := 5 * time.Minute; d < 2*time.Hour; d += 5 * time.Minute {
		line(events.CodexKindActivity, d, true)
	}
	end := line(events.CodexKindTurnCompleted, 2*time.Hour, false)
	r.b.Handle(bctx, end)
	if days := r.days(); !slices.Equal(days, []string{"2026-11-05", "2026-11-06"}) {
		t.Fatalf("completion refreshed %v", days)
	}
	dm, err := r.b.Builder.Day(bctx, model.MustParseLocalDate("2026-11-06"))
	if err != nil {
		t.Fatal(err)
	}
	if len(dm.Lanes.Agents) != 1 {
		t.Fatalf("missing overnight turn: %+v", dm.Lanes.Agents)
	}
	for _, b := range dm.Lanes.Agents[0].Blocks {
		if !b.Start.Equal(at("2026-11-06", 0)) || !b.End.Equal(start.Add(2*time.Hour+3*time.Minute)) || b.Capped {
			t.Fatalf("unexpected block %+v", b)
		}
	}
}

func TestDayLookbackIgnoresUnrelatedBackfill(t *testing.T) {
	r := newBridgeRig(t, false)
	friday := model.MustParseLocalDate("2026-11-06")
	start := friday.Start(time.UTC)
	line := func(session string, at time.Time, kind events.CodexRolloutKind) {
		r.append(events.CodexStream(session), events.CodexRolloutSeenV1{ThreadID: session, RootThreadID: session,
			TurnID: "turn", RolloutPath: "/root.jsonl", At: at, Kind: kind})
	}
	line("monday", start.Add(-4*24*time.Hour), events.CodexKindTurnStarted)
	line("monday", start.Add(time.Hour), events.CodexKindTurnCompleted)
	line("boundary", start.Add(-24*time.Hour), events.CodexKindTurnStarted)
	line("boundary", start.Add(time.Hour), events.CodexKindTurnCompleted)
	snapshot := func() daymodel.Snapshot {
		t.Helper()
		s, err := r.b.Builder.Snapshot(bctx, friday)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()
	line("backfill", start.Add(-24*time.Hour-time.Nanosecond), events.CodexKindTurnStarted)
	after := snapshot()
	if before.Hash != after.Hash {
		t.Errorf("unrelated backfill changed Friday's hash from %s to %s", before.Hash, after.Hash)
	}
	if ts := after.Inputs.Turns; len(ts) != 1 || ts[0].SessionID != "boundary" {
		t.Errorf("Friday's turns = %+v, want only the prompt at the lookback boundary", ts)
	}
}

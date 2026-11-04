package sleep

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

var _ app.Service = (*Detector)(nil)

// seqClock returns the given times in order, one per call.
type seqClock struct {
	mu    sync.Mutex
	times []time.Time
}

func (c *seqClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.times[0]
	if len(c.times) > 1 {
		c.times = c.times[1:]
	}
	return t
}

func TestDetectorEmitsSuspendedOnWallClockGap(t *testing.T) {
	ctx := context.Background()
	mem := storetest.NewMemory()
	t0 := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	offsets := []time.Duration{
		0,                               // Start
		30 * time.Second,                // normal tick
		3*time.Minute + 30*time.Second,  // gap 3m > 30s + 2m: suspended
		4 * time.Minute,                 // normal
		6*time.Minute + 29*time.Second,  // gap 2m29s: not more than 2m30s
		66*time.Minute + 29*time.Second, // gap 60m (sleep overnight): suspended
		66*time.Minute + 59*time.Second, // flush tick
	}
	clk := &seqClock{}
	for _, o := range offsets {
		clk.times = append(clk.times, at(o))
	}
	ticks := make(chan time.Time)
	d := &Detector{Appender: mem, Now: clk.now, Ticks: ticks}
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx); err == nil {
		t.Fatal("double start accepted")
	}
	// An unbuffered send completes only once the previous tick is processed.
	for range offsets[1:] {
		ticks <- time.Time{}
	}
	ticks <- time.Time{} // ensures the flush tick was fully processed
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Stop(ctx); err != nil {
		t.Fatal("second stop:", err)
	}

	evs, _ := mem.ReadStream(ctx, events.SystemStream, 0)
	var got []events.SystemSuspendedV1
	for _, e := range evs {
		if e.Type != events.TypeSystemSuspended || e.Source != events.SourceSystem {
			t.Fatalf("unexpected event %+v", e)
		}
		v, err := events.DecodeAs[events.SystemSuspendedV1](events.Default, e)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	want := []events.SystemSuspendedV1{
		{Start: t0.Add(30 * time.Second), End: t0.Add(3*time.Minute + 30*time.Second)},
		{Start: t0.Add(6*time.Minute + 29*time.Second), End: t0.Add(66*time.Minute + 29*time.Second)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			t.Fatalf("event %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestDetectorNeedsAppender(t *testing.T) {
	if err := (&Detector{}).Start(context.Background()); err == nil {
		t.Fatal("started without an appender")
	}
	if (&Detector{}).Name() != "sleep-detector" {
		t.Fatal("name")
	}
}

func TestDetectorRealTicker(t *testing.T) {
	// Now is called once by Start and once per tick: wait for the tick.
	calls := make(chan struct{}, 8)
	d := &Detector{Appender: storetest.NewMemory(), Tick: time.Millisecond,
		Now: func() time.Time {
			select {
			case calls <- struct{}{}:
			default:
			}
			return time.Now()
		}}
	if err := d.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-calls // Start
	select {
	case <-calls: // the real ticker fired
	case <-time.After(10 * time.Second):
		t.Fatal("the real ticker never ticked")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

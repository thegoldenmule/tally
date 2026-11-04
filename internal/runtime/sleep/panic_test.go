package sleep

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// onceAppender panics on its first append, then appends to the memory store.
type onceAppender struct {
	*storetest.Memory
	calls atomic.Int32
}

func (a *onceAppender) Append(ctx context.Context, d []events.Draft) ([]events.Envelope, error) {
	if a.calls.Add(1) == 1 {
		panic("boom")
	}
	return a.Memory.Append(ctx, d)
}

// TestDetectorSurvivesPanic (M2): a tick that panics is recovered and the
// next gap is still recorded.
func TestDetectorSurvivesPanic(t *testing.T) {
	ctx := context.Background()
	mem := &onceAppender{Memory: storetest.NewMemory()}
	t0 := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	clk := &seqClock{times: []time.Time{t0, t0.Add(10 * time.Minute), t0.Add(20 * time.Minute), t0.Add(20*time.Minute + 30*time.Second)}}
	ticks := make(chan time.Time)
	d := &Detector{Appender: mem, Now: clk.now, Ticks: ticks}
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		ticks <- time.Time{}
	}
	ticks <- time.Time{} // the last tick was fully processed
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	evs, _ := mem.ReadStream(ctx, events.SystemStream, 0)
	if len(evs) != 1 || mem.calls.Load() != 2 {
		t.Fatalf("events %d, appends %d", len(evs), mem.calls.Load())
	}
}

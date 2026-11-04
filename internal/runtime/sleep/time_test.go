package sleep

import (
	"context"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store/storetest"
)

// TestDetectorClockJumps (WP P5-time): the wall clock jumping back (an NTP
// correction, a manual change) never produces a suspended interval, let
// alone an inverted one; ticks after it are measured from the new time, so a
// later real sleep is still found. A local DST change is invisible (the
// detector works on instants), and times in another location compare the
// same.
func TestDetectorClockJumps(t *testing.T) {
	ctx := context.Background()
	mem := storetest.NewMemory()
	chi, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatal(err)
	}
	// Around the 2026-11-01 fall-back (07:00Z): local wall time repeats.
	t0 := time.Date(2026, 11, 1, 6, 58, 0, 0, time.UTC)
	clk := &seqClock{times: []time.Time{
		t0,                                // Start
		t0.Add(30 * time.Second).In(chi),  // normal, in another location
		t0.Add(60 * time.Second),          // normal across nothing
		t0.Add(90 * time.Second),          // 01:59:30 CDT
		t0.Add(120 * time.Second).In(chi), // 01:00:00 CST: wall clock "went back" an hour, the instant did not
		t0.Add(-50 * time.Minute),         // the clock jumps back 52 minutes
		t0.Add(-50*time.Minute + 30*time.Second),
		t0.Add(-10 * time.Minute), // a 39.5-minute sleep after the jump
		t0.Add(-10*time.Minute + 30*time.Second),
	}}
	n := len(clk.times)
	ticks := make(chan time.Time)
	d := &Detector{Appender: mem, Now: clk.now, Ticks: ticks}
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < n; i++ {
		ticks <- time.Time{}
	}
	ticks <- time.Time{} // the last tick was processed
	if err := d.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	evs, _ := mem.ReadStream(ctx, events.SystemStream, 0)
	if len(evs) != 1 {
		t.Fatalf("%d events, want the one real sleep", len(evs))
	}
	v, err := events.DecodeAs[events.SystemSuspendedV1](events.Default, evs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !v.Start.Equal(t0.Add(-50*time.Minute+30*time.Second)) || !v.End.Equal(t0.Add(-10*time.Minute)) || !v.Start.Before(v.End) {
		t.Fatalf("suspended %v–%v", v.Start, v.End)
	}
	if v.Start.Location() != time.UTC || v.End.Location() != time.UTC {
		t.Fatalf("times not in UTC: %v %v", v.Start.Location(), v.End.Location())
	}
}

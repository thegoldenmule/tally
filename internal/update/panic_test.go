package update

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/model"
)

// TestServiceLoopRecoversPanic (M2): a periodic check that panics (here
// the settings callback) is recovered and counted instead of crashing the
// daemon, and the service still stops cleanly.
func TestServiceLoopRecoversPanic(t *testing.T) {
	safego.Reset()
	p := newPaths(t)
	var calls atomic.Int32
	checked := make(chan struct{})
	s := NewService(ServiceOptions{Paths: p, Version: "1.0.0", FirstCheck: time.Millisecond,
		Settings: func() model.UpdateSettings {
			// NewService reads the settings once; the first periodic check
			// panics.
			if calls.Add(1) == 2 {
				defer close(checked)
				panic("source with a token")
			}
			return model.DefaultSettings("off").Update
		}})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-checked:
	case <-time.After(10 * time.Second):
		t.Fatal("no check")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := safego.Stats()
		if len(st) == 1 && st[0].Service == s.Name() && st[0].Panics == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stats %+v", st)
		}
		time.Sleep(10 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

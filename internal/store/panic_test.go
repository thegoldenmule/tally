package store_test

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/store"
)

// TestRetentionLoopSurvivesPanic (M2): a retention pass that panics is
// recovered and the next pass runs.
func TestRetentionLoopSurvivesPanic(t *testing.T) {
	d := openTemp(t, store.Options{})
	var calls atomic.Int32
	r := &store.RetentionService{Blobs: d, Interval: 10 * time.Millisecond, Logger: slog.New(slog.DiscardHandler),
		Days: func(context.Context) int {
			if calls.Add(1) == 1 {
				panic("boom")
			}
			return 90
		}}
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for calls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no pass after the panic")
		}
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

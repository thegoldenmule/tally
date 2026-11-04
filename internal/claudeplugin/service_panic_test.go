package claudeplugin

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// panicManager panics on the first Status call, like odd CLI output
// tripping a parser bug would, then works.
type panicManager struct {
	Manager
	calls atomic.Int32
}

func (p *panicManager) Status(ctx context.Context) (Status, error) {
	if p.calls.Add(1) == 1 {
		panic("claude output with a token")
	}
	return p.Manager.Status(ctx)
}

// TestStatusServiceSurvivesPanic (M2): a panicking check is recovered and
// the next tick checks again.
func TestStatusServiceSurvivesPanic(t *testing.T) {
	e := newEnv(t, "0.3.0")
	got := make(chan struct{}, 1)
	s := &StatusService{Manager: &panicManager{Manager: e.m}, Interval: 10 * time.Millisecond, OnStatus: func(Status, error) {
		select {
		case got <- struct{}{}:
		default:
		}
	}}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no status after the panic")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Fatal(err)
	}
}

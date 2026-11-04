package update

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// fakeClock is a clock that tests move and the service's goroutines read.
type fakeClock struct{ ns atomic.Int64 }

func newClock(t time.Time) *fakeClock {
	c := &fakeClock{}
	c.set(t)
	return c
}

func (c *fakeClock) set(t time.Time)     { c.ns.Store(t.UnixNano()) }
func (c *fakeClock) now() time.Time      { return time.Unix(0, c.ns.Load()).UTC() }
func (c *fakeClock) add(d time.Duration) { c.set(c.now().Add(d)) }

var okAt = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

// confirmed is a switch to 1.1.0 that wrote update-ok at okAt.
func confirmed() State {
	t := okAt
	return State{From: "1.0.0", To: "1.1.0", StartedAt: okAt.Add(-time.Minute), UpdateOK: true, OKAt: &t}
}

func installed(t *testing.T, st *State) runtime.Paths {
	t.Helper()
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("new"))
	writeFile(t, p.BinPrev, []byte("old"))
	if st != nil {
		if err := WriteState(p.UpdateState, *st); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestPreviousFresh(t *testing.T) {
	pending := State{From: "1.0.0", To: "1.1.0", StartedAt: okAt}
	noOKAt := confirmed()
	noOKAt.OKAt = nil // window counts from StartedAt
	rolled := confirmed()
	rolled.RolledBack = true
	running := confirmed()
	running.Rollback = &RollbackProgress{Phase: PhaseExported}
	requested := confirmed()
	requested.RollbackRequested = true
	for name, c := range map[string]struct {
		st            State
		at            time.Time
		fresh, expire bool
	}{
		"none":               {State{}, okAt, false, false},
		"pending long after": {pending, okAt.Add(30 * RollbackWindow), true, false},
		"just confirmed":     {confirmed(), okAt, true, false},
		"inside the window":  {confirmed(), okAt.Add(RollbackWindow - time.Second), true, false},
		"window ends":        {confirmed(), okAt.Add(RollbackWindow), false, true},
		"after the window":   {confirmed(), okAt.Add(RollbackWindow + time.Hour), false, true},
		"no ok_at":           {noOKAt, okAt.Add(RollbackWindow - time.Second), false, true},
		"rolled back":        {rolled, okAt, false, false},
		"rollback running":   {running, okAt.Add(2 * RollbackWindow), false, false},
		"requested, expired": {requested, okAt.Add(2 * RollbackWindow), false, false},
		"requested, in time": {requested, okAt, true, false},
		"staged":             {State{From: "1.0.0", To: "1.1.0", Staged: true}, okAt, false, false},
	} {
		if got := c.st.PreviousFresh(c.at); got != c.fresh {
			t.Errorf("%s: PreviousFresh = %v, want %v", name, got, c.fresh)
		}
		if got := c.st.previousExpired(c.at); got != c.expire {
			t.Errorf("%s: previousExpired = %v, want %v", name, got, c.expire)
		}
	}
}

func TestServiceRollbackWindow(t *testing.T) {
	st := confirmed()
	p := installed(t, &st)
	clock := newClock(okAt.Add(RollbackWindow - time.Hour))
	restarts := 0
	s := NewService(ServiceOptions{
		Paths: p, Version: "1.1.0", Now: clock.now,
		Restart: func(context.Context) error { restarts++; return nil },
	})
	if !s.Status().CanRollback {
		t.Fatal("can_rollback false inside the window")
	}
	clock.add(2 * time.Hour)
	if s.Status().CanRollback {
		t.Fatal("can_rollback true after the window")
	}
	if _, err := s.Rollback(context.Background()); !errors.Is(err, ErrRollbackExpired) {
		t.Fatalf("rollback after the window: %v", err)
	}
	if got := mustState(t, p); got.RollbackRequested || restarts != 0 {
		t.Fatalf("refused rollback requested anyway: %+v, %d restarts", got, restarts)
	}
	// Without a recorded switch bin/tally.prev is not offered either.
	q := installed(t, nil)
	s2 := NewService(ServiceOptions{Paths: q, Version: "1.1.0", Now: clock.now})
	if _, err := s2.Rollback(context.Background()); !errors.Is(err, ErrRollbackExpired) || s2.Status().CanRollback {
		t.Fatalf("rollback without a state: %v", err)
	}
	// Inside the window: a manual request, which does not skip 1.1.0.
	clock.set(okAt.Add(time.Hour))
	if _, err := s.Rollback(context.Background()); err != nil || restarts != 1 {
		t.Fatalf("rollback inside the window: %v (%d restarts)", err, restarts)
	}
	if got := mustState(t, p); !got.RollbackRequested || !got.RollbackManual {
		t.Fatalf("%+v", got)
	}
}

func TestPrunePrevious(t *testing.T) {
	after := okAt.Add(RollbackWindow + time.Minute)
	pending := State{From: "1.0.0", To: "1.1.0", StartedAt: okAt}
	requested := confirmed()
	requested.RollbackRequested = true
	cs := confirmed()
	for name, c := range map[string]struct {
		st    *State
		at    time.Time
		prune bool
	}{
		"inside the window":  {&cs, okAt.Add(RollbackWindow - time.Minute), false},
		"after the window":   {&cs, after, true},
		"pending":            {&pending, after.Add(30 * RollbackWindow), false},
		"rollback requested": {&requested, after, false},
		"no state":           {nil, after, false},
	} {
		p := installed(t, c.st)
		pruned, err := PrunePrevious(p, c.at)
		if err != nil || pruned != c.prune || exists(p.BinPrev) == c.prune {
			t.Errorf("%s: pruned %v, %v; tally.prev exists %v", name, pruned, err, exists(p.BinPrev))
		}
		if !exists(p.Bin) {
			t.Errorf("%s: bin/tally deleted", name)
		}
	}
	// Never while an apply or rollback holds update.lock.
	p := installed(t, &cs)
	unlock, err := lockUpdate(p)
	if err != nil {
		t.Fatal(err)
	}
	if pruned, err := PrunePrevious(p, after); !errors.Is(err, ErrBusy) || pruned || !exists(p.BinPrev) {
		t.Fatalf("pruned under update.lock: %v %v", pruned, err)
	}
	unlock()
}

func TestServicePrunesAtStart(t *testing.T) {
	st := confirmed()
	p := installed(t, &st)
	clock := newClock(okAt.Add(RollbackWindow - time.Minute))
	s := NewService(ServiceOptions{Paths: p, Version: "1.1.0", Now: clock.now, FirstCheck: time.Hour})
	s.prune() // what Start and every periodic check run
	if !exists(p.BinPrev) || !s.Status().CanRollback {
		t.Fatal("tally.prev pruned inside the window")
	}
	ctx := context.Background()
	clock.add(2 * time.Minute)
	statuses := make(chan bool, 4)
	s = NewService(ServiceOptions{
		Paths: p, Version: "1.1.0", Now: clock.now, FirstCheck: time.Hour,
		OnStatus: func(st apitypes.UpdateStatus) { statuses <- st.CanRollback },
	})
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Stop(ctx) }()
	select {
	case can := <-statuses:
		if can {
			t.Fatal("status after the prune offers a rollback")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no status after the prune")
	}
	if exists(p.BinPrev) {
		t.Fatal("tally.prev kept after the window")
	}
}

func TestManualRollbackDoesNotSkip(t *testing.T) {
	ctx := context.Background()
	st := confirmed()
	p := installed(t, &st)
	if err := RequestRollback(p.UpdateState); err != nil {
		t.Fatal(err)
	}
	res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"})
	if err != nil || res.Decision != Restart || string(readFile(t, p.Bin)) != "old" {
		t.Fatal(res, err)
	}
	got := mustState(t, p)
	if !got.RolledBack || !got.RolledBackManually || got.Skipped("1.1.0") || got.RollbackManual || got.RollbackRequested {
		t.Fatalf("%+v", got)
	}

	// The offline CLI rollback is manual too.
	p = installed(t, &st)
	if _, err := Rollback(ctx, RollbackOptions{Paths: p, Manual: true}); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, p); !got.RolledBackManually || got.Skipped("1.1.0") {
		t.Fatalf("%+v", got)
	}
}

func TestHealthRollbackSkips(t *testing.T) {
	ctx := context.Background()
	// Attempts exhausted.
	pending := State{From: "1.0.0", To: "1.1.0", StartedAt: okAt, Attempts: MaxAttempts}
	p := installed(t, &pending)
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"}); err != nil || res.Decision != Restart {
		t.Fatal(res, err)
	}
	if got := mustState(t, p); !got.RolledBack || got.RolledBackManually || !got.Skipped("1.1.0") {
		t.Fatalf("%+v", got)
	}

	// A takeover that deferred its rollback, even over a manual request.
	pending.Attempts = 1
	p = installed(t, &pending)
	if err := RequestRollback(p.UpdateState); err != nil {
		t.Fatal(err)
	}
	if err := requestRollback(p.UpdateState, false); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, p); !got.RollbackRequested || got.RollbackManual {
		t.Fatalf("forced request lost: %+v", got)
	}
	if res, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"}); err != nil || res.Decision != Restart {
		t.Fatal(res, err)
	}
	if got := mustState(t, p); !got.RolledBack || got.RolledBackManually || !got.Skipped("1.1.0") {
		t.Fatalf("%+v", got)
	}

	// A request written by an older binary has no manual mark: skipped.
	old := confirmed()
	old.RollbackRequested = true
	p = installed(t, &old)
	if _, err := Startup(ctx, StartupOptions{Paths: p, CurrentVersion: "1.1.0"}); err != nil {
		t.Fatal(err)
	}
	if got := mustState(t, p); !got.Skipped("1.1.0") {
		t.Fatalf("%+v", got)
	}
}

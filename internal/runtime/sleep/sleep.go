// Package sleep detects system sleep and suspend (PLAN.md §7.5). The daemon
// ticks every 30 s; when the wall-clock time between two ticks exceeds the
// interval by more than 2 minutes it appends system.suspended {start: last
// tick, end: this tick}.
//
// Times are compared after Round(0), which strips Go's monotonic reading:
// whether the monotonic clock advances during sleep differs by OS (on Windows
// it may include sleep time), while the wall clock always does. This only
// works while the daemon runs.
package sleep

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/store"
)

// Defaults from PLAN.md §7.5.
const (
	DefaultTick  = 30 * time.Second
	DefaultSlack = 2 * time.Minute
)

// ServiceName is the detector's app.Service name.
const ServiceName = "sleep-detector"

// Detector is an app.Service that appends system.suspended events.
type Detector struct {
	// Appender receives the events.
	Appender store.Appender
	// Tick is the tick interval (default [DefaultTick]).
	Tick time.Duration
	// Slack is how much longer than Tick a gap must be (default [DefaultSlack]).
	Slack time.Duration
	// Now is the wall clock (default time.Now).
	Now func() time.Time
	// Ticks, when set, replaces the internal ticker (tests).
	Ticks <-chan time.Time
	// Logger receives append failures (default slog.Default()).
	Logger *slog.Logger

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	last   time.Time
}

// Name implements app.Service.
func (d *Detector) Name() string { return ServiceName }

// Start implements app.Service: it records the first tick time and starts
// the ticking goroutine.
func (d *Detector) Start(ctx context.Context) error {
	if d.Appender == nil {
		return errors.New("sleep: Detector needs an Appender")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cancel != nil {
		return errors.New("sleep: already started")
	}
	if d.Tick <= 0 {
		d.Tick = DefaultTick
	}
	if d.Slack <= 0 {
		d.Slack = DefaultSlack
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	ticks := d.Ticks
	var ticker *time.Ticker
	if ticks == nil {
		ticker = time.NewTicker(d.Tick)
		ticks = ticker.C
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	d.cancel, d.done = cancel, make(chan struct{})
	d.last = d.Now().Round(0)
	go func() {
		defer close(d.done)
		if ticker != nil {
			defer ticker.Stop()
		}
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ctx.Done():
				return
			case _, ok := <-ticks:
				if !ok {
					return
				}
				// A panic in one tick is recovered (logged, counted); the
				// detector keeps ticking.
				_ = safego.Do(d.Logger, ServiceName, func() { d.tick(runCtx) })
			}
		}
	}()
	return nil
}

// tick compares this tick's wall-clock time with the previous one.
func (d *Detector) tick(ctx context.Context) {
	now := d.Now().Round(0)
	d.mu.Lock()
	last := d.last
	d.last = now
	d.mu.Unlock()
	if now.Sub(last) <= d.Tick+d.Slack {
		return
	}
	draft, err := events.NewDraft(events.SystemStream, events.SystemSuspendedV1{Start: last.UTC(), End: now.UTC()},
		events.Meta{OccurredAt: now.UTC(), Source: events.SourceSystem, Actor: events.ActorDaemon})
	if err == nil {
		_, err = d.Appender.Append(ctx, []events.Draft{draft})
	}
	if err != nil {
		d.Logger.Warn("sleep detector: append system.suspended", "err", err)
	}
}

// Stop implements app.Service.
func (d *Detector) Stop(ctx context.Context) error {
	d.mu.Lock()
	cancel, done := d.cancel, d.done
	d.cancel = nil
	d.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

package claudeplugin

import (
	"context"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/app/safego"
)

// StatusInterval is how often the daemon re-checks the plugin (PLAN.md
// §11.3: at startup, every 30 minutes and on demand).
const StatusInterval = 30 * time.Minute

// StatusService is the daemon's plugin status checker, an app.Service: it
// calls Manager.Status at start and then every Interval, so status changes
// are recorded (integration.claude_status_changed) even when nobody opens
// Settings → Integrations.
type StatusService struct {
	// Manager is checked.
	Manager Manager
	// Interval defaults to [StatusInterval].
	Interval time.Duration
	// OnStatus, if set, receives every status (for SSE pushes, logs).
	OnStatus func(Status, error)

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// Name implements app.Service.
func (s *StatusService) Name() string { return "claude-plugin-status" }

// Start implements app.Service: it runs the first check in the background
// (a slow claude CLI must not delay daemon start) and returns.
func (s *StatusService) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return nil
	}
	interval := s.Interval
	if interval <= 0 {
		interval = StatusInterval
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.cancel, s.done = cancel, done
	// The goroutine closes its own channel: Stop clears s.done under the
	// mutex, so the field must not be read here.
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			// One check runs under safego.Do: a panic (odd CLI output) is
			// recovered, logged and counted, and the next tick checks again.
			_ = safego.Do(nil, s.Name(), func() {
				st, err := s.Manager.Status(ctx)
				if s.OnStatus != nil && ctx.Err() == nil {
					s.OnStatus(st, err)
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return nil
}

// Stop implements app.Service.
func (s *StatusService) Stop(ctx context.Context) error {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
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

// Package app is the daemon's service contract (C6, PLAN.md §15.3 Phase 3):
// long-running parts of the daemon (spool ingester, calendar poller, sleep
// detector, backup scheduler, update checker, plugin status checker,
// backfill, git scanner) implement [Service] and are started and stopped by
// a [Registry]. The composition root (cmd/daemon.go) is wired in Phase 3.
package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// Service is a long-running daemon component.
type Service interface {
	// Name is unique within a registry ("spool-ingester", "calendar-poller", …).
	Name() string
	// Start starts the service and returns once it is running; background
	// work must stop when ctx is cancelled or Stop is called.
	Start(ctx context.Context) error
	// Stop stops the service and waits for it, within ctx's deadline.
	Stop(ctx context.Context) error
}

// Registry starts services in registration order and stops them in reverse.
type Registry struct {
	mu       sync.Mutex
	services []Service
	started  []Service
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Add registers s. Names must be unique. Services cannot be added while running.
func (r *Registry) Add(s Service) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.started) > 0 {
		return fmt.Errorf("app: cannot add %q while services are running", s.Name())
	}
	for _, x := range r.services {
		if x.Name() == s.Name() {
			return fmt.Errorf("app: service %q registered twice", s.Name())
		}
	}
	r.services = append(r.services, s)
	return nil
}

// Services returns the registered services in order.
func (r *Registry) Services() []Service {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.services)
}

// StartAll starts every service in order. If one fails, the services
// already started are stopped in reverse order and the error is returned.
func (r *Registry) StartAll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.started) > 0 {
		return errors.New("app: services already started")
	}
	for _, s := range r.services {
		if err := s.Start(ctx); err != nil {
			stopErr := r.stopLocked(ctx)
			return errors.Join(fmt.Errorf("app: start %s: %w", s.Name(), err), stopErr)
		}
		r.started = append(r.started, s)
	}
	return nil
}

// StopAll stops the started services in reverse order. Every service gets
// a Stop call even if an earlier one fails; the errors are joined.
func (r *Registry) StopAll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopLocked(ctx)
}

func (r *Registry) stopLocked(ctx context.Context) error {
	var errs []error
	for i := len(r.started) - 1; i >= 0; i-- {
		if err := r.started[i].Stop(ctx); err != nil {
			errs = append(errs, fmt.Errorf("app: stop %s: %w", r.started[i].Name(), err))
		}
	}
	r.started = nil
	return errors.Join(errs...)
}

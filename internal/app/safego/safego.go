// Package safego keeps one poison input from crash-looping the daemon. A
// background service runs each iteration of its loop (one spool pass, one
// calendar sync, one repository scan, …) through [Do]; a panic in it is
// recovered, logged without its value and counted, and the loop goes on
// with the next iteration. Input-driven services also learn which input
// panicked (the returned *[PanicError]) and skip or quarantine it so the
// next iteration does not hit it again.
//
// The panic value is never logged or returned as text: it may hold a
// prompt, a calendar URL or a token. Only its Go type, the message of a
// runtime error (an index out of range, a nil dereference: no user data)
// and the stack frames (function, file and line) are kept. The failure
// counts are served by GET /control/diagnostics and shown by `tally
// doctor` (check "background_panics").
package safego

import (
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// maxFrames bounds the stack kept for a recovered panic.
const maxFrames = 32

// PanicError is a recovered panic, with no trace of its value.
type PanicError struct {
	// Service names the loop that panicked ("spool-ingester", …).
	Service string
	// Type is the panic value's Go type ("runtime.boundsError", "string").
	Type string
	// Runtime is the message of a runtime.Error ("index out of range [3]
	// with length 2"), which carries no user data; empty otherwise.
	Runtime string
	// Frames are the panicking goroutine's frames, innermost first, as
	// "function file:line".
	Frames []string
}

// Error names the service and the panic's type, never its value.
func (e *PanicError) Error() string {
	if e.Runtime != "" {
		return fmt.Sprintf("%s: recovered panic: %s", e.Service, e.Runtime)
	}
	return fmt.Sprintf("%s: recovered panic of type %s", e.Service, e.Type)
}

// IsPanic reports whether err is or wraps a *[PanicError].
func IsPanic(err error) bool {
	var p *PanicError
	return errors.As(err, &p)
}

// Stat counts the panics recovered in one service since the daemon started.
type Stat struct {
	Service  string    `json:"service"`
	Panics   int       `json:"panics"`
	Last     time.Time `json:"last"`
	LastType string    `json:"last_type"`
}

var (
	mu    sync.Mutex
	stats = map[string]*Stat{}
)

// Stats returns the per-service panic counts, sorted by service.
func Stats() []Stat {
	mu.Lock()
	defer mu.Unlock()
	out := make([]Stat, 0, len(stats))
	for _, s := range stats {
		out = append(out, *s)
	}
	slices.SortFunc(out, func(a, b Stat) int { return strings.Compare(a.Service, b.Service) })
	return out
}

// Reset clears the counts (tests).
func Reset() {
	mu.Lock()
	stats = map[string]*Stat{}
	mu.Unlock()
}

// Do runs fn and returns nil, or the *[PanicError] of a panic in fn after
// logging it (redacted) to log (slog.Default() when nil) and counting it.
func Do(log *slog.Logger, service string, fn func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = recovered(log, service, r)
		}
	}()
	fn()
	return nil
}

// DoErr is [Do] for a function that returns an error: fn's error, or the
// *[PanicError] of a panic in it.
func DoErr(log *slog.Logger, service string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = recovered(log, service, r)
		}
	}()
	return fn()
}

// Go runs fn in a new goroutine under [Do]: a panic ends the goroutine
// (logged and counted) instead of the process. Loops should still wrap
// each iteration in [Do], so that they keep running.
func Go(log *slog.Logger, service string, fn func()) {
	go func() { _ = Do(log, service, fn) }()
}

// Recovered builds, logs and counts the *[PanicError] for r, a value
// returned by recover() in the caller's own deferred function.
func Recovered(log *slog.Logger, service string, r any) *PanicError {
	return recovered(log, service, r)
}

func recovered(log *slog.Logger, service string, r any) *PanicError {
	pe := &PanicError{Service: service, Type: fmt.Sprintf("%T", r), Frames: frames()}
	if re, ok := r.(runtime.Error); ok {
		pe.Runtime = re.Error()
	}
	mu.Lock()
	s := stats[service]
	if s == nil {
		s = &Stat{Service: service}
		stats[service] = s
	}
	s.Panics++
	s.Last = time.Now().UTC()
	s.LastType = pe.Type
	mu.Unlock()
	if log == nil {
		log = slog.Default()
	}
	log.Error("recovered panic in background service; continuing",
		"service", service, "panic_type", pe.Type, "runtime_error", pe.Runtime, "frames", strings.Join(pe.Frames, " <- "))
	return pe
}

// own reports whether fn is one of this package's recovering wrappers.
func own(fn string) bool {
	for _, name := range []string{"Do", "DoErr", "Go", "Recovered", "recovered", "frames"} {
		full := "github.com/thegoldenmule/tally/internal/app/safego." + name
		if fn == full || strings.HasPrefix(fn, full+".") {
			return true
		}
	}
	return false
}

// frames returns the stack of the panicking goroutine below the runtime's
// panic machinery and this package.
func frames() []string {
	pcs := make([]uintptr, 64)
	n := runtime.Callers(3, pcs)
	fs := runtime.CallersFrames(pcs[:n])
	var out []string
	for {
		f, more := fs.Next()
		if !strings.HasPrefix(f.Function, "runtime.") && !own(f.Function) {
			out = append(out, fmt.Sprintf("%s %s:%d", f.Function, f.File, f.Line))
		}
		if !more || len(out) >= maxFrames {
			return out
		}
	}
}

package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"tally/internal/events"
	"tally/internal/runtime"
)

// Restart strategies (PLAN.md §12.3 step 3).
//
// Supervised (macOS launchd, Linux systemd): after [Updater.Apply] the
// daemon shuts down and exits with [ExitRestart]; the service manager starts
// the new binary. Every start calls [Startup] first, which counts attempts
// and rolls back once [MaxAttempts] starts went by without update-ok.
//
// Unsupervised (Windows Run key, lazily spawned daemons): after Apply the
// old daemon shuts its services down and calls [Takeover], which releases
// the lock, starts the new binary with `daemon --takeover <oldpid>`, and
// waits for update-ok; on failure it kills the new process and rolls back.
const (
	// ExitRestart is the exit code that asks the service manager to start
	// the daemon again (EX_TEMPFAIL). The launchd plist and systemd unit
	// restart on any exit except 0 (PLAN.md §10.3).
	ExitRestart = 75
	// MaxAttempts is how many starts a new binary gets without update-ok
	// before the next start rolls back.
	MaxAttempts = 3
	// HealthyAfter is how long a new binary must run healthily before it
	// writes update-ok.
	HealthyAfter = 30 * time.Second
	// TakeoverTimeout is how long [Takeover] waits for update-ok.
	TakeoverTimeout = 90 * time.Second
)

// Decision is what the daemon does after [Startup].
type Decision int

// Decision values.
const (
	// Run: continue starting.
	Run Decision = iota
	// Restart: Startup rolled back; exit with [ExitRestart] so that the
	// restored binary starts (or, unsupervised, just exit: the next hook
	// spawns it).
	Restart
)

// StartupOptions configures [Startup].
type StartupOptions struct {
	Paths          runtime.Paths
	CurrentVersion string
	// MaxAttempts defaults to [MaxAttempts].
	MaxAttempts int
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// StartupResult is the outcome of [Startup].
type StartupResult struct {
	Decision Decision
	State    State
	// Updated is set on the first start of a new binary: the caller appends
	// it as system.updated once the store is open (PLAN.md §12.3 step 3).
	Updated *events.SystemUpdatedV1
	// Rollback is set when Startup rolled back.
	Rollback *RollbackResult
}

// Startup is the update step of the daemon start sequence. Call it after
// taking the lock and before opening, backing up or migrating the database
// (PLAN.md §15.3 Phase 3 step 3), in every role: supervised starts and
// `daemon --takeover` children alike.
//
//   - No switch pending, or this binary is not the switch's target: Run.
//   - A rollback was requested ([RequestRollback]): roll back, Restart.
//   - A switch is pending and already had [MaxAttempts] starts without
//     update-ok: roll back, Restart.
//   - Otherwise: count this start and Run; the first start also returns
//     Updated.
//
// If the rollback itself fails, Startup returns the error with Decision Run:
// the daemon should log it and keep running the binary it has.
func Startup(ctx context.Context, o StartupOptions) (StartupResult, error) {
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = MaxAttempts
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	st, err := ReadState(o.Paths.UpdateState)
	if err != nil {
		return StartupResult{State: st}, err
	}
	res := StartupResult{State: st}
	rollback := func() (StartupResult, error) {
		rr, err := Rollback(ctx, RollbackOptions{Paths: o.Paths, Now: o.Now})
		if err != nil {
			return res, fmt.Errorf("update: rollback at startup: %w", err)
		}
		res.Decision, res.Rollback = Restart, &rr
		res.State, err = ReadState(o.Paths.UpdateState)
		return res, err
	}
	switch {
	case st.RollbackRequested && !st.RolledBack:
		return rollback()
	case st.RollbackRequested:
		st.RollbackRequested = false
		res.State = st
		return res, WriteState(o.Paths.UpdateState, st)
	case !st.Pending() || !sameVersion(st.To, o.CurrentVersion):
		return res, nil
	case st.Attempts >= o.MaxAttempts:
		return rollback()
	}
	st.Attempts++
	if err := WriteState(o.Paths.UpdateState, st); err != nil {
		return res, err
	}
	res.State = st
	if st.Attempts == 1 {
		res.Updated = &events.SystemUpdatedV1{From: st.From, To: st.To}
	}
	return res, nil
}

// WatchHealth writes update-ok once the binary has run for after (use
// [HealthyAfter]) and healthy, if given, returns nil. It returns whether it
// marked anything; it returns early with ctx's error when the daemon stops
// first. It does nothing when no switch to version is pending.
func WatchHealth(ctx context.Context, statePath, version string, after time.Duration, healthy func(context.Context) error) (bool, error) {
	st, err := ReadState(statePath)
	if err != nil || !st.Pending() || !sameVersion(st.To, version) {
		return false, err
	}
	t := time.NewTimer(after)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-t.C:
	}
	if healthy != nil {
		if err := healthy(ctx); err != nil {
			return false, fmt.Errorf("update: not healthy, update-ok not written: %w", err)
		}
	}
	return MarkOK(statePath, version, time.Now())
}

// ErrTakeoverFailed is returned by [Takeover] when the new binary did not
// write update-ok in time; the update has been rolled back.
var ErrTakeoverFailed = errors.New("update: takeover failed")

// TakeoverOptions configures [Takeover].
type TakeoverOptions struct {
	Paths runtime.Paths
	// ReleaseLock releases daemon.lock (required). The old daemon must have
	// stopped its services and closed the database before calling Takeover.
	ReleaseLock func() error
	// Spawn starts the new binary and returns its pid; default
	// runtime.SpawnDetached.
	Spawn func(runtime.SpawnOptions) (int, error)
	// Env is the new process's environment; default
	// runtime.ChildEnv(os.Environ()).
	Env []string
	// Timeout defaults to [TakeoverTimeout]; Poll (state file polling) to 250 ms.
	Timeout, Poll time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Takeover is the unsupervised restart (PLAN.md §12.3 step 3): it releases
// the lock, spawns `<data>/bin/tally daemon --data-dir <data> --takeover
// <pid>` and waits up to Timeout for update-ok. It returns nil on success;
// the old process should then exit 0. If the new process exits or the
// timeout passes without update-ok, it kills the new process, rolls back
// ([Rollback]) and returns an error wrapping [ErrTakeoverFailed] (joined
// with any rollback error). The old process may then take the lock again
// and keep running: the binary on disk is its own again.
func Takeover(ctx context.Context, o TakeoverOptions) error {
	if o.ReleaseLock == nil {
		return errors.New("update: Takeover needs ReleaseLock")
	}
	if o.Spawn == nil {
		o.Spawn = runtime.SpawnDetached
	}
	if o.Env == nil {
		o.Env = runtime.ChildEnv(os.Environ())
	}
	if o.Timeout <= 0 {
		o.Timeout = TakeoverTimeout
	}
	if o.Poll <= 0 {
		o.Poll = 250 * time.Millisecond
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	st, err := ReadState(o.Paths.UpdateState)
	if err != nil {
		return err
	}
	if !st.Pending() {
		return errors.New("update: Takeover without a pending update")
	}
	if err := o.ReleaseLock(); err != nil {
		return fmt.Errorf("update: release lock: %w", err)
	}
	pid, err := o.Spawn(runtime.SpawnOptions{
		Exe:  o.Paths.Bin,
		Args: []string{"daemon", "--data-dir", o.Paths.DataDir, "--takeover", strconv.Itoa(os.Getpid())},
		Dir:  o.Paths.DataDir,
		Env:  o.Env,
	})
	if err != nil {
		return rollbackAfter(ctx, o, nil, nil, fmt.Errorf("spawn %s: %w", o.Paths.Bin, err))
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return rollbackAfter(ctx, o, nil, nil, fmt.Errorf("find new process %d: %w", pid, err))
	}
	// Wait only works for our own child. If it fails (the spawner reaped
	// it), Takeover falls back to polling until the timeout.
	waited := make(chan struct{})
	var waitOK bool
	go func() {
		_, err := proc.Wait()
		waitOK = err == nil
		close(waited)
	}()
	exited := waited // set to nil once Wait has failed

	deadline := time.NewTimer(o.Timeout)
	defer deadline.Stop()
	tick := time.NewTicker(o.Poll)
	defer tick.Stop()
	ok := func() bool {
		s, err := ReadState(o.Paths.UpdateState)
		return err == nil && s.UpdateOK
	}
	for {
		select {
		case <-ctx.Done():
			return rollbackAfter(ctx, o, proc, waited, ctx.Err())
		case <-exited:
			if !waitOK {
				exited = nil
				continue
			}
			if ok() {
				return nil
			}
			return rollbackAfter(ctx, o, nil, nil, fmt.Errorf("new process %d exited before update-ok", pid))
		case <-deadline.C:
			if ok() {
				return nil
			}
			return rollbackAfter(ctx, o, proc, waited, fmt.Errorf("no update-ok from process %d within %s", pid, o.Timeout))
		case <-tick.C:
			if ok() {
				return nil
			}
		}
	}
}

// rollbackAfter kills proc (if any), waits for it to be gone (waited closes
// when its Wait returns), rolls back and returns the takeover error.
func rollbackAfter(ctx context.Context, o TakeoverOptions, proc *os.Process, waited <-chan struct{}, cause error) error {
	if proc != nil {
		_ = proc.Kill()
		// The killed process must be gone before its binary and database
		// are swapped (Windows keeps them locked until it exits).
		select {
		case <-waited:
		case <-time.After(10 * time.Second):
		}
	}
	_, rerr := Rollback(context.WithoutCancel(ctx), RollbackOptions{Paths: o.Paths, Now: o.Now})
	return errors.Join(fmt.Errorf("%w: %w", ErrTakeoverFailed, cause), rerr)
}

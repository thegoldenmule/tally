package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// Restart strategies (PLAN.md §12.3 step 3).
//
// Supervised (macOS launchd, Linux systemd; [Supervised] reports it from
// $TALLY_SUPERVISOR): after [Updater.Apply] the daemon shuts down and exits
// with [ExitRestart]; the service manager starts the new binary. Every start
// calls [Startup] first, which counts attempts and rolls back once
// [MaxAttempts] starts went by without update-ok.
//
// Unsupervised (Windows Run key, lazily spawned daemons): after Apply the
// old daemon shuts its services down and calls [Takeover], which releases
// the lock, starts the new binary with `daemon --takeover <oldpid>`, and
// waits for update-ok; on failure it kills the new process, takes the lock
// back and rolls back.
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
	// Restart: do not run; exit with [ExitRestart]. Either a rollback
	// finished (the restored binary should start), or a rollback is in
	// progress and could not finish (the error says why; the next start
	// resumes it). Unsupervised, just exit: the next hook spawns the daemon.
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
	// Rollback is set when Startup ran (or resumed) a rollback.
	Rollback *RollbackResult
}

// Startup is the update step of the daemon start sequence. Call it after
// taking the lock and before [CheckSchema] and opening the store (PLAN.md
// §15.3 Phase 3 step 3), in every role: supervised starts and
// `daemon --takeover` children alike.
//
//   - A staged state (Apply was interrupted) is kept if this binary is its
//     target and dropped otherwise.
//   - A rollback in progress is resumed, whatever version runs. It never
//     returns Run while one is unfinished: Restart, with the error if it
//     could not finish.
//   - A rollback was requested ([RequestRollback]), or a switch is pending
//     and already had [MaxAttempts] starts without update-ok: roll back and
//     Restart. If the rollback cannot even start (no bin/tally.prev, or the
//     database is too new for a binary-only rollback), nothing was touched:
//     Run with the error, and the request is cleared.
//   - A pending switch to this binary: count this start and Run; the first
//     start also returns Updated.
//   - Otherwise Run.
func Startup(ctx context.Context, o StartupOptions) (StartupResult, error) {
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = MaxAttempts
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	p := o.Paths
	st, err := ReadState(p.UpdateState)
	if err != nil {
		return StartupResult{State: st}, err
	}
	res := StartupResult{State: st}

	if st.Staged {
		if sameVersion(st.To, o.CurrentVersion) {
			st.Staged = false // the rename happened before the interruption
		} else {
			st = State{SkipVersions: st.SkipVersions} // it did not: forget it
		}
		if err := WriteState(p.UpdateState, st); err != nil {
			return res, err
		}
		res.State = st
	}

	// manual: a user's request (RollbackManual); otherwise a failed health
	// check forced the rollback and the version is skipped.
	rollback := func(clearRequest, manual bool) (StartupResult, error) {
		rr, err := Rollback(ctx, RollbackOptions{Paths: p, Now: o.Now, Manual: manual})
		res.Rollback = &rr
		cur, rerr := ReadState(p.UpdateState)
		if rerr != nil {
			return res, errors.Join(err, rerr)
		}
		res.State = cur
		switch {
		case err == nil && cur.Rollback != nil && cur.Rollback.DBOnly:
			res.Decision = Run
		case err == nil, cur.RollbackInProgress():
			res.Decision = Restart
		default: // could not start: nothing touched
			res.Decision = Run
			if clearRequest && cur.RollbackRequested {
				cur.RollbackRequested, cur.RollbackManual = false, false
				res.State = cur
				err = errors.Join(err, WriteState(p.UpdateState, cur))
			}
		}
		if err != nil {
			err = fmt.Errorf("update: rollback at startup: %w", err)
		}
		return res, err
	}

	switch {
	case st.RollbackInProgress(): // resumed as planned, whatever the options
		return rollback(false, false)
	case st.RollbackRequested:
		return rollback(true, st.RollbackManual)
	case !st.Pending() || !sameVersion(st.To, o.CurrentVersion):
		return res, nil
	case st.Attempts >= o.MaxAttempts:
		return rollback(false, false)
	}
	st.Attempts++
	if err := WriteState(p.UpdateState, st); err != nil {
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

// ErrTakeoverFailed matches every [*TakeoverError].
var ErrTakeoverFailed = errors.New("update: takeover failed")

// TakeoverError reports a failed [Takeover].
type TakeoverError struct {
	Cause error
	// Relocked: Takeover holds daemon.lock again (through ReacquireLock).
	// The old daemon may restart its services and keep running.
	Relocked bool
	// RolledBack: the rollback finished; bin/tally is the old binary again.
	RolledBack bool
	// Deferred: the rollback could not run now and was requested for the
	// next start instead ([RequestRollback]).
	Deferred bool
}

// Error describes the cause and what became of the rollback.
func (e *TakeoverError) Error() string {
	s := "update: takeover failed: " + e.Cause.Error()
	switch {
	case e.RolledBack:
		s += " (rolled back)"
	case e.Deferred:
		s += " (rollback deferred to the next start)"
	}
	return s
}

// Unwrap returns the cause.
func (e *TakeoverError) Unwrap() []error { return []error{ErrTakeoverFailed, e.Cause} }

// TakeoverOptions configures [Takeover].
type TakeoverOptions struct {
	Paths runtime.Paths
	// ReleaseLock releases daemon.lock (required). The old daemon must have
	// stopped its services and closed the database before calling Takeover.
	ReleaseLock func() error
	// ReacquireLock tries once to take daemon.lock back (required); false
	// means someone else holds it. Takeover retries it for LockTimeout
	// before touching the database.
	ReacquireLock func() (bool, error)
	// Spawn starts the new binary and returns its pid; default
	// runtime.SpawnDetached. Takeover waits on the child as its parent; if
	// the spawner reaps it instead, Takeover only kills the pid while
	// runtime.ProcessIdentity proves it is still the same process, and
	// otherwise defers the rollback.
	Spawn func(runtime.SpawnOptions) (int, error)
	// Env is the new process's environment; default
	// runtime.DaemonEnv(os.Environ()) (a daemon keeps CLAUDE_CONFIG_DIR).
	Env []string
	// DaemonFlags are the running daemon's own flags, passed on to the new
	// process so it comes back the way it was started (--port, --dev,
	// --vite-port, …); default [DaemonFlags](os.Args). --data-dir and
	// --takeover are always set by Takeover itself. The spawn of a
	// restored older binary after a rollback gets none of them.
	DaemonFlags []string
	// LockHolder reports the version of the daemon that holds daemon.lock
	// when a failed takeover cannot take the lock back, and an error when
	// none answers healthily. Default: GET /control/health of the daemon
	// daemon.json names (runtime/client).
	LockHolder func(ctx context.Context) (version string, err error)
	// Timeout defaults to [TakeoverTimeout]; Poll (state file polling) to
	// 250 ms; LockTimeout to 10 s; KillWait (how long a killed child may
	// take to exit) to 10 s.
	Timeout, Poll, LockTimeout, KillWait time.Duration
	// Now is the clock (default time.Now).
	Now func() time.Time

	deadline time.Time // Timeout after the spawn, on the real clock
}

func (o *TakeoverOptions) defaults() error {
	if o.ReleaseLock == nil || o.ReacquireLock == nil {
		return errors.New("update: Takeover needs ReleaseLock and ReacquireLock")
	}
	if o.Spawn == nil {
		o.Spawn = runtime.SpawnDetached
	}
	if o.Env == nil {
		o.Env = runtime.DaemonEnv(os.Environ())
	}
	if o.DaemonFlags == nil {
		o.DaemonFlags = DaemonFlags(os.Args)
	}
	if o.LockHolder == nil {
		o.LockHolder = func(ctx context.Context) (string, error) {
			c, err := client.Connect(o.Paths)
			if err != nil {
				return "", err
			}
			h, err := c.Health(ctx)
			return h.Version, err
		}
	}
	if o.Timeout <= 0 {
		o.Timeout = TakeoverTimeout
	}
	if o.Poll <= 0 {
		o.Poll = 250 * time.Millisecond
	}
	if o.LockTimeout <= 0 {
		o.LockTimeout = 10 * time.Second
	}
	if o.KillWait <= 0 {
		o.KillWait = 10 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return nil
}

// Takeover is the unsupervised restart (PLAN.md §12.3 step 3). The caller
// holds daemon.lock and has stopped its services and closed the database.
//
// With a pending switch it releases the lock, spawns `<data>/bin/tally
// daemon --data-dir <data> --takeover <pid>` (plus DaemonFlags) and waits
// up to Timeout for update-ok. It returns nil on success; the old process
// should then exit 0. If the new process exits or the timeout passes
// without update-ok, it kills the new process, waits until it is gone,
// takes the lock back (ReacquireLock, retried for LockTimeout) and rolls
// back. If the lock is held by someone else (typically a SessionStart hook
// lazily spawned bin/tally in the moment the lock was free, and the child
// exited "already running"), it waits until Timeout for that daemon:
// healthy and running the new version means the update took after all, so
// Takeover returns nil. Otherwise, or if the child cannot be proven gone,
// it requests the rollback for the next start instead of touching the
// database. Failures return a [*TakeoverError]. If ctx ends first, Takeover returns
// ctx's error and leaves the new process running: a cancelled wait is not a
// failed update (the attempts counter still guards it).
//
// With a rollback requested ([Service.Rollback]) it rolls back in place,
// still holding the lock, then releases it, spawns the restored binary and
// returns nil.
func Takeover(ctx context.Context, o TakeoverOptions) error {
	if err := o.defaults(); err != nil {
		return err
	}
	st, err := ReadState(o.Paths.UpdateState)
	if err != nil {
		return err
	}
	if st.RollbackRequested || st.RollbackInProgress() {
		if _, err := Rollback(ctx, RollbackOptions{Paths: o.Paths, Now: o.Now, Manual: st.RollbackManual}); err != nil {
			return &TakeoverError{Cause: err, Relocked: true}
		}
		if err := o.ReleaseLock(); err != nil {
			return fmt.Errorf("update: release lock: %w", err)
		}
		// The restored binary is older: it may not know this daemon's
		// flags, so it starts with --data-dir only.
		if _, err := o.spawnWith(nil); err != nil {
			return &TakeoverError{Cause: err, RolledBack: true}
		}
		return nil
	}
	if !st.Pending() {
		return errors.New("update: Takeover without a pending update or rollback request")
	}
	if err := o.ReleaseLock(); err != nil {
		return fmt.Errorf("update: release lock: %w", err)
	}
	o.deadline = time.Now().Add(o.Timeout) // wall clock: o.Now may be fake
	pid, err := o.spawn()
	if err != nil {
		return o.fail(ctx, nil, fmt.Errorf("spawn %s: %w", o.Paths.Bin, err))
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		// Only Windows fails here, and only when the process is gone.
		return o.fail(ctx, nil, fmt.Errorf("new process %d is gone: %w", pid, err))
	}
	c := watchChild(pid, proc)
	exited := (<-chan struct{})(c.waited)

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
			if ok() {
				return nil
			}
			return ctx.Err()
		case <-exited:
			if !c.waitOK {
				exited = nil // Wait is not ours to use; poll until the deadline
				continue
			}
			if ok() {
				return nil
			}
			return o.fail(ctx, nil, fmt.Errorf("new process %d exited before update-ok", pid))
		case <-deadline.C:
			if ok() {
				return nil
			}
			return o.fail(ctx, c, fmt.Errorf("no update-ok from process %d within %s", pid, o.Timeout))
		case <-tick.C:
			if ok() {
				return nil
			}
		}
	}
}

// child is the process Takeover spawned. Killing it by pid is only safe
// while the pid provably still names it: while it is our unreaped child
// (the Wait goroutine has not returned), or, when Wait is not available
// (the spawner reaped it), while runtime.ProcessIdentity still returns the
// identity recorded right after the spawn (WP D's start-time proof).
type child struct {
	pid    int
	proc   *os.Process
	ident  string // "" when the OS cannot tell
	waited chan struct{}
	waitOK bool // valid once waited is closed
}

func watchChild(pid int, proc *os.Process) *child {
	c := &child{pid: pid, proc: proc, waited: make(chan struct{})}
	if id, err := runtime.ProcessIdentity(pid); err == nil {
		c.ident = id
	}
	go func() {
		_, err := proc.Wait()
		c.waitOK = err == nil
		close(c.waited)
	}()
	return c
}

// stop kills the child if it still runs and waits up to d until it is gone.
func (c *child) stop(d time.Duration) error {
	select {
	case <-c.waited:
	default:
		_ = c.proc.Kill() // still our unreaped child: the pid is its own
		if !waitGone(c.waited, d) {
			return errors.New("the killed process did not exit")
		}
	}
	if c.waitOK {
		return nil
	}
	return c.stopByIdentity(d)
}

// stopByIdentity is stop for a child we cannot wait on.
func (c *child) stopByIdentity(d time.Duration) error {
	if c.ident == "" {
		return errors.New("the new process cannot be identified safely, so it was not killed")
	}
	same := func() bool {
		if !runtime.ProcessAlive(c.pid) {
			return false
		}
		id, err := runtime.ProcessIdentity(c.pid)
		return err == nil && id == c.ident
	}
	if !same() {
		return nil // gone, or the pid now names another process
	}
	_ = c.proc.Kill()
	deadline := time.Now().Add(d)
	for same() {
		if time.Now().After(deadline) {
			return errors.New("the killed process did not exit")
		}
		time.Sleep(25 * time.Millisecond)
	}
	return nil
}

func (o *TakeoverOptions) spawn() (int, error) { return o.spawnWith(o.DaemonFlags) }

func (o *TakeoverOptions) spawnWith(flags []string) (int, error) {
	args := []string{"daemon", "--data-dir", o.Paths.DataDir, "--takeover", strconv.Itoa(os.Getpid())}
	return o.Spawn(runtime.SpawnOptions{
		Exe:  o.Paths.Bin,
		Args: append(args, flags...),
		Dir:  o.Paths.DataDir,
		Env:  o.Env,
	})
}

// DaemonFlags returns the flags of a `tally daemon` command line (args is
// os.Args) without --data-dir and --takeover, which [Takeover] sets itself:
// everything after the "daemon" subcommand, in order. A command line that
// is not `tally daemon …` (a test binary) has none.
//
// The new binary of an update parses the old binary's flags, so `tally
// daemon` flags must stay append-only: never remove, rename or change the
// meaning of one (hide it instead). The reverse direction is not needed:
// the restored older binary after a rollback gets none of these flags.
func DaemonFlags(args []string) []string {
	if len(args) < 2 || args[1] != "daemon" {
		return []string{}
	}
	out := []string{}
	for i := 2; i < len(args); i++ {
		a := args[i]
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if strings.HasPrefix(a, "-") && (name == "data-dir" || name == "takeover") {
			if !hasValue {
				i++ // the value is the next argument
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

// holderTookOver waits until the deadline for the daemon that holds
// daemon.lock to answer healthily, and reports whether it runs version.
// A healthy holder on another version is a definite no. When ctx ends first
// it returns ctx's error.
func (o *TakeoverOptions) holderTookOver(ctx context.Context, version string) (bool, error) {
	deadline := time.NewTimer(time.Until(o.deadline))
	defer deadline.Stop()
	tick := time.NewTicker(o.Poll)
	defer tick.Stop()
	var last error
	for {
		if s, err := ReadState(o.Paths.UpdateState); err == nil && s.UpdateOK {
			return true, nil // it even wrote update-ok already
		}
		hctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		v, err := o.LockHolder(hctx)
		cancel()
		switch {
		case err == nil && sameVersion(v, version):
			return true, nil
		case err == nil:
			return false, fmt.Errorf("the daemon holding daemon.lock runs %s, not %s", v, version)
		}
		last = err
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			return false, fmt.Errorf("no healthy daemon holds daemon.lock: %w", last)
		case <-tick.C:
		}
	}
}

// fail ends a failed takeover: stop the child (if it may still run), take
// the lock back and roll back, or defer the rollback when the child cannot
// be proven gone or the lock is held by someone else.
func (o *TakeoverOptions) fail(ctx context.Context, c *child, cause error) error {
	waitCtx := ctx // waiting for a lock holder may be cancelled; the rollback may not
	ctx = context.WithoutCancel(ctx)
	deferRollback := func(why error) error {
		err := requestRollback(o.Paths.UpdateState, false) // forced: skip the version
		return &TakeoverError{Cause: errors.Join(cause, why, err), Deferred: err == nil}
	}
	if c != nil {
		if err := c.stop(o.KillWait); err != nil {
			return deferRollback(err)
		}
	}
	ok, err := retryLock(o.ReacquireLock, o.LockTimeout, 100*time.Millisecond)
	if err != nil || !ok {
		why := errors.Join(errors.New("daemon.lock is held by another process"), err)
		if err == nil {
			// Someone else took the lock while it was free. If that is the
			// new binary and it is healthy, the update took: rolling back
			// at its next start would undo a working update.
			st, serr := ReadState(o.Paths.UpdateState)
			if serr != nil {
				return deferRollback(errors.Join(why, serr))
			}
			took, herr := o.holderTookOver(waitCtx, st.To)
			if took {
				return nil
			}
			if cerr := waitCtx.Err(); cerr != nil {
				// A cancelled wait is not a failed update: request nothing
				// (the holder's attempts counter still guards it).
				return cerr
			}
			why = errors.Join(why, herr)
		}
		return deferRollback(why)
	}
	if _, err := Rollback(ctx, RollbackOptions{Paths: o.Paths, Now: o.Now}); err != nil {
		return &TakeoverError{Cause: errors.Join(cause, err), Relocked: true}
	}
	return &TakeoverError{Cause: cause, Relocked: true, RolledBack: true}
}

// waitGone waits for the Wait goroutine to report the exit.
func waitGone(waited <-chan struct{}, d time.Duration) bool {
	select {
	case <-waited:
		return true
	case <-time.After(d):
		return false
	}
}

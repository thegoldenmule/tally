package update

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
)

func TestDaemonFlags(t *testing.T) {
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"tally", "daemon"}, []string{}},
		{[]string{"tally", "daemon", "--port", "4100", "--dev", "--vite-port=5174"}, []string{"--port", "4100", "--dev", "--vite-port=5174"}},
		{[]string{"tally", "daemon", "--data-dir", "/d", "--port=0", "--takeover", "12", "--dev=false"}, []string{"--port=0", "--dev=false"}},
		{[]string{"tally", "daemon", "--data-dir=/d", "--takeover=12", "--port", "1"}, []string{"--port", "1"}},
		{[]string{"tally.test", "-test.run=X"}, []string{}},
		{[]string{"tally"}, []string{}},
	} {
		if got := DaemonFlags(c.args); !slices.Equal(got, c.want) {
			t.Errorf("DaemonFlags(%q) = %q, want %q", c.args, got, c.want)
		}
	}
}

// The takeover child comes back the way the old daemon was started.
func TestTakeoverPassesDaemonFlags(t *testing.T) {
	t.Parallel()
	p := installRelease(t)
	var args []string
	o := takeoverOpts(t, p, "ok", func() (bool, error) { return true, nil })
	o.DaemonFlags = []string{"--port", "4100", "--dev"}
	spawn := o.Spawn
	o.Spawn = func(so runtime.SpawnOptions) (int, error) {
		args = so.Args
		so.Args = so.Args[:5] // the stub does not know --port / --dev
		return spawn(so)
	}
	if err := Takeover(context.Background(), o); err != nil {
		t.Fatalf("%v\n%s", err, stubLog(t, p))
	}
	want := []string{"daemon", "--data-dir", p.DataDir, "--takeover", strconv.Itoa(os.Getpid()), "--port", "4100", "--dev"}
	if !slices.Equal(args, want) {
		t.Fatalf("args %q, want %q", args, want)
	}
}

// The race of defect V1-9: between the old daemon releasing daemon.lock and
// the takeover child taking it, a SessionStart hook lazily spawns
// bin/tally (the new binary). The child exits "already running" and the
// old daemon cannot take the lock back. If the daemon holding the lock is
// healthy and runs the new version, the update took: no rollback request.
func TestTakeoverLostLockRace(t *testing.T) {
	t.Parallel()
	errNotYet := errors.New("connection refused")
	cases := []struct {
		name string
		// holder answers the n-th LockHolder call (from 1).
		holder   func(p runtime.Paths, n int) (string, error)
		timeout  time.Duration
		tookOver bool
	}{
		{"healthy new daemon", func(_ runtime.Paths, n int) (string, error) {
			if n < 3 {
				return "", errNotYet // still opening the store
			}
			return "v1.1.0", nil
		}, 30 * time.Second, true},
		{"new daemon already wrote update-ok", func(p runtime.Paths, n int) (string, error) {
			if n == 2 {
				if _, err := MarkOK(p.UpdateState, "1.1.0", time.Now()); err != nil {
					return "", err
				}
			}
			return "", errNotYet
		}, 30 * time.Second, true},
		{"old version holds the lock", func(runtime.Paths, int) (string, error) { return "1.0.0", nil }, 30 * time.Second, false},
		{"nothing healthy answers", func(runtime.Paths, int) (string, error) { return "", errNotYet }, 2 * time.Second, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := installRelease(t)
			var (
				mu     sync.Mutex
				held   bool // the lock, as the hook-spawned daemon and the old daemon see it
				calls  int
				hooked bool
			)
			o := takeoverOpts(t, p, "ok", func() (bool, error) {
				mu.Lock()
				defer mu.Unlock()
				return !held, nil
			})
			o.Timeout = c.timeout
			spawnReal := o.Spawn
			// The fake spawner: the hook's daemon grabs the free lock first,
			// so the takeover child exits at once (here: bin/tally --version,
			// which exits 0 without touching anything, like "already running").
			o.Spawn = func(so runtime.SpawnOptions) (int, error) {
				mu.Lock()
				held, hooked = true, true
				mu.Unlock()
				so.Args = []string{"--version"}
				return spawnReal(so)
			}
			o.LockHolder = func(context.Context) (string, error) {
				mu.Lock()
				calls++
				n := calls
				mu.Unlock()
				return c.holder(p, n)
			}
			err := Takeover(context.Background(), o)
			if !hooked {
				t.Fatal("spawner not called")
			}
			st := mustState(t, p)
			if v := binVersion(t, p.Bin); v != "1.1.0" {
				t.Fatalf("bin/tally is %s", v)
			}
			if c.tookOver {
				if err != nil || st.RollbackRequested || st.RolledBack {
					t.Fatalf("err %v, state %+v", err, st)
				}
				return
			}
			var te *TakeoverError
			if !errors.As(err, &te) || !te.Deferred || te.Relocked || te.RolledBack {
				t.Fatalf("%#v", err)
			}
			if !st.RollbackRequested || st.RolledBack {
				t.Fatalf("%+v", st)
			}
		})
	}
}

// A takeover cancelled while it waits for the lock holder is not a failed
// update: it returns ctx's error and requests no rollback.
func TestTakeoverLostLockRaceCancelled(t *testing.T) {
	t.Parallel()
	p := installRelease(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := takeoverOpts(t, p, "ok", func() (bool, error) { return false, nil })
	spawnReal := o.Spawn
	o.Spawn = func(so runtime.SpawnOptions) (int, error) {
		so.Args = []string{"--version"} // exits at once, like "already running"
		return spawnReal(so)
	}
	o.LockHolder = func(context.Context) (string, error) {
		cancel() // the daemon shuts down while Takeover waits
		return "", errors.New("connection refused")
	}
	start := time.Now()
	err := Takeover(ctx, o)
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTakeoverFailed) {
		t.Fatalf("got %#v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the wait did not stop on cancel")
	}
	if st := mustState(t, p); st.RollbackRequested || st.RolledBack {
		t.Fatalf("%+v", st)
	}
}

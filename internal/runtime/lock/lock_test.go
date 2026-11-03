package lock

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if p := os.Getenv("TALLY_TEST_LOCK"); p != "" {
		l, err := TryAcquire(p)
		switch {
		case errors.Is(err, ErrHeld):
			os.Stdout.WriteString("held")
		case err != nil:
			os.Stdout.WriteString("error " + err.Error())
		default:
			os.Stdout.WriteString("acquired")
			_ = l.Release()
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func otherProcess(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "TALLY_TEST_LOCK="+path)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func TestSingleInstance(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "daemon.lock")
	if held, err := Held(path); err != nil || held {
		t.Fatalf("held before anyone locked: %v %v", held, err)
	}
	l, err := TryAcquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryAcquire(path); !errors.Is(err, ErrHeld) {
		t.Fatalf("second acquire in-process: %v", err)
	}
	if got := otherProcess(t, path); got != "held" {
		t.Fatalf("other process: %s", got)
	}
	if held, _ := Held(path); !held {
		t.Fatal("Held = false while locked")
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	_ = l.Release()
	if got := otherProcess(t, path); got != "acquired" {
		t.Fatalf("after release: %s", got)
	}
	var nilLock *Lock
	if nilLock.Release() != nil {
		t.Fatal("nil release")
	}
}

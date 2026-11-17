//go:build unix

package codexcli

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Ctrl-C reaches only the terminal's foreground group, which no longer
// includes codex: execRunner must kill codex's group itself and pass the
// signal on to tally.
func TestExecRunnerForwardsInterrupt(t *testing.T) {
	// Stands in for tally's own handler (the daemon's), so the forwarded
	// SIGINT does not end the test binary.
	got := make(chan os.Signal, 4)
	signal.Notify(got, os.Interrupt)
	defer signal.Stop(got)

	pidFile := filepath.Join(t.TempDir(), "pid")
	done := make(chan error, 1)
	go func() {
		_, err := execRunner(context.Background(), os.Environ(), t.TempDir(), "/bin/sh", "-c", `sleep 30 & echo $! > "$0"; wait`, pidFile)
		done <- err
	}()
	var child int
	for deadline := time.Now().Add(5 * time.Second); child == 0; {
		if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
			child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake codex never started its child")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an interrupted codex reported success")
		}
	case <-time.After(waitDelay):
		t.Fatal("execRunner kept running after Ctrl-C")
	}
	// The original signal and the forwarded one.
	for i := 0; i < 2; i++ {
		select {
		case <-got:
		case <-time.After(2 * time.Second):
			t.Fatalf("tally saw %d interrupts; want the forwarded one too", i)
		}
	}
	for deadline := time.Now().Add(2 * time.Second); syscall.Kill(child, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(child, syscall.SIGKILL)
			t.Fatal("codex's child survived Ctrl-C")
		}
	}
}

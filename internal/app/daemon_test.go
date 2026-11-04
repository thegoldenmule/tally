package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/runtime/lock"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunDaemonLifecycle(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	var log []string
	reg := NewRegistry()
	_ = reg.Add(svc{name: "fake", log: &log})
	out := &syncBuf{}
	ready := make(chan runtime.DaemonInfo, 1)
	done := make(chan error, 1)
	go func() {
		done <- RunDaemon(context.Background(), DaemonOptions{
			Paths: p, Version: "v-test", Port: 0, Out: out, Services: reg,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			Ready:  func(i runtime.DaemonInfo) { ready <- i },
		})
	}()
	var info runtime.DaemonInfo
	select {
	case info = <-ready:
	case err := <-done:
		t.Fatalf("daemon exited: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("daemon not ready")
	}
	if info.PID != os.Getpid() || info.Port == 0 || !strings.Contains(out.String(), "listening on http://127.0.0.1:") {
		t.Fatalf("info %+v out %q", info, out.String())
	}

	// A second daemon on the same data dir exits with ErrAlreadyRunning.
	out2 := &syncBuf{}
	err := RunDaemon(context.Background(), DaemonOptions{Paths: p, Out: out2, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if !errors.Is(err, ErrAlreadyRunning) || !strings.Contains(out2.String(), "already running") {
		t.Fatalf("second daemon: %v %q", err, out2.String())
	}

	ctx := context.Background()
	c, err := client.WaitReady(ctx, p, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if h, err := c.Health(ctx); err != nil || h.Version != "v-test" {
		t.Fatalf("health %+v %v", h, err)
	}
	if code, err := c.AuthCode(ctx); err != nil || len(code.Code) != 32 || !strings.HasPrefix(code.Path, "/auth?code=") {
		t.Fatalf("code %+v %v", code, err)
	}
	// An open SSE stream must not hold up shutdown.
	tok, _ := runtime.ReadToken(p)
	req, _ := http.NewRequest("GET", c.BaseURL()+"/api/stream", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream %v %v", resp, err)
	}
	defer resp.Body.Close()

	start := time.Now()
	if err := c.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(ShutdownTimeout + 5*time.Second):
		t.Fatal("daemon did not stop")
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("shutdown took %s (SSE stream held it up?)", d)
	}
	if _, err := os.Stat(p.DaemonJSON); !os.IsNotExist(err) {
		t.Fatal("daemon.json left behind")
	}
	if held, _ := lock.Held(p.DaemonLock); held {
		t.Fatal("lock still held")
	}
	if want := []string{"start fake", "stop fake"}; strings.Join(log, ",") != strings.Join(want, ",") {
		t.Fatalf("services %v", log)
	}
	// The token is stable across restarts.
	tok2, _ := runtime.LoadOrCreateToken(p)
	if tok2 != tok {
		t.Fatal("token changed")
	}
}

func TestRunDaemonServiceFailure(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	var log []string
	reg := NewRegistry()
	_ = reg.Add(svc{name: "bad", log: &log, startErr: errors.New("boom")})
	err := RunDaemon(context.Background(), DaemonOptions{Paths: p, Services: reg, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err %v", err)
	}
	if held, _ := lock.Held(p.DaemonLock); held {
		t.Fatal("lock still held after failed start")
	}
}

func TestRunDaemonCancel(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- RunDaemon(ctx, DaemonOptions{Paths: p, Ready: func(runtime.DaemonInfo) { close(ready) }})
	}()
	<-ready
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The default logger wrote JSON to logs/daemon.log.
	b, _ := os.ReadFile(p.DaemonLog)
	if !strings.Contains(string(b), `"msg":"daemon started"`) {
		t.Fatalf("daemon.log: %s", b)
	}
}

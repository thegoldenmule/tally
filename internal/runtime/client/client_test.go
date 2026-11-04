package client

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/api/server"
	"github.com/thegoldenmule/tally/internal/runtime"
)

func TestClientAgainstServer(t *testing.T) {
	p := runtime.NewPaths(t.TempDir(), "")
	if _, err := Connect(p); !errors.Is(err, runtime.ErrNoDaemon) {
		t.Fatalf("no daemon: %v", err)
	}
	_ = runtime.EnsureDirs(p)
	ln, err := server.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = runtime.WriteDaemonInfo(p, runtime.DaemonInfo{PID: os.Getpid(), Port: port, Version: "v"})
	if _, err := Connect(p); !errors.Is(err, runtime.ErrNoToken) {
		t.Fatalf("no token: %v", err)
	}
	tok, _ := runtime.LoadOrCreateToken(p)
	stopped := make(chan struct{})
	s, err := server.New(server.Config{Port: port, Token: tok, Version: "v", OnStop: func() { close(stopped) }})
	if err != nil {
		t.Fatal(err)
	}
	hs := s.HTTPServer()
	go func() { _ = hs.Serve(ln) }()
	defer hs.Close()

	ctx := context.Background()
	c, err := WaitReady(ctx, p, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.BaseURL(), "http://127.0.0.1:") {
		t.Fatal(c.BaseURL())
	}
	code, err := c.AuthCode(ctx)
	if err != nil || code.ExpiresAt.IsZero() {
		t.Fatalf("%+v %v", code, err)
	}
	if err := c.Do(ctx, "GET", "/api/settings", nil); err == nil || !strings.Contains(err.Error(), "501") {
		t.Fatalf("stub call: %v", err)
	}
	if err := c.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	<-stopped

	// A daemon.json whose port is served by another pid is not trusted.
	_ = runtime.WriteDaemonInfo(p, runtime.DaemonInfo{PID: 1, Port: port})
	if runtime.ProcessAlive(1) {
		c2, err := Connect(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c2.Health(ctx); err == nil {
			t.Fatal("pid mismatch accepted")
		}
	}
	if err := WaitExit(ctx, os.Getpid(), 50*time.Millisecond); err == nil {
		t.Fatal("WaitExit on a live pid returned nil")
	}
}

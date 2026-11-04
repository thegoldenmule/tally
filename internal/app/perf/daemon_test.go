package perf

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/compose"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/model"
	tallyrt "github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/client"
	"github.com/thegoldenmule/tally/internal/store"
)

// daemonRSS runs the composed daemon (every service, as `tally daemon`
// wires it, with the Claude plugin faked and Claude isolated) in this
// process on a copy of the year at src, serves days through its API with
// the bearer token, and reports the process RSS before and after.
func daemonRSS(t *testing.T, src *store.DB, days []model.LocalDate, res *results) {
	t.Helper()
	p := tallyrt.NewPaths(t.TempDir(), "")
	if err := tallyrt.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	if err := src.Backup(context.Background(), p.DB); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	before := rss()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ready := make(chan struct{})
	opts := compose.Options{Plugin: plugintest.NewFake(), IsolateClaude: true}
	start := time.Now()
	go func() {
		done <- app.RunDaemon(ctx, app.DaemonOptions{Paths: p, Version: "0.0.0-perf", Port: 0,
			Logger: slog.New(slog.DiscardHandler), Compose: opts.Wire,
			Ready: func(tallyrt.DaemonInfo) { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("daemon exited: %v", err)
	case <-time.After(60 * time.Second):
		t.Fatal("daemon not ready")
	}
	startup := time.Since(start)
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(app.ShutdownTimeout + 5*time.Second):
			t.Error("daemon did not stop")
		}
	}()
	atStart := rss()
	c, err := client.Connect(p)
	if err != nil {
		t.Fatal(err)
	}
	token, err := tallyrt.ReadToken(p)
	if err != nil {
		t.Fatal(err)
	}
	var slowest time.Duration
	for _, d := range days {
		req, _ := http.NewRequest(http.MethodGet, c.BaseURL()+"/api/days/"+d.String(), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		t0 := time.Now()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if el := time.Since(t0); el > slowest {
			slowest = el
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("daemon GET day %s: %d", d, resp.StatusCode)
		}
	}
	res.note("daemon", fmt.Sprintf("composed daemon on a copy of the year (%s): ready in %s; process RSS %s before, %s once started, %s after serving %d days (slowest %s)",
		filepath.Base(p.DB), ms(startup), before, atStart, rss(), len(days), ms(slowest)))
}

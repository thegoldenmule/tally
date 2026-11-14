package cmd

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
	"github.com/spf13/pflag"

	"github.com/thegoldenmule/tally/internal/api"
	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/api/server"
	"github.com/thegoldenmule/tally/internal/api/system"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/settings"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

type fakeUpdater struct{ calls []string }

func (f *fakeUpdater) st(state apitypes.UpdateState) apitypes.UpdateStatus {
	return apitypes.UpdateStatus{State: state, CurrentVersion: "1.0.0", LatestVersion: "1.1.0", Channel: "stable", Source: "file:///x"}
}
func (f *fakeUpdater) Status() apitypes.UpdateStatus { return f.st(apitypes.UpdateAvailable) }
func (f *fakeUpdater) Check(context.Context) (apitypes.UpdateStatus, error) {
	f.calls = append(f.calls, "check")
	return f.st(apitypes.UpdateAvailable), nil
}
func (f *fakeUpdater) Apply(context.Context) (apitypes.UpdateStatus, error) {
	f.calls = append(f.calls, "apply")
	return f.st(apitypes.UpdateRestarting), nil
}
func (f *fakeUpdater) Rollback(context.Context) (apitypes.UpdateStatus, error) {
	f.calls = append(f.calls, "rollback")
	return f.st(apitypes.UpdateRestarting), nil
}

// startTestDaemon serves the real API (fake plugin manager and updater, a
// real store) on a data dir as if `tally daemon` ran there: daemon.json
// names this process, which is alive.
func startTestDaemon(t *testing.T) (data string, plugin *plugintest.Fake, up *fakeUpdater, db *store.DB) {
	t.Helper()
	data = t.TempDir()
	p := runtime.NewPaths(data, exeSuffix())
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, err := projectors.Registry()
	if err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(context.Background(), p.DB, store.Options{Projections: reg, BackupDir: p.Backups})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	plugin, up = plugintest.NewFake(), &fakeUpdater{}
	plugin.Path = p.ClaudeMarketplace
	ln, err := server.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if err := runtime.WriteDaemonInfo(p, runtime.DaemonInfo{PID: os.Getpid(), Port: port, Version: "test"}); err != nil {
		t.Fatal(err)
	}
	tok, err := runtime.LoadOrCreateToken(p)
	if err != nil {
		t.Fatal(err)
	}
	s, err := server.New(server.Config{Port: port, Token: tok, Version: "test", Deps: api.Deps{System: system.Deps{
		Plugin: plugin, Updates: up, Store: db, Paths: p,
		Settings: func(ctx context.Context) (model.Settings, error) { return settings.Load(ctx, db.ReadDB(), "off") },
	}}})
	if err != nil {
		t.Fatal(err)
	}
	hs := s.HTTPServer()
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	return data, plugin, up, db
}

// runCLI runs `tally <args>` against rootCmd and resets the flag globals.
func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	// pflag keeps Changed between Execute calls; an earlier test's --source
	// must not make this one run the direct path.
	updateCmd.PersistentFlags().VisitAll(func(f *pflag.Flag) { f.Changed = false })
	claudeStatusJSON, updateCheckJSON = false, false
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	t.Cleanup(func() {
		rootCmd.SetOut(nil)
		rootCmd.SetErr(nil)
		rootCmd.SetArgs(nil)
		claudeStatusJSON, claudeDataDir = false, ""
		updateDataDir, updateSource, updateChannel, updateFromFile = "", "", string(model.ChannelStable), ""
		updateCheckJSON, updateRollbackBackup, updateRollbackDBOnly = false, "", false
		rebuildDataDir, rebuildProjections = "", nil
		purgeDataDir, purgeKinds, purgeBefore = "", nil, ""
	})
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), err
}

func init() {
	// Command tests never find, let alone run, the developer's real claude.
	claudeplugin.CLIFallback = false
}

// The claude commands act on the caller's environment (its PATH and
// CLAUDE_CONFIG_DIR), never through the daemon; afterwards a running daemon
// is asked to refresh its status.
func TestClaudeCommandsRunDirectlyAndRefreshTheDaemon(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no claude CLI for the caller
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data, plugin, _, _ := startTestDaemon(t) // its fake has a CLI; the CLI must not use it

	out, err := runCLI(t, "claude", "status", "--json", "--data-dir", data)
	if !errors.Is(err, errClaudeBroken) || !strings.Contains(out, `"found": false`) {
		t.Fatalf("status was answered by the daemon, not the caller's environment: %v\n%s", err, out)
	}
	before := len(plugin.Calls())
	out, err = runCLI(t, "claude", "install", "--data-dir", data)
	if !errors.Is(err, claudeplugin.ErrCLINotFound) || !strings.Contains(out, "claude plugin install tally@tally-local") {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if s, _ := plugin.Status(context.Background()); s.Plugin.Installed {
		t.Fatal("the daemon's manager installed on the CLI's behalf")
	}
	if got := plugin.Calls()[before:]; !slices.Contains(got, "Status") {
		t.Fatalf("daemon was not refreshed: %v", got)
	}
	if _, err := os.Stat(system.PluginLockPath(data)); err != nil {
		t.Fatalf("plugin lock file: %v", err)
	}
}

// A UI action in flight (the daemon's lock) makes the CLI say so.
func TestClaudeCommandRefusesWhileAnActionRuns(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data := t.TempDir()
	fl := flock.New(system.PluginLockPath(data))
	if ok, err := fl.TryLock(); err != nil || !ok {
		t.Fatal(err)
	}
	defer fl.Unlock()
	_, err := runCLI(t, "claude", "repair", "--data-dir", data)
	if err == nil || !strings.Contains(err.Error(), "another plugin action is running") {
		t.Fatalf("err %v", err)
	}
}

// A short hold (the daemon's re-render after an MCP toggle) is waited out:
// the command runs, and here fails only for want of a claude CLI.
func TestClaudeCommandWaitsOutAShortHold(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	data := t.TempDir()
	fl := flock.New(system.PluginLockPath(data))
	if ok, err := fl.TryLock(); err != nil || !ok {
		t.Fatal(err)
	}
	time.AfterFunc(300*time.Millisecond, func() { _ = fl.Unlock() })
	_, err := runCLI(t, "claude", "repair", "--data-dir", data)
	if !errors.Is(err, claudeplugin.ErrCLINotFound) {
		t.Fatalf("err %v, want the missing CLI (the lock was released in time)", err)
	}
}

func TestUpdateCommandsGoThroughTheDaemon(t *testing.T) {
	data, _, up, _ := startTestDaemon(t)
	out, err := runCLI(t, "update", "check", "--data-dir", data)
	if err != nil || !strings.Contains(out, "latest   1.1.0") || !strings.Contains(out, "update available") {
		t.Fatalf("check: %v\n%s", err, out)
	}
	out, err = runCLI(t, "update", "apply", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Update to 1.1.0") {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	out, err = runCLI(t, "update", "rollback", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Rolling back from 1.0.0") {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	if strings.Join(up.calls, ",") != "check,apply,rollback" {
		t.Fatalf("daemon calls %v", up.calls)
	}
	// An explicit --source is "this source, now": the direct path, no daemon.
	if _, err := runCLI(t, "update", "check", "--data-dir", data, "--source", "off"); err == nil {
		t.Fatal("--source off ran through the daemon")
	}
	if len(up.calls) != 3 {
		t.Fatalf("daemon was called for an explicit --source: %v", up.calls)
	}
}

func TestRebuildAndPurgeGoThroughTheDaemon(t *testing.T) {
	data, _, _, db := startTestDaemon(t)
	// The daemon holds daemon.lock in real life; the direct path would
	// refuse. Through the API both work.
	out, err := runCLI(t, "rebuild", "--data-dir", data, "--projection", "settings")
	if err != nil || !strings.Contains(out, "rebuilt settings from") {
		t.Fatalf("rebuild: %v\n%s", err, out)
	}
	out, err = runCLI(t, "rebuild", "--data-dir", data)
	if err != nil || !strings.Contains(out, "rebuilt ") {
		t.Fatalf("rebuild all: %v\n%s", err, out)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := db.PutBlob(context.Background(), store.BlobPrompt, []byte("p"), old); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI(t, "purge", "--data-dir", data, "--kind", "prompt", "--before", "2021-01-01")
	if err != nil || !strings.Contains(out, "purged 1 blobs") {
		t.Fatalf("purge: %v\n%s", err, out)
	}
	if _, err := db.PutBlob(context.Background(), store.BlobCommand, []byte("c"), old); err != nil {
		t.Fatal(err)
	}
	out, err = runCLI(t, "purge", "--data-dir", data, "--kind", "text", "--before", "2021-01-01T00:00:00Z")
	if err != nil || !strings.Contains(out, "purged 1 blobs") {
		t.Fatalf("purge by instant: %v\n%s", err, out)
	}
}

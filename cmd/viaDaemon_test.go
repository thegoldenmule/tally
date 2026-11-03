package cmd

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"tally/internal/api"
	"tally/internal/api/apitypes"
	"tally/internal/api/server"
	"tally/internal/api/system"
	"tally/internal/app/projectors"
	"tally/internal/claudeplugin/plugintest"
	"tally/internal/model"
	"tally/internal/projections/settings"
	"tally/internal/runtime"
	"tally/internal/store"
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

func TestClaudeCommandsGoThroughTheDaemon(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // no claude CLI: only the daemon's fake can answer
	data, plugin, _, _ := startTestDaemon(t)

	out, err := runCLI(t, "claude", "status", "--json", "--data-dir", data)
	if err != nil && !strings.Contains(out, `"health"`) {
		t.Fatalf("status: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"path": "/usr/local/bin/claude"`) {
		t.Fatalf("status was not answered by the daemon:\n%s", out)
	}
	out, err = runCLI(t, "claude", "install", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Installed tally@tally-local") {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if s, _ := plugin.Status(context.Background()); !s.Plugin.Installed {
		t.Fatal("the daemon's manager was not asked to install")
	}
	out, err = runCLI(t, "claude", "repair", "--data-dir", data)
	if err != nil || !strings.Contains(out, "health is ok") {
		t.Fatalf("repair: %v\n%s", err, out)
	}
	out, err = runCLI(t, "claude", "status", "--data-dir", data)
	if err != nil || !strings.Contains(out, "health:      ok") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	out, err = runCLI(t, "claude", "uninstall", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Uninstalled") {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}

	plugin.CLIFound = false
	out, err = runCLI(t, "claude", "install", "--data-dir", data)
	if err == nil || !strings.Contains(out, "claude plugin install tally@tally-local") || !strings.Contains(out, "Run these commands yourself") {
		t.Fatalf("install without CLI: %v\n%s", err, out)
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
	if _, err := runCLI(t, "purge", "--data-dir", data, "--kind", "prompt", "--before", "2021-01-01T00:00:00Z"); err == nil {
		t.Fatal("an RFC 3339 instant is not expressible through the API")
	}
}

package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/update"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

// runUpdate runs `tally update <args>` and returns its output.
func runUpdate(t *testing.T, args ...string) (string, error) {
	t.Helper()
	updateDataDir, updateSource, updateChannel, updateFromFile = "", "", string(model.ChannelStable), ""
	updateCheckJSON, updateRollbackBackup, updateRollbackDBOnly = false, "", false
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(append([]string{"update"}, args...))
	t.Cleanup(func() { rootCmd.SetArgs(nil); rootCmd.SetOut(nil); rootCmd.SetErr(nil) })
	err := rootCmd.ExecuteContext(context.Background())
	return out.String(), err
}

func TestUpdateCommands(t *testing.T) {
	k := updatetest.NewKey(t)
	old := update.TrustedKeys
	update.TrustedKeys = k.PublicLine()
	t.Cleanup(func() { update.TrustedKeys = old })
	oldVersion := rootCmd.Version
	rootCmd.Version = "1.0.0"
	t.Cleanup(func() { rootCmd.Version = oldVersion })

	rels := t.TempDir()
	updatetest.Write(t, rels, updatetest.Release{Tag: "v1.1.0", Binary: []byte("v1.1.0"), Key: &k})
	archive := updatetest.Write(t, t.TempDir(), updatetest.Release{Tag: "v1.2.0", Binary: []byte("v1.2.0"), Key: &k})
	suffix := ""
	if goruntime.GOOS == "windows" {
		suffix = ".exe"
	}
	data := t.TempDir()
	p := runtime.NewPaths(data, suffix)
	if err := os.MkdirAll(filepath.Dir(p.Bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Bin, []byte("v1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := update.FileURL(rels)

	out, err := runUpdate(t, "check", "--data-dir", data, "--source", src)
	if err != nil || !strings.Contains(out, "latest   1.1.0") || !strings.Contains(out, "update available") {
		t.Fatalf("check: %v\n%s", err, out)
	}
	out, err = runUpdate(t, "check", "--data-dir", data, "--source", src, "--json")
	if err != nil || !strings.Contains(out, `"available": true`) {
		t.Fatalf("check --json: %v\n%s", err, out)
	}
	if _, err := runUpdate(t, "check", "--data-dir", data); !errors.Is(err, update.ErrDisabled) {
		t.Fatalf("default source in tests is off: %v", err)
	}
	if _, err := runUpdate(t, "check", "--data-dir", data, "--source", src, "--channel", "nightly"); err == nil {
		t.Fatal("bad channel accepted")
	}

	out, err = runUpdate(t, "apply", "--data-dir", data, "--source", src)
	if err != nil || !strings.Contains(out, "Installed tally 1.1.0 (was 1.0.0)") {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(p.Bin); string(b) != "v1.1.0" {
		t.Fatalf("bin = %q", b)
	}

	// A second install waits for the first one's update-ok.
	if _, err := runUpdate(t, "--data-dir", data, "--from-file", archive); !errors.Is(err, update.ErrBusy) {
		t.Fatalf("install while pending: %v", err)
	}
	if _, err := update.MarkOK(p.UpdateState, "1.1.0", time.Now()); err != nil {
		t.Fatal(err)
	}
	out, err = runUpdate(t, "--data-dir", data, "--from-file", archive)
	if err != nil || !strings.Contains(out, "Installed tally 1.2.0") {
		t.Fatalf("--from-file: %v\n%s", err, out)
	}

	out, err = runUpdate(t, "rollback", "--data-dir", data)
	if err != nil || !strings.Contains(out, "Rolled back from 1.2.0 to 1.0.0") {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(p.Bin); string(b) != "v1.1.0" {
		t.Fatalf("bin after rollback = %q (tally.prev holds the binary replaced last)", b)
	}
	if _, err := runUpdate(t, "rollback", "--data-dir", data); !errors.Is(err, update.ErrNoPrevious) {
		t.Fatalf("second rollback: %v", err)
	}

	out, err = runUpdate(t)
	if err != nil || !strings.Contains(out, "--from-file") {
		t.Fatalf("help: %v\n%s", err, out)
	}
}

func TestUpdateRollbackRefusesWhileDaemonRuns(t *testing.T) {
	data := t.TempDir()
	p := runtime.NewPaths(data, "")
	unlock, err := update.LockOffline(p) // stands in for the running daemon
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := runUpdate(t, "rollback", "--data-dir", data); !errors.Is(err, update.ErrDaemonRunning) {
		t.Fatalf("got %v", err)
	}
}

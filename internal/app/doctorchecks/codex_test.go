package doctorchecks_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/app/doctorchecks"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/codex"
	"github.com/thegoldenmule/tally/internal/store"
)

func init() {
	// These tests never find, let alone run, the developer's real codex.
	missing := filepath.Join(os.TempDir(), "tally-doctor-tests-no-codex", "codex")
	doctorchecks.CodexClient = func(doctor.Env) *codexcli.Client { return codexcli.New(codexcli.Config{CLI: missing}) }
}

func TestCodexSessionsResult(t *testing.T) {
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-time.Minute)
	if r := doctorchecks.CodexSessionsResult(nil, now); r.Status != doctor.Skip {
		t.Fatalf("no reader: %+v", r)
	}
	if r := doctorchecks.CodexSessionsResult(&codex.Stats{Enabled: true}, now); r.Status != doctor.OK || !strings.Contains(r.Detail, "first pass") {
		t.Fatalf("no pass yet: %+v", r)
	}
	if r := doctorchecks.CodexSessionsResult(&codex.Stats{Enabled: true, Passes: 1, Home: "/nowhere", LastPass: &recent}, now); r.Status != doctor.OK ||
		!strings.Contains(r.Detail, "no Codex sessions at /nowhere") {
		t.Fatalf("home missing is not a failure: %+v", r)
	}
	ok := codex.Stats{Enabled: true, Passes: 2, Home: "/h", HomeFound: true, Files: 3, Threads: 3, LastPass: &recent,
		LastActivity: &recent, NewestCLIVersion: codexcli.TestedVersion}
	if r := doctorchecks.CodexSessionsResult(&ok, now); r.Status != doctor.OK || !strings.Contains(r.Detail, "3 threads") ||
		!strings.Contains(r.Detail, "newest cli_version 0.169.0") {
		t.Fatalf("ok: %+v", r)
	}

	newer := ok
	newer.NewestCLIVersion = "0.170.0"
	if r := doctorchecks.CodexSessionsResult(&newer, now); r.Status != doctor.Warn || !strings.Contains(r.Detail, "Codex 0.170.0 is newer than 0.169.0") || r.Fix == "" {
		t.Fatalf("untested version: %+v", r)
	}

	failing := ok
	failing.Errors, failing.LastError = 2, "rollout-x.jsonl: permission denied"
	if r := doctorchecks.CodexSessionsResult(&failing, now); r.Status != doctor.Warn || !strings.Contains(r.Detail, "permission denied") {
		t.Fatalf("errors: %+v", r)
	}

	stuck := ok
	old := now.Add(-time.Hour)
	stuck.LastPass = &old
	if r := doctorchecks.CodexSessionsResult(&stuck, now); r.Status != doctor.Warn || !strings.Contains(r.Detail, "last full scan finished 1h0m0s ago") {
		t.Fatalf("stuck: %+v", r)
	}
}

func TestCodexMCPResult(t *testing.T) {
	srv := func(cmd string, args ...string) *codexcli.Server {
		return &codexcli.Server{Name: "tally", Enabled: true, Transport: codexcli.Transport{Type: "stdio", Command: cmd, Args: args}}
	}
	for _, c := range []struct {
		name   string
		r      codexcli.Registration
		mode   claudeplugin.MCPMode
		status doctor.Status
		want   string
	}{
		{"no codex", codexcli.Registration{State: codexcli.StateNoCLI}, claudeplugin.MCPOn, doctor.OK, "codex CLI not found"},
		{"absent", codexcli.Registration{State: codexcli.StateAbsent}, claudeplugin.MCPOn, doctor.OK, "`tally codex mcp on` registers it"},
		{"registered", codexcli.Registration{State: codexcli.StateRegistered, Ours: true, Server: srv("/d/bin/tally", "mcp", "--data-dir", "/d")},
			claudeplugin.MCPOn, doctor.OK, "registered with Codex (/d/bin/tally mcp --data-dir /d)"},
		{"registered, mcp off", codexcli.Registration{State: codexcli.StateRegistered, Ours: true, Server: srv("/d/bin/tally")},
			claudeplugin.MCPOff, doctor.OK, "mcp.enabled is off"},
		{"older binary", codexcli.Registration{State: codexcli.StateOther, Ours: true, Server: srv("/old/tally", "mcp", "--data-dir", "/d")},
			claudeplugin.MCPOn, doctor.Warn, "another binary"},
		{"foreign", codexcli.Registration{State: codexcli.StateOther, Server: srv("/opt/other")}, claudeplugin.MCPOn, doctor.Warn, "another MCP server named tally (/opt/other)"},
	} {
		r := doctorchecks.CodexMCPResult(c.r, c.mode)
		if r.Status != c.status || !strings.Contains(r.Detail, c.want) {
			t.Errorf("%s: %+v", c.name, r)
		}
		if c.name == "foreign" && !strings.Contains(r.Fix, "tally codex mcp on --replace") {
			t.Errorf("foreign fix: %q", r.Fix)
		}
	}
}

// The checks themselves: codex_sessions skips while codex.enabled is off;
// codex_mcp reports a missing codex as information.
func TestCodexChecks(t *testing.T) {
	ctx := context.Background()
	p := runtime.NewPaths(t.TempDir(), "")
	env := doctor.Env{Paths: p, Version: "0.0.0-test", Now: time.Now}
	r := run(t, env)
	if r["codex_mcp"].Status != doctor.OK || !strings.Contains(r["codex_mcp"].Detail, "codex CLI not found") {
		t.Fatalf("codex_mcp: %+v", r["codex_mcp"])
	}
	if r["codex_sessions"].Status != doctor.Skip || !strings.Contains(r["codex_sessions"].Detail, "daemon not running") {
		t.Fatalf("codex_sessions without a daemon: %+v", r["codex_sessions"])
	}

	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, _ := projectors.Registry()
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	dr, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "codex.enabled", Value: json.RawMessage(`false`)},
		events.Meta{OccurredAt: time.Now(), Source: events.SourceUser})
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	r = run(t, env)
	if r["codex_sessions"].Status != doctor.Skip || !strings.Contains(r["codex_sessions"].Detail, "codex.enabled") {
		t.Fatalf("codex_sessions while off: %+v", r["codex_sessions"])
	}
}

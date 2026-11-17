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

	"github.com/thegoldenmule/tally/internal/api/system/codexsvc"
	"github.com/thegoldenmule/tally/internal/app/doctorchecks"
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/claudeplugin"
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
	"github.com/thegoldenmule/tally/internal/store"
)

// TestMain keeps every test here (Checks includes codex_mcp) away from the
// developer's Codex: the client is the production one but names a codex
// that does not exist, the lookup never searches the usual install
// locations, and CODEX_HOME is a scratch folder.
func TestMain(m *testing.M) {
	codexcli.CLIFallback = false
	scratch, err := os.MkdirTemp("", "tally-doctorchecks-tests")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("CODEX_HOME", filepath.Join(scratch, "codex-home"))
	missing := filepath.Join(scratch, "no-codex", "codex")
	doctorchecks.CodexClient = func(env doctor.Env) *codexcli.Client {
		return codexsvc.NewClient(env.Paths, codexcli.Config{CLI: missing})
	}
	code := m.Run()
	_ = os.RemoveAll(scratch)
	os.Exit(code)
}

func run(t *testing.T, env doctor.Env) map[string]doctor.Result {
	t.Helper()
	out := map[string]doctor.Result{}
	for _, r := range doctor.Run(context.Background(), env, doctorchecks.Checks()).Results {
		out[r.Name] = r
	}
	return out
}

func TestChecks(t *testing.T) {
	fake := plugintest.NewFake()
	doctorchecks.PluginManager = func(doctor.Env, *store.DB) (claudeplugin.Manager, error) { return fake, nil }
	ctx := context.Background()
	p := runtime.NewPaths(t.TempDir(), "")
	env := doctor.Env{Paths: p, Version: "0.0.0-test", Now: time.Now}

	// No database yet.
	r := run(t, env)
	if r["database"].Status != doctor.Skip || r["settings"].Status != doctor.Skip || r["ingest"].Status != doctor.Skip {
		t.Fatalf("empty dir: %+v", r)
	}
	if r["calendar_secrets"].Status != doctor.OK {
		t.Fatalf("secrets: %+v", r["calendar_secrets"])
	}

	// A current database with one invalid stored setting.
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, _ := projectors.Registry()
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	dr, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "grid_minutes", Value: json.RawMessage(`7`)},
		events.Meta{OccurredAt: time.Now(), Source: events.SourceUser})
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	r = run(t, env)
	if r["database"].Status != doctor.OK {
		t.Fatalf("database: %+v", r["database"])
	}
	// The fix names the UI's Settings → Preferences section, where the form is.
	if r["settings"].Status != doctor.Warn || !strings.Contains(r["settings"].Detail, "grid_minutes") || !strings.Contains(r["settings"].Fix, "Settings → Preferences") {
		t.Fatalf("settings: %+v", r["settings"])
	}

	// A schema newer than this binary.
	if _, err := d.WriteDB().Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, doctorchecks.BinarySchemaVersion()+1); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	r = run(t, env)
	if r["database"].Status != doctor.Fail || !strings.Contains(r["database"].Detail, "newer than this binary") {
		t.Fatalf("schema newer: %+v", r["database"])
	}

	// Plaintext calendar secrets.
	if err := os.WriteFile(filepath.Join(p.DataDir, calendar.SecretsFileName), []byte(`{"a":"b"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r = run(t, env); r["calendar_secrets"].Status != doctor.Warn {
		t.Fatalf("secrets: %+v", r["calendar_secrets"])
	}
	if r["claude_plugin"].Name != "claude_plugin" || r["claude_plugin"].Status == "" {
		t.Fatalf("plugin: %+v", r["claude_plugin"])
	}
}

// The claude_plugin check reports the MCP switch and whether .mcp.json is
// rendered, and warns when they disagree.
func TestClaudePluginMCP(t *testing.T) {
	ctx := context.Background()
	fake := plugintest.NewFake()
	doctorchecks.PluginManager = func(doctor.Env, *store.DB) (claudeplugin.Manager, error) { return fake, nil }
	p := runtime.NewPaths(t.TempDir(), "")
	env := doctor.Env{Paths: p, Version: "0.0.0-test", Now: time.Now}
	if _, err := fake.Render(ctx); err != nil {
		t.Fatal(err)
	}
	if err := fake.Install(ctx); err != nil { // health ok
		t.Fatal(err)
	}
	if r := run(t, env)["claude_plugin"]; !strings.Contains(r.Detail, "mcp: unknown, rendered: no") || r.Status != doctor.OK {
		t.Fatalf("no database: %+v", r)
	}

	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, _ := projectors.Registry()
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	mcpFile := filepath.Join(p.ClaudeMarketplace, filepath.FromSlash(claudeplugin.MCPFile))
	if err := os.MkdirAll(filepath.Dir(mcpFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpFile, []byte(`{"mcpServers":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	if r := run(t, env)["claude_plugin"]; !strings.Contains(r.Detail, "mcp: on, rendered: yes") || r.Status != doctor.OK {
		t.Fatalf("default on, rendered: %+v", r)
	}

	d, err = store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	dr, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "mcp.enabled", Value: json.RawMessage(`false`)},
		events.Meta{OccurredAt: time.Now(), Source: events.SourceUser})
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	r := run(t, env)["claude_plugin"]
	if !strings.Contains(r.Detail, "mcp: off, rendered: yes") || r.Status != doctor.Warn || !strings.Contains(r.Fix, "tally restart") {
		t.Fatalf("off but rendered: %+v", r)
	}
	if err := os.Remove(mcpFile); err != nil {
		t.Fatal(err)
	}
	if r := run(t, env)["claude_plugin"]; !strings.Contains(r.Detail, "mcp: off, rendered: no") || r.Status != doctor.OK {
		t.Fatalf("off, not rendered: %+v", r)
	}
}

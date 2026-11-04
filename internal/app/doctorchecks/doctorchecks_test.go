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
	"github.com/thegoldenmule/tally/internal/claudeplugin/plugintest"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/runtime/doctor"
	"github.com/thegoldenmule/tally/internal/sources/calendar"
	"github.com/thegoldenmule/tally/internal/store"
)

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
	if r["settings"].Status != doctor.Warn || !strings.Contains(r["settings"].Detail, "grid_minutes") {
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

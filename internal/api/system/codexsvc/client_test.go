package codexsvc_test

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
	"github.com/thegoldenmule/tally/internal/app/projectors"
	"github.com/thegoldenmule/tally/internal/codexcli"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/runtime"
	"github.com/thegoldenmule/tally/internal/store"
)

func TestHomeForAndNewClient(t *testing.T) {
	envHome := filepath.Join(t.TempDir(), "env-codex")
	t.Setenv("CODEX_HOME", envHome)
	p := runtime.NewPaths(t.TempDir(), "")

	// No database: $CODEX_HOME, like the daemon without the setting.
	if got := codexsvc.HomeFor(ctx, p); got != envHome {
		t.Fatalf("no database: %q, want %q", got, envHome)
	}

	// codex.home stored: that folder, for every client of this data dir.
	setHome := filepath.Join(t.TempDir(), "set-codex")
	if err := runtime.EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	reg, _ := projectors.Registry()
	d, err := store.Open(ctx, p.DB, store.Options{Projections: reg, Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	v, _ := json.Marshal(setHome)
	dr, _ := events.NewDraft(events.SettingsStream, events.SettingsChangedV1{Key: "codex.home", Value: v},
		events.Meta{OccurredAt: time.Now(), Source: events.SourceUser})
	if _, err := d.Append(ctx, []events.Draft{dr}); err != nil {
		t.Fatal(err)
	}
	_ = d.Close()
	if got := codexsvc.HomeFor(ctx, p); got != setHome {
		t.Fatalf("with codex.home: %q, want %q", got, setHome)
	}

	f := &fakeCodex{servers: map[string][]string{}}
	var homes []string
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := codexsvc.NewClient(p, codexcli.Config{CLI: self, Dir: t.TempDir(),
		Run: func(cx context.Context, env []string, dir, exe string, args ...string) ([]byte, error) {
			for _, kv := range env {
				if h, ok := strings.CutPrefix(kv, "CODEX_HOME="); ok {
					homes = append(homes, h)
				}
			}
			return f.run(cx, env, dir, exe, args...)
		}})
	r, err := c.Registration(ctx, p.DataDir, filepath.Join(t.TempDir(), "tally"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(ctx, r); err != nil {
		t.Fatal(err)
	}
	if len(homes) != 2 || homes[0] != setHome || homes[1] != setHome {
		t.Errorf("CODEX_HOME of the calls %q, want %s each", homes, setHome)
	}
	if _, err := os.Stat(codexcli.LockPath(p.DataDir)); err != nil {
		t.Errorf("Register did not take the Codex lock: %v", err)
	}
}
